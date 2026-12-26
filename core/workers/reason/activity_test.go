package reason

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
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
	if !idle.Equal(ActivityFacts{}) {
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
	w.requestTracker.AddEvent("tool", "run", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "t"}})
	w.requestTracker.AddEvent("tool", "run", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "t"}})
	w.mu.Unlock()
	w.mu.Lock()
	w.enqueueUrgent()
	w.compaction = &compaction{}
	// waiting() == true and remaining() == 3 (2 of 5 attempts consumed).
	w.rateLimit = rateLimitState{attempts: 2, retry: timerTicket{id: "rl_test", provider: "timer"}}
	facts := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if facts.Reasoning || facts.Unhandled != 1 || facts.Urgent != 1 || facts.PendingTools != 2 ||
		!facts.Compacting || !facts.RateLimitPending || facts.RateLimitRemaining != 3 {
		t.Fatalf("facts scalars = %+v", facts)
	}
	if len(facts.TrackedTools) != 2 {
		t.Fatalf("tracked_tools = %+v, want 2", facts.TrackedTools)
	}
	for _, tool := range facts.TrackedTools {
		if tool.Name != "t" || tool.Event != "run" || tool.TargetID != "tool" || tool.Status != "pending" || tool.IssuedAt == 0 {
			t.Fatalf("tracked tool = %+v, want pending t event=run on tool with issued_at", tool)
		}
	}
	changed = ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 2 {
		t.Fatalf("changed events = %d, want 2", len(changed))
	}
	changedTools, _ := changed[1].Payload["tracked_tools"].([]map[string]any)
	if len(changedTools) != 2 {
		t.Fatalf("changed tracked_tools = %#v, want 2", changed[1].Payload["tracked_tools"])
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
	replyTools, ok := reply.Payload["tracked_tools"].([]map[string]any)
	if !ok || len(replyTools) != 2 {
		t.Fatalf("reply tracked_tools = %#v, want 2 entries", reply.Payload["tracked_tools"])
	}
	if replyTools[0]["status"] != "pending" || replyTools[0]["call_id"] == "" || replyTools[0]["name"] != "t" || replyTools[0]["event"] != "run" {
		t.Fatalf("reply tracked tool = %#v", replyTools[0])
	}

	// Neither activity event is a model tool.
	for _, def := range w.LLMToolDefs() {
		if def.Name == ToolNameOfCapability(Capability{Event: TypeWorkerActivityStatus}) {
			t.Fatalf("worker.activity.status must not be a model tool")
		}
	}
}

// TestActivityTrackedAsyncTools verifies parked async calls stay visible in
// activity facts and changed broadcasts until their late result arrives, and
// that changes to the tracker snapshot trigger activity.changed.
func TestActivityTrackedAsyncTools(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.mu.Lock()
	w.requestTracker.AddEvent("workspace", "bash", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "sync", ToolName: "bash"},
	})
	w.requestTracker.AddEvent("workspace", "worker.retry", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "bg", ToolName: "request"},
	})
	w.requestTracker.Park("bg", requesttracker.PreemptCauseAsync)
	facts := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()

	if facts.PendingTools != 1 || len(facts.TrackedTools) != 2 {
		t.Fatalf("facts = %+v, want 1 pending and 2 tracked", facts)
	}
	byID := map[string]TrackedTool{}
	for _, tool := range facts.TrackedTools {
		byID[tool.CallID] = tool
	}
	bg := byID["bg"]
	if bg.Name != "request" || bg.Event != "worker.retry" || bg.TargetID != "workspace" ||
		bg.Status != "parked" || bg.ParkCause != "async" || bg.IssuedAt == 0 {
		t.Fatalf("async tracked tool = %+v", bg)
	}
	if sync := byID["sync"]; sync.Name != "bash" || sync.Event != "bash" || sync.Status != "pending" || sync.ParkCause != "" {
		t.Fatalf("sync tracked tool = %+v", sync)
	}

	changed := ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 1 {
		t.Fatalf("changed events = %d, want 1", len(changed))
	}
	payloadTools, _ := changed[0].Payload["tracked_tools"].([]map[string]any)
	if len(payloadTools) != 2 {
		t.Fatalf("changed tracked_tools = %#v, want 2", changed[0].Payload["tracked_tools"])
	}
	foundAsync := false
	for _, tool := range payloadTools {
		if tool["call_id"] == "bg" && tool["event"] == "worker.retry" && tool["status"] == "parked" && tool["park_cause"] == "async" {
			foundAsync = true
		}
	}
	if !foundAsync {
		t.Fatalf("changed payload lost the async tool: %#v", payloadTools)
	}

	// The late result removes the parked call and emits another change.
	late := event.New(event.TypeRequestCompleted, "workspace", nil)
	late.RequestId = "bg"
	w.mu.Lock()
	if got := w.requestTracker.ResolveLate(late); got == nil {
		w.mu.Unlock()
		t.Fatal("late result did not resolve parked async call")
	}
	facts = w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if len(facts.TrackedTools) != 1 || facts.TrackedTools[0].CallID != "sync" || facts.PendingTools != 1 {
		t.Fatalf("after late result facts = %+v", facts)
	}
	if got := len(ch.eventsOf(TypeWorkerActivityChanged)); got != 2 {
		t.Fatalf("changed events after late result = %d, want 2", got)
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
