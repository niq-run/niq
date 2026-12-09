package baseworker

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

// discoverReply dispatches one worker.discover and returns the single reply.
func discoverReply(t *testing.T, w *BaseWorker, ch *recordingChannel, args map[string]any) event.Event {
	t.Helper()
	before := len(ch.sent)
	evt := event.New(event.TypeWorkerDiscover, "peer", args)
	evt.RequestId = "req-discover"
	w.AnswerDiscover(evt)
	if len(ch.sent) != before+1 {
		t.Fatalf("sent %d replies, want 1", len(ch.sent)-before)
	}
	return ch.sent[len(ch.sent)-1]
}

// TestDiscoverIndexIsThin verifies the default answer is the capability list
// only: event + description, no schemas, Internal excluded.
func TestDiscoverIndexIsThin(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	w.SetPresence(Presence{Type: "test"})
	w.Register(Extension{
		Event:       "spawn",
		Description: "Create a new worker.",
		Parameters:  ObjectSchema(map[string]any{"type": map[string]any{"type": "string"}}),
		Response:    StringSchema("the created worker"),
	}, func(event.Event) {})
	w.Register(Extension{Event: "secret", Internal: true, Description: "owner only"}, func(event.Event) {})

	reply := discoverReply(t, &w, ch, map[string]any{})
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("reply = %s, want request.completed", reply.Type)
	}
	if reply.Payload["detail"] != false {
		t.Fatalf("detail = %v, want false", reply.Payload["detail"])
	}
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	if len(entries) != 1 || entries[0]["event"] != "spawn" {
		t.Fatalf("responds_to = %+v, want just spawn", reply.Payload["responds_to"])
	}
	if _, present := entries[0]["parameters"]; present {
		t.Fatal("the thin index must not carry parameters")
	}
	if _, present := entries[0]["response"]; present {
		t.Fatal("the thin index must not carry a reply schema")
	}
}

// TestDiscoverCapArrayCarriesSchemas verifies cap accepts an array: several
// capabilities come back in one call, each with its schema and note.
func TestDiscoverCapArrayCarriesSchemas(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	w.SetPresence(Presence{Type: "test"})
	w.Register(Extension{
		Event:       "spawn",
		Description: "Create a new worker.",
		Parameters:  ObjectSchema(map[string]any{"type": map[string]any{"type": "string"}}),
		Response:    StringSchema("the created worker"),
	}, func(event.Event) {})
	w.Register(Extension{Event: "archive", Description: "Archive a worker."}, func(event.Event) {})
	w.RegisterCapabilityNotes(map[event.EventType]CapabilityNoteFunc{
		"archive": func(map[string]any) string { return "# Archive" },
	})

	reply := discoverReply(t, &w, ch, map[string]any{"cap": []any{"spawn", "archive"}})
	if reply.Payload["detail"] != true {
		t.Fatalf("detail = %v, want true", reply.Payload["detail"])
	}
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	if len(entries) != 2 {
		t.Fatalf("responds_to = %+v, want spawn + archive", reply.Payload["responds_to"])
	}
	for _, e := range entries {
		switch e["event"] {
		case "spawn":
			if _, present := e["parameters"]; !present {
				t.Fatal("cap mode must carry parameters for spawn")
			}
			if _, present := e["response"]; !present {
				t.Fatal("cap mode must carry the reply schema for spawn")
			}
		case "archive":
			if _, present := e["notes"]; !present {
				t.Fatal("archive must carry its note")
			}
		}
	}
}

// TestDiscoverCapReturnsOneEntryAndNote verifies cap mode filters to one
// capability and renders its note, with params selecting a specific note.
func TestDiscoverCapReturnsOneEntryAndNote(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	w.SetPresence(Presence{Type: "test"})
	w.Register(Extension{
		Event:       "spawn",
		Description: "Create a new worker.",
		Parameters:  ObjectSchema(map[string]any{"type": map[string]any{"type": "string"}}),
	}, func(event.Event) {})
	w.Register(Extension{Event: "archive", Description: "Archive a worker."}, func(event.Event) {})
	w.RegisterCapabilityNotes(map[event.EventType]CapabilityNoteFunc{
		"spawn": func(params map[string]any) string {
			if ArgString(params, "worker") == "reason" {
				return "# Spawn a reason worker"
			}
			return "# Spawn"
		},
	})

	reply := discoverReply(t, &w, ch, map[string]any{
		"cap":    "spawn",
		"params": map[string]any{"worker": "reason"},
	})
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	if len(entries) != 1 || entries[0]["event"] != "spawn" {
		t.Fatalf("cap mode must return exactly spawn: %+v", reply.Payload["responds_to"])
	}
	caps, _ := reply.Payload["cap"].([]string)
	if len(caps) != 1 || caps[0] != "spawn" || reply.Payload["detail"] != true {
		t.Fatalf("cap/detail = %v/%v", reply.Payload["cap"], reply.Payload["detail"])
	}
	if got, _ := entries[0]["notes"].(string); !strings.Contains(got, "Spawn a reason worker") {
		t.Fatalf("notes = %q, want the params-selected note", got)
	}

	// A capability without a note carries no notes field.
	reply = discoverReply(t, &w, ch, map[string]any{"cap": "archive"})
	entries, _ = reply.Payload["responds_to"].([]map[string]any)
	if _, present := entries[0]["notes"]; present {
		t.Fatal("archive has no note; notes must be absent")
	}
}

// TestDiscoverUnknownCapFails verifies an unknown cap is answered with
// request.failed naming what the worker serves, not an empty list.
func TestDiscoverUnknownCapFails(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	w.Register(Extension{Event: "spawn"}, func(event.Event) {})

	reply := discoverReply(t, &w, ch, map[string]any{"cap": "nope"})
	if reply.Type != event.TypeRequestFailed {
		t.Fatalf("reply = %s, want request.failed", reply.Type)
	}
	msg, _ := reply.Payload["error"].(string)
	if !strings.Contains(msg, `"nope"`) || !strings.Contains(msg, "spawn") {
		t.Fatalf("error = %q, want the unknown name and the served list", msg)
	}
}

// TestDiscoverCapHidesInternal verifies an Internal capability cannot be read
// through cap mode by a peer.
func TestDiscoverCapHidesInternal(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	w.Register(Extension{Event: "secret", Internal: true}, func(event.Event) {})

	reply := discoverReply(t, &w, ch, map[string]any{"cap": "secret"})
	if reply.Type != event.TypeRequestFailed {
		t.Fatalf("reply = %s, want request.failed for an internal capability", reply.Type)
	}
}

// TestDiscoverIsStableSorted pins the ordering: entries are sorted by event
// so the reply is byte-identical across calls (prompt-prefix friendly).
func TestDiscoverIsStableSorted(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w", ch)
	for _, name := range []event.EventType{"c", "a", "b"} {
		w.Register(Extension{Event: name}, func(event.Event) {})
	}
	reply := discoverReply(t, &w, ch, map[string]any{})
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	got := []string{entries[0]["event"].(string), entries[1]["event"].(string), entries[2]["event"].(string)}
	if got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("order = %v, want [a b c]", got)
	}
}
