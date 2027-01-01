package reason

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// This file pins the side-compaction contract: an acknowledgement instead of a
// blocking reply, one flight at a time, a fold that preserves everything that
// arrived while the summary ran, and the safety rails (timeout, panic, failure
// backoff, abort suppression).

// compactStub is a provider that answers the worker's reasoning rounds
// immediately and its summarizer call on demand (gated, failing, panicking or
// overflowing), so a test can hold a compaction in flight.
type compactStub struct {
	mu sync.Mutex

	reasonRoundErr error // returned for a reasoning round when non-nil
	summaryErr     error
	summaryPanic   bool
	gate           chan struct{} // released by the test to finish the summary
	started        chan struct{} // closed when the summarizer is entered
	startOnce      sync.Once

	summaryCalls int
	roundCalls   int
}

func isSummaryRequest(req *llm.CompletionRequest) bool {
	return req != nil && req.Context != nil &&
		strings.HasPrefix(req.Context.SystemPrompt, compactionSummarizerPreamble)
}

func (p *compactStub) Complete(ctx context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST"}}}}, nil
}

func (p *compactStub) CompleteStream(ctx context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	if isSummaryRequest(req) {
		p.mu.Lock()
		p.summaryCalls++
		p.mu.Unlock()
		if p.started != nil {
			p.startOnce.Do(func() { close(p.started) })
		}
		if p.gate != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.gate:
			}
		}
		if p.summaryPanic {
			panic("summarizer boom")
		}
		if p.summaryErr != nil {
			return nil, p.summaryErr
		}
		es := llm.NewEventStream()
		es.Push(llm.EventTextDelta{Delta: "DIGEST of older history"})
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop"})
		return es, nil
	}

	p.mu.Lock()
	p.roundCalls++
	err := p.reasonRoundErr
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	es := llm.NewEventStream()
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}

func (p *compactStub) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// startCompactWorker starts the generic reason worker (which registers the
// default toolkit, including context.compress) on a channel that delivers
// self-addressed events back to the worker, the way the real bus does — the
// system triggers (hard budget, pre-flight, overflow) all reach the handler
// through that self-Send.
func startCompactWorker(t *testing.T, prov llm.LLMProvider) (*BaseReasonWorker, *selfLoopChannel, context.CancelFunc) {
	t.Helper()
	ch := &selfLoopChannel{mockChannel: newMockChannel()}
	w := NewWorker(Config{ID: "r1", Provider: prov, Bus: ch}).BaseReasonWorker
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		w.Stop()
		cancel()
	})
	return w, ch, cancel
}

// newCompactWorker builds an unstarted generic reason worker, for tests that
// dispatch events synchronously through process().
func newCompactWorker(prov llm.LLMProvider) *BaseReasonWorker {
	return NewWorker(Config{ID: "r1", Provider: prov, Bus: newTestChannel()}).BaseReasonWorker
}

// seedHistory appends n plain user messages: enough for a fold with a tiny
// tail budget to have something to fold.
func seedHistory(w *BaseReasonWorker, n int) {
	for i := 0; i < n; i++ {
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText,
				Text: "history " + strings.Repeat("x", 40)}},
		}}})
	}
}

// seedPendingCompressCall puts the transcript in the state a dispatched
// context_compress call leaves it in: an assistant tool_call followed by its
// pending placeholder, tracked as an outstanding request.
func seedPendingCompressCall(w *BaseReasonWorker, callID string) {
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: callID, ToolName: "context_compress"}},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: callID, ToolName: "context_compress"},
	}})
	w.requestTracker.Add(w.ID(), []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: callID, ToolName: "context_compress"},
	})
}

// compressEvent builds the directed event a dispatched context_compress call
// produces: its own event type with the call id as RequestId.
func compressEvent(target, callID string) event.Event {
	evt := event.New(TypeContextCompress, target, map[string]any{"reason": string(ReasonModel)})
	evt.RequestId = callID
	return evt
}

