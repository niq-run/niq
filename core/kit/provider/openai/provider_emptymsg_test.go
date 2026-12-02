package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

// TestMessageToChatSkipsEmptyAssistant covers the fallback fix: a persisted
// assistant message that has neither content nor tool calls (the artifact of a
// meta round that collapsed to an empty assistant message) must not be shipped
// to upstream, which rejects it with a 400 and wedges every later request.
func TestMessageToChatSkipsEmptyAssistant(t *testing.T) {
	// The precise damaged shape: role assistant, zero content blocks (so the
	// snapshot round-trips to a nil slice and contentToPayload yields "").
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: nil, StopReason: "stop"},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{}},
	}

	ctx := &llm.Context{Messages: msgs}
	got := buildMessages(ctx)
	if len(got) != 0 {
		t.Fatalf("expected empty assistant messages to be dropped, got %d message(s): %+v", len(got), got)
	}
}

// TestMessageToChatKeepsMeaningfulAssistant guards against over-eager dropping:
// assistant messages that carry text, tool calls, or reasoning must still pass
// through.
func TestMessageToChatKeepsMeaningfulAssistant(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentThinking, Text: "think"}}},
	}

	ctx := &llm.Context{Messages: msgs}
	got := buildMessages(ctx)
	if len(got) != 3 {
		t.Fatalf("expected all 3 meaningful messages kept, got %d: %+v", len(got), got)
	}
	if got[0].Content != "hello" {
		t.Fatalf("text payload: got %#v", got[0].Content)
	}
	if len(got[1].ToolCalls) != 1 {
		t.Fatalf("tool call payload: got %+v", got[1].ToolCalls)
	}
	if got[2].ReasoningContent == nil || *got[2].ReasoningContent != "think" {
		t.Fatalf("reasoning payload: got %v", got[2].ReasoningContent)
	}
}

// TestEchoReasoningContentEmptyDocumentsDeepSeekContract verifies that in
// DeepSeek thinking mode an assistant turn without a thinking block still
// ships reasoning_content: "". The field must be present — not omitted — or
// the next tools-enabled request is rejected with 400.
func TestEchoReasoningContentEmptyDocumentsDeepSeekContract(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}},
	}

	withEcho := buildMessagesWithEcho(&llm.Context{Messages: msgs}, true)
	if len(withEcho) != 1 {
		t.Fatalf("expected 1 message, got %d", len(withEcho))
	}
	if withEcho[0].ReasoningContent == nil {
		t.Fatal("reasoning_content must be present in echo mode, even when empty")
	}
	if *withEcho[0].ReasoningContent != "" {
		t.Fatalf("expected empty reasoning_content, got %q", *withEcho[0].ReasoningContent)
	}
	body, err := json.Marshal(withEcho[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"reasoning_content":""`) {
		t.Fatalf("empty reasoning_content was dropped from JSON: %s", body)
	}

	withoutEcho := buildMessages(&llm.Context{Messages: msgs})
	if len(withoutEcho) != 1 {
		t.Fatalf("expected 1 message, got %d", len(withoutEcho))
	}
	if withoutEcho[0].ReasoningContent != nil {
		t.Fatalf("ordinary mode must omit reasoning_content, got %v", withoutEcho[0].ReasoningContent)
	}
	body, err = json.Marshal(withoutEcho[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "reasoning_content") {
		t.Fatalf("ordinary mode leaked reasoning_content: %s", body)
	}
}

// TestEchoReasoningContentKeepsNonEmpty verifies the flag does not overwrite
// reasoning that the transcript actually carries.
func TestEchoReasoningContentKeepsNonEmpty(t *testing.T) {
	msgs := []llm.Message{{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "think"},
			{Type: llm.ContentText, Text: "hi"},
		},
	}}
	got := buildMessagesWithEcho(&llm.Context{Messages: msgs}, true)
	if len(got) != 1 || got[0].ReasoningContent == nil || *got[0].ReasoningContent != "think" {
		t.Fatalf("reasoning content was not preserved: %+v", got)
	}
}
