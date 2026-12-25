package reason

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestEnsureToolCallIDsAvoidsTranscriptIDsAndDuplicates verifies the worker is
// the single owner of tool-call ids: a model-supplied id that collides with an
// id already in the transcript (or repeats inside the same message) is
// rewritten to a fresh call_<seq>, and the fresh sequence skips taken ids.
func TestEnsureToolCallIDsAvoidsTranscriptIDsAndDuplicates(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	existing := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "bash"}
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{existing},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{existing}})

	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "bash"}, // collides with transcript
		{Type: llm.ContentToolCall, ToolName: "read"},                       // missing
		{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "read"}, // duplicate in message
	}}
	w.ensureToolCallIDs(msg)

	seen := map[string]bool{"call_1": true} // transcript's id is off-limits
	for i, b := range msg.Content {
		if b.Type != llm.ContentToolCall {
			continue
		}
		if b.ToolCallID == "" {
			t.Fatalf("call %d still has an empty id", i)
		}
		if seen[b.ToolCallID] {
			t.Fatalf("call %d id %q collides with an existing/earlier id", i, b.ToolCallID)
		}
		seen[b.ToolCallID] = true
	}
}

// TestPrepareReasoningRepairsSendCopy verifies a structurally damaged live
// transcript (duplicate call ids + results) is repaired in the request copy
// before sending, while the live transcript itself is left untouched.
func TestPrepareReasoningRepairsSendCopy(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "dup", ToolName: "bash", ToolArguments: `{}`}
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{call, call},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call, call}})

	_, req := w.prepareReasoning()
	if req == nil || req.Context == nil {
		t.Fatal("prepareReasoning returned no request")
	}
	msgs := req.Context.Messages
	if len(msgs) != 3 {
		t.Fatalf("request messages = %d, want 3 (assistant + 2 results)", len(msgs))
	}
	var callIDs []string
	for _, b := range msgs[0].Content {
		if b.Type == llm.ContentToolCall {
			callIDs = append(callIDs, b.ToolCallID)
		}
	}
	if len(callIDs) != 2 || callIDs[0] == "" || callIDs[0] == callIDs[1] {
		t.Fatalf("request call ids = %v, want two distinct non-empty ids", callIDs)
	}
	if msgs[1].ToolCallID != callIDs[0] || msgs[2].ToolCallID != callIDs[1] {
		t.Fatalf("request results = %q,%q, want paired with %v", msgs[1].ToolCallID, msgs[2].ToolCallID, callIDs)
	}

	// The live transcript was not rewritten by the send-time copy repair.
	live := w.transcript.Render()
	if len(live) != 3 || live[0].Content[0].ToolCallID != "dup" {
		t.Fatalf("send-time repair mutated the live transcript: %+v", live)
	}
}
