package reason

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// TestDefaultPreloadTargets verifies the generic reason worker preloads the
// program and directory workers by default, and that an explicit list wins.
func TestDefaultPreloadTargets(t *testing.T) {
	w := NewWorker(Config{
		ID: "r1", Bus: newMockChannel(),
		ProgramWorkerID: "program", DirectoryWorkerID: "directory",
	})
	if got, want := w.preloadTargets, []string{"program", "directory"}; !slices.Equal(got, want) {
		t.Fatalf("default preload targets = %v, want %v", got, want)
	}

	override := NewWorker(Config{
		ID: "r1", Bus: newMockChannel(),
		ProgramWorkerID: "program", DirectoryWorkerID: "directory",
		PreloadTargets: []string{"only-me"},
	})
	if got, want := override.preloadTargets, []string{"only-me"}; !slices.Equal(got, want) {
		t.Fatalf("explicit preload targets = %v, want %v", got, want)
	}
}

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

// TestLazyRestoreDefersPreload verifies a lazy worker does not run capability
// preload (or seed its transcript) before restore; the preload starts only
// after the restore triggered by the first stateful event.
func TestLazyRestoreDefersPreload(t *testing.T) {
	seed := NewWorker(Config{
		ID: "r1", Bus: newMockChannel(),
		SeedMessages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "restored"}},
		}},
	})
	blob, err := seed.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	ch := newMockChannel()
	w := NewWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Bus: ch,
		ProgramWorkerID: "program", PreloadTargets: []string{"program"},
	})
	w.SetRestoreTrigger(func() error { return w.Restore(blob) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Presence chatter after Start still must not restore or preload.
	ch.in <- event.New(event.TypeWorkerReady, "peer", map[string]any{"type": "reason"})
	waitCond(t, 2*time.Second, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.peers["peer"] == "reason"
	}, "presence processed")
	if w.Restored() {
		t.Fatal("presence restored lazy worker")
	}
	if n := len(ch.eventsOf(event.TypeWorkerDiscover)); n != 0 {
		t.Fatalf("preload sent %d discover events before restore", n)
	}

	ch.in <- event.New(event.TypeWorkerReadme, "peer", nil)
	waitCond(t, 2*time.Second, func() bool {
		return w.Restored() && len(ch.eventsOf(event.TypeWorkerDiscover)) > 0
	}, "restore and deferred preload")
}
