package openairesponses

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// TestBuildInputRepairsToolCalls verifies replaying an unusable function call
// cannot wedge the conversation: the Responses adapter sends "{}" arguments
// and a placeholder name instead of values the API rejects with a 400, while
// preserving a usable call verbatim.
func TestBuildInputRepairsToolCalls(t *testing.T) {
	ctx := &llm.Context{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":`},
		}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash", ToolArguments: `{"cmd":"ls"}`},
		}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c3", ToolName: "", ToolArguments: `{}`},
		}},
	}}

	got := buildInput(ctx)
	if len(got) != 3 {
		t.Fatalf("input items = %d, want 3", len(got))
	}
	if got[0].Arguments != "{}" {
		t.Fatalf("malformed args sent as %q, want {}", got[0].Arguments)
	}
	if got[1].Arguments != `{"cmd":"ls"}` {
		t.Fatalf("valid args changed: %q", got[1].Arguments)
	}
	if got[2].Name != helper.InvalidToolName {
		t.Fatalf("missing name sent as %q, want %q", got[2].Name, helper.InvalidToolName)
	}
}
