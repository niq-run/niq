package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestProviderCompleteToolCall(t *testing.T) {
	var gotReq messagesRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "test-key" {
			t.Fatalf("x-api-key = %q", r.Header.Get("x-api-key"))
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(messagesResponse{
			ID: "msg_1",
			Content: []respContentBlock{
				{Type: "text", Text: "Hello"},
				{Type: "tool_use", ID: "toolu_1", Name: "workspace.read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
			},
			StopReason: stringPtr("tool_use"),
			Usage: &anthropicUsage{
				InputTokens:          3,
				OutputTokens:         4,
				CacheReadInputTokens: 2,
			},
		})
	}))
	defer srv.Close()

	p := New(Config{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Model:   "claude-test",
		Client:  srv.Client(),
	})

	resp, err := p.Complete(context.Background(), &llm.CompletionRequest{
		Context: &llm.Context{
			SystemPrompt: "sys",
			Messages: []llm.Message{{
				Role:    llm.RoleUser,
				Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "read it"}},
			}},
			Tools: []llm.ToolDef{{Name: "workspace.read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
		},
		ToolChoice: llm.ToolChoiceRequired,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if gotReq.Model != "claude-test" || gotReq.System != "sys" || gotReq.Stream {
		t.Fatalf("unexpected request: %+v", gotReq)
	}
	if len(gotReq.Tools) != 1 || gotReq.Tools[0].Name != "workspace.read_file" {
		t.Fatalf("unexpected tools: %+v", gotReq.Tools)
	}
	tc, ok := gotReq.ToolChoice.(map[string]any)
	if !ok || tc["type"] != "any" {
		t.Fatalf("tool choice = %#v", gotReq.ToolChoice)
	}

	if len(resp.Message.Content) != 2 {
		t.Fatalf("content blocks = %d", len(resp.Message.Content))
	}
	if resp.Message.Content[0].Type != llm.ContentText || resp.Message.Content[0].Text != "Hello" {
		t.Fatalf("text block = %+v", resp.Message.Content[0])
	}
	if resp.Message.Content[1].Type != llm.ContentToolCall ||
		resp.Message.Content[1].ToolCallID != "toolu_1" ||
		resp.Message.Content[1].ToolName != "workspace.read_file" ||
		resp.Message.Content[1].ToolArguments != `{"path":"a.go"}` {
		t.Fatalf("tool block = %+v", resp.Message.Content[1])
	}
	// InputTokens is normalized to the TOTAL prompt (uncached 3 + cache read 2),
	// so budget/occupancy math counts the whole prompt.
	if resp.Usage.InputTokens != 5 || resp.Usage.OutputTokens != 4 || resp.Usage.TotalTokens != 9 ||
		resp.Usage.CacheReadTokens == nil || *resp.Usage.CacheReadTokens != 2 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestProviderStreamText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/v1/messages") {
			t.Fatalf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`
event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}
`))
	}))
	defer srv.Close()

	p := New(Config{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Model:   "claude-stream",
		Client:  srv.Client(),
	})

	es, err := p.CompleteStream(context.Background(), &llm.CompletionRequest{
		Context: &llm.Context{
			Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}},
		},
	})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}

	msg, err := es.Result(context.Background())
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if len(msg.Content) != 1 || msg.Content[0].Type != llm.ContentText || msg.Content[0].Text != "Hi" {
		t.Fatalf("message = %+v", msg.Content)
	}
	if msg.Usage == nil || msg.Usage.OutputTokens != 3 {
		t.Fatalf("usage = %+v", msg.Usage)
	}
}

func TestProviderStreamThinkingSignature(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`
event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me think"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"done"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}

event: message_stop
data: {"type":"message_stop"}
`))
	}))
	defer srv.Close()

	p := New(Config{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Model:   "claude-thinking",
		Client:  srv.Client(),
	})
	es, err := p.CompleteStream(context.Background(), &llm.CompletionRequest{
		Context: &llm.Context{
			Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}},
		},
	})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}
	msg, err := es.Result(context.Background())
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if len(msg.Content) != 2 {
		t.Fatalf("content blocks = %d: %+v", len(msg.Content), msg.Content)
	}
	if b := msg.Content[0]; b.Type != llm.ContentThinking || b.Text != "let me think" || b.Signature != "sig-abc" {
		t.Fatalf("thinking block = %+v", b)
	}

	// The stored thinking block must be echoed back with its signature on the
	// next turn, otherwise Anthropic rejects the request with a 400.
	msgs := buildMessages(&llm.Context{Messages: []llm.Message{msg}})
	if len(msgs) != 1 {
		t.Fatalf("echo messages = %d", len(msgs))
	}
	parts, ok := msgs[0].Content.([]map[string]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("echo content = %#v", msgs[0].Content)
	}
	if parts[0]["type"] != "thinking" || parts[0]["signature"] != "sig-abc" {
		t.Fatalf("echo thinking = %#v", parts[0])
	}
}

func stringPtr(s string) *string {
	return &s
}

// TestThinkingMapping verifies the effort→thinking-budget mapping is applied only
// when the provider opts in, and that Anthropic's constraints are honored
// (max_tokens > budget, temperature dropped).
func TestThinkingMapping(t *testing.T) {
	high := llm.ReasoningEffortHigh

	t.Run("enabled", func(t *testing.T) {
		p := &Provider{model: "claude", anthropicVersion: "2023-06-01", thinking: true}
		temp := float32(0.2)
		req := &llm.CompletionRequest{Context: &llm.Context{
			Messages:        []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}},
			ReasoningEffort: &high,
			Temperature:     &temp,
		}}
		body, err := p.buildRequestBody(req, false)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		var mr messagesRequest
		if err := json.Unmarshal(body, &mr); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if mr.Thinking == nil || mr.Thinking.Type != "enabled" || mr.Thinking.BudgetTokens != 16384 {
			t.Fatalf("thinking = %+v, want enabled/16384", mr.Thinking)
		}
		if mr.MaxTokens <= mr.Thinking.BudgetTokens {
			t.Fatalf("max_tokens %d must exceed budget %d", mr.MaxTokens, mr.Thinking.BudgetTokens)
		}
		if mr.Temperature != nil {
			t.Fatalf("temperature must be dropped when thinking is enabled")
		}
	})

	t.Run("disabled", func(t *testing.T) {
		p := &Provider{model: "claude", anthropicVersion: "2023-06-01", thinking: false}
		req := &llm.CompletionRequest{Context: &llm.Context{
			Messages:        []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}},
			ReasoningEffort: &high,
		}}
		body, err := p.buildRequestBody(req, false)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		var mr messagesRequest
		if err := json.Unmarshal(body, &mr); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if mr.Thinking != nil {
			t.Fatalf("thinking = %+v, want nil when provider does not opt in", mr.Thinking)
		}
	})
}
