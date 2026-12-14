package anthropic

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// TestToolInputRepairsArguments verifies Anthropic's tool_use input is always a
// JSON object: malformed and non-object values replay as {}, while a valid
// object is preserved. Anthropic rejects a non-object input with a 400.
func TestToolInputRepairsArguments(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{"cmd":`, `{}`},
		{``, `{}`},
		{`[]`, `{}`},
		{`"x"`, `{}`},
		{`null`, `{}`},
		{`{"cmd":"ls"}`, `{"cmd":"ls"}`},
	}
	for _, c := range cases {
		if got := string(toolInput(c.in)); got != c.want {
			t.Fatalf("toolInput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestAssistantContentRepairsName verifies a replayed tool_use always carries a
// non-empty name, since Anthropic rejects it otherwise.
func TestAssistantContentRepairsName(t *testing.T) {
	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":"ls"}`},
	}}
	parts := anthropicAssistantContent(msg)
	if len(parts) != 1 {
		t.Fatalf("parts = %d, want 1", len(parts))
	}
	if got := parts[0]["name"]; got != helper.InvalidToolName {
		t.Fatalf("missing name sent as %v, want %q", got, helper.InvalidToolName)
	}
}
