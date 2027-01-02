package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/core/itfs/event"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// TestMCPHelperProcess is the tiny stdio MCP server the integration tests
// spawn: the test binary re-executes itself with GO_WANT_MCP_HELPER=1 and this
// test function runs the SDK server over stdin/stdout instead of running tests.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	srv := sdk.NewServer(&sdk.Implementation{Name: "test-mcp", Version: "1.2.3"}, nil)
	srv.AddTool(&sdk.Tool{
		Name:        "echo",
		Description: "Echo text back",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
			},
			"required": []any{"text"},
		},
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		text, _ := args["text"].(string)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "echo:" + text}}}, nil
	})
	srv.AddTool(&sdk.Tool{Name: "fail", Description: "Always fails", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "boom"}}}, nil
		})
	srv.AddTool(&sdk.Tool{Name: "marker", Description: "Return configured env marker", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "marker:" + os.Getenv("MCP_MARKER")}}}, nil
		})
	if err := srv.Run(context.Background(), &sdk.StdioTransport{}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func helperMCPServer(name, cwd string, extraEnv map[string]string) MCPServerConfig {
	env := map[string]string{"GO_WANT_MCP_HELPER": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return MCPServerConfig{
		Name:    name,
		Command: os.Args[0],
		Args:    []string{"-test.run=TestMCPHelperProcess"},
		Cwd:     cwd,
		Env:     env,
	}
}

func waitReplyAny(t *testing.T, ch *stubChannel, reqID string, timeout time.Duration) event.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ch.mu.Lock()
		for _, e := range ch.sent {
			if e.RequestId == reqID && (e.Type == event.TypeRequestCompleted || e.Type == event.TypeRequestFailed || e.Type == event.TypeRequestCanceled) {
				ch.mu.Unlock()
				return e
			}
		}
		ch.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for reply to %s", reqID)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func waitSentType(t *testing.T, ch *stubChannel, typ event.EventType, timeout time.Duration) event.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ch.mu.Lock()
		for _, e := range ch.sent {
			if e.Type == typ {
				ch.mu.Unlock()
				return e
			}
		}
		ch.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for sent event %s", typ)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func callMCP(t *testing.T, w *WorkspaceWorker, ch *stubChannel, typ event.EventType, caller string, payload map[string]any, reqID string) event.Event {
	t.Helper()
	evt := event.New(typ, caller, payload)
	evt.RequestId = reqID
	if !w.DispatchExtension(evt) {
		t.Fatalf("workspace does not serve %s", typ)
	}
	return waitReplyAny(t, ch, reqID, 10*time.Second)
}

func mustMCPCompleted(t *testing.T, reply event.Event) {
	t.Helper()
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("reply = %s payload=%+v, want request.completed", reply.Type, reply.Payload)
	}
}

func mustMCPFailed(t *testing.T, reply event.Event, want string) {
	t.Helper()
	if reply.Type != event.TypeRequestFailed {
		t.Fatalf("reply = %s payload=%+v, want request.failed", reply.Type, reply.Payload)
	}
	msg, _ := reply.Payload["error"].(string)
	if !strings.Contains(msg, want) {
		t.Fatalf("error = %q, want %q", msg, want)
	}
}

