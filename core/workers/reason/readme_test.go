package reason

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// readmeReply dispatches one worker.readme request and returns the reply text.
func readmeReply(t *testing.T, w *BaseReasonWorker, ch *testChannel) string {
	t.Helper()
	evt := event.New(event.TypeWorkerReadme, "peer", nil)
	evt.RequestId = "req-read"
	if !w.DispatchExtension(evt) {
		t.Fatal("worker.readme is not registered")
	}
	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) == 0 {
		t.Fatal("worker.readme produced no reply")
	}
	text, _ := replies[len(replies)-1].Payload["result"].(string)
	return text
}

func updateReply(t *testing.T, w *BaseReasonWorker, ch *testChannel, args map[string]any) event.Event {
	t.Helper()
	before := replyCount(ch)
	evt := event.New(TypeReadmeUpdate, "peer", args)
	evt.RequestId = "req-upd"
	if !w.DispatchExtension(evt) {
		t.Fatal("worker.readme.update is not registered")
	}
	// A changed identity also broadcasts worker.ready, so scan for the reply
	// rather than assuming it is the last event.
	ch.mu.Lock()
	defer ch.mu.Unlock()
	for i := before; i < len(ch.out); i++ {
		switch ch.out[i].Type {
		case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected:
			return ch.out[i]
		}
	}
	t.Fatal("worker.readme.update produced no reply")
	return event.Event{}
}

func replyCount(ch *testChannel) int {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return len(ch.out)
}

// TestReadmeRendersWhoamiAndFocus verifies the seed renders as a Markdown
// heading plus the focus, and presence uses the one-line identity.
func TestReadmeRendersWhoamiAndFocus(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Bus: ch,
		Whoami: "issue triager", Focus: "## Current\n\nwatching new bugs",
	})

	got := w.Readme()
	for _, want := range []string{"# issue triager", "watching new bugs"} {
		if !strings.Contains(got, want) {
			t.Fatalf("readme = %q, want %q", got, want)
		}
	}
	if got := w.PresenceInfo().Description; got != "issue triager" {
		t.Fatalf("presence description = %q, want whoami", got)
	}
	if got := readmeReply(t, w, ch); got != w.Readme() {
		t.Fatalf("worker.readme = %q, want %q", got, w.Readme())
	}
}

// TestReadmeUpdateIsPartial verifies whoami and focus update independently:
// changing one leaves the other alone.
func TestReadmeUpdateIsPartial(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Bus: ch,
		Whoami: "issue triager", Focus: "old focus",
	})

	reply := updateReply(t, w, ch, map[string]any{"focus": "  new focus  "})
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("update failed: %+v", reply.Payload)
	}
	if w.whoami != "issue triager" || w.focus != "new focus" {
		t.Fatalf("whoami/focus = %q/%q, want whoami kept and focus trimmed", w.whoami, w.focus)
	}

	reply = updateReply(t, w, ch, map[string]any{"whoami": "  bug triager  "})
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("update failed: %+v", reply.Payload)
	}
	if w.whoami != "bug triager" || w.focus != "new focus" {
		t.Fatalf("whoami/focus = %q/%q", w.whoami, w.focus)
	}
	if got := w.PresenceInfo().Description; got != "bug triager" {
		t.Fatalf("presence description = %q, want the updated whoami", got)
	}
}

// TestReadmeRejectsBadWhoami pins the identity constraints: one line, bounded
// length, no Markdown heading/list prefix.
func TestReadmeRejectsBadWhoami(t *testing.T) {
	cases := map[string]string{
		"multiline": "first\nsecond",
		"too long":  strings.Repeat("x", whoamiMaxRunes+1),
		"markdown":  "# heading",
	}
	for name, whoami := range cases {
		t.Run(name, func(t *testing.T) {
			ch := newTestChannel()
			w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: ch, Whoami: "ok"})
			reply := updateReply(t, w, ch, map[string]any{"whoami": whoami})
			if reply.Type != event.TypeRequestFailed {
				t.Fatalf("reply = %s, want request.failed", reply.Type)
			}
			if w.whoami != "ok" {
				t.Fatalf("a rejected update must not change state: %q", w.whoami)
			}
		})
	}
}

