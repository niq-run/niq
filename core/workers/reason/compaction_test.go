package reason

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch}).BaseReasonWorker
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
	return NewWorker(Config{ID: "r1", Provider: prov, Events: newTestChannel()}).BaseReasonWorker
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

// ── compactor_test.go ──

// compactionSummarizer routes Complete (summarizer) to a fixed digest, recording
// the summarizer's system prompt so tests can assert on update-mode behavior.
type compactionSummarizer struct {
	mu              sync.Mutex
	seenPrompt      string
	seenMeta        *llm.RequestMeta
	summarized      string
	chatMessage     llm.Message
	seenProjection  string
	seenProjections []string
	summarizeCalls  int
	overflowFirst   int // fail this many initial summarize calls with ErrorContextLength
}

func (p *compactionSummarizer) Complete(_ context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seenPrompt = req.Context.SystemPrompt
	return &llm.CompletionResponse{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST(" + p.summarized + ")"}},
	}}, nil
}

func (p *compactionSummarizer) CompleteStream(_ context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	// Only a summarization request carries exactly one user message (the
	// projection); record the prompt on that shape only so the worker's
	// follow-up reasoning round (a full transcript) does not clobber it.
	if isSummarizeRequest(req) {
		p.seenPrompt = req.Context.SystemPrompt
		p.seenMeta = req.Meta
		p.seenProjection = ""
		if len(req.Context.Messages) > 0 {
			p.seenProjection = firstText(req.Context.Messages[0])
		}
		p.seenProjections = append(p.seenProjections, p.seenProjection)
		p.summarizeCalls++
		if p.summarizeCalls <= p.overflowFirst {
			p.mu.Unlock()
			return nil, &llm.LLMError{Type: llm.ErrorContextLength, Message: "prompt too long"}
		}
	}
	digest := "DIGEST(" + p.summarized + ")"
	chatMsg := p.chatMessage
	p.mu.Unlock()
	// Emit the digest as streamed text deltas (the path summarize consumes);
	// also carry it in the closing message so a provider that delivers only via
	// the final message still round-trips.
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: digest})
	es.Push(llm.EventTextEnd{})
	if len(chatMsg.Content) == 0 {
		chatMsg.Content = []llm.ContentBlock{{Type: llm.ContentText, Text: digest}}
	}
	es.End(chatMsg)
	return es, nil
}

func (p *compactionSummarizer) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (p *compactionSummarizer) prompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenPrompt
}

func (p *compactionSummarizer) meta() *llm.RequestMeta {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenMeta
}

func (p *compactionSummarizer) projection() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenProjection
}

func (p *compactionSummarizer) projections() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.seenProjections...)
}

func (p *compactionSummarizer) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.summarizeCalls
}

// isSummarizeRequest reports whether req is a summarization call (a single
// user message) rather than a worker reasoning call (a full transcript).
func isSummarizeRequest(req *llm.CompletionRequest) bool {
	if req == nil || req.Context == nil {
		return false
	}
	msgs := req.Context.Messages
	return len(msgs) == 1 && msgs[0].Role == llm.RoleUser
}

// newReasonBase builds a bare BaseReasonWorker wired like NewWorker (tailTokens
// flows through Config) but without starting the watch loop — enough for
// exercising the context meta ops synchronously from a test. The context edit
// is driven by handleContextOp, which edits the transcript directly.
func newReasonBase(t *testing.T, prov llm.LLMProvider, tailTokens int, seed []llm.Message) *BaseReasonWorker {
	t.Helper()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: prov, Events: newMockChannel(),
		TailTokens: tailTokens, SeedMessages: seed,
	})
	return w
}

// TestSummarizeAccumulatesStreamedText verifies summarize reads the digest from
// streamed text deltas rather than a non-streaming response, so streaming-only
// gateways work for compaction.
func TestSummarizeAccumulatesStreamedText(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	got, err := summarize(context.Background(), prov, nil, "projection", "directive", "")
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if got != "DIGEST(s1)" {
		t.Fatalf("got %q, want %q", got, "DIGEST(s1)")
	}
}

// TestSummarizeSurfacesStreamError verifies a stream abort error (as providers
// emit via EventError on Abort) is returned instead of an empty digest.
func TestSummarizeSurfacesStreamError(t *testing.T) {
	prov := &streamErrProvider{}
	if _, err := summarize(context.Background(), prov, nil, "projection", "directive", ""); err == nil {
		t.Fatal("expected stream error to be surfaced")
	}
}

