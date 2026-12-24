package reason

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
)

func TestActivityFactsAndChanged(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)

	// First refresh publishes the initial (idle) snapshot; a second refresh with
	// unchanged facts publishes nothing.
	w.mu.Lock()
	idle := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if idle != (ActivityFacts{}) {
		t.Fatalf("idle facts = %+v, want zero", idle)
	}
	changed := ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 1 {
		t.Fatalf("changed events = %d, want 1", len(changed))
	}
	if !changed[0].Transient {
		t.Fatalf("worker.activity.changed must be transient")
	}

	// Work facts: pending tools, queued urgent work, compaction and a
	// rate-limit retry are independent.
	w.mu.Lock()
	w.requestTracker.Add("tool", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "t"}})
	w.requestTracker.Add("tool", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "t"}})
	w.mu.Unlock()
	w.mu.Lock()
	w.enqueueUrgent()
	w.compaction = &compaction{}
	// waiting() == true and remaining() == 3 (2 of 5 attempts consumed).
	w.rateLimit = rateLimitState{attempts: 2, retry: timerTicket{id: "rl_test", provider: "timer"}}
	facts := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	want := ActivityFacts{Unhandled: 1, Urgent: 1, PendingTools: 2, Compacting: true, RateLimitPending: true, RateLimitRemaining: 3}
	if facts != want {
		t.Fatalf("facts = %+v, want %+v", facts, want)
	}
	changed = ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 2 {
		t.Fatalf("changed events = %d, want 2", len(changed))
	}

	// worker.activity.status answers with the same facts.
	req := event.New(TypeWorkerActivityStatus, "user", nil)
	req.RequestId = "req-activity"
	w.mu.Lock()
	if !w.DispatchExtension(req) {
		w.mu.Unlock()
		t.Fatal("worker.activity.status was not handled")
	}
	w.mu.Unlock()
	replies := ch.eventsOf(event.TypeRequestCompleted)
	var reply *event.Event
	for i := range replies {
		if replies[i].RequestId == "req-activity" {
			reply = &replies[i]
		}
	}
	if reply == nil {
		t.Fatal("no request.completed reply")
	}
	if got, _ := reply.Payload["compacting"].(bool); !got {
		t.Fatalf("reply compacting = %v, want true", reply.Payload["compacting"])
	}
	if got, _ := reply.Payload["pending_tools"].(int); got != 2 && reply.Payload["pending_tools"] != 2 {
		t.Fatalf("reply pending_tools = %v, want 2", reply.Payload["pending_tools"])
	}
	if got, _ := reply.Payload["rate_limit_remaining"]; got != 3 && got != float64(3) {
		t.Fatalf("reply rate_limit_remaining = %v, want 3", got)
	}

	// Neither activity event is a model tool.
	for _, def := range w.LLMToolDefs() {
		if def.Name == ToolNameOfCapability(Capability{Event: TypeWorkerActivityStatus}) {
			t.Fatalf("worker.activity.status must not be a model tool")
		}
	}
}

func TestRateLimitBackoffMarker(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}
	if err := w.scheduleRateLimitBackoff("tr", cause); err == nil {
		t.Fatal("want backoff error")
	}
	w.mu.Lock()
	waiting, remaining := w.rateLimit.waiting(), w.rateLimit.remaining()
	w.mu.Unlock()
	if !waiting || remaining != maxRateLimitRetries-1 {
		t.Fatalf("after first 429: waiting=%v remaining=%d, want true/%d", waiting, remaining, maxRateLimitRetries-1)
	}

	// No timer worker: no reminder can be scheduled, so the round fails with the
	// original error instead of pausing forever with a stale marker.
	ch2 := newTestChannel()
	w2 := newTestWorker(nil, ch2)
	if err := w2.scheduleRateLimitBackoff("tr", cause); err == nil || err.Error() != cause.Error() {
		t.Fatalf("without timer: err = %v, want original error", err)
	}
	w2.mu.Lock()
	if w2.rateLimit.waiting() || w2.rateLimit.attempts != 0 {
		t.Fatalf("without timer: waiting=%v attempts=%d, want false/0", w2.rateLimit.waiting(), w2.rateLimit.attempts)
	}
	w2.mu.Unlock()
}
