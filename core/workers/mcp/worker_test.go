package mcp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/core/itfs/event"
)

// TestRegistrationIncludesDiscoveryAndManagement: a worker always offers
// progressive discovery plus runtime server management. There is no mode.
func TestRegistrationIncludesDiscoveryAndManagement(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, evt := range []string{
		string(EvtServerList), string(EvtToolList), string(EvtToolDesc), string(EvtToolCall),
		string(EvtServerAdd), string(EvtServerRemove), string(EvtServerUpdate),
		string(event.TypeWorkerReadme),
	} {
		if !have[evt] {
			t.Errorf("missing extension %s", evt)
		}
	}
	for _, gone := range []string{"mcp.expose"} {
		if have[gone] {
			t.Errorf("retired extension %s must not be registered", gone)
		}
	}
}

// TestSnapshotIsEmpty pins the storage contract: servers are configuration,
// so the worker's state blob is always empty and a stale one is inert.
func TestSnapshotIsEmpty(t *testing.T) {
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		Servers: []ServerConfig{{Name: "a", URL: "https://a"}},
	})
	if snap, err := w.Snapshot(); err != nil || snap != nil {
		t.Fatalf("Snapshot = %q, %v; want nil,nil", snap, err)
	}
	if err := w.Restore([]byte(`{"servers":[{"name":"b","url":"https://b"}]}`)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := w.clients["b"]; ok {
		t.Fatal("a stale snapshot must not add a server")
	}
}

// TestReadmeStatesAllowedTools verifies the readme reports the worker-level
// fallback allowlist (per-server lists live on each server).
func TestReadmeStatesAllowedTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{},
		AllowedTools: []string{"search", "fetch_content"}})
	text := w.readmeText()
	if !strings.Contains(text, "default allowed tools") || !strings.Contains(text, "search, fetch_content") {
		t.Fatalf("readme missing the fallback allowlist:\n%s", text)
	}
	if strings.Contains(text, "exposure:") || strings.Contains(text, "mode: fixed") {
		t.Fatalf("readme still describes a retired mode:\n%s", text)
	}

	all := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	if got := all.readmeText(); strings.Contains(got, "default allowed tools") {
		t.Fatalf("readme without an allowlist = %q, want no line", got)
	}
}

// TestFilterAllowedTools verifies a server's allowlist filters that server's
// tool surface (and callability), and that the worker-level list is only a
// fallback for servers that declare none.
func TestFilterAllowedTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, AllowedTools: []string{"global"}})
	w.mu.Lock()
	w.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv", AllowedTools: []string{"a", "c"}}, nil)
	w.clients["other"] = newServerClient(ServerConfig{Name: "other", URL: "https://other"}, nil)
	w.mu.Unlock()

	got := w.filterAllowed("srv", []toolInfo{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "global"}})
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "c" {
		t.Fatalf("srv filtered = %+v, want [a c]", got)
	}
	if w.toolAllowed("srv", "b") || !w.toolAllowed("srv", "a") {
		t.Fatal("srv toolAllowed mismatch")
	}
	if w.toolAllowed("srv", "global") {
		t.Fatal("a server list must override the worker-level fallback")
	}

	// A server with no own list falls back to the worker-level one.
	fallback := w.filterAllowed("other", []toolInfo{{Name: "global"}, {Name: "x"}})
	if len(fallback) != 1 || fallback[0].Name != "global" {
		t.Fatalf("fallback filtered = %+v, want [global]", fallback)
	}
	if !w.toolAllowed("other", "global") || w.toolAllowed("other", "x") {
		t.Fatal("fallback toolAllowed mismatch")
	}

	all := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	all.mu.Lock()
	all.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv"}, nil)
	all.mu.Unlock()
	if len(all.filterAllowed("srv", []toolInfo{{Name: "x"}})) != 1 || !all.toolAllowed("srv", "anything") {
		t.Fatal("unset allowlist must not filter")
	}
}

// TestSetToolsOnlyCaches: the tool list is data for tool.list/call, not a set
// of per-tool bus extensions (the ready surface is gone).
func TestSetToolsOnlyCaches(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	w.mu.Lock()
	w.setTools("srv", []toolInfo{{Name: "doThing", Description: "does a thing"}})
	w.mu.Unlock()
	if got := w.toolsForCached("srv"); got != 1 {
		t.Fatalf("cached tools = %d, want 1", got)
	}
	for _, e := range w.Extensions() {
		if strings.HasPrefix(string(e.Event), "mcp.srv.") {
			t.Fatalf("tool extension %s must not be registered", e.Event)
		}
	}
}

