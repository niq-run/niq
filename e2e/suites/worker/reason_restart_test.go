//go:build e2e

package worker_e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EReasonRestartRestoresTranscriptLazily runs one turn, restarts the
// project process (which starts the reason worker without restoring it), then
// sends a second input. The lazy restore must load the persisted snapshot
// before handling that input, so the second model request carries the first
// turn's prompt and answer.
func TestE2EReasonRestartRestoresTranscriptLazily(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "first answer")

	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "p"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "FIRST_TURN_QUESTION")
	stream.Await(t, "the first answer", 30*time.Second, func(evt event.Event) bool {
		return evt.Type == "reason.response"
	})
	if n := len(stub.Requests()); n < 1 {
		t.Fatalf("first turn never reached the model: %d requests", n)
	}

	g.StopProject(t, project)
	g.WaitProject(t, project, false)
	g.StartProject(t, project)
	g.WaitProject(t, project, true)

	g.SendTextInput(t, project, "niq", "SECOND_TURN_QUESTION")
	harness.WaitFor(t, "the second model request after restart", 30*time.Second, func() bool {
		return len(stub.Requests()) >= 2
	})
	msgs := requestMessages(t, stub.Requests()[1])
	joined := make([]string, 0, len(msgs))
	for _, m := range msgs {
		joined = append(joined, messageText(m))
	}
	all := strings.Join(joined, "\n")
	if !strings.Contains(all, "FIRST_TURN_QUESTION") {
		t.Fatalf("second request lost the restored prompt: %s", requestJSON(t, stub.Requests()[1]))
	}
	if !strings.Contains(all, "first answer") {
		t.Fatalf("second request lost the restored answer: %s", requestJSON(t, stub.Requests()[1]))
	}
	if !strings.Contains(all, "SECOND_TURN_QUESTION") {
		t.Fatalf("second request lacks the new input: %s", requestJSON(t, stub.Requests()[1]))
	}
}