func autoCompressEvent(target string, reason compactionReason) event.Event {
	return event.New(TypeContextCompress, target, map[string]any{"reason": string(reason)})
}

// noteIn reports whether any transcript message contains needle.
func noteIn(w *BaseReasonWorker, needle string) bool {
	for _, m := range w.Messages() {
		for _, b := range m.Content {
			if strings.Contains(b.Text, needle) {
				return true
			}
		}
	}
	return false
}

// waitFlightDone waits for the compaction flight to end.
func waitFlightDone(t *testing.T, w *BaseReasonWorker) {
	t.Helper()
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.compaction == nil
	}, "the compaction flight to end")
}

// TestAppliedCompactionKeepsUsageValue verifies finishCompaction advances the
// compaction generation instead of discarding the recorded usage: the old
// value remains tagged with its generation for diagnostics, but is ignored by
// pre-flight once the generation moves on.
func TestAppliedCompactionKeepsUsageValue(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.lastUsageTokens = 990_000
	w.lastUsageCompactionGen = 3
	w.compactionGen = 3
	c := &compaction{req: compactionRequest{reason: ReasonPreflight}}
	w.compaction = c
	w.finishCompaction(c, compactionOutcome{applied: true})

	w.mu.Lock()
	got, gotCompGen, current := w.lastUsageTokens, w.lastUsageCompactionGen, w.compactionGen
	flight := w.compaction
	w.mu.Unlock()
	if got != 990_000 || gotCompGen != 3 {
		t.Fatalf("usage after applied compaction = (%d, compgen %d), want (990000, 3)", got, gotCompGen)
	}
	if current != 4 {
		t.Fatalf("compactionGen after applied compaction = %d, want 4", current)
	}
	if flight != nil {
		t.Fatal("the compaction flight must be retired")
	}
}

// TestModelCompressAcksImmediatelyAndDoesNotWake verifies the model-invoked
// path answers its call in place with "compaction started", settles the
// request, and schedules no round — the completion note is what wakes it.
func TestModelCompressAcksImmediatelyAndDoesNotWake(t *testing.T) {
	gate := make(chan struct{})
	prov := &compactStub{gate: gate, started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 1)
	seedPendingCompressCall(w, "cc1")
	w.mu.Unlock()

	ch.in <- compressEvent(w.ID(), "cc1")
	<-prov.started

	waitCond(t, testTimeout, func() bool {
		return noteIn(w, "compaction started")
	}, "the compress call to be acknowledged")
	w.mu.Lock()
	resolved := w.requestTracker.Resolved()
	unhandled := w.hasUnhandled()
	w.mu.Unlock()
	if !resolved {
		t.Fatal("the ack must settle the call")
	}
	if unhandled {
		t.Fatal("the ack must not schedule a round")
	}

	close(gate)
	waitCond(t, testTimeout, func() bool {
		return noteIn(w, "DIGEST of older history") && noteIn(w, "context compaction completed")
	}, "the digest and the completion note")
	waitCond(t, testTimeout, func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		return prov.roundCalls >= 1
	}, "the completion to schedule a round")
	w.mu.Lock()
	inFlight := w.compaction != nil
	w.mu.Unlock()
	if inFlight {
		t.Fatal("the flight must be retired when the outcome lands")
	}
}

// TestSecondCompressAcksAlreadyCompacting verifies a second call while one
// compaction is running is answered "already compacting" and starts nothing.
func TestSecondCompressAcksAlreadyCompacting(t *testing.T) {
	gate := make(chan struct{})
	prov := &compactStub{gate: gate, started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 1)
	seedPendingCompressCall(w, "cc1")
	w.mu.Unlock()

	ch.in <- compressEvent(w.ID(), "cc1")
	<-prov.started

	w.mu.Lock()
	seedPendingCompressCall(w, "cc2")
	w.mu.Unlock()
	ch.in <- compressEvent(w.ID(), "cc2")

	waitCond(t, testTimeout, func() bool { return noteIn(w, "already running") },
		"the second call to be acknowledged as already compacting")
	if got := prov.summaryCalls; got != 1 {
		t.Fatalf("summarizer calls = %d, want 1 (a second flight must not start)", got)
	}
	close(gate)
	waitFlightDone(t, w)
}