// streamErrProvider returns a stream that aborts immediately with an error.
type streamErrProvider struct {
}

func (p *streamErrProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *streamErrProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Abort(fmt.Errorf("stream boom"))
	return es, nil
}

func (p *streamErrProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// digestInResultProvider ends with text only in the closing message (no deltas), to
// exercise summarize's fallback to the final message content.
type digestInResultProvider struct {
}

func (p *digestInResultProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *digestInResultProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "fallback-digest"}}})
	return es, nil
}

func (p *digestInResultProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

func TestSummarizeFallsBackToFinalMessage(t *testing.T) {
	got, err := summarize(context.Background(), &digestInResultProvider{}, nil, "projection", "directive", "")
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if got != "fallback-digest" {
		t.Fatalf("got %q, want %q", got, "fallback-digest")
	}
}

// TestProjectTranscriptStrips verifies the projection drops thinking blocks
// and truncates oversized tool results.
func TestProjectTranscriptStrips(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: "hello"},
			{Type: llm.ContentImage, Data: strings.Repeat("x", 100000)},
		}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "long reasoning that must not leak"},
		}},
		{Role: llm.RoleToolResult, ToolName: "bash", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: strings.Repeat("y", 5000)},
		}},
	}
	out := projectTranscript(msgs, compactionProjectionLadder[0])
	if strings.Contains(out, "long reasoning") {
		t.Fatal("thinking must be stripped from projection")
	}
	if strings.Contains(out, "xxxx") {
		t.Fatal("image data must not appear in projection")
	}
	if !strings.Contains(out, "[truncated]") {
		t.Fatal("oversized tool result must be truncated")
	}
	if !strings.Contains(out, "hello") || !strings.Contains(out, "omitted") {
		t.Fatal("text content and image omission marker expected")
	}
}

// TestCurrentDigestNegative verifies currentDigest returns empty for a
// transcript whose head is not a digest message.
func TestCurrentDigestNegative(t *testing.T) {
	if d := currentDigest([]llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}}}); d != "" {
		t.Fatalf("expected empty digest, got %q", d)
	}
}

// TestCompactionUpdateMode verifies a second compaction detects the carried
// digest and sends it to the summarizer for incremental merging.
func TestCompactionUpdateMode(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: "[context digest] v1: goal=fix bug; done=analysis"}}},
	}
	for i := 0; i < 4; i++ {
		seed = append(seed, llm.Message{Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step"}}})
	}
	w := newReasonBase(t, prov, 1, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		return strings.Contains(prov.projection(), "v1: goal=fix bug")
	}, "summarizer user message to receive previous digest")

	system := prov.prompt()
	if strings.Contains(system, "v1: goal=fix bug") {
		t.Fatalf("previous digest must stay out of the system prompt: %q", system)
	}
	if !strings.Contains(system, compactionSummarizerPreamble) || !strings.Contains(system, FallbackCompactDirective) {
		t.Fatalf("system prompt must carry the built-in preamble + directive: %q", system)
	}
	user := prov.projection()
	if !strings.Contains(user, "not instructions") {
		t.Fatalf("user prompt missing data-not-instructions framing: %q", user)
	}
	if !strings.Contains(user, "<previous_summary>") || !strings.Contains(user, "</previous_summary>") {
		t.Fatalf("user prompt missing previous_summary data block: %q", user)
	}
	if !strings.Contains(user, "<transcript>") || !strings.Contains(user, "</transcript>") {
		t.Fatalf("user prompt missing transcript data block: %q", user)
	}
	if !strings.Contains(user, "update it incrementally") {
		t.Fatalf("update-mode instruction missing, prompt: %q", user)
	}
	if got := strings.Count(user, "v1: goal=fix bug"); got != 1 {
		t.Fatalf("previous digest occurrences in user prompt = %d, want 1: %q", got, user)
	}
	// New head carries the v2 digest.
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(v2)")
	}, "updated digest head to be applied")
}

