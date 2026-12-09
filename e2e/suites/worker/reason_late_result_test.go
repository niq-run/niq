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

	"github.com/niq-run/niq/e2e/harness"
)

// lateResultModel is an OpenAI-compatible stub that reproduces the exact window
// this change fixes. Its FIRST request emits one async `request` tool call to the
// workspace (a slow bash), and its SECOND request deliberately holds the round in
// flight (reasoning == true) long enough for that bash to finish — so the async
// result arrives *during* the follow-up round's streaming. Every later request
// answers immediately.
//
// On the old code (late results routed through wakeIfIdle) the result was dropped
// in that window and, because the round ends text-only, no further round ran: the
// model was called twice. With the `scheduled` queue mark, the text-only end
// launches one more round that carries the late result in its transcript.
type lateResultModel struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	calls  int
}

func newLateResultModel(t *testing.T) *lateResultModel {
	t.Helper()
	m := &lateResultModel{}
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

		switch n {
		case 1:
			// Fire the async workspace call: bash sleeps, then prints a marker the
			// follow-up round can be asserted on. `command` is the workspace's bash
			// argument; async=true parks it and does not wait.
			args := `{"target":"ws","event":"bash","arguments":{"command":"sleep 0.5; echo LATE_$(printf DONE)"},"async":true}`
			write(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"request","arguments":%q}}]},"finish_reason":null}]}`, args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			write(`[DONE]`)
		case 2:
			// Keep this round streaming until the async bash (~0.5s) has finished,
			// so its result lands mid-round. 2s leaves a wide margin over the sleep.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Second):
			}
			fallthrough
		default:
			write(`{"choices":[{"delta":{"content":"followed up"},"finish_reason":null}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`[DONE]`)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *lateResultModel) BaseURL() string { return m.srv.URL + "/v1" }

func (m *lateResultModel) Bodies() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies...)
}

// TestE2ELateAsyncResultSchedulesFollowupRound proves end-to-end that a late async
// result arriving while a round is in flight is not silently dropped: the round
// it would have been lost in ends text-only, yet one more round is launched and
// carries the result.
func TestE2ELateAsyncResultSchedulesFollowupRound(t *testing.T) {
	t.Parallel()
	model := newLateResultModel(t)

	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, model.BaseURL())
	g := s.Start(t)
	const project = "p"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	code, body := g.PostJSON(t, "/p/"+project+"/api/input", map[string]any{
		"content": []map[string]any{{"type": "text", "text": "start the async task"}},
		"targets": []string{"niq"},
	})
	if code != http.StatusAccepted {
		t.Fatalf("input: %d %s", code, body)
	}

	// New behaviour: the late async result yields a *third* model call (a fresh
	// round). The old behaviour stops at two — the result was dropped.
	harness.WaitFor(t, "a follow-up round after the late async result", 30*time.Second, func() bool {
		return len(model.Bodies()) >= 3
	})

	bodies := model.Bodies()
	// The round that was in flight when the result landed was built before the
	// bash finished, so it must not already carry it — the result really landed
	// mid-round, not before it started.
	if strings.Contains(bodies[1], "LATE_DONE") {
		t.Fatalf("the in-flight round already saw the result; the late window was not exercised:\n%s", bodies[1])
	}
	// The follow-up round started at the idle end carries the late result.
	if !strings.Contains(bodies[2], "LATE_DONE") {
		t.Fatalf("the follow-up round does not carry the late async result:\n%s", bodies[2])
	}
}
