package workspace

import (
	"os"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// TestPlaywrightMCP is an opt-in end-to-end integration test against the real
// Microsoft Playwright MCP server (@playwright/mcp): spawn it as a stdio
// subprocess, list its tools, navigate to example.com and evaluate JS in the
// page. Run with:
//
//	NIQ_TEST_PLAYWRIGHT_MCP=1 go test ./core/workers/workspace -run TestPlaywrightMCP -v
func TestPlaywrightMCP(t *testing.T) {
	if os.Getenv("NIQ_TEST_PLAYWRIGHT_MCP") != "1" {
		t.Skip("set NIQ_TEST_PLAYWRIGHT_MCP=1 to run the real Playwright MCP integration")
	}
	mount := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	sc := MCPServerConfig{
		Name:    "playwright",
		Command: "npx",
		Args: []string{
			"-y", "@playwright/mcp@0.0.88",
			"--headless", "--isolated", "--browser", "chrome", "--no-sandbox",
			"--output-dir", mount,
		},
		Cwd: mount,
	}
	w := New(Config{ID: "ws-playwright", Events: ch, Backend: b, MCPServers: []MCPServerConfig{sc}})
	w.buildHandlers()
	defer w.Stop()

	call := func(typ event.EventType, payload map[string]any, id string) event.Event {
		evt := event.New(typ, "caller", payload)
		evt.RequestId = id
		if !w.DispatchExtension(evt) {
			t.Fatalf("workspace does not serve %s", typ)
		}
		deadline := time.Now().Add(120 * time.Second)
		for {
			ch.mu.Lock()
			for _, e := range ch.sent {
				if e.RequestId == id && (e.Type == event.TypeRequestCompleted || e.Type == event.TypeRequestFailed || e.Type == event.TypeRequestCanceled) {
					ch.mu.Unlock()
					return e
				}
			}
			ch.mu.Unlock()
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %s", id)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	reply := call(EvtMCPToolList, map[string]any{"server": "playwright"}, "list-1")
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("tool list failed: %+v", reply.Payload)
	}
	tools, _ := reply.Payload["result"].([]map[string]any)
	t.Logf("tool count = %d", len(tools))
	for _, tool := range tools {
		if tool["name"] == "browser_navigate" || tool["name"] == "browser_snapshot" || tool["name"] == "browser_take_screenshot" || tool["name"] == "browser_evaluate" {
			t.Logf("tool: %v — %v", tool["name"], tool["description"])
		}
	}
	if len(tools) == 0 {
		t.Fatal("no tools from playwright mcp")
	}

	reply = call(EvtMCPToolCall, map[string]any{
		"server": "playwright", "tool": "browser_navigate",
		"arguments": map[string]any{"url": "https://example.com"},
	}, "nav-1")
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("browser_navigate failed: %+v", reply.Payload)
	}
	t.Logf("navigate result:\n%v", reply.Payload["result"])

	reply = call(EvtMCPToolCall, map[string]any{
		"server": "playwright", "tool": "browser_evaluate",
		"arguments": map[string]any{"function": "() => ({ title: document.title, url: location.href, text: document.body.innerText.slice(0, 200) })"},
	}, "eval-1")
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("browser_evaluate failed: %+v", reply.Payload)
	}
	t.Logf("evaluate result:\n%v", reply.Payload["result"])

	reply = call(EvtMCPServerList, map[string]any{}, "servers-1")
	t.Logf("servers: %+v", reply.Payload)
}