// TestMCPStaticServerProgressiveFlow covers the full lazy connect + progressive
// discovery/call path against a real stdio MCP child process.
func TestMCPStaticServerProgressiveFlow(t *testing.T) {
	mount := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	sc := helperMCPServer("demo", mount, map[string]string{"MCP_MARKER": "from-config"})
	w := New(Config{ID: "ws-mcp", Events: ch, Backend: b, MCPServers: []MCPServerConfig{sc}})
	w.buildHandlers()
	defer w.Stop()

	// Configured but not started yet.
	reply := callMCP(t, w, ch, EvtMCPServerList, "caller", map[string]any{}, "list-1")
	mustMCPCompleted(t, reply)
	list, _ := reply.Payload["result"].([]map[string]any)
	if len(list) != 1 || list[0]["name"] != "demo" || list[0]["status"] != "configured" {
		t.Fatalf("server list = %+v", reply.Payload)
	}

	// Listing tools spawns the child and caches the tool list.
	reply = callMCP(t, w, ch, EvtMCPToolList, "caller", map[string]any{"server": "demo"}, "tools-1")
	mustMCPCompleted(t, reply)
	tools, _ := reply.Payload["result"].([]map[string]any)
	names := map[string]bool{}
	for _, m := range tools {
		n, _ := m["name"].(string)
		names[n] = true
	}
	for _, want := range []string{"echo", "fail", "marker"} {
		if !names[want] {
			t.Fatalf("tools missing %q: %+v", want, tools)
		}
	}

	// server.list now reports connected + protocol/server info + pid.
	reply = callMCP(t, w, ch, EvtMCPServerList, "caller", map[string]any{}, "list-2")
	mustMCPCompleted(t, reply)
	list, _ = reply.Payload["result"].([]map[string]any)
	if list[0]["status"] != "connected" || list[0]["protocol_version"] == "" || list[0]["server_info"] == nil || list[0]["pid"] == nil {
		t.Fatalf("connected server list = %+v", list[0])
	}

	// tool.desc returns definitions in request order with per-item errors.
	reply = callMCP(t, w, ch, EvtMCPToolDesc, "caller", map[string]any{"server": "demo", "tools": []any{"echo", "nope"}}, "desc-1")
	mustMCPCompleted(t, reply)
	defs, _ := reply.Payload["result"].([]map[string]any)
	if len(defs) != 2 || defs[0]["name"] != "echo" || defs[0]["schema"] == nil {
		t.Fatalf("desc = %+v", defs)
	}
	if errText, _ := defs[1]["error"].(string); !strings.Contains(errText, "unknown tool") {
		t.Fatalf("desc unknown item = %+v", defs[1])
	}

	// tool.call returns rendered text.
	reply = callMCP(t, w, ch, EvtMCPToolCall, "caller", map[string]any{
		"server": "demo", "tool": "echo", "arguments": map[string]any{"text": "hello"},
	}, "call-1")
	mustMCPCompleted(t, reply)
	if got, _ := reply.Payload["result"].(string); got != "echo:hello" {
		t.Fatalf("echo result = %q, want echo:hello", got)
	}

	reply = callMCP(t, w, ch, EvtMCPToolCall, "caller", map[string]any{
		"server": "demo", "tool": "marker",
	}, "call-2")
	mustMCPCompleted(t, reply)
	if got, _ := reply.Payload["result"].(string); got != "marker:from-config" {
		t.Fatalf("marker result = %q, want marker:from-config", got)
	}

	// A remote isError result is a failed request, not a successful text reply.
	reply = callMCP(t, w, ch, EvtMCPToolCall, "caller", map[string]any{
		"server": "demo", "tool": "fail",
	}, "call-3")
	mustMCPFailed(t, reply, "boom")
}