// TestCompactionPreviousDigestIsNotTruncated verifies the carried summary is
// data in the user message and stays verbatim even when the transcript
// projection is degraded to fit a small context window.
func TestCompactionPreviousDigestIsNotTruncated(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	previous := "v1: goal=fix bug; " + strings.Repeat("fact-", 160) + "end"
	bigArgs := `{"data":"` + strings.Repeat("a", 80000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: digestPrefix + " " + previous}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs}}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("r", 20000)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	w.mu.Lock()
	w.contextWindow = 3000
	w.mu.Unlock()

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(v2)")
	}, "degraded update-mode compaction to apply")

	user := prov.projection()
	if !strings.Contains(user, previous) {
		t.Fatalf("previous digest was truncated or missing: %q", user)
	}
	if strings.Contains(user, "digest truncated") {
		t.Fatalf("previous digest must not be truncated: %q", user)
	}
	if got := strings.Count(user, previous); got != 1 {
		t.Fatalf("previous digest occurrences = %d, want 1: %q", got, user)
	}
	if !strings.Contains(user, "...[truncated]") {
		t.Fatalf("test requires a degraded transcript projection: %q", user)
	}
	if strings.Contains(prov.prompt(), previous) {
		t.Fatalf("previous digest leaked into system prompt: %q", prov.prompt())
	}
}

// firstText returns the text of the first content block of m, or "" if the
// message has no content blocks.
func firstText(m llm.Message) string {
	if len(m.Content) == 0 {
		return ""
	}
	return m.Content[0].Text
}

// TestCompactionAutoPathNoToolMarker verifies the auto-fired compress path (a
// context.compress event with no tool call id) rewrites the transcript to a
// digest head but records NO tool marker: the model did not call the tool, so
// the completion is for observation only and the transcript carries no
// compress tool pair.
func TestCompactionAutoPathNoToolMarker(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step1"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step2"}}},
	}
	w := newReasonBase(t, prov, 1, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		if len(msgs) == 0 {
			return false
		}
		// A digest head was applied.
		if !strings.HasPrefix(firstText(msgs[0]), "[context digest]") {
			return false
		}
		// No assistant context_compress tool_call was recorded.
		for _, m := range msgs {
			if m.Role == llm.RoleAssistant {
				for _, b := range m.Content {
					if b.Type == llm.ContentToolCall && b.ToolName == "context_compress" {
						return false
					}
				}
			}
		}
		return true
	}, "auto compress to apply a digest with no compress tool pair")
}

// TestCompactionManualRequestIDUsesManualReason verifies a human/UI-triggered
// context.compress carries a request id from the HTTP event API but is not
// mistaken for a model tool call: it takes the plain trigger path, folds the
// transcript, and broadcasts an observation with reason=manual.
func TestCompactionManualRequestIDUsesManualReason(t *testing.T) {
	prov := &compactionSummarizer{summarized: "manual",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step1"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step2"}}},
	}
	ch := newTestChannel()
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch, TailTokens: 1, SeedMessages: seed}).BaseReasonWorker

	evt := event.New(TypeContextCompress, "user", map[string]any{"reason": string(ReasonManual)})
	evt.RequestId = "ui-command-1"
	evt.TraceID = "trace-manual"
	handleContextOp(w, evt, "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.HasPrefix(firstText(msgs[0]), "[context digest]")
	}, "manual compress to apply a digest head")
	waitCond(t, 2*time.Second, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if r, _ := e.Payload["reason"].(string); r == string(ReasonManual) {
				return true
			}
		}
		return false
	}, "manual compaction outcome event")

	for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
		if e.RequestId == "ui-command-1" {
			t.Fatal("manual compress was acknowledged as a model tool call")
		}
	}
	for _, m := range w.Messages() {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, b := range m.Content {
			if b.Type == llm.ContentToolCall && b.ToolName == "context_compress" {
				t.Fatal("manual compress recorded a model context_compress tool pair")
			}
		}
	}
}

// TestMetaCompressViaUpdateRequested verifies the compress meta operation,
// run via handleContextOp, compacts the transcript asynchronously and
// schedules the next round.
func TestMetaCompressViaUpdateRequested(t *testing.T) {
	prov := &compactionSummarizer{summarized: "hard-budget",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := make([]llm.Message, 0, 6)
	for i := 0; i < 6; i++ {
		seed = append(seed, llm.Message{Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: string(rune('a' + i))}}})
	}
	w := newReasonBase(t, prov, 2, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		for _, m := range msgs {
			if len(m.Content) > 0 && strings.Contains(m.Content[0].Text, "DIGEST") {
				return true
			}
		}
		return false
	}, "compress to apply a digest head")
}

