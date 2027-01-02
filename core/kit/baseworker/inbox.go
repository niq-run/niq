package baseworker

import (
	"context"
	"errors"
	"fmt"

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

// SubmitInternal enqueues a local-only internal event into this activation's
// mailbox self-inbound stream.
func (in *Inbox) SubmitInternal(ctx context.Context, evt coreworker.InternalEvent) error {
	if in == nil || in.mb == nil {
		return fmt.Errorf("baseworker: no mailbox")
	}
	return in.mb.SubmitInternal(ctx, evt)
}

// Ack marks the delivery processed and releases the next queued event.
func (in *Inbox) Ack(seq uint64) {
	if in != nil && in.mb != nil {
		in.mb.Ack(seq)
	}
}

// CloseInbound stops accepting new external and internal events while keeping
// already accepted deliveries drainable.
func (in *Inbox) CloseInbound() {
	if in != nil && in.mb != nil {
		in.mb.CloseInbound()
	}
}

// Drain waits until inbound is closed and all accepted deliveries have been
// acknowledged.
func (in *Inbox) Drain(ctx context.Context) error {
	if in == nil || in.mb == nil {
		return nil
	}
	return in.mb.Drain(ctx)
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
// (standalone assembly or distributed worker-runtime) must supply it before
// Start / OpenInbox; there is no built-in fallback mailbox.
func (w *BaseWorker) SetMailboxOpener(op MailboxOpener) {
	w.mailboxOpener = op
}

// OpenInbox creates this activation's mailbox over the worker's bus channel
// and returns its single delivery stream. The runtime must have injected a
// mailbox opener with SetMailboxOpener; there is no fallback. Cancelling ctx
// closes the mailbox.
func (w *BaseWorker) OpenInbox(ctx context.Context) (*Inbox, error) {
	if w.Channel == nil {
		return nil, fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	if w.mailboxOpener == nil {
		return nil, fmt.Errorf("baseworker: %s has no mailbox opener injected", w.ID())
	}
	var patcher coreworker.ConfigPatcher
	if w.patchConfig != nil {
		patcher = configPatcherFunc(w.patchConfig)
	}
	mb, err := w.mailboxOpener(ctx, w.ID(), w.Channel, patcher)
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

// DetachInbox forgets the activation inbox if it is still the current one. It
// is called after a successful graceful shutdown has closed the mailbox, so
// diagnostics and later SubmitInternal calls see no open activation.
func (w *BaseWorker) DetachInbox(in *Inbox) {
	b := w.bus()
	b.mu.Lock()
	if b.inbox == in {
		b.inbox = nil
	}
	b.mu.Unlock()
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

// SubmitInternal enqueues a local-only internal event into the current
// activation's mailbox. It fails when no activation inbox is open.
func (w *BaseWorker) SubmitInternal(ctx context.Context, evt coreworker.InternalEvent) error {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in == nil {
		return fmt.Errorf("baseworker: %s has no open inbox", w.ID())
	}
	return in.SubmitInternal(ctx, evt)
}

// ServeDeliveries consumes raw deliveries until the stream closes or ctx is
// done. The handler is responsible for external event restore gates and for
// dispatch of internal events; Ack is still issued only after the handler
// returns.
func (w *BaseWorker) ServeDeliveries(ctx context.Context, in *Inbox, handle func(context.Context, coreworker.Delivery)) {
	if in == nil {
		return
	}
	for {
		select {
		case d, ok := <-in.deliveries:
			if !ok {
				return
			}
			handle(ctx, d)
			in.Ack(d.Seq)
		case <-ctx.Done():
			return
		}
	}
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
			if d.Internal == nil && w.PrepareEvent(d.Event) {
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
