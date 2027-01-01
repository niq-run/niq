package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/worker"
)

// TestWorkerViewFromRosterAttachesReasonActivity verifies the API DTO decodes
// the roster's generic activity JSON into the reason-specific typed field,
// while deriving the legacy placement badges from the raw placement.
func TestWorkerViewFromRosterAttachesReasonActivity(t *testing.T) {
	raw := json.RawMessage(`{
		"reasoning": true,
		"unhandled": 2,
		"urgent": 1,
		"pending_tools": 3,
		"tracked_tools": [{
			"call_id": "c1", "name": "request", "event": "worker.retry", "target_id": "worker-b",
			"status": "parked", "park_cause": "async", "issued_at": 1798252425000
		}],
		"compacting": true,
		"rate_limit_pending": false,
		"rate_limit_remaining": 0
	}`)
	v := workerViewFromRoster(worker.WorkerRosterEntry{
		ID: "worker-a", Type: "reason", Placement: worker.PlacementInProcess,
		State: "running", Online: true, Activity: raw,
	})
	if !v.Managed || v.State != "running" || v.Unmanaged {
		t.Fatalf("placement mapping = %+v, want managed/running", v)
	}
	if v.Activity == nil {
		t.Fatal("activity JSON was not decoded into reason.ActivityFacts")
	}
	facts := v.Activity
	if !facts.Reasoning || facts.Unhandled != 2 || facts.Urgent != 1 || facts.PendingTools != 3 || !facts.Compacting {
		t.Fatalf("decoded facts = %+v", facts)
	}
	if len(facts.TrackedTools) != 1 {
		t.Fatalf("decoded tracked_tools = %+v, want 1", facts.TrackedTools)
	}
	if tool := facts.TrackedTools[0]; tool.CallID != "c1" || tool.Event != "worker.retry" || tool.TargetID != "worker-b" || tool.Status != "parked" || tool.ParkCause != "async" {
		t.Fatalf("decoded tracked tool = %+v", tool)
	}

	// Non-matching generic JSON must not break the list entry.
	other := workerViewFromRoster(worker.WorkerRosterEntry{ID: "w", Type: "other",
		Placement: worker.PlacementManagedProcess, State: "stopped", Activity: json.RawMessage(`"generic"`),
		Timers: []worker.ScheduledTimer{{TimerID: "t1", TickType: "reminder", Purpose: "ping", FireAt: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}}})
	if other.Activity != nil || !other.Unmanaged || other.UnmanagedState != "stopped" {
		t.Fatalf("managed-process mapping/activity fallback = %+v", other)
	}
	if len(other.Timers) != 1 || other.Timers[0].TimerID != "t1" || other.Timers[0].TickType != "reminder" {
		t.Fatalf("timer mapping = %+v", other.Timers)
	}
}
