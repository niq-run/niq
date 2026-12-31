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
	"time"
)

// StubModel is an OpenAI-compatible chat-completions endpoint that answers with
// a fixed text. It is how the reason path is exercised without a model: the
// project's provider.json points at this server, so the adapter, the transcript
// and the reply events are all real.
type StubModel struct {
	srv    *httptest.Server
	text   string
	chunks []string
	delay  time.Duration

	mu       sync.Mutex
	requests []map[string]any
}

// NewStubModel starts the server and stops it when the test ends.
func NewStubModel(t *testing.T, text string) *StubModel {
	return newStubModel(t, text, 0)
}

// NewSlowStubModel answers after delay, for cancellation tests that need a
// prompt to stay in flight.
func NewSlowStubModel(t *testing.T, text string, delay time.Duration) *StubModel {
	return newStubModel(t, text, delay)
}

// NewChunkedStubModel streams the answer as several content deltas, for
// asserting chunk order and concatenation on the ACP side.
func NewChunkedStubModel(t *testing.T, chunks []string) *StubModel {
	return newStubModel(t, "", 0).withChunks(chunks)
}

func (s *StubModel) withChunks(chunks []string) *StubModel {
	s.chunks = chunks
	return s
}

func newStubModel(t *testing.T, text string, delay time.Duration) *StubModel {
	t.Helper()
	s := &StubModel{text: text, delay: delay}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.mu.Unlock()

		if s.delay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(s.delay):
			}
		}

		// One streamed turn: role, content, stop. The adapter consumes SSE, so
		// answering in that shape is what a real provider does.
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		write := func(payload string) {
			fmt.Fprintf(w, "data: %s\n\n", payload)
			if flusher != nil {
				flusher.Flush()
			}
		}
		write(`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`)
		if len(s.chunks) > 0 {
			for _, c := range s.chunks {
				write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, c))
			}
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`[DONE]`)
			return
		}
		write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, s.text))
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`[DONE]`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// BaseURL is what provider.json's base_url wants (the adapter appends the path).
func (s *StubModel) BaseURL() string { return s.srv.URL + "/v1" }

// Requests is every decoded request body, for asserting what the worker sent.
func (s *StubModel) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

// WriteProviderTo points the sandbox's provider config at baseURL. The type
// "deepseek" is the OpenAI-compatible chat-completions adapter; the key is a
// placeholder because the stub never checks it.
func WriteProviderTo(t *testing.T, s *Sandbox, baseURL string) {
	WriteProviderWithModels(t, s, baseURL, "stub-model")
}

// WriteProviderWithModels is WriteProviderTo with a named model list, for
// model-selection tests.
func WriteProviderWithModels(t *testing.T, s *Sandbox, baseURL string, models ...string) {
	t.Helper()
	list := make([]string, 0, len(models))
	for _, m := range models {
		list = append(list, fmt.Sprintf(`{"name": %q, "context_window": 200000}`, m))
	}
	s.WriteFile("common/providers/provider.json", fmt.Sprintf(`{
  "active": "stub",
  "providers": [
    {
      "name": "stub",
      "type": "deepseek",
      "api_key": "sk-e2e-placeholder",
      "base_url": %q,
      "model": %q,
      "models": [%s]
    }
  ]
}
`, baseURL, models[0], strings.Join(list, ",")))
}

// StubModelSpec is one model entry for WriteProviderSpecs, carrying the
// capability fields a reasoning-effort test needs to declare.
type StubModelSpec struct {
	Name             string
	ContextWindow    int
	Reasoning        *bool
	ReasoningEfforts []string
	InputTypes       []string
}

// BoolPtr is a convenience for a tri-state reasoning declaration in StubModelSpec.
func BoolPtr(b bool) *bool { return &b }

// WriteProviderSpecs writes a stub provider whose model entries carry optional
// capability metadata (reasoning support / allowed efforts / input modalities).
// Omit Reasoning to leave it undeclared (the backend default is "supported").
func WriteProviderSpecs(t *testing.T, s *Sandbox, baseURL string, specs []StubModelSpec) {
	t.Helper()
	rows := make([]string, 0, len(specs))
	for _, sp := range specs {
		cw := sp.ContextWindow
		if cw == 0 {
			cw = 200000
		}
		parts := []string{fmt.Sprintf(`"name": %q`, sp.Name), fmt.Sprintf(`"context_window": %d`, cw)}
		if sp.Reasoning != nil {
			parts = append(parts, fmt.Sprintf(`"reasoning": %v`, *sp.Reasoning))
		}
		if len(sp.ReasoningEfforts) > 0 {
			es, _ := json.Marshal(sp.ReasoningEfforts)
			parts = append(parts, fmt.Sprintf(`"reasoning_efforts": %s`, es))
		}
		if len(sp.InputTypes) > 0 {
			its, _ := json.Marshal(sp.InputTypes)
			parts = append(parts, fmt.Sprintf(`"input_types": %s`, its))
		}
		rows = append(rows, "{"+strings.Join(parts, ", ")+"}")
	}
	s.WriteFile("common/providers/provider.json", fmt.Sprintf(`{
  "active": "stub",
  "providers": [
    {
      "name": "stub",
      "type": "deepseek",
      "api_key": "sk-e2e-placeholder",
      "base_url": %q,
      "model": %q,
      "models": [%s]
    }
  ]
}
`, baseURL, specs[0].Name, strings.Join(rows, ",")))
}

