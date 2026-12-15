package openai

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// TestBuildMessagesRepairsToolCalls verifies the adapter never puts an
// unusable tool call on the wire when replaying history: strict
// OpenAI-compatible backends reject malformed arguments or a missing function
// name with a 400. A usable call is passed through unchanged.
func TestBuildMessagesRepairsToolCalls(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "bad"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash", ToolArguments: `{"cmd":"ls"}`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c2", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c3", ToolName: "", ToolArguments: `{}`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c3", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "bad"}}},
	}

	got := buildMessages(&llm.Context{Messages: msgs})
	if len(got) != 6 {
		t.Fatalf("messages = %d, want 6", len(got))
	}
	if args := got[0].ToolCalls[0].Function.Arguments; args != "{}" {
		t.Fatalf("malformed args sent as %q, want {}", args)
	}
	if args := got[2].ToolCalls[0].Function.Arguments; args != `{"cmd":"ls"}` {
		t.Fatalf("valid args changed: %q", args)
	}
	if name := got[4].ToolCalls[0].Function.Name; name != helper.InvalidToolName {
		t.Fatalf("missing name sent as %q, want %q", name, helper.InvalidToolName)
	}
}
