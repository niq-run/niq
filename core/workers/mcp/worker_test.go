package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	w := New(WorkerConfig{ID: "mcp", Events: channel{}})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, evt := range []string{
		string(EvtServerList), string(EvtToolList), string(EvtToolDesc), string(EvtToolCall),
		string(EvtServerAdd), string(EvtServerRemove), string(EvtServerUpdate),
		string(EvtEventList), string(EvtEventSubscribe), string(EvtEventUnsubscribe), string(EvtEventSubscriptions),
		string(evtApproverSet), string(event.TypeElicitationResponse),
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
		ID: "mcp", Events: channel{},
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
	w := New(WorkerConfig{ID: "mcp", Events: channel{},
		AllowedTools: []string{"search", "fetch_content"}})
	text := w.readmeText()
	if !strings.Contains(text, "default allowed tools") || !strings.Contains(text, "search, fetch_content") {
		t.Fatalf("readme missing the fallback allowlist:\n%s", text)
	}
	if strings.Contains(text, "exposure:") || strings.Contains(text, "mode: fixed") {
		t.Fatalf("readme still describes a retired mode:\n%s", text)
	}

	all := New(WorkerConfig{ID: "mcp", Events: channel{}})
	if got := all.readmeText(); strings.Contains(got, "default allowed tools") {
		t.Fatalf("readme without an allowlist = %q, want no line", got)
	}
}

// TestFilterAllowedTools verifies a server's allowlist filters that server's
// tool surface (and callability), and that the worker-level list is only a
// fallback for servers that declare none.
func TestFilterAllowedTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Events: channel{}, AllowedTools: []string{"global"}})
	w.mu.Lock()
	w.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv", AllowedTools: []string{"a", "c"}}, nil, clientHooks{})
	w.clients["other"] = newServerClient(ServerConfig{Name: "other", URL: "https://other"}, nil, clientHooks{})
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

	all := New(WorkerConfig{ID: "mcp", Events: channel{}})
	all.mu.Lock()
	all.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv"}, nil, clientHooks{})
	all.mu.Unlock()
	if len(all.filterAllowed("srv", []toolInfo{{Name: "x"}})) != 1 || !all.toolAllowed("srv", "anything") {
		t.Fatal("unset allowlist must not filter")
	}
}

// TestSetToolsOnlyCaches: the tool list is data for tool.list/call, not a set
// of per-tool bus extensions (the ready surface is gone).
func TestSetToolsOnlyCaches(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Events: channel{}})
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
// prompt), and the schemas are fetched on demand with mcp.tool.desc.
func TestToolListIsCompactAndDescCarriesSchemas(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	withTestMailbox(w)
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

	descEvt := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tools": []any{"echo"}})
	descEvt.RequestId = "desc"
	w.handleToolDesc(context.Background(), descEvt)
	defs, ok := waitReply(t, ch.sent, "desc").Payload["result"].([]map[string]any)
	if !ok || len(defs) != 1 {
		t.Fatalf("tool.desc = %#v, want one definition", defs)
	}
	desc := defs[0]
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

// TestToolListIsCached: a server's tool list is a remote round trip, so a
// second list must be answered from memory unless refresh is set. The cache is
// seeded with a sentinel to tell the two paths apart without counting HTTP.
func TestToolListIsCached(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	w.mu.Lock()
	w.setTools("test", []toolInfo{{Name: "sentinel", Description: "from the cache"}})
	w.mu.Unlock()

	cached := event.New(EvtToolList, "caller", map[string]any{"server": "test"})
	cached.RequestId = "cached"
	w.handleToolList(context.Background(), cached)
	list, ok := waitReply(t, ch.sent, "cached").Payload["result"].([]map[string]any)
	if !ok || len(list) != 1 || list[0]["name"] != "sentinel" {
		t.Fatalf("cached tool.list = %#v, want the seeded sentinel", list)
	}

	refresh := event.New(EvtToolList, "caller", map[string]any{"server": "test", "refresh": true})
	refresh.RequestId = "refresh"
	w.handleToolList(context.Background(), refresh)
	list, ok = waitReply(t, ch.sent, "refresh").Payload["result"].([]map[string]any)
	if !ok || len(list) == 0 || list[0]["name"] == "sentinel" {
		t.Fatalf("refresh tool.list = %#v, want a fresh remote list", list)
	}
}

// TestToolListChangedRefreshesCache verifies the worker subscribes to the
// server's list_changed notification (via SDK subscriptions/listen on modern
// protocol) and refreshes its tool cache without an explicit refresh call.
func TestToolListChangedRefreshesCache(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "list-changed", Version: "1.0"}, nil)
	addEcho := func(name string) {
		server.AddTool(&mcp.Tool{
			Name:        name,
			Description: name,
			InputSchema: map[string]any{"type": "object"},
		}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name}}}, nil
		})
	}
	addEcho("first")
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	w := New(WorkerConfig{
		ID: "mcp", Events: &replyStreamProbe{},
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	if tools, err := w.toolsFor(context.Background(), "test"); err != nil || len(tools) != 1 {
		t.Fatalf("initial tools = %v, %v; want 1 tool", tools, err)
	}
	addEcho("second")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if w.toolsForCached("test") == 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("cached tools after list_changed = %d, want 2", w.toolsForCached("test"))
}

// TestServerListReportsNegotiatedProtocol verifies mcp.server.list surfaces
// the protocol version and remote server identity once connected.
func TestServerListReportsNegotiatedProtocol(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()
	if _, err := w.toolsFor(context.Background(), "test"); err != nil {
		t.Fatalf("connect: %v", err)
	}

	evt := event.New(EvtServerList, "caller", map[string]any{})
	evt.RequestId = "list"
	w.handleServerList(context.Background(), evt)
	list, ok := waitReply(t, ch.sent, "list").Payload["result"].([]map[string]any)
	if !ok || len(list) != 1 {
		t.Fatalf("server.list = %#v", list)
	}
	entry := list[0]
	if entry["protocol_version"] == nil || entry["protocol_version"] == "" {
		t.Fatalf("server.list missing protocol_version: %#v", entry)
	}
	info, ok := entry["server_info"].(map[string]any)
	if !ok || info["name"] != "test" {
		t.Fatalf("server_info = %#v, want the remote server identity", entry["server_info"])
	}
}

// replyStreamProbe is a WorkerSideChannel that discards replies; for tests
// that only inspect the worker's cache.
type replyStreamProbe struct{}

func (*replyStreamProbe) ID() string { return "probe" }
func (*replyStreamProbe) Send(context.Context, event.Event, ...string) error {
	return nil
}
func (*replyStreamProbe) Broadcast(context.Context, event.Event) error { return nil }
func (*replyStreamProbe) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (*replyStreamProbe) Close() error { return nil }

// TestToolDescRejectsUnknownTool keeps the layer honest: a name the server does
// not expose (or an allowlist filters out) comes back as a per-item error, and
// a request without a tools array fails outright.
func TestToolDescRejectsUnknownTool(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL, AllowedTools: []string{"echo"}}},
	})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	unknown := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tools": []any{"nope"}})
	unknown.RequestId = "unknown"
	w.handleToolDesc(context.Background(), unknown)
	defs, ok := waitReply(t, ch.sent, "unknown").Payload["result"].([]map[string]any)
	if !ok || len(defs) != 1 || defs[0]["error"] == nil {
		t.Fatalf("unknown tool reply = %#v, want one error entry", defs)
	}

	// The retired single form is gone: tool without tools is rejected.
	single := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tool": "echo"})
	single.RequestId = "single"
	w.handleToolDesc(context.Background(), single)
	reply := waitFailed(t, ch.sent, "single")
	if err, _ := reply.Payload["error"].(string); err == "" {
		t.Fatalf("single-form reply = %#v, want an error", reply.Payload)
	}
}

