package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestBuildWithRefsAutoHeadersAndTemplates(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{}}`))
	}))
	defer srv.Close()

	meta := &llm.RequestMeta{
		WorkerID:    "oncall",
		SessionID:   "niq-proj-oncall-abcdef123456",
		TraceID:     "0192f3c4-b5a6-7d8e-9f00-123456789abc",
		RequestKind: "reason",
	}
	entry := Entry{
		Name: "test", Type: "openai", APIKey: "k", BaseURL: srv.URL, Model: "m",
		Headers: map[string]string{
			"X-Session-Copy": "${session.id}",
			"X-Worker-Copy":  "${worker.id}",
			"X-Trace-Copy":   "${trace.id}",
		},
	}
	p := BuildWithRefs(entry, nil)
	if _, err := p.Complete(context.Background(), &llm.CompletionRequest{Context: &llm.Context{}, Meta: meta}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got.Get("User-Agent") != "niq" || got.Get("x-session-id") != meta.SessionID || got.Get("traceparent") == "" {
		t.Fatalf("auto headers missing: %v", got)
	}
	if got.Get("X-Session-Copy") != meta.SessionID || got.Get("X-Worker-Copy") != "oncall" || got.Get("X-Trace-Copy") != meta.TraceID {
		t.Fatalf("template headers = %q / %q / %q", got.Get("X-Session-Copy"), got.Get("X-Worker-Copy"), got.Get("X-Trace-Copy"))
	}

	off := false
	entry.AutoHeaders = &off
	p = BuildWithRefs(entry, nil)
	if _, err := p.Complete(context.Background(), &llm.CompletionRequest{Context: &llm.Context{}, Meta: meta}); err != nil {
		t.Fatalf("Complete (auto off): %v", err)
	}
	if got.Get("traceparent") != "" || got.Get("x-session-id") != "" || got.Get("User-Agent") == "niq" {
		t.Fatalf("auto_headers=false still sent auto headers: %v", got)
	}
	if got.Get("X-Session-Copy") != meta.SessionID {
		t.Fatalf("configured template header lost with auto off: %q", got.Get("X-Session-Copy"))
	}
}