// TestMCPDynamicAddRemovePersists covers runtime mcp.server.add / remove,
// allowed_tools filtering and declaration patching.
func TestMCPDynamicAddRemovePersists(t *testing.T) {
	mount := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	var lastPatch map[string]any
	w := New(Config{ID: "ws-mcp-dyn", Events: ch, Backend: b, PatchConfig: func(p map[string]any) error {
		lastPatch = p
		return nil
	}})
	w.buildHandlers()
	defer w.Stop()

	sc := helperMCPServer("dyn", mount, nil)
	sc.AllowedTools = []string{"echo"}
	reply := callMCP(t, w, ch, EvtMCPServerAdd, "caller", map[string]any{
		"name": sc.Name, "command": sc.Command, "args": []any{"-test.run=TestMCPHelperProcess"},
		"cwd": sc.Cwd, "env": map[string]any{"GO_WANT_MCP_HELPER": "1"},
		"allowed_tools": []any{"echo"},
	}, "add-1")
	mustMCPCompleted(t, reply)
	if got, _ := reply.Payload["result"].(string); !strings.Contains(got, "added MCP server dyn (1 tools)") {
		t.Fatalf("add result = %q", got)
	}
	if lastPatch == nil || lastPatch["mcp_servers"] == nil {
		t.Fatalf("patch = %+v, want mcp_servers", lastPatch)
	}

	reply = callMCP(t, w, ch, EvtMCPToolList, "caller", map[string]any{"server": "dyn"}, "tools-1")
	mustMCPCompleted(t, reply)
	tools, _ := reply.Payload["result"].([]map[string]any)
	if len(tools) != 1 || tools[0]["name"] != "echo" {
		t.Fatalf("filtered tools = %+v, want only echo", tools)
	}
	reply = callMCP(t, w, ch, EvtMCPToolCall, "caller", map[string]any{"server": "dyn", "tool": "fail"}, "call-1")
	mustMCPFailed(t, reply, "not allowed")

	reply = callMCP(t, w, ch, EvtMCPServerRemove, "caller", map[string]any{"name": "dyn"}, "rm-1")
	mustMCPCompleted(t, reply)
	if got := fmt.Sprint(lastPatch["mcp_servers"]); got != "[]" {
		t.Fatalf("patched mcp_servers = %#v, want empty", lastPatch["mcp_servers"])
	}
	reply = callMCP(t, w, ch, EvtMCPServerList, "caller", map[string]any{}, "list-1")
	mustMCPCompleted(t, reply)
	list, _ := reply.Payload["result"].([]map[string]any)
	if len(list) != 0 {
		t.Fatalf("servers after remove = %+v", list)
	}
}

// TestMCPRuntimeAddRequiresApproval verifies a non-approver's add parks behind
// the approver and applies once approved.
func TestMCPRuntimeAddRequiresApproval(t *testing.T) {
	mount := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	var patches int
	w := New(Config{ID: "ws-mcp-appr", Events: ch, Backend: b, Approver: "approver-w", PatchConfig: func(map[string]any) error {
		patches++
		return nil
	}})
	w.buildHandlers()
	defer w.Stop()

	sc := helperMCPServer("dyn", mount, nil)
	evt := event.New(EvtMCPServerAdd, "reason-1", map[string]any{
		"name": sc.Name, "command": sc.Command, "args": []any{"-test.run=TestMCPHelperProcess"},
		"cwd": sc.Cwd, "env": map[string]any{"GO_WANT_MCP_HELPER": "1"},
	})
	evt.RequestId = "add-parked"
	if !w.DispatchExtension(evt) {
		t.Fatal("workspace does not serve mcp.server.add")
	}
	req := waitSentType(t, ch, event.TypeElicitationRequest, time.Second)
	if req.WorkerId != "ws-mcp-appr" || req.OriginWorkerID != "reason-1" {
		t.Fatalf("approval request attribution = %+v", req)
	}
	ctx, _ := req.Payload["context"].(map[string]any)
	if ctx["action"] != string(EvtMCPServerAdd) || ctx["name"] != "dyn" {
		t.Fatalf("approval context = %+v", ctx)
	}
	if len(w.parkedApprovals()) != 1 {
		t.Fatalf("parked = %d, want 1", len(w.parkedApprovals()))
	}
	// Not added while parked.
	if len(w.mcpClients) != 0 {
		t.Fatal("server was added before approval")
	}

	dec := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{
		"request_id": req.ID, "action": "accept",
	})
	dec.RequestId = "approver-call-1"
	if !w.DispatchExtension(dec) {
		t.Fatal("elicitation.response not served")
	}
	reply := waitReplyAny(t, ch, "add-parked", 10*time.Second)
	mustMCPCompleted(t, reply)
	if patches != 1 {
		t.Fatalf("patches = %d, want 1", patches)
	}
	approverReply := waitReplyAny(t, ch, "approver-call-1", time.Second)
	mustMCPCompleted(t, approverReply)
	if len(w.parkedApprovals()) != 0 {
		t.Fatalf("parked after approval = %d, want 0", len(w.parkedApprovals()))
	}
}