// ToolStub is an OpenAI-compatible model that emits one tool call on its first
// request and a final text on the next. It finds the tool by suffix in the
// request's tool list, so a test does not need to know a worker's generated id.
// ToolScript is one scripted tool call the stub emits, in order. For the
// reason's `request` escape hatch, ArgsJSON carries the full argument object
// and "__ACP_TARGET__" is replaced with the workspace worker id at emit time.
type ToolScript struct {
	ToolName string
	ArgsJSON string
}

type ToolStub struct {
	srv        *httptest.Server
	toolSuffix string
	argsJSON   string
	finalText  string
	script     []ToolScript
	workerID   string

	mu         sync.Mutex
	requests   []map[string]any
	calls      int
	chosenTool string
}

// NewToolScriptStub emits one scripted tool call per model request (in order),
// then the final text. The ACP test answers each request as the IDE.
func NewToolScriptStub(t *testing.T, script []ToolScript, finalText string) *ToolStub {
	t.Helper()
	s := &ToolStub{script: script, finalText: finalText}
	s.start(t)
	return s
}

// SetWorkerID fills "__ACP_TARGET__" in scripted args.
func (s *ToolStub) SetWorkerID(id string) {
	s.mu.Lock()
	s.workerID = id
	s.mu.Unlock()
}

// NewToolStub starts a tool-calling model. toolSuffix is matched against the
// advertised function names (e.g. "__ide_read_text_file").
func NewToolStub(t *testing.T, toolSuffix, argsJSON, finalText string) *ToolStub {
	t.Helper()
	s := &ToolStub{toolSuffix: toolSuffix, argsJSON: argsJSON, finalText: finalText}
	s.start(t)
	return s
}

func (s *ToolStub) start(t *testing.T) {
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.calls++
		n := s.calls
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
		write(`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`)
		if s.script != nil {
			if n <= len(s.script) {
				sc := s.script[n-1]
				s.mu.Lock()
				s.chosenTool = sc.ToolName
				args := strings.ReplaceAll(sc.ArgsJSON, "__ACP_TARGET__", s.workerID)
				s.mu.Unlock()
				write(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":null}]}`, n, sc.ToolName, args))
				write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
				write(`[DONE]`)
				return
			}
			write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, s.finalText))
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`[DONE]`)
			return
		}
		if n == 1 {
			name := findToolName(req["tools"], s.toolSuffix)
			s.mu.Lock()
			s.chosenTool = name
			args := s.argsJSON
			s.mu.Unlock()
			if name == "" {
				// No matching tool was advertised: say so in text so the test
				// failure points at discovery, not at a hung turn.
				write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, "NO_TOOL:"+s.toolSuffix))
				write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
				write(`[DONE]`)
				return
			}
			write(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":null}]}`, name, args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			write(`[DONE]`)
			return
		}
		write(fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, s.finalText))
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`[DONE]`)
	}))
	t.Cleanup(s.srv.Close)
}

func (s *ToolStub) BaseURL() string { return s.srv.URL + "/v1" }

// SetArgsJSON replaces the tool-call arguments; used when the target id is only
// known after session/new.
func (s *ToolStub) SetArgsJSON(args string) {
	s.mu.Lock()
	s.argsJSON = args
	s.mu.Unlock()
}

func (s *ToolStub) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

func (s *ToolStub) ChosenTool() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chosenTool
}

func findToolName(v any, suffix string) string {
	arr, _ := v.([]any)
	for _, item := range arr {
		m, _ := item.(map[string]any)
		fn, _ := m["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if name == suffix || strings.HasSuffix(name, suffix) {
			return name
		}
	}
	return ""
}

// ToolNames is the function names advertised in the first request, for
// diagnosing discovery in a failing test.
func (s *ToolStub) ToolNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return nil
	}
	arr, _ := s.requests[0]["tools"].([]any)
	var out []string
	for _, item := range arr {
		m, _ := item.(map[string]any)
		fn, _ := m["function"].(map[string]any)
		if name, _ := fn["name"].(string); name != "" {
			out = append(out, name)
		}
	}
	return out
}
