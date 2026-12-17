package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestProviderSendsObservabilityHeaders(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	p := New(Config{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Model:   "m",
		Client:  srv.Client(),
		Headers: map[string]string{
			"X-Tenant":     "team-${worker.id}",
			"User-Agent":   "custom-ua",
			"X-From-Store": "static",
		},
	})
	meta := &llm.RequestMeta{
		WorkerID:    "w-1",
		SessionID:   "niq-proj-w-1-abcdef123456",
		TraceID:     "0192f3c4-b5a6-7d8e-9f00-123456789abc",
		RequestKind: "reason",
	}
	ctx := context.Background()
	if _, err := p.Complete(ctx, &llm.CompletionRequest{Context: &llm.Context{}, Meta: meta}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	es, err := p.CompleteStream(ctx, &llm.CompletionRequest{Context: &llm.Context{}, Meta: meta})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}
	for {
		if _, ok := es.Next(); !ok {
			break
		}
	}
	if _, err := p.ListModels(ctx); err != nil {
		t.Fatalf("ListModels: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("seen %d requests, want 3", len(seen))
	}
	for i, h := range []http.Header{seen[0], seen[1]} {
		if h.Get("User-Agent") != "custom-ua" {
			t.Fatalf("request %d User-Agent = %q, want configured override", i, h.Get("User-Agent"))
		}
		if h.Get("x-session-id") != meta.SessionID || h.Get("x-niq-session-id") != meta.SessionID {
			t.Fatalf("request %d session headers = %q / %q", i, h.Get("x-session-id"), h.Get("x-niq-session-id"))
		}
		if h.Get("x-niq-trace-id") != meta.TraceID || h.Get("x-niq-request-kind") != meta.RequestKind {
			t.Fatalf("request %d trace/kind headers = %q / %q", i, h.Get("x-niq-trace-id"), h.Get("x-niq-request-kind"))
		}
		if h.Get("X-Tenant") != "team-w-1" {
			t.Fatalf("request %d X-Tenant = %q", i, h.Get("X-Tenant"))
		}
		tp := strings.Split(h.Get("traceparent"), "-")
		if len(tp) != 4 || tp[0] != "00" || tp[1] != "0192f3c4b5a67d8e9f00123456789abc" || len(tp[2]) != 16 || tp[3] != "01" {
			t.Fatalf("request %d traceparent = %q", i, h.Get("traceparent"))
		}
		if h.Get("x-request-id") == "" {
			t.Fatalf("request %d missing x-request-id", i)
		}
	}
	if seen[0].Get("x-request-id") == seen[1].Get("x-request-id") || seen[0].Get("traceparent") == seen[1].Get("traceparent") {
		t.Fatal("each HTTP request must get a fresh request id and span id")
	}
	list := seen[2]
	if list.Get("User-Agent") != "custom-ua" || list.Get("X-From-Store") != "static" {
		t.Fatalf("ListModels headers = %v", list)
	}
	if list.Get("traceparent") != "" || list.Get("x-session-id") != "" || list.Get("x-request-id") != "" {
		t.Fatalf("ListModels must not carry inference metadata headers: %v", list)
	}
}

func TestProviderDisableAutoHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{}}`))
	}))
	defer srv.Close()
	p := New(Config{
		APIKey: "k", BaseURL: srv.URL, Model: "m", Client: srv.Client(),
		DisableAutoHeaders: true,
		Headers:            map[string]string{"X-Static": "1"},
	})
	meta := &llm.RequestMeta{WorkerID: "w", SessionID: "niq-w-abcdef123456", TraceID: "0192f3c4-b5a6-7d8e-9f00-123456789abc"}
	if _, err := p.Complete(context.Background(), &llm.CompletionRequest{Context: &llm.Context{}, Meta: meta}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	for _, k := range []string{"traceparent", "x-session-id", "x-niq-session-id", "x-request-id", "x-niq-trace-id"} {
		if v := got.Get(k); v != "" {
			t.Fatalf("auto header %s = %q with auto disabled", k, v)
		}
	}
	if got.Get("User-Agent") == "niq" {
		t.Fatal("default niq User-Agent must be disabled")
	}
	if got.Get("X-Static") != "1" {
		t.Fatalf("configured header missing: %v", got)
	}
}
