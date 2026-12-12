package mcp

import (
	"context"
	"errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

func TestFixedModeRegistersOnlyDiscovery(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeReady, Fixed: true})
	have := map[event.EventType]bool{}
	for _, e := range w.Extensions() {
		have[e.Event] = true
	}
	for _, want := range []event.EventType{EvtServerList, EvtToolList, EvtToolCall} {
		if !have[want] {
			t.Errorf("missing discovery extension %s", want)
		}
	}
	for _, no := range []event.EventType{EvtServerAdd, EvtServerRemove, EvtServerUpdate, EvtExpose} {
		if have[no] {
			t.Errorf("fixed mode must not register %s", no)
		}
	}
}

// TestFixedModeIgnoresSnapshot verifies a fixed worker keeps its configured
// servers and produces no snapshot (config is authoritative).
// TestFixedModeIgnoresLegacyState verifies a fixed worker keeps its configured
// servers and never adopts a legacy snapshot (it never wrote one).
// TestSnapshotIsEmpty pins the storage contract for every mode: servers and the
// exposure mode are configuration, so nothing is persisted as worker state.
func TestSnapshotIsEmpty(t *testing.T) {
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		Servers: []ServerConfig{{Name: "a", URL: "https://a"}},
	})
	if snap, err := w.Snapshot(); err != nil || snap != nil {
		t.Fatalf("Snapshot = %q, %v; want nil,nil", snap, err)
	}
	// A stale snapshot from an older build is inert.
	if err := w.Restore([]byte(`{"servers":[{"name":"b","url":"https://b"}]}`)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := w.clients["b"]; ok {
		t.Fatal("a stale snapshot must not add a server")
	}
}
func TestReadmeStatesAllowedTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Fixed: true, Expose: ExposeReady,
		AllowedTools: []string{"search", "fetch_content"}})
	text := w.readmeText()
	if !strings.Contains(text, "allowed tools: search, fetch_content") {
		t.Fatalf("readme missing the allowlist:\n%s", text)
	}
	if !strings.Contains(text, "mode: fixed") || !strings.Contains(text, "exposure: ready") {
		t.Fatalf("readme missing the mode/exposure:\n%s", text)
	}

	all := New(WorkerConfig{ID: "mcp", Bus: channel{}})
	if got := all.readmeText(); !strings.Contains(got, "allowed tools: all") {
		t.Fatalf("readme without an allowlist = %q, want 'allowed tools: all'", got)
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
	if !w.toolAllowed("srv", "a") || w.toolAllowed("srv", "global") {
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

func TestNewSeedsStaticServers(t *testing.T) {
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{}, Expose: ExposeAgentic,
		Servers: []ServerConfig{{Name: "a", URL: "https://a"}},
	})
	if _, ok := w.clients["a"]; !ok {
		t.Fatal("static server not seeded into clients")
	}
}

// TestRestoreAdoptsLegacyWithoutShadowingConfig: a legacy state file must not
// override the declaration. Servers the config already defines win; only the
// ones it lacks are adopted, and Start later migrates them into params.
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

// TestExposePersistsDeclaration verifies a mode switch is declared before it is
// applied, so a failed write does not change the surface the worker serves.
func TestExposePersistsDeclaration(t *testing.T) {
	var patches []map[string]any
	fail := true
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{}, Expose: ExposeAgentic,
		PatchConfig: func(p map[string]any) error {
			if fail {
				return errors.New("control plane unavailable")
			}
			patches = append(patches, p)
			return nil
		},
	})

	evt := event.New(EvtExpose, "caller", map[string]any{"mode": ExposeReady})
	evt.RequestId = "req-1"
	w.handleExpose(context.Background(), evt)
	w.mu.Lock()
	got := w.cfg.Expose
	w.mu.Unlock()
	if got != ExposeAgentic {
		t.Fatalf("mode after a failed write = %q, want the old mode", got)
	}

	fail = false
	w.handleExpose(context.Background(), evt)
	w.mu.Lock()
	got = w.cfg.Expose
	w.mu.Unlock()
	if got != ExposeReady {
		t.Fatalf("mode = %q, want ready", got)
	}
	if len(patches) != 1 || patches[0]["expose"] != ExposeReady {
		t.Fatalf("patches = %v", patches)
	}
}

