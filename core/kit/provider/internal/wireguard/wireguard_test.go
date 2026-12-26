package wireguard

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

func TestNormalizeAssistantMessage(t *testing.T) {
	msg := llm.Message{Role: llm.Role(""), Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolName: "", ToolArguments: "not-json"},
		{Type: llm.ContentToolCall, ToolCallID: "x", ToolName: "bash", ToolArguments: "{}"},
		{Type: llm.ContentToolCall, ToolCallID: "x", ToolName: "bash", ToolArguments: "[]"},
	}}
	NormalizeAssistantMessage(&msg, "niq_fallback_")
	if msg.Role != llm.RoleAssistant {
		t.Fatalf("role = %q, want assistant", msg.Role)
	}
	ids := []string{msg.Content[0].ToolCallID, msg.Content[1].ToolCallID, msg.Content[2].ToolCallID}
	if ids[0] != "niq_fallback_1" || ids[1] != "x" || ids[2] != "niq_fallback_2" {
		t.Fatalf("ids = %v, want [niq_fallback_1 x niq_fallback_2]", ids)
	}
	// Names/arguments are left verbatim for the worker: malformed arguments must
	// fail the call with an explanatory result, not silently become "{}".
	if msg.Content[0].ToolName != "" || msg.Content[0].ToolArguments != "not-json" {
		t.Fatalf("response normalization must not rewrite name/args: %+v", msg.Content[0])
	}
	if msg.Content[2].ToolArguments != "[]" {
		t.Fatalf("response normalization rewrote non-object args: %q", msg.Content[2].ToolArguments)
	}
}

// TestPrepareRequestMessagesWireOnly pins the provider/wireguard boundary: it
// normalizes wire hazards (names/args, empty messages, empty tool_result) but
// deliberately does NOT do transcript semantics — an unpaired tool call is not
// dropped here (that is the transcript validator's job).
func TestPrepareRequestMessagesWireOnly(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: nil}, // empty message dropped
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: "bad"},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: nil}, // empty result filled, not dropped
	}
	out := PrepareRequestMessages(msgs)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2 (empty user dropped; dangling call kept for transcript to own): %+v", len(out), out)
	}
	call := out[0].Content[0]
	if call.ToolCallID != "c1" || call.ToolName != helper.InvalidToolName || call.ToolArguments != "{}" {
		t.Fatalf("call not wire-normalized: %+v", call)
	}
	if len(out[1].Content) != 1 || out[1].Content[0].Text != "[empty tool result]" {
		t.Fatalf("empty tool_result not filled: %+v", out[1].Content)
	}
	// Input must not be mutated (copy-on-write).
	if msgs[1].Content[0].ToolName != "" || msgs[1].Content[0].ToolArguments != "bad" {
		t.Fatalf("input mutated: %+v", msgs[1].Content[0])
	}
}