// TestAutoCompressIsSilentAndCompletionWakes verifies the system-triggered path:
// the attempt is recorded as a note, no round is scheduled, and the completion
// note schedules one.
func TestAutoCompressIsSilentAndCompletionWakes(t *testing.T) {
	gate := make(chan struct{})
	prov := &compactStub{gate: gate, started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 2)
	w.mu.Unlock()

	ch.in <- autoCompressEvent(w.ID(), ReasonBudget)
	<-prov.started

	waitCond(t, testTimeout, func() bool { return noteIn(w, "context compaction started") },
		"the auto compaction start note")
	w.mu.Lock()
	unhandled := w.hasUnhandled()
	w.mu.Unlock()
	if unhandled {
		t.Fatal("an auto compaction must not schedule a round when it starts")
	}

	close(gate)
	waitCond(t, testTimeout, func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		return prov.roundCalls >= 1
	}, "the completion to schedule the next round")
	if len(ch.eventsOf(event.TypeRequestCompleted)) == 0 {
		t.Fatal("the auto completion should be published for observers")
	}
	if !noteIn(w, "context compaction completed") {
		t.Fatal("the completion note must be in the transcript")
	}
}

// TestCompactionPreservesLiveWrites verifies a write that lands while the
// summary runs survives the fold.
func TestCompactionPreservesLiveWrites(t *testing.T) {
	gate := make(chan struct{})
	prov := &compactStub{gate: gate, started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 2)
	w.mu.Unlock()

	ch.in <- autoCompressEvent(w.ID(), ReasonBudget)
	<-prov.started

	w.mu.Lock()
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "arrived during compaction"}}}}})
	w.mu.Unlock()

	close(gate)
	waitCond(t, testTimeout, func() bool { return noteIn(w, "arrived during compaction") },
		"the mid-compaction input to survive the fold")
}

// TestCompactionFailureBacksOff verifies a failing summarizer is retried a
// bounded number of times and then refused, so it cannot drive a loop.
func TestCompactionFailureBacksOff(t *testing.T) {
	prov := &compactStub{summaryErr: errors.New("provider down")}
	w := newCompactWorker(prov)
	w.contextWindow = 6000
	w.tailTokens = 1
	seedHistory(w, 2)

	for i := 0; i < maxCompactionFailures+2; i++ {
		w.process(context.Background(), autoCompressEvent(w.ID(), ReasonBudget))
		waitFlightDone(t, w)
	}

	w.mu.Lock()
	failures := w.compactionFailures
	w.mu.Unlock()
	if failures != maxCompactionFailures {
		t.Fatalf("failures = %d, want the streak capped at %d", failures, maxCompactionFailures)
	}
	if got := prov.summaryCalls; got != maxCompactionFailures {
		t.Fatalf("summarizer calls = %d, want %d (the cooldown must refuse new flights)",
			got, maxCompactionFailures)
	}
}

// TestCompactionPanicIsContained verifies a panicking summarizer degrades to a
// failed attempt instead of taking the process down.
func TestCompactionPanicIsContained(t *testing.T) {
	prov := &compactStub{summaryPanic: true}
	w := newCompactWorker(prov)
	w.tailTokens = 1
	seedHistory(w, 2)

	w.process(context.Background(), autoCompressEvent(w.ID(), ReasonBudget))
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.compaction == nil && w.compactionFailures == 1
	}, "the panic to be recorded as a failed compaction")

	if !noteIn(w, "context compaction failed") || !noteIn(w, "panicked") {
		t.Fatal("a panic must leave a failure note")
	}
}