func TestRegistrationIncludesAgenticAndManagement(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeAgentic})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, evt := range []string{
		string(EvtServerList), string(EvtToolList), string(EvtToolCall),
		string(EvtServerAdd), string(EvtServerRemove), string(EvtServerUpdate),
		string(EvtExpose), string(event.TypeWorkerReadme),
	} {
		if !have[evt] {
			t.Errorf("missing extension %s", evt)
		}
	}
}

// TestReadyModeRegistersAndUnregistersTools verifies ready mode binds one
// extension per cached tool and withdraws it when the tools go away.
func TestReadyModeRegistersAndUnregistersTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeReady})
	w.mu.Lock()
	w.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv"}, nil)
	w.setTools("srv", []toolInfo{
		{Name: "doThing", Description: "does a thing", Schema: map[string]any{"type": "object"}},
	})
	w.mu.Unlock()

	evtName := string(toolEventName("srv", "doThing"))
	if !hasExtension(w, evtName) {
		t.Fatal("ready mode did not register mcp.srv.doThing")
	}
	// The registered extension is what peers discover in worker.ready.
	found := false
	for _, e := range w.WatchEntries(false) {
		if e["event"] == evtName {
			found = true
		}
	}
	if !found {
		t.Fatal("registered tool not announced in ready")
	}

	w.mu.Lock()
	w.setTools("srv", nil)
	w.mu.Unlock()
	if hasExtension(w, evtName) {
		t.Fatal("removed tool extension survived")
	}
	for _, e := range w.WatchEntries(false) {
		if e["event"] == evtName {
			t.Fatal("removed tool still announced")
		}
	}
}

// TestAgenticModeDoesNotRegisterPerTool verifies the default mode keeps a fixed
// capability surface even when tool lists are cached.
func TestAgenticModeDoesNotRegisterPerTool(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeAgentic})
	w.mu.Lock()
	w.setTools("srv", []toolInfo{{Name: "doThing"}})
	w.mu.Unlock()
	if hasExtension(w, string(toolEventName("srv", "doThing"))) {
		t.Fatal("agentic mode must not register per-tool extensions")
	}
}

func hasExtension(w *Worker, evt string) bool {
	for _, e := range w.Extensions() {
		if string(e.Event) == evt {
			return true
		}
	}
	return false
}

// TestReadmeTextDescribesWorker verifies the agent-facing guide carries the
// workflow and a snapshot of the current mode and servers.
func TestReadmeTextDescribesWorker(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeReady})
	w.mu.Lock()
	w.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv"}, nil)
	w.setTools("srv", []toolInfo{{Name: "doThing"}})
	w.mu.Unlock()

	text := w.readmeText()
	for _, want := range []string{
		"mcp.server.list", "mcp.tool.list", "mcp.tool.call",
		"exposure: ready", "mode: dynamic", "mcp.server.add", "srv",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("readme missing %q", want)
		}
	}
}

// TestReadmeTextFixedMode verifies the guide reflects a fixed worker (no
// management events).
func TestReadmeTextFixedMode(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Fixed: true})
	text := w.readmeText()
	if !strings.Contains(text, "mode: fixed") || !strings.Contains(text, "management: disabled") {
		t.Fatalf("fixed readme = %q", text)
	}
}

// TestExposeSwitchWithdrawsTools verifies switching to agentic withdraws the
// ready-mode tool extensions while keeping the cached tool list.
func TestExposeSwitchWithdrawsTools(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeReady})
	w.mu.Lock()
	w.clients["srv"] = newServerClient(ServerConfig{Name: "srv", URL: "https://srv"}, nil)
	w.setTools("srv", []toolInfo{{Name: "doThing", Description: "does a thing"}})
	w.mu.Unlock()

	evtName := string(toolEventName("srv", "doThing"))
	if !hasExtension(w, evtName) {
		t.Fatal("tool extension not registered in ready mode")
	}

	w.applyExpose(ExposeAgentic)
	if hasExtension(w, evtName) {
		t.Fatal("tool extension survived the switch to agentic")
	}
	w.mu.Lock()
	mode, cached := w.cfg.Expose, len(w.tools["srv"])
	w.mu.Unlock()
	if mode != ExposeAgentic {
		t.Fatalf("mode = %q, want %q", mode, ExposeAgentic)
	}
	if cached != 1 {
		t.Fatalf("tool cache = %d, want 1 (kept for a later re-registration)", cached)
	}
}

