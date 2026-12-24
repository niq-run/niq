// Activity facts: what a reason worker is doing right now, reported as raw
// facts rather than a derived busy/idle verdict.
//
// worker.activity.status is a read-only query (request/reply, transient) that
// answers with the facts; worker.activity.changed is a transient broadcast
// emitted whenever the facts change. Neither is a model tool — they exist for
// observers (the project API / WebUI) that show worker status.
package reason

import (
	"context"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

const (
	// TypeWorkerActivityStatus asks a worker for its current activity facts.
	TypeWorkerActivityStatus event.EventType = "worker.activity.status"
	// TypeWorkerActivityChanged is broadcast (transient) when the facts change.
	// The payload is a complete snapshot, never a delta.
	TypeWorkerActivityChanged event.EventType = "worker.activity.changed"
)

// ActivityFacts is the full snapshot a worker reports. Consumers derive
// "working" themselves (reasoning || pending_tools > 0 || unhandled > 0 ||
// urgent > 0 || compacting || rate_limit_pending).
type ActivityFacts struct {
	// Reasoning: a reasoning round is in flight (LLM call/stream/finalize).
	Reasoning bool `json:"reasoning"`
	// Unhandled: queued transcript changes the model has not handled yet
	// (input, tool results, reminders, ...). Urgent is the subset that asked
	// to preempt the current wait.
	Unhandled int `json:"unhandled"`
	Urgent    int `json:"urgent"`
	// PendingTools: tool requests still awaited (Pending; parked calls are not
	// counted).
	PendingTools int `json:"pending_tools"`
	// Compacting: a context compaction is in flight. Independent of Reasoning
	// (side-compaction can run alongside a round).
	Compacting bool `json:"compacting"`
	// RateLimitPending / RateLimitRemaining: a 429 backoff reminder is
	// scheduled and the worker is waiting for it; Remaining is how many retries
	// are left after that scheduled one.
	RateLimitPending   bool `json:"rate_limit_pending"`
	RateLimitRemaining int  `json:"rate_limit_remaining"`
}

// registerWorkerActivity registers the read-only activity query. It is
// deliberately not Internal: the project API (user worker) asks it. It is not
// part of the model tool scope, so it never becomes one of the model's tools.
func (w *BaseReasonWorker) registerWorkerActivity() {
	w.Register(baseworker.Extension{
		Event: TypeWorkerActivityStatus,
		Response: baseworker.ObjectSchema(map[string]any{
			"reasoning":            map[string]any{"type": "boolean"},
			"unhandled":            map[string]any{"type": "number"},
			"urgent":               map[string]any{"type": "number"},
			"pending_tools":        map[string]any{"type": "number"},
			"compacting":           map[string]any{"type": "boolean"},
			"rate_limit_pending":   map[string]any{"type": "boolean"},
			"rate_limit_remaining": map[string]any{"type": "number"},
		}),
		Description: "Read this worker's activity facts: whether a round is running, " +
			"how much work is queued or awaited, whether a compaction is in flight " +
			"and whether a rate-limit retry is scheduled. Read-only.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(evt event.Event) {
		w.handleActivityStatus(evt)
	})
}

// activityFactsLocked reads the current facts. Caller holds w.mu.
func (w *BaseReasonWorker) activityFactsLocked() ActivityFacts {
	facts := ActivityFacts{
		Reasoning:          w.isReasoning,
		Unhandled:          w.unhandledCount,
		Urgent:             w.urgentCount,
		Compacting:         w.compaction != nil,
		RateLimitPending:   w.rateLimit.waiting(),
		RateLimitRemaining: w.rateLimit.remaining(),
	}
	if w.requestTracker != nil {
		facts.PendingTools = w.requestTracker.PendingCount()
	}
	return facts
}

// activityPayload renders facts as the wire payload (shared by the status
// reply and the changed broadcast).
func activityPayload(facts ActivityFacts, workerID string) map[string]any {
	payload := map[string]any{
		"reasoning":            facts.Reasoning,
		"unhandled":            facts.Unhandled,
		"urgent":               facts.Urgent,
		"pending_tools":        facts.PendingTools,
		"compacting":           facts.Compacting,
		"rate_limit_pending":   facts.RateLimitPending,
		"rate_limit_remaining": facts.RateLimitRemaining,
	}
	if workerID != "" {
		payload["worker_id"] = workerID
	}
	return payload
}

// refreshActivityLocked compares the current facts with the last broadcast and
// emits worker.activity.changed (transient, full snapshot) only when they
// differ. Caller holds w.mu.
func (w *BaseReasonWorker) refreshActivityLocked() {
	cur := w.activityFactsLocked()
	if w.activityKnown && cur == w.lastActivity {
		return
	}
	w.activityKnown = true
	w.lastActivity = cur
	if w.Channel == nil {
		return
	}
	evt := event.New(TypeWorkerActivityChanged, w.ID(), activityPayload(cur, w.ID()))
	evt.Transient = true // presence-like: live only, not durable history
	_ = w.Channel.Broadcast(context.Background(), evt)
}

// handleActivityStatus answers a worker.activity.status request. It runs under
// w.mu (the event loop holds it for the whole dispatch).
func (w *BaseReasonWorker) handleActivityStatus(evt event.Event) {
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, activityPayload(w.activityFactsLocked(), w.ID()), evt.TraceID)
}