// TestToolDescBatch verifies the array form: every requested definition comes
// back in request order in one reply, and a bad name is reported in its own
// slot (unknown vs. filtered out) instead of failing the whole batch.
func TestToolDescBatch(t *testing.T) {
	ts := newTestMCPServerWith(t, "", func(s *mcp.Server) {
		s.AddTool(&mcp.Tool{
			Name:        "second",
			Description: "second tool",
			InputSchema: map[string]any{"type": "object"},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "second"}},
			}, nil
		})
	})
	defer ts.Close()

	ch := newReplyStream()
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		// "missing" is allowed but does not exist on the server, so the batch
		// exercises the unknown-tool path separately from the not-allowed one.
		Servers: []ServerConfig{{Name: "test", URL: ts.URL,
			AllowedTools: []string{"echo", "second", "missing"}}},
	})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer w.Stop()

	batch := event.New(EvtToolDesc, "caller", map[string]any{
		"server": "test",
		"tools":  []any{"second", "blocked", "echo", "missing"},
	})
	batch.RequestId = "batch"
	w.handleToolDesc(context.Background(), batch)
	list, ok := waitReply(t, ch.sent, "batch").Payload["result"].([]map[string]any)
	if !ok || len(list) != 4 {
		t.Fatalf("tool.desc batch = %#v, want 4 entries", list)
	}
	if list[0]["name"] != "second" || list[0]["schema"] == nil {
		t.Fatalf("batch[0] = %#v, want second's definition", list[0])
	}
	if list[1]["name"] != "blocked" || list[1]["error"] == nil {
		t.Fatalf("batch[1] = %#v, want a not-allowed error", list[1])
	}
	if list[2]["name"] != "echo" || list[2]["response"] == nil {
		t.Fatalf("batch[2] = %#v, want echo's definition with its output schema", list[2])
	}
	if list[3]["name"] != "missing" || list[3]["error"] == nil {
		t.Fatalf("batch[3] = %#v, want an unknown-tool error", list[3])
	}

	// A present-but-empty array is a caller bug, not a quiet single-form call.
	empty := event.New(EvtToolDesc, "caller", map[string]any{"server": "test", "tools": []any{}})
	empty.RequestId = "empty"
	w.handleToolDesc(context.Background(), empty)
	if failed := waitFailed(t, ch.sent, "empty"); failed.Payload["error"] == nil {
		t.Fatalf("empty tools reply = %#v, want an error", failed.Payload)
	}
}

func TestNewSeedsStaticServers(t *testing.T) {
	w := New(WorkerConfig{
		ID: "mcp", Events: channel{},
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
		ID: "mcp", Events: channel{},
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
		ID: "mcp", Events: channel{},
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
	w.clients["gh"] = newServerClient(sc, nil, clientHooks{})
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
	plain := New(WorkerConfig{ID: "mcp", Events: channel{}})
	if err := plain.persistServers(); err != nil {
		t.Fatalf("no store must not be an error: %v", err)
	}
}

// TestRemovePersistsDeclaration verifies a runtime remove writes the remaining
// set into the declaration instead of signalling a state checkpoint.
func TestRemovePersistsDeclaration(t *testing.T) {
	var patches []map[string]any
	w := New(WorkerConfig{
		ID: "mcp", Events: channel{},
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
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	// Start so the handlers run on the worker's run context and Stop tears the
	// sessions down (a live session would keep ts.Close waiting).
	withTestMailbox(w)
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
