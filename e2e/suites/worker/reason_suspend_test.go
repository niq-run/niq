//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

type e2eWorkerRow struct {
	ID     string `json:"id"`
	Online bool   `json:"online"`
	State  string `json:"state"`
}

func workerRow(t *testing.T, g *harness.Gateway, project, id string) (e2eWorkerRow, bool) {
	t.Helper()
	code, body := g.Get(t, "/p/"+project+"/api/workers")
	if code != http.StatusOK {
		return e2eWorkerRow{}, false
	}
	var rows []e2eWorkerRow
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return e2eWorkerRow{}, false
	}
	for _, row := range rows {
		if row.ID == id {
			return row, true
		}
	}
	return e2eWorkerRow{}, false
}

func waitWorkerState(t *testing.T, g *harness.Gateway, project, id string, online bool, state string) {
	t.Helper()
	harness.WaitFor(t, fmt.Sprintf("worker %s online=%v state=%s", id, online, state), 10*time.Second, func() bool {
		row, ok := workerRow(t, g, project, id)
		return ok && row.Online == online && row.State == state
	})
}

func responseCount(stream *harness.Stream) int {
	n := 0
	for _, evt := range stream.Events() {
		if evt.Type == "reason.response" {
			n++
		}
	}
	return n
}

// TestE2EReasonSuspendIdleResumePreservesTranscript suspends an idle reason
// worker, verifies it leaves the bus and refuses events while suspended, then
// resumes it and proves the restored snapshot still carries the prior turn.
func TestE2EReasonSuspendIdleResumePreservesTranscript(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "stay-resumed")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "p"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "IDLE_FIRST_QUESTION")
	stream.Await(t, "the first answer", 30*time.Second, func(evt event.Event) bool {
		return evt.Type == "reason.response"
	})
	if got := len(stub.Requests()); got < 1 {
		t.Fatalf("first turn never reached the model: %d requests", got)
	}

	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/suspend", nil); code != http.StatusAccepted {
		t.Fatalf("suspend niq: %d %s", code, body)
	}
	waitWorkerState(t, g, project, "niq", false, "suspended")
	// Observation events are admitted but do not wake a sleeping worker; it must
	// remain suspended until an explicit resume.
	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/event", map[string]any{"type": "worker.health"}); code != http.StatusOK {
		t.Fatalf("suspended niq observation event status = %d %s, want 200 accepted", code, body)
	}
	waitWorkerState(t, g, project, "niq", false, "suspended")

	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/resume", nil); code != http.StatusAccepted {
		t.Fatalf("resume niq: %d %s", code, body)
	}
	waitWorkerState(t, g, project, "niq", true, "running")

	g.SendTextInput(t, project, "niq", "IDLE_SECOND_QUESTION")
	harness.WaitFor(t, "the second model request after resume", 30*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	harness.WaitFor(t, "the second reason answer after resume", 30*time.Second, func() bool {
		return responseCount(stream) >= 2
	})
	req := stub.Requests()[1]
	joined := renderedRequest(t, req)
	for _, needle := range []string{"IDLE_FIRST_QUESTION", "stay-resumed", "IDLE_SECOND_QUESTION"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("second request after resume lost %q: %s", needle, requestJSON(t, req))
		}
	}
}

// TestE2EReasonSuspendDuringTurnCancelsAndResumes holds one model call in
// flight, suspends the worker, and verifies Shutdown cancels the attempt
// promptly without emitting a late response. Resume then continues from the
// persisted transcript (the accepted input remains, the canceled round did not).
func TestE2EReasonSuspendDuringTurnCancelsAndResumes(t *testing.T) {
	t.Parallel()
	const delay = 2 * time.Second
	stub := harness.NewSlowStubModel(t, "AFTER_RESUME_ANSWER", delay)
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "p"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "CANCELED_INPUT")
	harness.WaitFor(t, "the in-flight model request", 30*time.Second, func() bool {
		return len(stub.Requests()) >= 1
	})

	start := time.Now()
	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/suspend", nil); code != http.StatusAccepted {
		t.Fatalf("suspend niq: %d %s", code, body)
	}
	if elapsed := time.Since(start); elapsed >= delay/2 {
		t.Fatalf("suspend took %v while the model delay was %v; it waited for the provider instead of canceling", elapsed, delay)
	}
	waitWorkerState(t, g, project, "niq", false, "suspended")

	// Let the provider delay pass while suspended: a canceled attempt must not
	// publish a late response.
	time.Sleep(delay + 300*time.Millisecond)
	if got := responseCount(stream); got != 0 {
		t.Fatalf("canceled turn emitted %d reason.response event(s) while suspended", got)
	}

	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/resume", nil); code != http.StatusAccepted {
		t.Fatalf("resume niq: %d %s", code, body)
	}
	waitWorkerState(t, g, project, "niq", true, "running")

	g.SendTextInput(t, project, "niq", "AFTER_RESUME_INPUT")
	harness.WaitFor(t, "the post-resume model request", 30*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	harness.WaitFor(t, "the post-resume response", 30*time.Second, func() bool {
		return responseCount(stream) >= 1
	})
	joined := renderedRequest(t, stub.Requests()[1])
	for _, needle := range []string{"CANCELED_INPUT", "AFTER_RESUME_INPUT"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("post-resume request lost %q: %s", needle, requestJSON(t, stub.Requests()[1]))
		}
	}
}

func renderedRequest(t *testing.T, req map[string]any) string {
	parts := make([]string, 0)
	for _, m := range requestMessages(t, req) {
		parts = append(parts, messageText(m))
	}
	return strings.Join(parts, "\n")
}
