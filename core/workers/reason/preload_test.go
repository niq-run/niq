package reason

import (
	"strings"
	"testing"
)

// TestPreloadSeedsSelfAndPeersIdempotent verifies finishPreloadLocked seeds the
// transcript with the worker's own schema and the collected peer schemas, and
// that a second run is a no-op (the marker makes it idempotent across restarts).
func TestPreloadSeedsSelfAndPeersIdempotent(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	w.mu.Lock()
	w.preloadTargets = []string{"prog"}
	w.preloadEntries = map[string][]map[string]any{
		"prog": {{"event": "run", "desc": "run a script"}},
	}
	w.finishPreloadLocked()
	w.mu.Unlock()

	var sawSelf, sawProg bool
	for _, m := range w.transcript.Render() {
		for _, b := range m.Content {
			if strings.Contains(b.Text, preloadMarker+"r1]") {
				sawSelf = true
			}
			if strings.Contains(b.Text, preloadMarker+"prog]") {
				sawProg = true
			}
		}
	}
	if !sawSelf || !sawProg {
		t.Fatalf("preload seeds missing (self=%v peer=%v): %+v", sawSelf, sawProg, w.transcript.Render())
	}

	w.mu.Lock()
	if !w.preloaded {
		t.Fatal("preloaded must be set after finish")
	}
	before := len(w.transcript.Render())
	w.finishPreloadLocked()
	w.mu.Unlock()
	if after := len(w.transcript.Render()); after != before {
		t.Fatalf("second finish must be a no-op, added %d messages", after-before)
	}
}