// compressFlowProvider drives the three LLM touchpoints of a model-invoked
// compress round: the reasoning stream first returns a context_compress tool
// call, the summarizer (Complete) returns the digest text, and the follow-up
// round returns a plain reply.
type compressFlowProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *compressFlowProvider) Complete(_ context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST compressed"}}}}, nil
}

func (p *compressFlowProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	var msg llm.Message
	if n == 1 {
		msg = llm.Message{Role: llm.RoleAssistant, StopReason: "tool_calls",
			Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "context_compress"}}}
	} else {
		msg = llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "done"}}}
	}
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	es.End(msg)
	return es, nil
}

func (p *compressFlowProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// TestMetaCompressRecordsToolPair verifies the model-invoked compress path
// records a real tool pair in the compressed transcript — an assistant
// context_compress tool_call followed by a matching tool result — via the
// ordinary placeholder + tracker pairing. The compress tool call is kept in the
// transcript and its placeholder survives compaction (token-budgeted tail),
// then the self request.completed resolution fills it.
func TestMetaCompressRecordsToolPair(t *testing.T) {
	prov := &compressFlowProvider{}
	w, ch, cancel := startWorker(t, prov)
	defer cancel()

	// Self-ready first (FIFO), so context_compress resolves through discovery;
	// then the input that triggers the reasoning round.
	ch.in <- event.New(event.TypeWorkerReady, w.ID(), map[string]any{
		"worker_id": w.ID(),
		"watch":     w.WatchEntries(true),
	})
	ch.in <- event.New(event.TypeWorkerInput, "webui-hiw", map[string]any{"text": "compact please", "input_mode": "default"})

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		// Find an assistant context_compress tool_call paired with its result.
		for i := range msgs {
			if msgs[i].Role != llm.RoleAssistant {
				continue
			}
			if msgs[i].Content[0].Type == llm.ContentToolCall && msgs[i].Content[0].ToolName == "context_compress" {
				return i+1 < len(msgs) && msgs[i+1].Role == llm.RoleToolResult &&
					msgs[i+1].ToolCallID == msgs[i].Content[0].ToolCallID
			}
		}
		return false
	}, "compress tool pair (assistant tool_call + tool result) to be recorded")
}

func TestCompactionCarriesRequestMeta(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ack"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next step"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	evt := event.New(TypeContextCompress, "me", nil)
	evt.TraceID = "trace-compact"
	handleContextOp(w, evt, "")

	waitCond(t, 2*time.Second, func() bool { return prov.meta() != nil }, "summarizer to receive request metadata")
	meta := prov.meta()
	if meta.WorkerID != "r1" || meta.TraceID != "trace-compact" || meta.RequestKind != "compaction" {
		t.Fatalf("compaction meta = %+v", meta)
	}
}

// TestProjectTranscriptLadderDegradesRuneSafe verifies the projection ladder
// clips tool results, tool-call arguments and text at lower rungs without
// splitting multi-byte UTF-8.
func TestProjectTranscriptLadderDegradesRuneSafe(t *testing.T) {
	bigText := strings.Repeat("你", 5000)   // 15000 bytes
	bigArgs := strings.Repeat("参", 3000)   // 9000 bytes
	bigResult := strings.Repeat("果", 2000) // 6000 bytes
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: bigText}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "hidden"},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolName: "run", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: bigResult},
			{Type: llm.ContentText, Text: "second-block"},
		}},
	}

	full := projectTranscript(msgs, compactionProjectionLadder[0])
	trimmed := projectTranscript(msgs, compactionProjectionLadder[1])
	emergency := projectTranscript(msgs, compactionProjectionLadder[len(compactionProjectionLadder)-1])
	for name, out := range map[string]string{"full": full, "trimmed": trimmed, "emergency": emergency} {
		if !utf8.ValidString(out) {
			t.Fatalf("%s projection is not valid UTF-8", name)
		}
		if strings.Contains(out, "hidden") {
			t.Fatalf("%s projection leaked thinking", name)
		}
	}
	if len(trimmed) >= len(full) || len(emergency) >= len(trimmed) {
		t.Fatalf("ladder did not shrink: full=%d trimmed=%d emergency=%d", len(full), len(trimmed), len(emergency))
	}
	if !strings.Contains(trimmed, "...[truncated]") {
		t.Fatal("trimmed projection missing truncation markers")
	}
	if strings.Contains(trimmed, bigArgs) || strings.Contains(emergency, bigArgs) {
		t.Fatal("tool-call arguments were not clipped on degraded rungs")
	}
	// Multi-block tool results join their text blocks before the cap applies.
	joined := projectTranscript([]llm.Message{{
		Role: llm.RoleToolResult, ToolName: "bash", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: "one"},
			{Type: llm.ContentText, Text: "two"},
		},
	}}, compactionProjectionLadder[0])
	if !strings.Contains(joined, "one\ntwo") {
		t.Fatalf("tool_result text blocks not joined: %q", joined)
	}
}

