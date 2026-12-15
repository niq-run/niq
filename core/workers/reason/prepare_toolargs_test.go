package reason

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestPrepareReasoningRepairsLegacyToolCalls verifies a transcript persisted
// before the ingress guard existed cannot wedge the first round after a
// restore: the request carries repaired arguments while the stored transcript
// is left as it was.
func TestPrepareReasoningRepairsLegacyToolCalls(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "bad"}}},
	}})

	_, req := w.prepareReasoning()
	if req == nil || req.Context == nil || len(req.Context.Messages) != 3 {
		t.Fatalf("request = %+v", req)
	}
	sent := req.Context.Messages[1].Content[0]
	if sent.ToolName != helper.InvalidToolName || sent.ToolArguments != "{}" {
		t.Fatalf("sent call = (%q, %q), want (%q, {})", sent.ToolName, sent.ToolArguments, helper.InvalidToolName)
	}
	stored := w.transcript.Render()[1].Content[0]
	if stored.ToolName != "" || stored.ToolArguments != `{"cmd":` {
		t.Fatalf("stored transcript was rewritten: %+v", stored)
	}
}

// TestPrepareReasoningKeepsValidToolCalls verifies the send-time repair is a
// no-op for a transcript the ingress guard already normalized.
func TestPrepareReasoningKeepsValidToolCalls(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":"ls"}`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}})

	_, req := w.prepareReasoning()
	got := req.Context.Messages[0].Content[0]
	if got.ToolName != "bash" || got.ToolArguments != `{"cmd":"ls"}` {
		t.Fatalf("valid call changed: %+v", got)
	}
}
