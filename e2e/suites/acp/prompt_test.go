//go:build e2e

package acp_e2e

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EInitializeNewPrompt is the M1 story end to end: handshake, create a
// session (and its reason worker), send a prompt, receive streamed text, and end
// the turn — while stdout stays pure JSON-RPC.
func TestE2EInitializeNewPrompt(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "hello from the stub")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acp"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)

	init := c.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	if got := init.Result()["protocolVersion"]; got != float64(1) {
		t.Fatalf("protocolVersion = %v, want 1", got)
	}

	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new returned no sessionId: %v\n%s", nw, c.Stderr())
	}

	prompt := func(text string) string {
		t.Helper()
		resp := c.Request(t, "session/prompt", map[string]any{
			"sessionId": sid,
			"prompt":    []any{map[string]any{"type": "text", "text": text}},
		})
		stop, _ := resp.Result()["stopReason"].(string)
		if stop != "end_turn" {
			t.Fatalf("stopReason = %q, want end_turn\n%s", stop, c.Stderr())
		}
		var b strings.Builder
		for _, f := range c.DrainNotifications() {
			u := f.Update()
			if u["sessionUpdate"] != "agent_message_chunk" {
				continue
			}
			content, _ := u["content"].(map[string]any)
			if s, _ := content["text"].(string); s != "" {
				b.WriteString(s)
			}
		}
		return b.String()
	}

	if got := prompt("ping the stub"); !strings.Contains(got, "hello from the stub") {
		t.Fatalf("first turn text = %q, want the stub's answer\n%s", got, c.Stderr())
	}
	// A second turn proves the session resets its trace/dedup state.
	if got := prompt("ping again"); !strings.Contains(got, "hello from the stub") {
		t.Fatalf("second turn text = %q, want the stub's answer\n%s", got, c.Stderr())
	}

	if reqs := stub.Requests(); len(reqs) < 2 {
		t.Fatalf("the stub was called %d times, want at least 2", len(reqs))
	}
	c.AssertClean(t)
}

// TestE2EUnsupportedMethod: an ACP method outside M1's scope must be a clean// JSON-RPC error, never a crash or a silent success.
func TestE2EUnsupportedMethod(t *testing.T) {
	t.Parallel()
	s := harness.NewSandbox(t)
	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL=http://127.0.0.1:9",
		"NIQ_ACP_PROJECT=acp",
	)
	c.Request(t, "initialize", map[string]any{"protocolVersion": 1})

	f := c.Send(t, "session/set_mode", map[string]any{})
	errObj := f.Error()
	if errObj == nil {
		t.Fatalf("session/set_mode should be rejected, got %v", f)
	}
	if code, _ := errObj["code"].(float64); code != -32601 {
		t.Fatalf("error code = %v, want -32601\n%s", errObj["code"], c.Stderr())
	}
	c.AssertClean(t)
}
