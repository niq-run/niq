package openairesponses

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

// TestProviderStreamDeterministicCallOrder verifies streamed function calls are
// emitted in a stable first-seen order (not Go map iteration order), so two
// identical responses produce the same content order every time.
func TestProviderStreamDeterministicCallOrder(t *testing.T) {
	body := `
event: response.output_item.added
data: {"type":"response.output_item.added","output_index":2,"item_id":"fc_b","item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"b"}}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","output_index":2,"item_id":"fc_b","arguments":"{}"}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item_id":"fc_a","item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"a"}}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc_a","arguments":"{}"}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","status":"completed"}}
`
	var want []string
	for iter := 0; iter < 10; iter++ {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(body))
		}))
		p := New(Config{APIKey: "k", BaseURL: srv.URL, Model: "m", Client: srv.Client()})
		es, err := p.CompleteStream(context.Background(), &llm.CompletionRequest{
			Context: &llm.Context{Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}}},
		})
		if err != nil {
			srv.Close()
			t.Fatalf("CompleteStream: %v", err)
		}
		msg, err := es.Result(context.Background())
		srv.Close()
		if err != nil {
			t.Fatalf("Result: %v", err)
		}
		var ids []string
		for _, b := range msg.Content {
			if b.Type == llm.ContentToolCall {
				ids = append(ids, b.ToolCallID)
			}
		}
		if iter == 0 {
			want = ids
			if !reflect.DeepEqual(want, []string{"call_b", "call_a"}) {
				t.Fatalf("order = %v, want [call_b call_a] (first-seen)", want)
			}
		} else if !reflect.DeepEqual(ids, want) {
			t.Fatalf("iter %d order = %v, want stable %v", iter, ids, want)
		}
	}
}