// TestMCPReadOnlyBlocksSpawnAndCall verifies read-only mode exposes read-only
// queries only and never starts a child process.
func TestMCPReadOnlyBlocksSpawnAndCall(t *testing.T) {
	mount := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	sc := helperMCPServer("ro", mount, nil)
	w := New(Config{ID: "ws-mcp-ro", Events: ch, Backend: b, Mode: ModeReadOnly, MCPServers: []MCPServerConfig{sc}})
	w.buildHandlers()
	defer w.Stop()

	reply := callMCP(t, w, ch, EvtMCPServerList, "caller", map[string]any{}, "list-1")
	mustMCPCompleted(t, reply)
	list, _ := reply.Payload["result"].([]map[string]any)
	if len(list) != 1 || list[0]["status"] != "configured" {
		t.Fatalf("readonly server list = %+v", list)
	}
	reply = callMCP(t, w, ch, EvtMCPToolList, "caller", map[string]any{"server": "ro"}, "tools-1")
	mustMCPFailed(t, reply, "readwrite mode is required")
	reply = callMCP(t, w, ch, EvtMCPToolCall, "caller", map[string]any{"server": "ro", "tool": "echo"}, "call-1")
	mustMCPFailed(t, reply, "readwrite mode")
	reply = callMCP(t, w, ch, EvtMCPServerAdd, "caller", map[string]any{"name": "x", "command": "echo"}, "add-1")
	mustMCPFailed(t, reply, "readwrite mode")
}

// TestParseMCPServers validates config parsing and error handling.
func TestParseMCPServers(t *testing.T) {
	cfg, err := ParseMCPServersParam(map[string]any{"mcp_servers": []any{
		map[string]any{"name": "a", "command": "npx", "args": []any{"-y", "pkg"}, "env": map[string]any{"K": "v"}},
	}})
	if err != nil || len(cfg) != 1 || cfg[0].Name != "a" || cfg[0].Command != "npx" || len(cfg[0].Args) != 2 || cfg[0].Env["K"] != "v" {
		t.Fatalf("ParseMCPServers = %+v, err=%v", cfg, err)
	}
	if _, err := ParseMCPServers([]any{map[string]any{"name": "a"}}); err == nil {
		t.Fatal("missing command must fail")
	}
	if _, err := ParseMCPServers([]any{
		map[string]any{"name": "a", "command": "x"},
		map[string]any{"name": "a", "command": "y"},
	}); err == nil {
		t.Fatal("duplicate names must fail")
	}
}

// TestMCPEnvIsMinimal ensures unrelated host variables are not inherited while
// configured values are passed (and ref resolution works through Credentials in
// the app; here a literal suffices).
func TestMCPEnvIsMinimal(t *testing.T) {
	t.Setenv("NIQ_TEST_LEAK_SECRET", "do-not-pass")
	mount := t.TempDir()
	w := New(Config{ID: "ws-mcp-env", Backend: backend.NewEmbeddedBackend([]string{mount})})
	env := w.mcpEnv(map[string]string{"EXPLICIT": "ok"})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	if !strings.Contains(joined, "\nEXPLICIT=ok\n") {
		t.Fatalf("configured env missing: %v", env)
	}
	if strings.Contains(joined, "NIQ_TEST_LEAK_SECRET") {
		t.Fatalf("host secret leaked into child env: %v", env)
	}
	if !strings.Contains(joined, "\nPATH=") {
		t.Fatalf("PATH not inherited: %v", env)
	}
	_ = filepath.Separator
}
