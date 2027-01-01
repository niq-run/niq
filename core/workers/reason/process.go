package reason

import (
	"context"
	"log"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// - worker.ready/gone: learn/forget a worker's tools & events
// - tool result: resolve / park-late / update placeholder
// - input: convert to messages + schedule (level 1/2/3 via input_mode)
func (w *BaseReasonWorker) process(_ context.Context, evt event.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.refreshActivityLocked()

	log.Printf("[reason %s] event: %s (from=%s)", w.ID(), evt.Type, evt.WorkerId)

	// Stamp before dispatch: "last active" means the worker was asked to do
	// something, not that it produced an answer. touchActive decides which
	// events count; baseworker carries the stamp to the assembly's activity
	// index (see base.go).
	w.touchActive(evt.Type)

	if w.dispatchPreloadReply(evt) {
		return
	}

	switch {
	case evt.Type == event.TypeWorkerAbort:
		w.handleAbort(evt)
	case evt.Type == event.TypeWorkerRetry:
		w.handleRetry(evt)
	case evt.Type == TypeTimerTimeout:
		w.handleTimeout(evt)
	case evt.Type == event.TypeWorkerReady:
		w.HandleWorkerReady(evt)
	case evt.Type == event.TypeWorkerGone:
		w.handleWorkerGone(evt)
	case evt.Type == event.TypeRequestProgressed:
		w.handleToolProgress(evt)
	case isToolResultEvent(evt.Type):
		w.handleToolResult(evt)
	case evt.Type == event.TypeWorkerInput:
		w.handleInput(evt)
	default:
		// Extension channel for any other event type: own tool events
		// (send_message, context.compress, provider.*) route here to the
		// registered extension by event type. An unregistered event is dropped.
		w.processExtension(evt)
	}
}

// processDelivery is the unified process entry for mailbox deliveries. External
// bus events go through the restored-state gate and ordinary handler dispatch;
// internal self-inbound events go through their dedicated branch. Both Ack
// only after the handler returns.
func (w *BaseReasonWorker) processDelivery(ctx context.Context, d coreworker.Delivery) {
	if d.Internal != nil {
		w.processInternal(ctx, *d.Internal)
		return
	}
	if !w.PrepareEvent(d.Event) {
		return
	}
	w.ensurePreload()
	w.process(ctx, d.Event)
	w.tryReason(ctx)
}
