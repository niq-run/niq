//go:build e2e

package acp_e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EPromptStreamsMultipleChunks asserts the ACP side reassembles the
// streamed answer in order. The reason batches deltas on a 3s cadence, so the
// stub's four deltas may coalesce into fewer agent_message_chunk updates; the
// contract is that the concatenation is exact, not the chunk count.
func TestE2EPromptStreamsMultipleChunks(t *testing.T) {
	t.Parallel()
	stub := harness.NewChunkedStubModel(t, []string{"hello ", "from ", "the ", "stub"})
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpstream"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	c.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c.Stderr())
	}

	resp := c.Request(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "go"}},
	})
	if stop, _ := resp.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("stopReason = %q\n%s", stop, c.Stderr())
	}

	var order []string
	for _, f := range c.DrainNotifications() {
		u := f.Update()
		if u["sessionUpdate"] != "agent_message_chunk" {
			continue
		}
		content, _ := u["content"].(map[string]any)
		if s, _ := content["text"].(string); s != "" {
			order = append(order, s)
		}
	}
	if len(order) == 0 {
		t.Fatalf("no message chunks\n%s", c.Stderr())
	}
	if got := strings.Join(order, ""); got != "hello from the stub" {
		t.Fatalf("streamed text = %q, want the stub answer in order (chunks %v)", got, order)
	}
	c.AssertClean(t)
}

// TestE2EIDEWorkerWriteAndExecThroughReason drives all three workspace tools in
// one turn: the stub model issues three `request` calls (read / write / exec),
// the reason forwards them to the session's ephemeral workspace worker, and the
// ACP process turns each into an fs/terminal request to the IDE.
func TestE2EIDEWorkerWriteAndExecThroughReason(t *testing.T) {
	t.Parallel()
	script := []harness.ToolScript{
		{ToolName: "request", ArgsJSON: `{"target":"__ACP_TARGET__","event":"ide.read_text_file","arguments":{"path":"/tmp/in.txt"}}`},
		{ToolName: "request", ArgsJSON: `{"target":"__ACP_TARGET__","event":"ide.write_text_file","arguments":{"path":"/tmp/out.txt","content":"written by test"}}`},
		{ToolName: "request", ArgsJSON: `{"target":"__ACP_TARGET__","event":"ide.exec","arguments":{"command":"echo","args":["done"]}}`},
	}
	stub := harness.NewToolScriptStub(t, script, "did read, write, and exec")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpcover"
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
	meta, _ := nw.Result()["_meta"].(map[string]any)
	workerID, _ := meta["niq.run/workspace_worker_id"].(string)
	if workerID == "" {
		t.Fatalf("session/new did not expose the workspace worker id: %v\n%s", nw, c.Stderr())
	}
	stub.SetWorkerID(workerID)

	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c.Stderr())
	}
	_, ch := c.Call(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "do all three"}},
	})

	var sawRead, sawWrite, sawExec bool
	var writeContent, execCommand string
	handle := func(req harness.Frame) {
		t.Helper()
		params, _ := req["params"].(map[string]any)
		switch req["method"] {
		case "fs/read_text_file":
			sawRead = true
			c.Respond(t, req, map[string]any{"content": "file body"})
		case "fs/write_text_file":
			sawWrite = true
			writeContent, _ = params["content"].(string)
			c.Respond(t, req, map[string]any{})
		case "terminal/create":
			sawExec = true
			execCommand, _ = params["command"].(string)
			c.Respond(t, req, map[string]any{"terminalId": "t1"})
		case "terminal/wait_for_exit":
			c.Respond(t, req, map[string]any{"exitCode": 0})
		case "terminal/output":
			c.Respond(t, req, map[string]any{"output": "done\n", "truncated": false})
		case "terminal/release":
			c.Respond(t, req, map[string]any{})
		default:
			t.Fatalf("unexpected agent request %v", req["method"])
		}
	}

	var finalText string
	deadline := time.After(30 * time.Second)
loop:
	for {
		select {
		case resp := <-ch:
			stop, _ := resp.Result()["stopReason"].(string)
			if stop != "end_turn" {
				t.Fatalf("stopReason = %q\n%s", stop, c.Stderr())
			}
			break loop
		case req := <-c.RequestFrames():
			handle(req)
		case <-deadline:
			t.Fatalf("turn timed out\n%s", c.Stderr())
		}
	}

	for _, f := range c.DrainNotifications() {
		u := f.Update()
		if u["sessionUpdate"] != "agent_message_chunk" {
			continue
		}
		content, _ := u["content"].(map[string]any)
		if s, _ := content["text"].(string); s != "" {
			finalText += s
		}
	}
	if !sawRead || !sawWrite || !sawExec {
		t.Fatalf("agent requests: read=%v write=%v exec=%v\n%s", sawRead, sawWrite, sawExec, c.Stderr())
	}
	if writeContent != "written by test" {
		t.Fatalf("write content = %q", writeContent)
	}
	if execCommand != "echo" {
		t.Fatalf("exec command = %q", execCommand)
	}
	if !strings.Contains(finalText, "did read, write, and exec") {
		t.Fatalf("turn text = %q, want the final answer\n%s", finalText, c.Stderr())
	}
	c.AssertClean(t)
}

// TestE2EModelSwitch: session/new advertises a model select option over the
// sandbox's two-model provider, and session/set_config_option switches it.
func TestE2EModelSwitch(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "ok")
	s := harness.NewSandbox(t)
	harness.WriteProviderWithModels(t, s, stub.BaseURL(), "stub-model", "stub-model-2")
	g := s.Start(t)
	const project = "acpmodel"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	c.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c.Stderr())
	}
	opts, _ := nw.Result()["configOptions"].([]any)
	if len(opts) != 1 {
		t.Fatalf("configOptions = %v, want one model option\n%s", nw.Result(), c.Stderr())
	}
	opt, _ := opts[0].(map[string]any)
	if opt["type"] != "select" || opt["currentValue"] != "stub\x1fstub-model" {
		t.Fatalf("initial model option = %v", opt)
	}

	resp := c.Request(t, "session/set_config_option", map[string]any{
		"sessionId": sid,
		"configId":  "model",
		"value":     "stub\x1fstub-model-2",
	})
	opts, _ = resp.Result()["configOptions"].([]any)
	if len(opts) != 1 {
		t.Fatalf("switch response configOptions = %v", resp.Result())
	}
	if got, _ := opts[0].(map[string]any)["currentValue"].(string); got != "stub\x1fstub-model-2" {
		t.Fatalf("currentValue = %q, want stub\\x1fstub-model-2", got)
	}

	// The switched session still turns.
	next := c.Request(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "go"}},
	})
	if stop, _ := next.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("stopReason = %q\n%s", stop, c.Stderr())
	}
}
