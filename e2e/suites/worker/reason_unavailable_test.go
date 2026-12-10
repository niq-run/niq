//go:build e2e

package worker_e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// unknownToolModel emits one call to a tool that does not exist, then answers
// normally. The failed call must be failed in place and the model must get a
// follow-up with the error tool_result.
type unknownToolModel struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	calls  int
}

func newUnknownToolModel(t *testing.T) *unknownToolModel {
	t.Helper()
	m := &unknownToolModel{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.bodies = append(m.bodies, string(body))
		m.calls++
		n := m.calls
		m.mu.Unlock()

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
		if n == 1 {
			write(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"definitely_not_a_tool","arguments":%q}}]},"finish_reason":null}]}`, "{}"))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			write(`[DONE]`)
			return
		}
		write(`{"choices":[{"delta":{"content":"recovered"},"finish_reason":null}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`[DONE]`)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *unknownToolModel) BaseURL() string { return m.srv.URL + "/v1" }

func (m *unknownToolModel) Bodies() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies...)
}

// TestE2EUnknownToolFailsInPlaceAndContinues proves the unavailable-tool path
// end to end: the failed call is written as an ordinary error tool_result, the
// model gets a follow-up carrying it, and no separate "tool call unavailable"
// assistant message is broadcast.
func TestE2EUnknownToolFailsInPlaceAndContinues(t *testing.T) {
	t.Parallel()
	model := newUnknownToolModel(t)
	g, project := startReasonSandbox(t, model.BaseURL())
	stream := g.Watch(t, project, "")

	code, body := g.PostJSON(t, "/p/"+project+"/api/input", map[string]any{
		"content": []map[string]any{{"type": "text", "text": "call the unknown tool"}},
		"targets": []string{"niq"},
	})
	if code != http.StatusAccepted {
		t.Fatalf("input: %d %s", code, body)
	}

	harness.WaitFor(t, "a follow-up call after the unavailable tool", 30*time.Second, func() bool {
		return len(model.Bodies()) >= 2
	})
	bodies := model.Bodies()
	if !strings.Contains(bodies[1], "Unknown tool") || !strings.Contains(bodies[1], "not available") {
		t.Fatalf("the follow-up request does not carry the error tool_result:\n%s", bodies[1])
	}

	// Wait for the recovery answer so the round has fully reached the stream.
	stream.Await(t, "the recovery answer", 15*time.Second, func(evt event.Event) bool {
		return evt.Type == "reason.response" && containsText(payloadOf(evt), "recovered")
	})

	// The old extra assistant message ("tool call unavailable: ...") must be
	// gone: the failure is carried only by the paired error tool_result.
	for _, evt := range stream.Events() {
		if evt.Type != "reason.response" {
			continue
		}
		if stop, _ := evt.Payload["stop_reason"].(string); stop == "tool_unavailable" {
			t.Fatalf("a tool_unavailable response was broadcast: %s", payloadOf(evt))
		}
		if strings.Contains(payloadOf(evt), "tool call unavailable") {
			t.Fatalf("the unavailable notice still reaches the stream: %s", payloadOf(evt))
		}
	}
}
