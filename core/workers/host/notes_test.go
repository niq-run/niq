package host

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

// note asks the host for one capability's note via discover's cap mode.
func note(t *testing.T, w *HostWorker, ch *recordingChannel, cap string, params map[string]any) string {
	t.Helper()
	args := map[string]any{"cap": cap}
	if params != nil {
		args["params"] = params
	}
	before := len(ch.sent)
	evt := event.New(event.TypeWorkerDiscover, "reason", args)
	evt.RequestId = "req-note"
	if !w.DispatchExtension(evt) {
		t.Fatal("host does not serve worker.discover")
	}
	if len(ch.sent) != before+1 {
		t.Fatalf("expected one reply, got %+v", ch.sent[before:])
	}
	reply := ch.sent[len(ch.sent)-1]
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("discover failed: %+v", reply.Payload)
	}
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	if len(entries) != 1 {
		t.Fatalf("cap mode returned %d entries, want 1", len(entries))
	}
	text, _ := entries[0]["notes"].(string)
	return text
}

// TestNotesSpawnReason verifies asking for spawn with params.worker=reason
// returns the reason spawn guide as the capability's note.
func TestNotesSpawnReason(t *testing.T) {
	ch := &recordingChannel{}
	w := New(Config{ID: "host", Events: ch})

	got := note(t, w, ch, "spawn", map[string]any{"worker": "reason"})
	for _, want := range []string{
		"# Spawn a reason worker",
		`"type": "reason"`,
		"`id`",
		"`programs`",
		"`subscriptions`",
		"`provider`",
		"`budget_soft`",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("reason guide missing %q:\n%s", want, got)
		}
	}
}

// TestNotesSpawnGeneral verifies the general spawn reference is returned when
// no type selector is given, and that an undocumented type still gets it with
// an explicit note.
func TestNotesSpawnGeneral(t *testing.T) {
	ch := &recordingChannel{}
	w := New(Config{ID: "host", Events: ch})

	general := note(t, w, ch, "spawn", nil)
	for _, want := range []string{"# spawn", "Type-specific guides", "workspace"} {
		if !strings.Contains(general, want) {
			t.Fatalf("general guide missing %q:\n%s", want, general)
		}
	}

	other := note(t, w, ch, "spawn", map[string]any{"worker": "timer"})
	if !strings.Contains(other, "No type-specific guide exists") {
		t.Fatalf("undocumented type must be called out:\n%s", other)
	}
}

// TestNotesLifecycleShared verifies the lifecycle verbs share one note (they
// differ only in what they do to the target, so repeating four near-identical
// pages would be noise).
func TestNotesLifecycleShared(t *testing.T) {
	ch := &recordingChannel{}
	w := New(Config{ID: "host", Events: ch})

	for _, evt := range []string{"suspend", "resume", "restart", "destroy"} {
		guide := note(t, w, ch, evt, nil)
		for _, want := range []string{"# suspend / resume / restart / destroy", `"worker_id"`, "immediately"} {
			if !strings.Contains(guide, want) {
				t.Fatalf("%s guide missing %q:\n%s", evt, want, guide)
			}
		}
	}
}

// TestNotesCoverUpdateArchive verifies the newer tools are documented too, so
// an agent can read the contract before calling them.
func TestNotesCoverUpdateArchive(t *testing.T) {
	ch := &recordingChannel{}
	w := New(Config{ID: "host", Events: ch, Manifest: &fakeBackend{}, Lifecycle: &fakeBackend{}})
	for cap, want := range map[string]string{
		"update":  "params",
		"archive": "archived",
	} {
		text := note(t, w, ch, cap, nil)
		if !strings.Contains(text, want) {
			t.Fatalf("%s note = %q, want it to mention %q", cap, text, want)
		}
	}
}

// TestDiscoverIndexListsTools verifies the thin index names the host's tools
// without carrying schemas.
func TestDiscoverIndexListsTools(t *testing.T) {
	ch := &recordingChannel{}
	w := New(Config{ID: "host", Events: ch})

	evt := event.New(event.TypeWorkerDiscover, "peer", map[string]any{})
	evt.RequestId = "req-index"
	if !w.DispatchExtension(evt) {
		t.Fatal("host does not serve worker.discover")
	}
	reply := ch.sent[len(ch.sent)-1]
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	var names []string
	for _, e := range entries {
		names = append(names, e["event"].(string))
		if _, present := e["parameters"]; present {
			t.Fatalf("thin index leaked a schema for %v", e["event"])
		}
	}
	for _, want := range []string{"spawn", "suspend", "resume", "restart", "destroy", "update", "archive"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("index missing %q: %v", want, names)
		}
	}
}

// recordingChannel captures sends so a test can inspect replies.
type recordingChannel struct {
	sent []event.Event
}

func (c *recordingChannel) ID() string { return "rec" }
func (c *recordingChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	c.sent = append(c.sent, evt)
	return nil
}
func (c *recordingChannel) Broadcast(context.Context, event.Event) error        { return nil }
func (c *recordingChannel) Receive(context.Context) (<-chan event.Event, error) { return nil, nil }
func (c *recordingChannel) Close() error                                        { return nil }
