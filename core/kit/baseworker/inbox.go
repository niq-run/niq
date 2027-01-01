package baseworker

import (
	"context"
	"errors"
	"fmt"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Mailbox is the activation-scoped receive endpoint understood by BaseWorker.
// It is the shared coreworker.Mailbox contract plus Close; the concrete
// implementation lives in core/runtime/mailbox and is injected by the runtime
// layer so core/kit stays below core/runtime in the layering.
type Mailbox interface {
	coreworker.Mailbox
	Close() error
}

// MailboxOpener builds one activation's mailbox. The runtime layer supplies
// it; it receives the already-built ConfigPatcher for the worker's declaration
// writer.
type MailboxOpener func(ctx context.Context, workerID string, ch corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (Mailbox, error)

// Inbox is one activation's mailbox-backed delivery stream. Custom worker
// loops consume it with ServeInbox, which acknowledges each delivery only
// after its handler returns (window 1).
type Inbox struct {
	mb         Mailbox
	deliveries <-chan coreworker.Delivery
}

// Ack marks the delivery processed and releases the next queued event.
func (in *Inbox) Ack(seq uint64) {
	if in != nil && in.mb != nil {
		in.mb.Ack(seq)
	}
}

// Idle reports whether the activation's mailbox has no queued events and no
// unacknowledged delivery. An Inbox without a mailbox is idle.
func (in *Inbox) Idle() bool {
	if in == nil || in.mb == nil {
		return true
	}
	return in.mb.Idle()
}

// MailboxIdle reports the delivery half of this worker's idle facts: whether
// the current activation's mailbox is idle. A worker without an open inbox is
// reported idle. The worker's own semantic Idle is reported separately.
func (w *BaseWorker) MailboxIdle() bool {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in == nil {
		return true
	}
	return in.Idle()
}

// Close closes the mailbox and its injected bus channel. Idempotent.
func (in *Inbox) Close() error {
	if in == nil || in.mb == nil {
		return nil
	}
	return in.mb.Close()
}

// Subscribe persists the worker's runtime subscription list through the
// mailbox's ConfigPatcher and hot-applies it after a successful write.
func (in *Inbox) Subscribe(ctx context.Context, patterns []event.EventPattern) error {
	if in == nil || in.mb == nil {
		return ErrConfigUnavailable
	}
	err := in.mb.Subscribe(ctx, patterns)
	if errors.Is(err, coreworker.ErrConfigUnavailable) {
		return fmt.Errorf("%w: no declaration writer", ErrConfigUnavailable)
	}
	return err
}

// configPatcherFunc adapts the legacy func-shaped BaseWorker patch hook to a
// context-aware ConfigPatcher for the mailbox.
type configPatcherFunc func(map[string]any) error

func (f configPatcherFunc) PatchConfig(_ context.Context, patch map[string]any) error {
	return f(patch)
}

// SetMailboxOpener injects the activation mailbox factory. The runtime layer
// (standalone assembly or distributed worker-runtime) supplies it; without one
// BaseWorker falls back to a direct pass-through inbox.
func (w *BaseWorker) SetMailboxOpener(op MailboxOpener) {
	w.mailboxOpener = op
}

// OpenInbox creates this activation's mailbox over the worker's bus channel
// and returns its single delivery stream. Cancelling ctx closes the mailbox.
func (w *BaseWorker) OpenInbox(ctx context.Context) (*Inbox, error) {
	if w.Channel == nil {
		return nil, fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	var patcher coreworker.ConfigPatcher
	if w.patchConfig != nil {
		patcher = configPatcherFunc(w.patchConfig)
	}
	var (
		mb  Mailbox
		err error
	)
	if w.mailboxOpener != nil {
		mb, err = w.mailboxOpener(ctx, w.ID(), w.Channel, patcher)
	} else {
		mb, err = newPassThroughInbox(ctx, w.Channel, patcher)
	}
	if err != nil {
		return nil, fmt.Errorf("baseworker: %s open mailbox: %w", w.ID(), err)
	}
	deliveries, err := mb.Receive(ctx)
	if err != nil {
		_ = mb.Close()
		return nil, fmt.Errorf("baseworker: %s receive mailbox: %w", w.ID(), err)
	}
	in := &Inbox{mb: mb, deliveries: deliveries}
	b := w.bus()
	b.mu.Lock()
	b.inbox = in
	b.mu.Unlock()
	return in, nil
}

// Subscribe changes the current activation's runtime subscription through the
// injected declaration patcher. It returns ErrConfigUnavailable when no inbox
// or declaration writer is wired.
func (w *BaseWorker) Subscribe(ctx context.Context, patterns []event.EventPattern) error {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in == nil {
		return ErrConfigUnavailable
	}
	return in.Subscribe(ctx, patterns)
}

// ServeInbox consumes deliveries, applies the lazy-restore gate, invokes
// handle synchronously and acknowledges only after the handler returns.
func (w *BaseWorker) ServeInbox(ctx context.Context, in *Inbox, handle func(context.Context, event.Event)) {
	if in == nil {
		return
	}
	for {
		select {
		case d, ok := <-in.deliveries:
			if !ok {
				return
			}
			if w.PrepareEvent(d.Event) {
				handle(ctx, d.Event)
			}
			in.Ack(d.Seq)
		case <-ctx.Done():
			return
		}
	}
}

// serveSteps is the standard Step loop over an inbox. Step applies the
// lazy-restore gate itself, so no pre-check is duplicated here.
func (w *BaseWorker) serveSteps(ctx context.Context, in *Inbox) {
	if in == nil {
		return
	}
	for {
		select {
		case d, ok := <-in.deliveries:
			if !ok {
				return
			}
			w.Step(d.Event)
			in.Ack(d.Seq)
		case <-ctx.Done():
			return
		}
	}
}

// passThroughInbox is the embedded / unit-test fallback: it reads the raw
// channel directly and wraps events in Deliveries for ServeInbox compatibility.
// It tracks the single in-flight delivery so Idle has the same meaning as the
// production mailbox. Production deployments inject the real mailbox.
type passThroughInbox struct {
	ch        corebus.WorkerSideChannel
	raw       <-chan event.Event
	patcher   coreworker.ConfigPatcher
	out       chan coreworker.Delivery
	ctx       context.Context
	mu        sync.Mutex
	seq       uint64
	inFlight  uint64
	sub       []event.EventPattern
	closeOnce sync.Once
}

func newPassThroughInbox(ctx context.Context, ch corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (Mailbox, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := ch.Receive(ctx)
	if err != nil {
		return nil, err
	}
	p := &passThroughInbox{ch: ch, raw: raw, patcher: patcher, out: make(chan coreworker.Delivery), ctx: ctx}
	go p.pump(raw)
	return p, nil
}

func (p *passThroughInbox) pump(raw <-chan event.Event) {
	defer close(p.out)
	for {
		select {
		case <-p.ctx.Done():
			return
		case evt, ok := <-raw:
			if !ok {
				return
			}
			p.mu.Lock()
			p.seq++
			seq := p.seq
			p.inFlight = seq
			d := coreworker.Delivery{Event: evt, Seq: seq}
			p.mu.Unlock()
			select {
			case p.out <- d:
			case <-p.ctx.Done():
				p.mu.Lock()
				if p.inFlight == seq {
					p.inFlight = 0
				}
				p.mu.Unlock()
				return
			}
		}
	}
}

func (p *passThroughInbox) Receive(context.Context) (<-chan coreworker.Delivery, error) {
	return p.out, nil
}

func (p *passThroughInbox) Ack(seq uint64) {
	p.mu.Lock()
	if p.inFlight == seq {
		p.inFlight = 0
	}
	p.mu.Unlock()
}

func (p *passThroughInbox) Idle() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inFlight == 0 && len(p.raw) == 0
}

func (p *passThroughInbox) Subscribe(ctx context.Context, patterns []event.EventPattern) error {
	if p.patcher == nil {
		return coreworker.ErrConfigUnavailable
	}
	next := make([]event.EventPattern, len(patterns))
	copy(next, patterns)
	if err := p.patcher.PatchConfig(ctx, map[string]any{"subscribe": next}); err != nil {
		return err
	}
	p.mu.Lock()
	p.sub = next
	p.mu.Unlock()
	return nil
}

func (p *passThroughInbox) Close() error {
	var err error
	p.closeOnce.Do(func() { err = p.ch.Close() })
	return err
}

var _ Mailbox = (*passThroughInbox)(nil)