// TestToolListIsCompactAndDescCarriesSchemas pins the discovery shape: the
// list is name + one-line description (a full registry is too large for a
// prompt), and the schemas are fetched one tool at a time with mcp.tool.desc.
func TestToolListIsCompactAndDescCarriesSchemas(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Bus: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	listEvt := event.New(EvtToolList, "caller", map[string]any{"server": "test"})
	listEvt.RequestId = "list"
	w.handleToolList(context.Background(), listEvt)
	list, ok := waitReply(t, ch.sent, "list").Payload["result"].([]map[string]any)
	if !ok || len(list) == 0 {
		t.Fatalf("tool.list = %#v", list)
	}
	entry := list[0]
	if _, present := entry["schema"]; present {
		t.Fatalf("tool.list leaked a schema: %#v", entry)
	}
	if _, present := entry["response"]; present {
		t.Fatalf("tool.list leaked an output schema: %#v", entry)
	}
	if entry["name"] != "echo" || entry["description"] == "" {
		t.Fatalf("tool.list entry = %#v, want name + description", entry)
	}

	descEvt := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tool": "echo"})
	descEvt.RequestId = "desc"
	w.handleToolDesc(context.Background(), descEvt)
	desc := waitReply(t, ch.sent, "desc").Payload
	if desc["name"] != "echo" {
		t.Fatalf("tool.desc = %#v", desc)
	}
	if _, ok := desc["schema"].(map[string]any); !ok {
		t.Fatalf("tool.desc schema = %#v", desc["schema"])
	}
	if _, ok := desc["response"].(map[string]any); !ok {
		t.Fatalf("tool.desc response = %#v", desc["response"])
	}
}

// TestToolDescRejectsUnknownTool keeps the new layer honest: describing a tool
// the server does not expose fails, and an allowlist filters it just like
// tool.list.
func TestToolDescRejectsUnknownTool(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Bus: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL, AllowedTools: []string{"echo"}}},
	})
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	unknown := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tool": "nope"})
	unknown.RequestId = "unknown"
	w.handleToolDesc(context.Background(), unknown)
	reply := waitFailed(t, ch.sent, "unknown")
	if err, _ := reply.Payload["error"].(string); err == "" {
		t.Fatalf("unknown tool reply = %#v, want an error", reply.Payload)
	}
}

func TestNewSeedsStaticServers(t *testing.T) {
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		Servers: []ServerConfig{{Name: "a", URL: "https://a"}},
	})
	if _, ok := w.clients["a"]; !ok {
		t.Fatal("static server not seeded into clients")
	}
}

// TestUpdatePersistsDeclaration verifies a runtime update writes the new
// endpoint into the declaration, and that a failed write leaves the running
// worker on its old endpoint.
func TestUpdatePersistsDeclaration(t *testing.T) {
	var patch map[string]any
	fail := true
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		Servers: []ServerConfig{{Name: "gh", URL: "https://old"}},
		PatchConfig: func(p map[string]any) error {
			if fail {
				return errors.New("control plane unavailable")
			}
			patch = p
			return nil
		},
	})

	evt := event.New(EvtServerUpdate, "caller", map[string]any{"name": "gh", "url": "https://new"})
	evt.RequestId = "req-1"
	w.handleServerUpdate(context.Background(), evt)
	if got := w.clients["gh"].cfg.URL; got != "https://old" {
		t.Fatalf("url after a failed write = %q, want the old endpoint", got)
	}

	fail = false
	w.handleServerUpdate(context.Background(), evt)
	if got := w.clients["gh"].cfg.URL; got != "https://new" {
		t.Fatalf("url = %q, want the new endpoint", got)
	}
	if patch == nil {
		t.Fatal("update was not written to the declaration")
	}
	servers := patch["servers"].([]any)
	if servers[0].(map[string]any)["url"] != "https://new" {
		t.Fatalf("persisted = %v", servers)
	}
}

// TestPersistServersWritesParamsAsGiven: the params patch carries the current
// servers with their header values untouched and their per-server allowlists.
func TestPersistServersWritesParamsAsGiven(t *testing.T) {
	var got map[string]any
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		PatchConfig: func(patch map[string]any) error {
			got = patch
			return nil
		},
	})
	sc := ServerConfig{
		Name: "gh", URL: "https://gh",
		Headers:      map[string]string{"Authorization": "Bearer ${env://GH_TOKEN}"},
		AllowedTools: []string{"search"},
	}
	w.mu.Lock()
	w.clients["gh"] = newServerClient(sc, nil)
	w.mu.Unlock()
	if err := w.persistServers(); err != nil {
		t.Fatalf("persist: %v", err)
	}
	servers, ok := got["servers"].([]any)
	if !ok || len(servers) != 1 {
		t.Fatalf("patch = %#v", got)
	}
	entry := servers[0].(map[string]any)
	headers := entry["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer ${env://GH_TOKEN}" {
		t.Fatalf("header = %v, want the reference unchanged", headers["Authorization"])
	}
	if allowed, _ := entry["allowed_tools"].([]any); len(allowed) != 1 || allowed[0] != "search" {
		t.Fatalf("allowed_tools = %v", entry["allowed_tools"])
	}

	// A host with no declaration store degrades to in-memory only.
	plain := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	if err := plain.persistServers(); err != nil {
		t.Fatalf("no store must not be an error: %v", err)
	}
}

