package anthropic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

// TestProviderStreamNonContiguousToolIndices verifies content block indices
// need not be contiguous (index 2 without an index 1): both tool_use blocks are
// emitted in index order instead of stopping at the first gap.
func TestProviderStreamNonContiguousToolIndices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`
event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"bash","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"t2","name":"read","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":2}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}
`))
	}))
	defer srv.Close()

	p := New(Config{APIKey: "test-key", BaseURL: srv.URL, Model: "claude-stream", Client: srv.Client()})
	es, err := p.CompleteStream(context.Background(), &llm.CompletionRequest{
		Context: &llm.Context{Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}}},
	})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}
	msg, err := es.Result(context.Background())
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	var ids []string
	for _, b := range msg.Content {
		if b.Type == llm.ContentToolCall {
			ids = append(ids, b.ToolCallID)
		}
	}
	if len(ids) != 2 || ids[0] != "t0" || ids[1] != "t2" {
		t.Fatalf("tool call ids = %v, want [t0 t2]", ids)
	}
	if msg.StopReason != "tool_calls" {
		t.Fatalf("stop_reason = %q, want tool_calls", msg.StopReason)
	}
}