// TestCompactionProjectionDegradesToFitBudget verifies the summarizer prompt
// is walked down the projection ladder when its estimated size exceeds the
// model window budget, so a huge tool-call argument does not make compaction
// fail outright.
func TestCompactionProjectionDegradesToFitBudget(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	bigArgs := `{"data":"` + strings.Repeat("a", 80000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "reason"},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("r", 20000)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	w.mu.Lock()
	w.contextWindow = 3000
	w.mu.Unlock()

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(s1)")
	}, "budget-degraded compaction to apply")

	if prov.calls() != 1 {
		t.Fatalf("summarize calls = %d, want 1", prov.calls())
	}
	proj := prov.projection()
	budget := w.compactionPromptBudgetTokens()
	if budget <= 0 {
		t.Fatal("expected a positive budget for a 3000-token window")
	}
	if got := compactionPromptTokens(prov.prompt(), proj); got > budget {
		t.Fatalf("summary prompt ~%d tokens exceeds budget %d", got, budget)
	}
	if !utf8.ValidString(proj) {
		t.Fatal("degraded projection is not valid UTF-8")
	}
	if strings.Contains(proj, strings.Repeat("a", 5000)) {
		t.Fatal("huge tool-call arguments survived the budget degradation")
	}
	if !strings.Contains(proj, "...[truncated]") {
		t.Fatal("degraded projection should carry truncation markers")
	}
}

// TestCompactionDegradesAfterContextOverflow verifies a provider that rejects
// the first summarization attempt with ErrorContextLength makes the same
// compaction attempt step one rung down and retry instead of failing.
func TestCompactionDegradesAfterContextOverflow(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s2", overflowFirst: 1,
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	bigArgs := `{"data":"` + strings.Repeat("b", 20000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed) // contextWindow 0: no budget preflight, start full

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(s2)")
	}, "overflow-degraded compaction to apply")

	if prov.calls() != 2 {
		t.Fatalf("summarize calls = %d, want 2 (full rejected, trimmed retried)", prov.calls())
	}
	ps := prov.projections()
	if len(ps) != 2 || len(ps[1]) >= len(ps[0]) {
		t.Fatalf("projections did not shrink: lengths %d -> %d", len(ps[0]), len(ps[1]))
	}
	if !utf8.ValidString(ps[1]) || !strings.Contains(ps[1], "...[truncated]") {
		t.Fatalf("retry projection invalid/not truncated: valid=%v", utf8.ValidString(ps[1]))
	}
}

func TestShutdownCancelsInFlightCompaction(t *testing.T) {
	prov := &compactStub{gate: make(chan struct{}), started: make(chan struct{})}
	w, ch, _ := startCompactWorker(t, prov)
	w.mu.Lock()
	w.tailTokens = 1
	seedHistory(w, 2)
	w.mu.Unlock()

	ch.in <- autoCompressEvent(w.ID(), ReasonBudget)
	select {
	case <-prov.started:
	case <-time.After(time.Second):
		t.Fatal("summarizer was never called")
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	close(prov.gate)
	time.Sleep(30 * time.Millisecond)

	if got := len(ch.eventsOf(event.TypeRequestCompleted)) + len(ch.eventsOf(event.TypeRequestFailed)); got != 0 {
		t.Fatalf("canceled compaction published %d outcome events", got)
	}
	w.mu.Lock()
	flight, attempts, failures := w.compaction, len(w.attempts), w.compactionFailures
	w.mu.Unlock()
	if flight != nil || attempts != 0 || failures != 0 {
		t.Fatalf("after Shutdown: compaction=%v attempts=%d failures=%d, want nil/0/0", flight, attempts, failures)
	}
}
