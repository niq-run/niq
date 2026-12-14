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

// slowToolModel's first call dispatches a non-async workspace bash that sleeps,
// so the worker has a Pending tool. Later calls answer immediately.
type slowToolModel struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	calls  int
}

func newSlowToolModel(t *testing.T, command string) *slowToolModel {
	t.Helper()
	m := &slowToolModel{}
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
			args := fmt.Sprintf(`{"target":"ws","event":"bash","arguments":{"command":%q}}`, command)
			write(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"request","arguments":%q}}]},"finish_reason":null}]}`, args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			write(`[DONE]`)
			return
		}
		write(`{"choices":[{"delta":{"content":"handled"},"finish_reason":null}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`[DONE]`)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *slowToolModel) BaseURL() string { return m.srv.URL + "/v1" }

func (m *slowToolModel) Bodies() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies...)
}

// waitForBash waits until the reason worker has dispatched the slow bash to the
// workspace. The request is tracked before the event is published, so once this
// event is visible the tool is Pending.
func waitForBash(t *testing.T, stream *harness.Stream) {
	t.Helper()
	harness.WaitFor(t, "the slow bash dispatch", 15*time.Second, func() bool {
		for _, evt := range stream.Events() {
			if evt.Type == event.EventType("bash") {
				return true
			}
		}
		return false
	})
}

// TestE2EUrgentParksPendingTool proves urgent input overrides Resolved(): with
// a tool still running, append-mode input opens a round immediately and parks
// the tool. The parked call's real result later arrives as a late result and
// gets its own follow-up.
func TestE2EUrgentParksPendingTool(t *testing.T) {
	t.Parallel()
	model := newSlowToolModel(t, "sleep 3; echo SLOW_DONE")
	g, project := startReasonSandbox(t, model.BaseURL())
	stream := g.Watch(t, project, "")

	g.SendTextInputMode(t, project, "niq", "start the slow task", "")
	waitForBash(t, stream)

	start := time.Now()
	g.SendTextInputMode(t, project, "niq", "handle this now", "append")
	harness.WaitFor(t, "a round while the tool is still running", 15*time.Second, func() bool {
		return len(model.Bodies()) >= 2
	})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("append did not preempt the pending tool: replacement took %v", took)
	}
	if !strings.Contains(model.Bodies()[1], "Tool call interrupted by new input") {
		t.Fatalf("the urgent request does not carry the parked tool result:\n%s", model.Bodies()[1])
	}

	harness.WaitFor(t, "the parked tool's late result", 20*time.Second, func() bool {
		return len(model.Bodies()) >= 3
	})
	if !strings.Contains(model.Bodies()[2], "SLOW_DONE") {
		t.Fatalf("the late result did not reach the model:\n%s", model.Bodies()[2])
	}
}

// TestE2EQueueWaitsForPendingTool proves the gentle half: queue-mode input does
// not open a round while a tool is Pending. It waits for the real result, which
// is then carried into the next request (not a parked placeholder).
func TestE2EQueueWaitsForPendingTool(t *testing.T) {
	t.Parallel()
	model := newSlowToolModel(t, "sleep 2; echo SLOW_DONE")
	g, project := startReasonSandbox(t, model.BaseURL())
	stream := g.Watch(t, project, "")

	g.SendTextInputMode(t, project, "niq", "start the slow task", "")
	waitForBash(t, stream)

	g.SendTextInputMode(t, project, "niq", "handle this later", "schedule")
	time.Sleep(700 * time.Millisecond)
	if n := len(model.Bodies()); n != 1 {
		t.Fatalf("queue mode opened a round while a tool was Pending: %d requests", n)
	}

	harness.WaitFor(t, "the queued input after the tool result", 20*time.Second, func() bool {
		return len(model.Bodies()) >= 2
	})
	body := model.Bodies()[1]
	if !strings.Contains(body, "SLOW_DONE") || !strings.Contains(body, "handle this later") {
		t.Fatalf("the follow-up request lacks the tool result or the queued input:\n%s", body)
	}
	if strings.Contains(body, "Tool call interrupted") {
		t.Fatalf("queue mode parked the pending tool instead of waiting:\n%s", body)
	}
}
