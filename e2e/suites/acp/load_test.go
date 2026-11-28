//go:build e2e

package acp_e2e

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2ESessionLoadReplaysHistory: a new ACP process (an editor restart) loads
// an existing session by id, receives the transcript as session/update
// notifications, and can continue with a fresh prompt.
func TestE2ESessionLoadReplaysHistory(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "hello from the stub")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpload"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	env := []string{
		"NIQ_ACP_GATEWAY_URL=" + g.URL(),
		"NIQ_ACP_PROJECT=" + project,
	}

	c1 := harness.NewACPClient(t, s, env...)
	c1.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	nw := c1.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	sid, _ := nw.Result()["sessionId"].(string)
	if sid == "" {
		t.Fatalf("session/new failed: %v\n%s", nw, c1.Stderr())
	}
	resp := c1.Request(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "first prompt"}},
	})
	if stop, _ := resp.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("first turn stopReason = %q\n%s", stop, c1.Stderr())
	}
	c1.Close() // editor closes; the reason worker stays declared

	c2 := harness.NewACPClient(t, s, env...)
	c2.Request(t, "initialize", map[string]any{"protocolVersion": 1})
	c2.Request(t, "session/load", map[string]any{
		"sessionId":  sid,
		"cwd":        s.Home,
		"mcpServers": []any{},
	})

	var user, agent strings.Builder
	for _, f := range c2.DrainNotifications() {
		u := f.Update()
		content, _ := u["content"].(map[string]any)
		text, _ := content["text"].(string)
		switch u["sessionUpdate"] {
		case "user_message_chunk":
			user.WriteString(text)
		case "agent_message_chunk":
			agent.WriteString(text)
		}
	}
	if !strings.Contains(user.String(), "first prompt") {
		t.Fatalf("replayed user text = %q\n%s", user.String(), c2.Stderr())
	}
	if !strings.Contains(agent.String(), "hello from the stub") {
		t.Fatalf("replayed agent text = %q\n%s", agent.String(), c2.Stderr())
	}

	// The loaded session is live, not just a transcript.
	next := c2.Request(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "second prompt"}},
	})
	if stop, _ := next.Result()["stopReason"].(string); stop != "end_turn" {
		t.Fatalf("second turn stopReason = %q\n%s", stop, c2.Stderr())
	}
}
