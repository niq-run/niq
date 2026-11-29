package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/impl/baseworker"
	"github.com/niq-run/niq/core/itfs/event"
)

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

// discoverEntry asks for one capability via discover's cap mode and returns
// its entry.
func discoverEntry(t *testing.T, w *Worker, ch *recordingChannel, cap string, params map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"cap": cap}
	if params != nil {
		args["params"] = params
	}
	before := len(ch.sent)
	evt := event.New(event.TypeWorkerDiscover, "caller", args)
	evt.RequestId = "req-note"
	if !w.DispatchExtension(evt) {
		t.Fatal("mcp does not serve worker.discover")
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
	return entries[0]
}

func noteOf(t *testing.T, w *Worker, ch *recordingChannel, cap string, params map[string]any) string {
	t.Helper()
	text, _ := discoverEntry(t, w, ch, cap, params)["notes"].(string)
	return text
}

// TestNotesCoverEveryFixedEvent verifies each server/tool management event has
// a usage guide (config-only workers still register the same guides; only the
// events themselves are absent).
func TestNotesCoverEveryFixedEvent(t *testing.T) {
	ch := &recordingChannel{}
	w := New(WorkerConfig{ID: "mcp", Bus: ch, Expose: ExposeAgentic})

	cases := []struct {
		event event.EventType
		want  []string
	}{
		{EvtServerList, []string{"# mcp.server.list", "cached tool count", "mcp.tool.list"}},
		{EvtServerAdd, []string{"# mcp.server.add", "name (required) and url (required)", "privileged"}},
		{EvtServerRemove, []string{"# mcp.server.remove", "withdraw its tools"}},
		{EvtServerUpdate, []string{"# mcp.server.update", "headers replace"}},
		{EvtToolList, []string{"# mcp.tool.list", "## Workflow", "mcp.tool.call"}},
		{EvtToolCall, []string{"# mcp.tool.call", "input schema", "reconnects on the next call"}},
		{EvtExpose, []string{"# mcp.expose", "## Modes", "agentic"}},
	}
	for _, tc := range cases {
		text := noteOf(t, w, ch, string(tc.event), nil)
		for _, want := range tc.want {
			if !strings.Contains(text, want) {
				t.Fatalf("%s guide missing %q:\n%s", tc.event, want, text)
			}
		}
	}
}

// TestNotesAreServerAgnostic verifies params never changes an mcp guide: usage
// is the same whatever server or tool the caller has in mind.
func TestNotesAreServerAgnostic(t *testing.T) {
	ch := &recordingChannel{}
	w := New(WorkerConfig{ID: "mcp", Bus: ch, Expose: ExposeAgentic})

	for _, evt := range []event.EventType{EvtToolList, EvtToolCall} {
		plain := noteOf(t, w, ch, string(evt), nil)
		selected := noteOf(t, w, ch, string(evt), map[string]any{"server": "github"})
		if selected != plain {
			t.Fatalf("%s guide changed with params:\n--- plain ---\n%s\n--- selected ---\n%s",
				evt, plain, selected)
		}
	}
}

// TestDiscoverIndexAndReadyTool verifies the thin index lists the mcp surface,
// and a ready-mode tool with no note still carries its declared schema in cap
// mode.
func TestDiscoverIndexAndReadyTool(t *testing.T) {
	ch := &recordingChannel{}
	w := New(WorkerConfig{ID: "mcp", Bus: ch, Fixed: true})

	before := len(ch.sent)
	evt := event.New(event.TypeWorkerDiscover, "caller", map[string]any{})
	evt.RequestId = "req-index"
	if !w.DispatchExtension(evt) {
		t.Fatal("mcp does not serve worker.discover")
	}
	reply := ch.sent[len(ch.sent)-1]
	entries, _ := reply.Payload["responds_to"].([]map[string]any)
	var names []string
	for _, e := range entries {
		names = append(names, e["event"].(string))
	}
	for _, want := range []string{"mcp.server.list", "mcp.tool.list", "mcp.tool.call", "worker.readme"} {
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
	if len(ch.sent) != before+1 {
		t.Fatalf("unexpected extra replies")
	}

	// A flattened ready-mode remote tool: no note, but the entry carries the
	// remote contract.
	w.Register(baseworker.Extension{
		Event:       "mcp.srv.echo",
		Description: "Echo a message.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"text": map[string]any{"type": "string"},
		}},
		Response: map[string]any{"type": "string"},
	}, func(event.Event) {})

	entry := discoverEntry(t, w, ch, "mcp.srv.echo", nil)
	if entry["desc"] != "Echo a message." {
		t.Fatalf("desc = %v", entry["desc"])
	}
	if _, ok := entry["parameters"].(map[string]any); !ok {
		t.Fatalf("parameters missing: %+v", entry)
	}
	if _, present := entry["notes"]; present {
		t.Fatal("a tool without a note must not carry notes")
	}
}

// TestMetaCapabilitiesAreReserved verifies a remote ready-mode tool can never
// overwrite the worker's own meta capabilities.
func TestMetaCapabilitiesAreReserved(t *testing.T) {
	if !reservedEvent(event.TypeWorkerReadme) {
		t.Fatal("worker.readme is not reserved")
	}
}
