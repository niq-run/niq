package mcp

import (
	"context"
	"strings"
	"testing"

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

// TestNotesCoverEveryEvent verifies each server/tool management event has a
// usage guide.
func TestNotesCoverEveryEvent(t *testing.T) {
	ch := &recordingChannel{}
	w := New(WorkerConfig{ID: "mcp", Events: ch})

	cases := []struct {
		event event.EventType
		want  []string
	}{
		{EvtServerList, []string{"# mcp.server.list", "cached tool count", "mcp.tool.list"}},
		{EvtServerAdd, []string{"# mcp.server.add", "name (required) and url (required)", "privileged"}},
		{EvtServerRemove, []string{"# mcp.server.remove", "withdraw its tools"}},
		{EvtServerUpdate, []string{"# mcp.server.update", "headers replace"}},
		{EvtToolList, []string{"# mcp.tool.list", "## Workflow", "mcp.tool.desc"}},
		{EvtToolDesc, []string{"# mcp.tool.desc", "JSON schema", "\"tools\"", "request order"}},
		{EvtToolCall, []string{"# mcp.tool.call", "input schema", "reconnects on the next call", "elicitation.request"}},
		{EvtEventList, []string{"# mcp.event.list", "poll/push/webhook", "2026-07-28"}},
		{EvtEventSubscribe, []string{"# mcp.event.subscribe", "directed mcp.event", "subscription_id"}},
		{EvtEventUnsubscribe, []string{"# mcp.event.unsubscribe", "subscription_id"}},
		{EvtEventSubscriptions, []string{"# mcp.event.subscriptions", "cursor"}},
		{evtApproverSet, []string{"# approver.set", "params.approver", "immediately declined"}},
		{event.TypeElicitationResponse, []string{"# elicitation.response", "ElicitResult", "content"}},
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
	w := New(WorkerConfig{ID: "mcp", Events: ch})

	for _, evt := range []event.EventType{EvtToolList, EvtToolDesc, EvtToolCall} {
		plain := noteOf(t, w, ch, string(evt), nil)
		selected := noteOf(t, w, ch, string(evt), map[string]any{"server": "github"})
		if selected != plain {
			t.Fatalf("%s guide changed with params:\n--- plain ---\n%s\n--- selected ---\n%s",
				evt, plain, selected)
		}
	}
}

// TestDiscoverIndexListsSurface verifies the thin index lists the mcp surface.
func TestDiscoverIndexListsSurface(t *testing.T) {
	ch := &recordingChannel{}
	w := New(WorkerConfig{ID: "mcp", Events: ch})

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
	for _, want := range []string{"mcp.server.list", "mcp.tool.list", "mcp.tool.desc", "mcp.tool.call", "worker.readme"} {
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
}
