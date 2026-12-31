package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// CompactionStub is an OpenAI-compatible chat-completions endpoint scripted for
// the reason worker's side compaction. It plays three roles:
//
//   - ordinary reasoning rounds answer with short text;
//   - the round whose request carries a marker emits the model's
//     context_compress tool call (one or two of them), exercising the
//     acknowledgement path;
//   - the summarizer request is gated, so a test can hold the compaction in
//     flight, send more input, and only then release it.
//
// It lives in the harness (not in one suite's test file) so every e2e suite can
// reuse it — the worker suite drives it through /api/input, an ACP suite through
// a session prompt.
type CompactionStub struct {
	srv          *httptest.Server
	gate         chan struct{}
	started      chan struct{}
	once         sync.Once
	double       bool
	compressOn   string
	usageByRound map[int]roundUsage

	mu           sync.Mutex
	roundCalls   int
	summaryCalls int
	requests     []map[string]any
}

// CompactionDigest is what the stub's summarizer answers; a test asserts a
// later round carries it as the transcript's digest head.
const CompactionDigest = "DIGEST OF OLD HISTORY"

// CompactionToolName is the LLM-facing name of the compress tool.
const CompactionToolName = "context_compress"

// roundUsage is a synthetic OpenAI usage block for one reasoning round.
type roundUsage struct {
	prompt     int
	completion int
}

// CompactionStubOption configures a CompactionStub.
type CompactionStubOption func(*CompactionStub)

// WithCompressOn makes the stub emit the context_compress call on every request
// whose rendered body contains marker. Using a marker (the text of the input
// that should ask for compression) instead of a round index keeps the test
// deterministic when inputs coalesce into fewer rounds.
func WithCompressOn(marker string) CompactionStubOption {
	return func(s *CompactionStub) { s.compressOn = marker }
}

// WithDoubleCompress makes the stub emit two context_compress calls in the same
// assistant message, to exercise the "already compacting" join.
func WithDoubleCompress() CompactionStubOption {
	return func(s *CompactionStub) { s.double = true }
}

// WithUsageOnRound makes one non-summarizer reasoning round report synthetic
// prompt/completion usage (1-based round index). It lets e2e tests drive soft/
// hard budget thresholds without needing a real tokenizer.
func WithUsageOnRound(round, promptTokens, completionTokens int) CompactionStubOption {
	return func(s *CompactionStub) {
		if s.usageByRound == nil {
			s.usageByRound = make(map[int]roundUsage)
		}
		s.usageByRound[round] = roundUsage{prompt: promptTokens, completion: completionTokens}
	}
}

// NewCompactionStub starts the server and stops it when the test ends.
func NewCompactionStub(t *testing.T, opts ...CompactionStubOption) *CompactionStub {
	t.Helper()
	s := &CompactionStub{gate: make(chan struct{}), started: make(chan struct{})}
	for _, opt := range opts {
		opt(s)
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		write := func(payload string) {
			fmt.Fprintf(w, "data: %s\n\n", payload)
			if flusher != nil {
				flusher.Flush()
			}
		}

		if IsSummarizerRequest(req) {
			s.mu.Lock()
			s.summaryCalls++
			s.mu.Unlock()
			s.once.Do(func() { close(s.started) })
			select {
			case <-r.Context().Done():
				return
			case <-s.gate:
			}
			write(`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`)
			write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, CompactionDigest))
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`[DONE]`)
			return
		}

		s.mu.Lock()
		s.roundCalls++
		n := s.roundCalls
		usage, hasUsage := s.usageByRound[n]
		s.mu.Unlock()
		writeUsage := func() {
			if hasUsage {
				write(fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`,
					usage.prompt, usage.completion, usage.prompt+usage.completion))
			}
		}

		write(`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`)
		if s.compressOn != "" && RequestHasText(req, s.compressOn) {
			write(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_c1","type":"function","function":{"name":"` +
				CompactionToolName + `","arguments":"{}"}}]},"finish_reason":null}]}`)
			if s.double {
				write(`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_c2","type":"function","function":{"name":"` +
					CompactionToolName + `","arguments":"{}"}}]},"finish_reason":null}]}`)
			}
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			writeUsage()
			write(`[DONE]`)
			return
		}
		write(fmt.Sprintf(`{"choices":[{"delta":{"content":"round-%d"},"finish_reason":null}]}`, n))
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		writeUsage()
		write(`[DONE]`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// BaseURL is what provider.json's base_url wants (the adapter appends the path).
func (s *CompactionStub) BaseURL() string { return s.srv.URL + "/v1" }

// ReleaseSummary lets the gated summarizer answer. It is safe to call once; a
// test that already let it through should not call it again.
func (s *CompactionStub) ReleaseSummary() { close(s.gate) }

// SummaryStarted is closed when the summarizer request arrives: the compaction is
// in flight and the worker's acknowledgement must already be observable.
func (s *CompactionStub) SummaryStarted() <-chan struct{} { return s.started }

// SummaryCalls is how many summarizer requests were received (one per flight).
func (s *CompactionStub) SummaryCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summaryCalls
}

// RoundCalls is how many ordinary reasoning rounds were requested.
func (s *CompactionStub) RoundCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.roundCalls
}

// Requests is every decoded request body, in arrival order.
func (s *CompactionStub) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

// IsSummarizerRequest recognizes the compaction's summarize call: its system
// prompt is the (fallback) compaction directive.
func IsSummarizerRequest(req map[string]any) bool {
	msgs, _ := req["messages"].([]any)
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if role, _ := mm["role"].(string); role != "system" {
			continue
		}
		text, _ := mm["content"].(string)
		if strings.Contains(text, "Summarize the following reasoning transcript") {
			return true
		}
	}
	return false
}

// RequestText flattens a request body for substring assertions.
func RequestText(req map[string]any) string {
	raw, _ := json.Marshal(req)
	return string(raw)
}

// RequestHasText reports whether the request body carries marker anywhere.
func RequestHasText(req map[string]any, marker string) bool {
	return strings.Contains(RequestText(req), marker)
}

// FindRoundWith waits until some recorded non-summarizer request contains every
// needle, and returns it. It is the assertion helper for "a later round was
// built on the digest plus what arrived during the compaction".
func (s *CompactionStub) FindRoundWith(needles ...string) (map[string]any, bool) {
	for _, req := range s.Requests() {
		if IsSummarizerRequest(req) {
			continue
		}
		text := RequestText(req)
		all := true
		for _, n := range needles {
			if !strings.Contains(text, n) {
				all = false
				break
			}
		}
		if all {
			return req, true
		}
	}
	return nil, false
}