// TestRemovePersistsDeclaration verifies a runtime remove writes the remaining
// set into the declaration instead of signalling a state checkpoint.
func TestRemovePersistsDeclaration(t *testing.T) {
	var patches []map[string]any
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		Servers: []ServerConfig{
			{Name: "a", URL: "https://a"},
			{Name: "b", URL: "https://b"},
		},
		PatchConfig: func(patch map[string]any) error {
			patches = append(patches, patch)
			return nil
		},
	})

	evt := event.New(EvtServerRemove, "caller", map[string]any{"name": "a"})
	evt.RequestId = "req-1"
	w.handleServerRemove(context.Background(), evt)

	if _, ok := w.clients["a"]; ok {
		t.Fatal("server not removed from clients")
	}
	if len(patches) != 1 {
		t.Fatalf("patches = %v, want one declaration write", patches)
	}
	servers := patches[0]["servers"].([]any)
	if len(servers) != 1 || servers[0].(map[string]any)["name"] != "b" {
		t.Fatalf("persisted servers = %v, want only b", servers)
	}
}

// replyStream captures the events a worker sends, so a test can observe the
// replies that travel back over the bus (concurrently dispatched handlers need
// a channel, not the slice recordingChannel uses).
type replyStream struct {
	sent chan event.Event
}

func newReplyStream() *replyStream {
	return &replyStream{sent: make(chan event.Event, 32)}
}

func (c *replyStream) ID() string { return "replies" }
func (c *replyStream) Send(_ context.Context, evt event.Event, _ ...string) error {
	select {
	case c.sent <- evt:
	default: // never block the code under test
	}
	return nil
}
func (c *replyStream) Broadcast(_ context.Context, _ event.Event) error { return nil }
func (c *replyStream) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (c *replyStream) Close() error { return nil }

// waitFailed waits for the request.failed answering callID.
func waitFailed(t *testing.T, sent <-chan event.Event, callID string) event.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case evt := <-sent:
			if evt.RequestId != callID {
				continue
			}
			if evt.Type != event.TypeRequestFailed {
				t.Fatalf("reply for %s = %s %#v, want a failure", callID, evt.Type, evt.Payload)
			}
			return evt
		case <-deadline:
			t.Fatalf("no failure reply for %s", callID)
		}
	}
}

// waitReply waits for the request.completed answering callID.
func waitReply(t *testing.T, sent <-chan event.Event, callID string) event.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case evt := <-sent:
			if evt.RequestId != callID {
				continue
			}
			if evt.Type != event.TypeRequestCompleted {
				t.Fatalf("reply for %s = %s %#v", callID, evt.Type, evt.Payload)
			}
			return evt
		case <-deadline:
			t.Fatalf("no reply for %s", callID)
		}
	}
}

// TestToolCallDoesNotBlockTheEventLoop verifies a remote call is dispatched and
// answered asynchronously: process returns immediately, a second call to the
// same (slow) server completes while the first is still in flight, and both
// replies reach the caller over the bus.
func TestToolCallDoesNotBlockTheEventLoop(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()

	ts := newTestMCPServerWith(t, "", func(s *mcp.Server) {
		s.AddTool(&mcp.Tool{
			Name:        "slow",
			Description: "blocks until released",
			InputSchema: map[string]any{"type": "object"},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "slow done"}},
			}, nil
		})
	})
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Bus: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	// Start so the handlers run on the worker's run context and Stop tears the
	// sessions down (a live session would keep ts.Close waiting).
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	slow := event.New(EvtToolCall, "caller", map[string]any{
		"server": "test", "tool": "slow", "arguments": map[string]any{},
	})
	slow.RequestId = "slow"
	start := time.Now()
	w.process(slow)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("dispatching a tool call blocked the event loop for %v", d)
	}

	fast := event.New(EvtToolCall, "caller", map[string]any{
		"server": "test", "tool": "echo", "arguments": map[string]any{"text": "hi"},
	})
	fast.RequestId = "fast"
	w.process(fast)

	// The fast call answers while the slow one still occupies the same server.
	reply := waitReply(t, ch.sent, "fast")
	if got, _ := reply.Payload["result"].(string); !strings.Contains(got, "echo: hi") {
		t.Fatalf("fast reply = %#v, want the echoed text", reply.Payload)
	}
	// ... and the slow call has NOT answered yet: it is still running.
	select {
	case evt := <-ch.sent:
		t.Fatalf("unexpected reply before the slow call finished: %s %#v", evt.Type, evt.Payload)
	default:
	}

	unblock()
	if got, _ := waitReply(t, ch.sent, "slow").Payload["result"].(string); !strings.Contains(got, "slow done") {
		t.Fatalf("slow reply = %q", got)
	}
}

// TestRenderResultKeepsStructuredContent verifies a result carrying both text
// and structuredContent returns both: the structured half is what a caller (or
// a PTC script) parses, and dropping it silently was the old behavior.
func TestRenderResultKeepsStructuredContent(t *testing.T) {
	got := renderResult(&mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: "human summary"}},
		StructuredContent: map[string]any{"ok": true, "count": 3},
	})
	if !strings.Contains(got, "human summary") {
		t.Fatalf("result = %q, want the text content kept", got)
	}
	if !strings.Contains(got, `"ok":true`) || !strings.Contains(got, `"count":3`) {
		t.Fatalf("result = %q, want the structured content too", got)
	}
}
