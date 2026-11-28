//go:build e2e

package acp_e2e

import (
	"testing"
	"time"

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2ECancelPrompt keeps a prompt in flight with a slow provider, then
// cancels it. The prompt response must be stopReason "cancelled", not a hang or
// a normal completion.
func TestE2ECancelPrompt(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "too late", 3*time.Second)
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acpcancel"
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

	_, ch := c.Call(t, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []any{map[string]any{"type": "text", "text": "say something slowly"}},
	})
	// Let the prompt goroutine enter the turn, then cancel it.
	time.Sleep(300 * time.Millisecond)
	c.Notify(t, "session/cancel", map[string]any{"sessionId": sid})

	resp := c.Await(t, ch, 10*time.Second)
	if stop, _ := resp.Result()["stopReason"].(string); stop != "cancelled" {
		t.Fatalf("stopReason = %q, want cancelled\n%s", stop, c.Stderr())
	}
	c.AssertClean(t)
}
