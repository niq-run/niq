package baseworker

import (
	"context"
	"fmt"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// InboxBackend is the activation-scoped receive endpoint understood by BaseWorker.
// It is the shared coreworker.Inbox contract plus Close; the concrete
// implementation lives in core/runtime/inbox and is injected by the runtime
// layer so core/kit stays below core/runtime in the layering.
type InboxBackend interface {
	coreworker.Inbox
	coreworker.InternalSink
	Close() error
}

// InboxOpener builds one activation's inbox. The deployment runtime supplies
// it; the activation input source (ExternalSource/lease) is bound by the opener
// rather than passed through a transport channel.
type InboxOpener func(ctx context.Context, workerID string) (InboxBackend, error)

// Inbox is one activation's mailbox-backed delivery stream. Custom worker
// loops consume it with ServeInbox, which acknowledges each delivery only
// after its handler returns (window 1).
type Inbox struct {
	backend   InboxBackend
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// Take claims the next delivery from this activation's inbox.
func (in *Inbox) Take(ctx context.Context) (coreworker.Delivery, error) {
	if in == nil || in.backend == nil {
		return coreworker.Delivery{}, coreworker.ErrInboxClosed
	}
	return in.backend.Take(ctx)
}

// Submit enqueues a local-only internal event into this activation's
// self-inbound sink.
func (in *Inbox) Submit(ctx context.Context, evt coreworker.InternalEvent) error {
	if in == nil || in.backend == nil {
		return fmt.Errorf("baseworker: no inbox")
	}
	return in.backend.Submit(ctx, evt)
}

// Ack marks the delivery processed and releases the next queued event.
func (in *Inbox) Ack(seq uint64) {
	if in != nil && in.backend != nil {
		in.backend.Ack(seq)
	}
}

// CloseInbound stops accepting new external and internal events while keeping
// already accepted deliveries drainable.
func (in *Inbox) CloseInbound() {
	if in != nil && in.backend != nil {
		in.backend.CloseInbound()
	}
}

// Drain waits until inbound is closed and all accepted deliveries have been
// acknowledged.
func (in *Inbox) Drain(ctx context.Context) error {
	if in == nil || in.backend == nil {
		return nil
	}
	return in.backend.Drain(ctx)
}

// Idle reports whether the activation's mailbox has no queued events and no
// unacknowledged delivery. An Inbox without a mailbox is idle.
func (in *Inbox) Idle() bool {
	if in == nil || in.backend == nil {
		return true
	}
	return in.backend.Idle()
}

// InboxIdle reports the delivery half of this worker's idle facts: whether
// the current activation's inbox is idle. A worker without an open inbox is
// reported idle. The worker's own semantic Idle is reported separately.
func (w *BaseWorker) InboxIdle() bool {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in == nil {
		return true
	}
	return in.Idle()
}

// Close closes the inbox backend and signals lifecycle watchers. Idempotent.
func (in *Inbox) Close() error {
	if in == nil || in.backend == nil {
		return nil
	}
	in.closeOnce.Do(func() {
		in.closeErr = in.backend.Close()
		if in.done != nil {
			close(in.done)
		}
	})
	return in.closeErr
}

// SetInboxOpener injects the activation inbox backend factory. The runtime layer
// (standalone assembly or distributed worker-runtime) must supply it before
// Start / OpenInbox; there is no built-in fallback inbox.
func (w *BaseWorker) SetInboxOpener(op InboxOpener) {
	w.inboxOpener = op
}

// OpenInbox creates this activation's inbox over the injected backend
// and returns its single delivery stream. The runtime must have injected a
// inbox opener with SetInboxOpener; there is no fallback. Cancelling ctx
// closes the inbox.
func (w *BaseWorker) OpenInbox(ctx context.Context) (*Inbox, error) {
	if w.inboxOpener == nil {
		return nil, fmt.Errorf("baseworker: %s has no inbox opener injected", w.ID())
	}
	backend, err := w.inboxOpener(ctx, w.ID())
	if err != nil {
		return nil, fmt.Errorf("baseworker: %s open inbox: %w", w.ID(), err)
	}
	in := &Inbox{backend: backend, done: make(chan struct{})}
	b := w.bus()
	b.mu.Lock()
	b.inbox = in
	b.mu.Unlock()
	if ctxDone := ctx.Done(); ctxDone != nil {
		go func() {
			select {
			case <-ctxDone:
				_ = in.Close()
			case <-in.done:
			}
		}()
	}
	return in, nil
}

// CloseInbox closes the current activation inbox, if any. Workers that own a
// custom event loop call it from Stop so the mailbox/source/lease is released
// synchronously instead of waiting for the context watcher goroutine.
func (w *BaseWorker) CloseInbox() {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in != nil {
		_ = in.Close()
	}
}

// DetachInbox forgets the activation inbox if it is still the current one. It
// is called after a successful graceful shutdown has closed the mailbox, so
// diagnostics and later SelfSink calls see no open activation.
func (w *BaseWorker) DetachInbox(in *Inbox) {
	b := w.bus()
	b.mu.Lock()
	if b.inbox == in {
		b.inbox = nil
	}
	b.mu.Unlock()
}

// SelfSink returns the current activation's self-inbound sink, or nil when no
// inbox is open.
func (w *BaseWorker) SelfSink() coreworker.InternalSink {
	b := w.bus()
	b.mu.Lock()
	in := b.inbox
	b.mu.Unlock()
	if in == nil {
		return nil
	}
	return in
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
		d, err := in.Take(ctx)
		if err != nil {
			return
		}
		handle(ctx, d)
		in.Ack(d.Seq)
	}
}

// ServeInbox consumes deliveries, applies the lazy-restore gate, invokes
// handle synchronously and acknowledges only after the handler returns.
func (w *BaseWorker) ServeInbox(ctx context.Context, in *Inbox, handle func(context.Context, event.Event)) {
	if in == nil {
		return
	}
	for {
		d, err := in.Take(ctx)
		if err != nil {
			return
		}
		if d.Internal == nil && w.PrepareEvent(d.Event) {
			handle(ctx, d.Event)
		}
		in.Ack(d.Seq)
	}
}

// serveSteps is the standard Step loop over an inbox. Step applies the
// lazy-restore gate itself, so no pre-check is duplicated here.
func (w *BaseWorker) serveSteps(ctx context.Context, in *Inbox) {
	if in == nil {
		return
	}
	for {
		d, err := in.Take(ctx)
		if err != nil {
			return
		}
		w.Step(d.Event)
		in.Ack(d.Seq)
	}
}
