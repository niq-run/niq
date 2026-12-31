package baseworker

// Outbound requests: a worker asking a peer a question and waiting for the
// answer. The reply is not a new protocol — it is an ordinary
// request.completed / request.failed / request.rejected event addressed back to
// this worker — but only the side holding the event stream can pair it with the
// request, so the pairing lives next to the loop (serve.go).

import (
	"context"
	"fmt"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// Request sends evt to target and waits for its correlated reply.
//
// The caller's event is normalized in place: a trace id and a request id are
// assigned when absent, so the reply can be paired even when the caller did not
// think about correlation. A request.completed reply is returned; a
// request.failed / request.rejected reply is returned together with a
// *ReplyError; a timeout, a stopped worker or ctx cancellation is a plain error.
func (w *BaseWorker) Request(ctx context.Context, target string, evt event.Event) (event.Event, error) {
	if target == "" {
		return event.Event{}, fmt.Errorf("baseworker: %s: request needs a target", w.ID())
	}
	if evt.TraceID == "" {
		evt.TraceID = evt.ID
	}
	if evt.RequestId == "" {
		evt.RequestId = evt.ID
	}

	b := w.bus()
	ch := make(chan event.Event, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return event.Event{}, fmt.Errorf("baseworker: %s is not serving; start it before requesting", w.ID())
	}
	b.pending[evt.RequestId] = ch
	stopCh := b.stopCh
	timeout := b.timeout
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.pending, evt.RequestId)
		b.mu.Unlock()
	}()

	if err := w.Send(ctx, evt, target); err != nil {
		return event.Event{}, fmt.Errorf("baseworker: send %s to %s: %w", evt.Type, target, err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply := <-ch:
		if reply.Type == event.TypeRequestCompleted {
			return reply, nil
		}
		return reply, &ReplyError{Type: reply.Type, Message: replyMessage(reply, evt.Type, target)}
	case <-stopCh:
		return event.Event{}, fmt.Errorf("baseworker: %s stopped while waiting for a reply from %s", w.ID(), target)
	case <-timer.C:
		return event.Event{}, fmt.Errorf("baseworker: timed out after %s waiting for a reply from %s to %s", timeout, target, evt.Type)
	case <-ctx.Done():
		return event.Event{}, ctx.Err()
	}
}

// resolveReply delivers evt to the pending request it answers, reporting whether
// it answered one. Progress notifications are not terminal, so they are ignored
// here (a caller that wants them watches with OnEvent).
func (w *BaseWorker) resolveReply(evt event.Event) bool {
	switch evt.Type {
	case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected, event.TypeRequestCanceled:
	default:
		return false
	}
	b := w.bus()
	b.mu.Lock()
	ch, ok := b.pending[evt.RequestId]
	b.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- evt:
	default: // a reply already arrived; the first one wins
	}
	return true
}

// ReplyError is a failed or rejected reply. It carries the reply event's type
// and message so a caller can inspect what the target said.
type ReplyError struct {
	Type    event.EventType
	Message string
}

func (e *ReplyError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("baseworker: reply %s without a message", e.Type)
	}
	return e.Message
}

func replyMessage(reply event.Event, requested event.EventType, target string) string {
	if msg, ok := reply.Payload["error"].(string); ok && msg != "" && msg != "<nil>" {
		return msg
	}
	if msg, ok := reply.Payload["reason"].(string); ok && msg != "" {
		return msg
	}
	if msg, ok := reply.Payload["status"].(string); ok && msg != "" {
		return msg
	}
	return fmt.Sprintf("%s to %s was answered with %s", requested, target, reply.Type)
}
