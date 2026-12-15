package api

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/workers/reason"
)

func TestObserveActivityChangedCachesFacts(t *testing.T) {
	s := &Server{}
	evt := event.New(reason.TypeWorkerActivityChanged, "worker-a", map[string]any{
		"worker_id":            "worker-a",
		"reasoning":            true,
		"unhandled":            float64(2),
		"urgent":               float64(1),
		"pending_tools":        float64(3),
		"compacting":           true,
		"rate_limit_pending":   false,
		"rate_limit_remaining": float64(0),
	})
	s.observeEvent(evt)
	facts, ok := s.cachedWorkerActivity("worker-a")
	if !ok {
		t.Fatal("activity was not cached")
	}
	if !facts.Reasoning || facts.Unhandled != 2 || facts.Urgent != 1 || facts.PendingTools != 3 || !facts.Compacting {
		t.Fatalf("cached facts = %+v", facts)
	}
	gone := event.New(event.TypeWorkerGone, "worker-a", nil)
	s.observeEvent(gone)
	if _, ok := s.cachedWorkerActivity("worker-a"); ok {
		t.Fatal("worker.gone should drop the cached activity")
	}
}
