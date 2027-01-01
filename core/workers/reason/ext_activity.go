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
	"slices"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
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
	// TrackedTools is the request-tracker snapshot for observer UIs: every call
	// still in flight, Pending or Parked (park_cause=async marks a fire-and-forget
	// task; other causes are preempted waits awaiting a late result). Ordered by
	// dispatch time then call id. This is where background async tasks remain
	// visible after their round is idle.
	TrackedTools []TrackedTool `json:"tracked_tools,omitempty"`
	// Compacting: a context compaction is in flight. Independent of Reasoning
	// (side-compaction can run alongside a round); together with Reasoning and
	// the tool/queue counts it tells an observer whether other work is still
	// being processed or the worker is waiting for compaction to finish.
	Compacting bool `json:"compacting"`
	// RateLimitPending / RateLimitRemaining: a 429 backoff reminder is
	// scheduled and the worker is waiting for it; Remaining is how many retries
	// are left after that scheduled one.
	RateLimitPending   bool `json:"rate_limit_pending"`
	RateLimitRemaining int  `json:"rate_limit_remaining"`
}

// TrackedTool is one request-tracker entry exposed through activity facts.
// Name is the model-facing tool name; Event is the capability event it was
// dispatched as (they differ for the generic request tool). Status is
// "pending" (awaited by the reasoner) or "parked" (no longer awaited;
// ParkCause says why, with "async" being a background task whose result will
// arrive later). IssuedAt is Unix milliseconds, 0 when unknown in older
// snapshots.
type TrackedTool struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Event     string `json:"event,omitempty"`
	TargetID  string `json:"target_id,omitempty"`
	Status    string `json:"status"`
	ParkCause string `json:"park_cause,omitempty"`
	IssuedAt  int64  `json:"issued_at,omitempty"`
}

// Equal reports whether two activity snapshots carry the same facts. Needed
// because TrackedTools makes ActivityFacts non-comparable with ==.
func (f ActivityFacts) Equal(other ActivityFacts) bool {
	return f.Reasoning == other.Reasoning &&
		f.Unhandled == other.Unhandled &&
		f.Urgent == other.Urgent &&
		f.PendingTools == other.PendingTools &&
		slices.Equal(f.TrackedTools, other.TrackedTools) &&
		f.Compacting == other.Compacting &&
		f.RateLimitPending == other.RateLimitPending &&
		f.RateLimitRemaining == other.RateLimitRemaining
}

// registerWorkerActivity registers the read-only activity query. It is
// deliberately not Internal: the project API (user worker) asks it. It is not
// part of the model tool scope, so it never becomes one of the model's tools.
func (w *BaseReasonWorker) registerWorkerActivity() {
	w.Register(baseworker.Extension{
		Event: TypeWorkerActivityStatus,
		Response: baseworker.ObjectSchema(map[string]any{
			"reasoning":     map[string]any{"type": "boolean"},
			"unhandled":     map[string]any{"type": "number"},
			"urgent":        map[string]any{"type": "number"},
			"pending_tools": map[string]any{"type": "number"},
			"tracked_tools": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"call_id":    map[string]any{"type": "string"},
						"name":       map[string]any{"type": "string"},
						"event":      map[string]any{"type": "string", "description": "capability event the call was dispatched as"},
						"target_id":  map[string]any{"type": "string"},
						"status":     map[string]any{"type": "string", "enum": []any{"pending", "parked"}},
						"park_cause": map[string]any{"type": "string", "description": "why a parked call stopped being awaited; async marks a fire-and-forget task"},
						"issued_at":  map[string]any{"type": "number", "description": "Unix milliseconds when the call was issued (0/absent when unknown)"},
					},
				},
			},
			"compacting":           map[string]any{"type": "boolean"},
			"rate_limit_pending":   map[string]any{"type": "boolean"},
			"rate_limit_remaining": map[string]any{"type": "number"},
		}),
		Description: "Read this worker's activity facts: whether a round is running, " +
			"how much work is queued or awaited, which tool calls are tracked (including " +
			"parked async tasks), whether a compaction is in flight and whether a " +
			"rate-limit retry is scheduled. Read-only.",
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
		requests := w.requestTracker.TrackedRequests()
		if len(requests) > 0 {
			facts.TrackedTools = make([]TrackedTool, 0, len(requests))
			for _, req := range requests {
				if req.Status == requesttracker.RequestPending {
					facts.PendingTools++
				}
				tool := TrackedTool{
					CallID:    req.CallID,
					Name:      req.Name,
					Event:     req.Event,
					TargetID:  req.TargetID,
					Status:    string(req.Status),
					ParkCause: string(req.ParkCause),
				}
				if !req.IssuedAt.IsZero() {
					tool.IssuedAt = req.IssuedAt.UnixMilli()
				}
				facts.TrackedTools = append(facts.TrackedTools, tool)
			}
		}
	}
	return facts
}

// activityPayload renders facts as the wire payload (shared by the status
// reply and the changed broadcast).
func activityPayload(facts ActivityFacts, workerID string) map[string]any {
	tracked := make([]map[string]any, 0, len(facts.TrackedTools))
	for _, tool := range facts.TrackedTools {
		item := map[string]any{
			"call_id": tool.CallID,
			"name":    tool.Name,
			"status":  tool.Status,
		}
		if tool.Event != "" {
			item["event"] = tool.Event
		}
		if tool.TargetID != "" {
			item["target_id"] = tool.TargetID
		}
		if tool.ParkCause != "" {
			item["park_cause"] = tool.ParkCause
		}
		if tool.IssuedAt != 0 {
			item["issued_at"] = tool.IssuedAt
		}
		tracked = append(tracked, item)
	}
	payload := map[string]any{
		"reasoning":            facts.Reasoning,
		"unhandled":            facts.Unhandled,
		"urgent":               facts.Urgent,
		"pending_tools":        facts.PendingTools,
		"tracked_tools":        tracked,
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
	if w.activityKnown && cur.Equal(w.lastActivity) {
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