// TestCompactionTimeoutEndsTheFlight verifies a hung summarizer is bounded: the
// flight ends as a failure and the transcript is untouched.
func TestCompactionTimeoutEndsTheFlight(t *testing.T) {
	old := compactionTimeout
	compactionTimeout = 80 * time.Millisecond
	t.Cleanup(func() { compactionTimeout = old })

	prov := &compactStub{gate: make(chan struct{})} // never released
	w := newCompactWorker(prov)
	w.tailTokens = 1
	seedHistory(w, 2)

	w.process(context.Background(), autoCompressEvent(w.ID(), ReasonBudget))
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.compaction == nil && w.compactionFailures == 1
	}, "the timed-out flight to end")
	if !noteIn(w, "context compaction failed") {
		t.Fatal("a timeout must leave a failure note")
	}
}

// TestOverflowYieldsToCompaction verifies a provider context overflow ends the
// round as "compacting" (not an error) and starts a compaction instead of
// retrying the same over-length request.
func TestOverflowYieldsToCompaction(t *testing.T) {
	prov := &compactStub{
		reasonRoundErr: &llm.LLMError{Type: llm.ErrorContextLength, Message: "too long"},
		gate:           make(chan struct{}),
		started:        make(chan struct{}),
	}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 1)
	w.mu.Unlock()

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "append"})
	<-prov.started

	waitCond(t, testTimeout, func() bool {
		for _, e := range ch.eventsOf(TypeReasonEnd) {
			if sr, _ := e.Payload["stop_reason"].(string); sr == string(StopReasonCompacting) {
				return true
			}
		}
		return false
	}, "reason.end(compacting) after a context overflow")
	if got := len(ch.eventsOf(TypeReasonResponse)); got != 0 {
		t.Fatalf("an overflow that yields must not publish an error response, got %d", got)
	}
	if got := prov.roundCalls; got != 1 {
		t.Fatalf("round calls = %d, want 1 (the over-length request must not be retried)", got)
	}
	close(prov.gate)
}

// TestPreflightRefusalYieldsToCompaction verifies the pre-flight branch ends the
// round as "compacting" and does not send a request.
func TestPreflightRefusalYieldsToCompaction(t *testing.T) {
	prov := &compactStub{gate: make(chan struct{}), started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)

	w.mu.Lock()
	w.contextWindow = 6000
	w.tailTokens = 1
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("word ", 2000)}}}}})
	w.mu.Unlock()

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "append"})
	<-prov.started

	waitCond(t, testTimeout, func() bool {
		for _, e := range ch.eventsOf(TypeReasonEnd) {
			if sr, _ := e.Payload["stop_reason"].(string); sr == string(StopReasonCompacting) {
				return true
			}
		}
		return false
	}, "reason.end(compacting) from the pre-flight refusal")
	if got := prov.roundCalls; got != 0 {
		t.Fatalf("round calls = %d, want 0 (the request must not be sent)", got)
	}
	close(prov.gate)
}

// TestAbortSuppressesCompactionWake verifies an abort keeps a completing
// compaction from starting a round; the note still lands.
func TestAbortSuppressesCompactionWake(t *testing.T) {
	gate := make(chan struct{})
	prov := &compactStub{gate: gate, started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 2)
	w.mu.Unlock()

	ch.in <- autoCompressEvent(w.ID(), ReasonBudget)
	<-prov.started
	ch.in <- event.New(event.TypeWorkerAbort, "swarm", nil)

	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.suppressWake
	}, "the abort to set the suppression flag")

	close(gate)
	waitCond(t, testTimeout, func() bool { return noteIn(w, "context compaction completed") },
		"the completion note to land after an abort")
	time.Sleep(50 * time.Millisecond) // let a (wrong) wake fire
	w.mu.Lock()
	unhandled := w.hasUnhandled()
	w.mu.Unlock()
	if unhandled {
		t.Fatal("a compaction completing after an abort must not schedule a round")
	}
}
