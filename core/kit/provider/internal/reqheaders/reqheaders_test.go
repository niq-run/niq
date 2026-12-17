package reqheaders

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func TestApplySetsConventionalHeaders(t *testing.T) {
	h := make(http.Header)
	meta := &llm.RequestMeta{
		WorkerID:    "oncall",
		SessionID:   "niq-proj-oncall-abcdef123456",
		TraceID:     "0192f3c4-b5a6-7d8e-9f00-123456789abc",
		RequestKind: "reason",
	}
	Apply(h, meta, nil, true)

	if got := h.Get("User-Agent"); got != "niq" {
		t.Fatalf("User-Agent = %q, want niq", got)
	}
	wantTrace := "0192f3c4b5a67d8e9f00123456789abc"
	tp := h.Get("traceparent")
	parts := strings.Split(tp, "-")
	if len(parts) != 4 || parts[0] != "00" || parts[1] != wantTrace || len(parts[2]) != 16 || parts[3] != "01" {
		t.Fatalf("traceparent = %q, want trace %s with 16-hex span and flags 01", tp, wantTrace)
	}
	if h.Get("x-niq-trace-id") != meta.TraceID {
		t.Fatalf("x-niq-trace-id = %q", h.Get("x-niq-trace-id"))
	}
	if h.Get("x-session-id") != meta.SessionID || h.Get("x-niq-session-id") != meta.SessionID {
		t.Fatalf("session headers = %q / %q", h.Get("x-session-id"), h.Get("x-niq-session-id"))
	}
	if got := h.Get("x-request-id"); !uuidRe.MatchString(got) {
		t.Fatalf("x-request-id = %q, want UUID", got)
	}
	if got := h.Get("x-niq-request-kind"); got != "reason" {
		t.Fatalf("x-niq-request-kind = %q", got)
	}
}

func TestApplyFreshPerRequestIDsAndStableTrace(t *testing.T) {
	meta := &llm.RequestMeta{WorkerID: "w", SessionID: "niq-w-abcdef123456", TraceID: "trace-1"}
	h1, h2 := make(http.Header), make(http.Header)
	Apply(h1, meta, nil, true)
	Apply(h2, meta, nil, true)

	if h1.Get("traceparent") == h2.Get("traceparent") {
		t.Fatal("traceparent must have a fresh span id per HTTP request")
	}
	if h1.Get("x-request-id") == h2.Get("x-request-id") {
		t.Fatal("x-request-id must be fresh per HTTP request")
	}
	// Non-UUID trace ids hash deterministically so the same causal trace still groups.
	p1, p2 := strings.Split(h1.Get("traceparent"), "-"), strings.Split(h2.Get("traceparent"), "-")
	if p1[1] != p2[1] || len(p1[1]) != 32 {
		t.Fatalf("deterministic trace id = %q vs %q", p1[1], p2[1])
	}
}

func TestApplyConfiguredHeadersOverrideAndExpand(t *testing.T) {
	h := make(http.Header)
	meta := &llm.RequestMeta{
		WorkerID:    "worker 泥鳅",
		SessionID:   "niq-p-worker-_de30-abcdef123456",
		TraceID:     "0192f3c4-b5a6-7d8e-9f00-123456789abc",
		RequestKind: "compaction",
	}
	configured := map[string]string{
		"x-session-id":       "override-session",
		"User-Agent":         "custom-ua",
		"x-test-template":    "s=${session.id};w=${worker.id};t=${trace.id};r=${request.id};k=${request.kind};missing=${nope}",
		"x-test-no-template": "plain-value",
	}
	Apply(h, meta, configured, true)
	if h.Get("x-session-id") != "override-session" {
		t.Fatalf("configured session override lost: %q", h.Get("x-session-id"))
	}
	if h.Get("User-Agent") != "custom-ua" {
		t.Fatalf("configured UA override lost: %q", h.Get("User-Agent"))
	}
	reqID := h.Get("x-request-id")
	want := "s=" + meta.SessionID + ";w=worker%20%E6%B3%A5%E9%B3%85;t=" + meta.TraceID + ";r=" + reqID + ";k=compaction;missing=${nope}"
	if got := h.Get("x-test-template"); got != want {
		t.Fatalf("template = %q, want %q", got, want)
	}
	if h.Get("x-test-no-template") != "plain-value" {
		t.Fatal("plain configured header lost")
	}
	if h.Get("x-niq-session-id") != meta.SessionID {
		t.Fatal("configured override of x-session-id must not clobber x-niq-session-id")
	}
}

func TestApplyDisabledAutoStillAppliesConfiguredAndUserAgent(t *testing.T) {
	h := make(http.Header)
	meta := &llm.RequestMeta{WorkerID: "w", SessionID: "niq-w-abcdef123456", TraceID: "0192f3c4-b5a6-7d8e-9f00-123456789abc"}
	Apply(h, meta, map[string]string{"x-vendor": "v-${session.id}", "User-Agent": "ua"}, false)
	for _, k := range []string{"traceparent", "x-session-id", "x-niq-session-id", "x-request-id", "x-niq-trace-id"} {
		if got := h.Get(k); got != "" {
			t.Fatalf("auto header %s = %q even though auto disabled", k, got)
		}
	}
	if h.Get("x-vendor") != "v-niq-w-abcdef123456" || h.Get("User-Agent") != "ua" {
		t.Fatalf("configured headers = %v", h)
	}
}

func TestApplyNilMetaOnlyUserAgentAndConfigured(t *testing.T) {
	h := make(http.Header)
	Apply(h, nil, map[string]string{"x-static": "1"}, true)
	if h.Get("User-Agent") != "niq" || h.Get("x-static") != "1" {
		t.Fatalf("headers = %v", h)
	}
	for _, k := range []string{"traceparent", "x-session-id", "x-request-id"} {
		if got := h.Get(k); got != "" {
			t.Fatalf("metadata header %s = %q without meta", k, got)
		}
	}
}
