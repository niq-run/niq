//go:build e2e

package worker_e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// bigInput pads the transcript past the default tail-token budget (10k) so a
// fold actually has something to fold.
func bigInput(tag string) string {
	return tag + " " + strings.Repeat("lorem ipsum dolor sit amet ", 800) // ~21KB
}

// TestE2ECompactionAcksImmediatelyThenFolds is the side-compaction contract end
// to end: the model's context_compress call is acknowledged while the summary
// is still running, an input that arrives meanwhile is not lost, and the next
// round sees the digest plus that input.
func TestE2ECompactionAcksImmediatelyThenFolds(t *testing.T) {
	t.Parallel()
	stub := harness.NewCompactionStub(t, harness.WithCompressOn("please compact now"))

	s := harness.NewSandbox(t)
	harness.WriteProviderSpecs(t, s, stub.BaseURL(), []harness.StubModelSpec{
		{Name: "stub-model", ContextWindow: 200000},
	})
	g := s.Start(t)
	const project = "compact"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")

	// Three large inputs grow the transcript past the 10k-token tail budget.
	// Inputs also coalesce into one round, so the size is what matters, not the
	// number of rounds.
	for i := 0; i < 3; i++ {
		g.SendTextInput(t, project, "niq", bigInput(fmt.Sprintf("bulk-%d", i)))
	}

	// The marker input makes the model ask for compression, on the round that
	// carries it.
	g.SendTextInput(t, project, "niq", "please compact now")

	ack := stream.Await(t, "the compress call to be acknowledged", 45*time.Second,
		func(evt event.Event) bool {
			return evt.Type == event.TypeRequestCompleted && evt.RequestId == "call_c1"
		})
	if !containsText(payloadOf(ack), "compaction started") {
		t.Fatalf("the ack should say compaction started: %s", payloadOf(ack))
	}
	// The acknowledgement came back without waiting for the summary: the
	// summarizer is entered (and stays gated until ReleaseSummary), so the model
	// was never blocked on it.
	select {
	case <-stub.SummaryStarted():
	case <-time.After(5 * time.Second):
		t.Fatal("the summarizer never started")
	}
	if got := stub.SummaryCalls(); got != 1 {
		t.Fatalf("summarizer calls = %d, want 1", got)
	}

	// An input that arrives mid-compaction must be preserved.
	g.SendTextInput(t, project, "niq", "arrived during the compaction")
	// Let the summary finish; the fold installs the digest and wakes the worker.
	stub.ReleaseSummary()

	// Some later round must see BOTH the digest and the mid-compaction input.
	harness.WaitFor(t, "a round built on the digest plus the mid-compaction input", 60*time.Second, func() bool {
		_, ok := stub.FindRoundWith("[context digest] "+harness.CompactionDigest, "arrived during the compaction")
		return ok
	})
}

// TestE2ECompactionSecondCallJoins verifies two compress calls emitted in one
// round are answered "started" and "already running", with exactly one summary.
func TestE2ECompactionSecondCallJoins(t *testing.T) {
	t.Parallel()
	stub := harness.NewCompactionStub(t,
		harness.WithCompressOn("compact twice"),
		harness.WithDoubleCompress(),
	)

	s := harness.NewSandbox(t)
	harness.WriteProviderSpecs(t, s, stub.BaseURL(), []harness.StubModelSpec{
		{Name: "stub-model", ContextWindow: 200000},
	})
	g := s.Start(t)
	const project = "join"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "compact twice")

	first := stream.Await(t, "the first compress call to be acknowledged", 45*time.Second,
		func(evt event.Event) bool {
			return evt.Type == event.TypeRequestCompleted && evt.RequestId == "call_c1"
		})
	if !containsText(payloadOf(first), "compaction started") {
		t.Fatalf("first ack = %s", payloadOf(first))
	}
	second := stream.Await(t, "the second compress call to be acknowledged", 45*time.Second,
		func(evt event.Event) bool {
			return evt.Type == event.TypeRequestCompleted && evt.RequestId == "call_c2"
		})
	if !containsText(payloadOf(second), "already running") {
		t.Fatalf("second ack = %s", payloadOf(second))
	}
	if got := stub.SummaryCalls(); got != 1 {
		t.Fatalf("summarizer calls = %d, want 1 (the second call must join)", got)
	}
	stub.ReleaseSummary()
}