// TestHandleExposeSetsAndReadsMode verifies the mcp.expose entry point: a mode
// sets it, and omitting mode reads it back without changing it.
func TestHandleExposeSetsAndReadsMode(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeAgentic})

	set := event.New(EvtExpose, "caller", map[string]any{"mode": ExposeReady})
	set.RequestId = "r1"
	w.handleExpose(context.Background(), set)
	w.mu.Lock()
	got := w.cfg.Expose
	w.mu.Unlock()
	if got != ExposeReady {
		t.Fatalf("mode after set = %q, want %q", got, ExposeReady)
	}

	read := event.New(EvtExpose, "caller", map[string]any{})
	read.RequestId = "r2"
	w.handleExpose(context.Background(), read)
	w.mu.Lock()
	got = w.cfg.Expose
	w.mu.Unlock()
	if got != ExposeReady {
		t.Fatalf("mode after read = %q, want %q", got, ExposeReady)
	}
}

// TestRestoreAppliesPersistedExpose verifies a switched mode rides the snapshot
// and overrides the constructor config on restore.
// TestRestoreAdoptsLegacyExpose verifies a mode persisted by an older build is
// adopted and flagged for migration into the declaration.
func TestSnapshotCarriesNothing(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeAgentic})
	w.clients["z"] = newServerClient(ServerConfig{Name: "z", URL: "https://z"}, nil)
	w.clients["a"] = newServerClient(ServerConfig{Name: "a", URL: "https://a"}, nil)
	if snap, err := w.Snapshot(); err != nil || snap != nil {
		t.Fatalf("Snapshot = %q, %v; want nil,nil", snap, err)
	}
}

// TestPersistServersWritesParamsAsGiven is the declaration write: the params
// patch carries the current servers with their header values untouched (a
// reference stays a reference; a literal is not converted on write).
func TestPersistServersWritesParamsAsGiven(t *testing.T) {
	var got map[string]any
	w := New(WorkerConfig{
		ID: "mcp", Bus: channel{},
		PatchConfig: func(patch map[string]any) error {
			got = patch
			return nil
		},
	})
	sc := ServerConfig{Name: "gh", URL: "https://gh", Headers: map[string]string{"Authorization": "Bearer ${env://GH_TOKEN}"}}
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
		ID: "mcp", Bus: channel{}, Expose: ExposeAgentic,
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
func TestReadyToolsCarryOutputSchema(t *testing.T) {
	w := New(WorkerConfig{ID: "mcp", Bus: channel{}, Expose: ExposeReady})
	w.mu.Lock()
	w.setTools("srv", []toolInfo{
		{Name: "typed", Description: "typed tool", Schema: map[string]any{"type": "object"},
			OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"ok": map[string]any{"type": "boolean"},
			}}},
		{Name: "plain", Description: "no output schema", Schema: map[string]any{"type": "object"}},
	})
	w.mu.Unlock()

	byEvent := map[string]map[string]any{}
	for _, e := range w.WatchEntries(false) {
		ev, _ := e["event"].(string)
		byEvent[ev] = e
	}
	typed, ok := byEvent[string(toolEventName("srv", "typed"))]
	if !ok {
		t.Fatalf("typed tool not exposed; events: %v", byEvent)
	}
	ret, ok := typed["response"].(map[string]any)
	if !ok || ret["type"] != "object" {
		t.Fatalf("typed.response = %#v, want the declared output schema", typed["response"])
	}
	if _, present := byEvent[string(toolEventName("srv", "plain"))]["response"]; present {
		t.Fatal("a tool without outputSchema must not advertise a response schema")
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
		ID: "mcp", Bus: ch, Expose: ExposeAgentic,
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
