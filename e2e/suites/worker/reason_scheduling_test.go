//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/e2e/harness"
)

// startReasonSandbox boots a project whose provider points at the given stub.
// It is local to these scheduling tests because they all need a scripted or
// slow model rather than the suite's default provider.
func startReasonSandbox(t *testing.T, baseURL string) (*harness.Gateway, string) {
	t.Helper()
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, baseURL)
	g := s.Start(t)
	const project = "p"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)
	return g, project
}

// postReasonInput sends one message to the project's reason worker.
func postReasonInput(t *testing.T, g *harness.Gateway, project, text, mode string) {
	t.Helper()
	body := map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"targets": []string{"niq"},
	}
	if mode != "" {
		body["input_mode"] = mode
	}
	code, resp := g.PostJSON(t, "/p/"+project+"/api/input", body)
	if code != http.StatusAccepted {
		t.Fatalf("input %q: %d %s", text, code, resp)
	}
}

// TestE2EInterruptPreemptsTheCurrentReasoning keeps a call in flight and sends
// an interrupt-mode input. The slow call must be cancelled and a new request
// must reach the model well before the slow one would have finished.
func TestE2EInterruptPreemptsTheCurrentReasoning(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "too late", 3*time.Second)
	g, project := startReasonSandbox(t, stub.BaseURL())

	postReasonInput(t, g, project, "first", "")
	harness.WaitFor(t, "the first model call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 1
	})

	start := time.Now()
	postReasonInput(t, g, project, "second", "interrupt")
	harness.WaitFor(t, "the interrupted call's replacement", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("interrupt did not preempt the slow call: replacement took %v", took)
	}
}

// TestE2EQueueWaitsForTheCurrentReasoning sends a queue-mode input while a slow
// call is in flight. It must not start another call until the first finishes.
func TestE2EQueueWaitsForTheCurrentReasoning(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "done", 1500*time.Millisecond)
	g, project := startReasonSandbox(t, stub.BaseURL())

	postReasonInput(t, g, project, "first", "")
	harness.WaitFor(t, "the first model call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 1
	})

	postReasonInput(t, g, project, "second", "schedule")
	time.Sleep(500 * time.Millisecond)
	if n := len(stub.Requests()); n != 1 {
		t.Fatalf("queue mode started a call while reasoning was in flight: %d requests", n)
	}

	harness.WaitFor(t, "the queued input after the first call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	raw, _ := json.Marshal(stub.Requests()[1])
	if !strings.Contains(string(raw), "second") {
		t.Fatalf("the follow-up request does not carry the queued input: %s", raw)
	}
}

// TestE2EMidCallInputFollowsTheAssistantOutput pins the transcript cursor: an
// input that arrives while a call is in flight is appended, but the call's
// answer is inserted before it. The next request must read
// first-input -> assistant answer -> mid-call input, never the reverse.
func TestE2EMidCallInputFollowsTheAssistantOutput(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "first answer", 1200*time.Millisecond)
	g, project := startReasonSandbox(t, stub.BaseURL())

	postReasonInput(t, g, project, "FIRST_INPUT", "")
	harness.WaitFor(t, "the first model call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 1
	})

	postReasonInput(t, g, project, "MID_CALL_INPUT", "append")
	harness.WaitFor(t, "the follow-up call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})

	msgs := requestMessages(t, stub.Requests()[1])
	first := indexOfMessage(msgs, "FIRST_INPUT")
	answer := indexOfMessage(msgs, "first answer")
	mid := indexOfMessage(msgs, "MID_CALL_INPUT")
	if first < 0 || answer < 0 || mid < 0 {
		t.Fatalf("expected first=%d answer=%d mid=%d in %s", first, answer, mid, requestJSON(t, stub.Requests()[1]))
	}
	if !(first < answer && answer < mid) {
		t.Fatalf("order first=%d answer=%d mid=%d; the answer must precede the mid-call input\n%s",
			first, answer, mid, requestJSON(t, stub.Requests()[1]))
	}
}

// TestE2EAbortStaysQuietUntilTheNextInput aborts an in-flight call. No
// follow-up may start, and the next input must wake the worker with the abort
// note in its context.
func TestE2EAbortStaysQuietUntilTheNextInput(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "too late", 3*time.Second)
	g, project := startReasonSandbox(t, stub.BaseURL())

	postReasonInput(t, g, project, "first", "")
	harness.WaitFor(t, "the first model call", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 1
	})

	code, body := g.PostJSON(t, "/p/"+project+"/api/abort", map[string]any{"target": "niq"})
	if code != http.StatusAccepted {
		t.Fatalf("abort: %d %s", code, body)
	}
	time.Sleep(600 * time.Millisecond)
	if n := len(stub.Requests()); n != 1 {
		t.Fatalf("abort started a follow-up call: %d requests", n)
	}

	postReasonInput(t, g, project, "after abort", "append")
	harness.WaitFor(t, "the input after abort", 15*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	raw, _ := json.Marshal(stub.Requests()[1])
	if !strings.Contains(string(raw), "reasoning was aborted") {
		t.Fatalf("the post-abort request does not carry the abort note: %s", raw)
	}
}

// requestMessages extracts the OpenAI-format messages array from a stub
// request body.
func requestMessages(t *testing.T, req map[string]any) []map[string]any {
	t.Helper()
	raw, ok := req["messages"].([]any)
	if !ok {
		t.Fatalf("request has no messages array: %s", requestJSON(t, req))
	}
	out := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		if mm, ok := m.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

// messageText flattens a message's content, which is a string for plain chat
// and an array of parts for multimodal input.
func messageText(m map[string]any) string {
	switch c := m["content"].(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, part := range c {
			if p, ok := part.(map[string]any); ok {
				if text, ok := p["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	}
	return ""
}

func indexOfMessage(msgs []map[string]any, needle string) int {
	for i, m := range msgs {
		if strings.Contains(messageText(m), needle) {
			return i
		}
	}
	return -1
}

func requestJSON(t *testing.T, req map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(req)
	return string(raw)
}
