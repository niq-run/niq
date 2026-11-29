//go:build e2e

package acp_e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EReasonCallsSessionWorkspaceWorker is the full acp workspace worker
// path: the stub model asks for a tool the session's ephemeral worker exposes,
// the reason worker dispatches to it (the only caller the ACL admits), the ACP
// process turns it into fs/read_text_file, and the result comes back into the
// conversation.
func TestE2EReasonCallsSessionWorkspaceWorker(t *testing.T) {
	t.Parallel()
	stub := harness.NewToolStub(t, "request", "", "the file says hi")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpws"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	c.Request(t, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": true, "writeTextFile": true},
			"terminal": true,
		},
	})
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c.Stderr())
	}
	meta, _ := nw.Result()["_meta"].(map[string]any)
	workerID, _ := meta["niq.run/workspace_worker_id"].(string)
	if workerID == "" {
		t.Fatalf("session/new did not expose the workspace worker id: %v", nw)
	}
	stub.SetArgsJSON(fmt.Sprintf(`{"target":%q,"event":"ide.read_text_file","arguments":{"path":"/tmp/hello.txt"}}`, workerID))
	_, ch := c.Call(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "read the file"}},
	})

	req, ok := c.TryNextRequest(15 * time.Second)
	if !ok {
		t.Fatalf("agent never requested fs/read_text_file (chosen %q); advertised tools: %v\n%s", stub.ChosenTool(), stub.ToolNames(), c.Stderr())
	}
	if req["method"] != "fs/read_text_file" {
		t.Fatalf("agent request = %v, want fs/read_text_file\n%s", req, c.Stderr())
	}
	params, _ := req["params"].(map[string]any)
	if params["path"] != "/tmp/hello.txt" {
		t.Fatalf("fs/read_text_file path = %v", params["path"])
	}
	c.Respond(t, req, map[string]any{"content": "file body"})

	resp := c.Await(t, ch, 20*time.Second)
	if stop, _ := resp.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn\n%s", stop, c.Stderr())
	}

	var text strings.Builder
	for _, f := range c.DrainNotifications() {
		u := f.Update()
		if u["sessionUpdate"] != "agent_message_chunk" {
			continue
		}
		content, _ := u["content"].(map[string]any)
		if s, _ := content["text"].(string); s != "" {
			text.WriteString(s)
		}
	}
	if strings.Contains(text.String(), "NO_TOOL") {
		t.Fatalf("the reason never saw %q; tool list was not ready", "__ide_read_text_file")
	}
	if !strings.Contains(text.String(), "the file says hi") {
		t.Fatalf("turn text = %q, want the final answer\n%s", text.String(), c.Stderr())
	}
	if stub.ChosenTool() == "" {
		t.Fatal("the stub never selected a tool")
	}
	c.AssertClean(t)
}

// TestE2EWorkspaceWorkerCallableByAnyPeer pins the transitional calling
// surface: accept_from is gone (it broke program.run, whose calls come from
// per-run program workers that no static allowlist can name), so any bus peer
// that knows the workspace worker's id can invoke it, and the call reaches the
// IDE. Restricting WHO can call is deferred to the directory-side visibility
// design; until then the roster listing is public.
func TestE2EWorkspaceWorkerCallableByAnyPeer(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "unused")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpscope"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	c.Request(t, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": true, "writeTextFile": true},
			"terminal": true,
		},
	})
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	if nw.Result()["sessionId"] == nil {
		t.Fatalf("session/new failed: %v", nw)
	}
	meta, _ := nw.Result()["_meta"].(map[string]any)
	workerID, _ := meta["niq.run/workspace_worker_id"].(string)
	if workerID == "" {
		t.Fatalf("session/new did not expose the workspace worker id: %v", nw)
	}

	peer := g.DialBus(t, project, "intruder")
	evt := harness.NewEvent(peer.ID, "ide.read_text_file", map[string]any{"path": "/tmp/x"})
	evt.RequestId = "req-deny"
	evt.TraceID = "trace-deny"
	if err := peer.Send(t, evt, workerID); err != nil {
		t.Fatalf("send: %v", err)
	}

	req, ok := c.TryNextRequest(10 * time.Second)
	if !ok {
		t.Fatalf("the peer's call never reached the IDE\n%s", c.Stderr())
	}
	if req["method"] != "fs/read_text_file" {
		t.Fatalf("agent request = %v, want fs/read_text_file", req)
	}
	c.Respond(t, req, map[string]any{"content": "leaked"})

	reply := peer.Await(t, "the call reply", 10*time.Second, func(e event.Event) bool {
		return e.Type == "request.completed" && e.RequestId == "req-deny"
	})
	if reply.Payload["content"] == nil {
		t.Fatalf("completed reply has no content: %v", reply.Payload)
	}
}
