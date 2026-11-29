//go:build e2e

package acp_e2e

import (
	"testing"
	"time"

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2ESteerRunningTurn keeps a prompt in flight with a slow provider, then
// steers it with `_session/steering`. The steer must come back "injected"
// immediately (the agent appends — niq's input_mode append — without touching
// the running turn), the steered text echoes as a user_message_chunk, and the
// original prompt still ends normally.
func TestE2ESteerRunningTurn(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "finally", 2*time.Second)
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpsteer"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	init := c.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	if meta, _ := init.Result()["_meta"].(map[string]any); meta == nil {
		t.Fatalf("initialize did not advertise _meta\n%s", init)
	}
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c.Stderr())
	}

	_, ch := c.Call(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "work slowly"}},
	})
	// Let the prompt goroutine enter the turn, then steer it.
	time.Sleep(500 * time.Millisecond)
	resp := c.Request(t, "_session/steering", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "focus on the tests"}},
	})
	if outcome, _ := resp.Result()["outcome"].(string); outcome != "injected" {
		t.Fatalf("steer outcome = %q, want injected\n%s", outcome, c.Stderr())
	}

	// Delivery confirmation: the steered text echoes as a user chunk while the
	// turn is still running.
	sawEcho := false
	deadline := time.Now().Add(3 * time.Second)
	for !sawEcho && time.Now().Before(deadline) {
		n := c.NextNotification(t, 3*time.Second)
		if u, _ := n["params"].(map[string]any)["update"].(map[string]any); u != nil {
			if u["sessionUpdate"] == "user_message_chunk" {
				if content, _ := u["content"].(map[string]any); content != nil && content["text"] == "focus on the tests" {
					sawEcho = true
				}
			}
		}
	}
	if !sawEcho {
		t.Fatalf("steered text never echoed\n%s", c.Stderr())
	}

	promptResp := c.Await(t, ch, 15*time.Second)
	if stop, _ := promptResp.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn\n%s", stop, c.Stderr())
	}
	c.AssertClean(t)
}