// TestReadmeLabelToggle verifies label updates are refused unless the worker
// enables them, and go through the injected declaration writer when enabled.
func TestReadmeLabelToggle(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		ch := newTestChannel()
		w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: ch})
		reply := updateReply(t, w, ch, map[string]any{"label": "task x"})
		if reply.Type != event.TypeRequestFailed {
			t.Fatalf("reply = %s, want request.failed", reply.Type)
		}
	})

	t.Run("enabled", func(t *testing.T) {
		ch := newTestChannel()
		var got string
		w := NewBaseReasonWorker(Config{
			ID: "r1", Provider: &staticProvider{}, Bus: ch,
			AllowLabelUpdate: true,
			PatchConfig: func(p map[string]any) error {
				got, _ = p["label"].(string)
				return nil
			},
		})
		reply := updateReply(t, w, ch, map[string]any{"label": "  task x  "})
		if reply.Type != event.TypeRequestCompleted {
			t.Fatalf("reply = %s, want request.completed", reply.Type)
		}
		if got != "task x" {
			t.Fatalf("label patch got %q, want the trimmed label", got)
		}
	})
}

// TestReadmeFallsBackToType verifies an empty whoami uses the worker type in
// presence and as the readme heading.
func TestReadmeFallsBackToType(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: ch})
	if got := w.PresenceInfo().Description; got != "reason worker" {
		t.Fatalf("description = %q, want the type fallback", got)
	}
	if got := w.Readme(); got != "# reason worker" {
		t.Fatalf("readme = %q, want the type fallback heading", got)
	}
}

// TestReadmeSurvivesSnapshot verifies whoami/focus restore over the config seed.
func TestReadmeSurvivesSnapshot(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: ch, Whoami: "seed", Focus: "old"})
	updateReply(t, w, ch, map[string]any{"whoami": "runtime", "focus": "new focus"})

	snap, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	w2 := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: newTestChannel(), Whoami: "seed", Focus: "old"})
	if err := w2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if w2.whoami != "runtime" || w2.focus != "new focus" {
		t.Fatalf("restored = %q/%q, want the runtime values", w2.whoami, w2.focus)
	}
	if got := w2.PresenceInfo().Description; got != "runtime" {
		t.Fatalf("restored description = %q", got)
	}
}

// TestReadmeBothHalvesAdvertised verifies the roster tells peers/HIW that the
// read and write capabilities exist.
func TestReadmeBothHalvesAdvertised(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: newTestChannel()})
	if !hasWatch(w.WatchEntries(false), TypeReadmeUpdate) {
		t.Fatal("worker.readme.update must be announced to peers")
	}
	if !hasWatch(w.WatchEntries(true), TypeReadmeUpdate) {
		t.Fatal("worker.readme.update must be in the worker's own view")
	}
	if !hasWatch(w.WatchEntries(false), event.TypeWorkerReadme) {
		t.Fatal("worker.readme must be peer-announced")
	}
}

// hasWatch reports whether a watch contract contains the event type.
func hasWatch(entries []map[string]any, typ event.EventType) bool {
	for _, e := range entries {
		if s, _ := e["event"].(string); s == string(typ) {
			return true
		}
	}
	return false
}

// TestReadmeThroughProcessDoesNotDeadlock guards the lock discipline of the
// readme extensions: process() holds w.mu for the whole dispatch, so a handler
// that takes it again self-deadlocks the event loop — the worker then stops
// processing events for good (it never logs the next event and never reasons
// again). Both halves must therefore use the *Locked accessors.
func TestReadmeThroughProcessDoesNotDeadlock(t *testing.T) {
	cases := []struct {
		name string
		evt  func() event.Event
	}{
		{"read", func() event.Event {
			e := event.New(event.TypeWorkerReadme, "r1", nil)
			e.RequestId = "req-read"
			return e
		}},
		{"update", func() event.Event {
			e := event.New(TypeReadmeUpdate, "r1", map[string]any{"whoami": " new role "})
			e.RequestId = "req-upd"
			return e
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: newTestChannel(), Whoami: "seed", Focus: "text"})
			done := make(chan struct{})
			go func() {
				w.process(context.Background(), tc.evt())
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatalf("process(worker.readme %s) deadlocked: the handler re-locked w.mu, which process already holds", tc.name)
			}
		})
	}
}
