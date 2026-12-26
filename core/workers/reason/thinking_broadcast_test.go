package reason

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// TestMetadataOnlyThinkingNotBroadcast verifies a provider thinking block with
// no readable text (only Responses ReasoningID/encrypted metadata or an
// Anthropic signature) stays in the transcript for replay but is not published
// as reason.thinking — otherwise the UI renders an empty thinking card.
func TestMetadataOnlyThinkingNotBroadcast(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop", Content: []llm.ContentBlock{
		{Type: llm.ContentThinking, Text: "", ReasoningID: "rs_1", ReasoningEncryptedContent: "enc"},
		{Type: llm.ContentText, Text: "answer"},
	}}}
	w, ch, _ := startBaseWorker(t, prov)
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hi"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("stop")
	}, "round to finish")

	if n := len(ch.eventsOf(TypeReasonThinking)); n != 0 {
		t.Fatalf("metadata-only thinking was broadcast %d time(s); want none", n)
	}
	msgs := w.transcript.Render()
	found := false
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.ContentThinking && b.ReasoningID == "rs_1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metadata-only thinking must stay in the transcript for replay: %+v", msgs)
	}
}

// TestVisibleThinkingBroadcast verifies a thinking block with text is still
// published.
func TestVisibleThinkingBroadcast(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop", Content: []llm.ContentBlock{
		{Type: llm.ContentThinking, Text: "plan"},
		{Type: llm.ContentText, Text: "answer"},
	}}}
	_, ch, _ := startBaseWorker(t, prov)
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hi"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("stop")
	}, "round to finish")

	evs := ch.eventsOf(TypeReasonThinking)
	if len(evs) != 1 {
		t.Fatalf("visible thinking events = %d, want 1", len(evs))
	}
	content, _ := evs[0].Payload["content"].([]any)
	if len(content) != 1 || content[0] != "plan" {
		t.Fatalf("thinking content = %#v, want [plan]", content)
	}
}
