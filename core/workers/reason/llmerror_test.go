package reason

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
)

func TestScheduleRateLimitBackoff(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}

	// The first maxRateLimitRetries hits schedule a retry timer and pause the
	// round; nothing is written to the transcript.
	for i := 1; i <= maxRateLimitRetries; i++ {
		err := w.scheduleRateLimitBackoff("tr", cause)
		if !errors.Is(err, errRateLimitBackoff) {
			t.Fatalf("attempt %d: want errRateLimitBackoff, got %v", i, err)
		}
		w.mu.Lock()
		attempts := w.rateLimit.attempts
		timerID := w.rateLimit.retry.id
		timerProvider := w.rateLimit.retry.provider
		waiting := w.rateLimit.waiting()
		remaining := w.rateLimit.remaining()
		n := len(w.transcript.Render())
		w.mu.Unlock()
		if attempts != i {
			t.Fatalf("attempt %d: rateLimitAttempts=%d, want %d", i, attempts, i)
		}
		if timerID == "" || timerProvider != "timer" {
			t.Fatalf("attempt %d: retry ticket = id:%q provider:%q, want armed at timer", i, timerID, timerProvider)
		}
		if !waiting || remaining != maxRateLimitRetries-i {
			t.Fatalf("attempt %d: waiting=%v remaining=%d, want true/%d", i, waiting, remaining, maxRateLimitRetries-i)
		}
		// The attempt fact is written by endRoundLocked at the round exit (see
		// TestRateLimitRoundTrip); scheduling alone leaves it untouched.
		if n != 0 {
			t.Fatalf("attempt %d: 429 must not write the transcript, got %d messages", i, n)
		}
	}

	// The next hit is terminal: the original error returns (the caller records
	// failed{retryable:true}) and no timer is scheduled.
	err := w.scheduleRateLimitBackoff("tr", cause)
	if !errors.Is(err, cause) {
		t.Fatalf("exhausted: want original error, got %v", err)
	}
	w.mu.Lock()
	if w.rateLimit.attempts != 0 || w.rateLimit.waiting() || w.rateLimit.retry.id != "" {
		t.Fatalf("exhausted: attempts=%d waiting=%v timerID=%q, want reset", w.rateLimit.attempts, w.rateLimit.waiting(), w.rateLimit.retry.id)
	}
	w.mu.Unlock()
	if n := len(w.transcript.Render()); n != 0 {
		t.Fatalf("exhausted: transcript has %d messages, want 0", n)
	}

	// Exactly maxRateLimitRetries elapse requests went to the timer worker, each
	// asking for a machine wakeup (worker.retry), not a worker.input reminder.
	reqs := ch.eventsOf("elapse")
	if len(reqs) != maxRateLimitRetries {
		t.Fatalf("dispatched %d elapse requests, want %d", len(reqs), maxRateLimitRetries)
	}
	for i, evt := range reqs {
		if d := evt.Payload["duration_ms"]; d != int64(rateLimitBackoffDuration.Milliseconds()) {
			t.Fatalf("req %d: duration_ms=%v, want %d", i, d, rateLimitBackoffDuration.Milliseconds())
		}
		if p, _ := evt.Payload["purpose"].(string); !strings.Contains(p, "429") {
			t.Fatalf("req %d: purpose %q must describe the 429", i, p)
		}
		if got := evt.Payload["deliver_event"]; got != string(event.TypeWorkerRetry) {
			t.Fatalf("req %d: deliver_event=%v, want %s", i, got, event.TypeWorkerRetry)
		}
		pl, _ := evt.Payload["payload"].(map[string]any)
		if pl["retry_source"] != "rate_limit_timer" {
			t.Fatalf("req %d: payload=%v, want retry_source=rate_limit_timer", i, pl)
		}
	}
}

func TestDecideLLMError(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	ctx := context.Background()

	cases := []struct {
		name         string
		err          *llm.LLMError
		wantRetry    bool
		wantCompress bool
	}{
		{"rate limit schedules backoff", &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}, false, false},
		{"context length compresses", &llm.LLMError{Type: llm.ErrorContextLength, Message: "over limit"}, false, true},
		{"bad request fails", &llm.LLMError{Type: llm.ErrorBadRequest, Message: "bad"}, false, false},
		{"auth fails", &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "no key"}, false, false},
		{"timeout retries", &llm.LLMError{Type: llm.ErrorTimeout, Message: "slow"}, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(ch.eventsOf(TypeContextCompress))
			retry, _ := w.decideLLMError(ctx, "tr", tc.err)
			if retry != tc.wantRetry {
				t.Fatalf("retry=%v, want %v", retry, tc.wantRetry)
			}
			gotCompress := len(ch.eventsOf(TypeContextCompress)) > before
			if gotCompress != tc.wantCompress {
				t.Fatalf("compress=%v, want %v", gotCompress, tc.wantCompress)
			}
		})
	}
}

// rateLimitProvider returns ErrorRateLimit for its first `failures` stream
// calls, then a plain text response.
type rateLimitProvider struct {
	failures int
	calls    int
}

func (p *rateLimitProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.calls++
	if p.calls <= p.failures {
		return nil, &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}
	}
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}
func (p *rateLimitProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}
}
func (p *rateLimitProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func TestRateLimitRoundTrip(t *testing.T) {
	prov := &rateLimitProvider{failures: 1}
	w, ch, _ := startBaseWorker(t, prov)

	// The timer worker is injected at assembly; the backoff resolves elapse
	// through this id, not through a discovered capability.
	announceElapse(w, "timer")

	// First user input: the round hits a 429 and pauses quietly.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("rate_limited")
	}, "reason.end rate_limited after 429")

	if n := len(ch.eventsOf("reason.response")); n != 0 {
		t.Fatalf("429 must not surface an error response, got %d", n)
	}

	w.mu.Lock()
	attempts := w.rateLimit.attempts
	timerID := w.rateLimit.retry.id
	la := w.lastAttempt
	w.mu.Unlock()
	if attempts != 1 {
		t.Fatalf("rateLimitAttempts=%d, want 1 after first 429", attempts)
	}
	if timerID == "" {
		t.Fatal("429 must arm a retry timer and record its id")
	}
	if la.outcome != attemptRateLimited || !la.retryable {
		t.Fatalf("lastAttempt=%+v, want rateLimited retryable", la)
	}
	// The rate_limited end carries meta.retryable so the UI offers the same
	// "retry now" action while the backoff waits.
	if !ch.hasStopReasonWithRetryable(string(StopReasonRateLimited), true) {
		t.Fatal("reason.end(rate_limited) must carry meta.retryable=true")
	}

	// 429 no longer writes the transcript: the retry keeps the prompt prefix.
	if transcriptHasText(w.transcript.Render(), "429") {
		t.Fatal("429 must not be recorded in the transcript")
	}

	// A stale timer id is dropped without touching state.
	baseline := len(w.transcript.Render())
	ch.in <- event.New(event.TypeWorkerRetry, "timer", map[string]any{
		"retry_source": "rate_limit_timer", "timer_id": "niq_rl_stale",
	})
	time.Sleep(50 * time.Millisecond)
	w.mu.Lock()
	if w.rateLimit.retry.id != timerID || !w.rateLimit.waiting() {
		w.mu.Unlock()
		t.Fatal("a stale timer id must not consume the armed wait")
	}
	w.mu.Unlock()
	if n := len(w.transcript.Render()); n != baseline {
		t.Fatalf("stale retry must not write the transcript, got %d messages, want %d", n, baseline)
	}

	// The matching timer delivers worker.retry (not a worker.input): no
	// transcript write, straight into the retry round.
	ch.in <- event.New(event.TypeWorkerRetry, "timer", map[string]any{
		"retry_source": "rate_limit_timer", "timer_id": timerID,
	})

	// The retry succeeds and the round completes.
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf("reason.response")) == 1
	}, "retried round succeeds")

	if transcriptHasText(w.transcript.Render(), "429") {
		t.Fatal("the retried prompt must not gain a 429 note")
	}
	if n := len(w.transcript.Render()); n != baseline+1 {
		t.Fatalf("transcript has %d messages, want %d (answer only; retry writes nothing)", n, baseline+1)
	}

	w.mu.Lock()
	attempts = w.rateLimit.attempts
	la = w.lastAttempt
	w.mu.Unlock()
	if attempts != 0 {
		t.Fatalf("rate-limit state must reset after success, got %d", attempts)
	}
	if la.outcome != attemptSucceeded {
		t.Fatalf("lastAttempt=%+v, want succeeded", la)
	}
}

// endHasRetryable reports whether a reason.end(error) event carries the given
// meta.retryable value.
func endHasRetryable(m *testChannel, want bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type != TypeReasonEnd {
			continue
		}
		if sr, _ := e.Payload["stop_reason"].(string); sr != string(StopReasonError) {
			continue
		}
		meta, _ := e.Payload["meta"].(map[string]any)
		if v, ok := meta["retryable"].(bool); ok && v == want {
			return true
		}
	}
	return false
}

// hasStopReasonWithRetryable reports whether a reason.end with stopReason
// carries the given meta.retryable value.
func (m *testChannel) hasStopReasonWithRetryable(stopReason string, want bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type != TypeReasonEnd {
			continue
		}
		if sr, _ := e.Payload["stop_reason"].(string); sr != stopReason {
			continue
		}
		meta, _ := e.Payload["meta"].(map[string]any)
		if v, ok := meta["retryable"].(bool); ok && v == want {
			return true
		}
	}
	return false
}

// hasStopReason reports whether any broadcast reason.end carries stopReason.
func (m *testChannel) hasStopReason(stopReason string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type == "reason.end" {
			if sr, _ := e.Payload["stop_reason"].(string); sr == stopReason {
				return true
			}
		}
	}
	return false
}

// transcriptHasText reports whether any message block in msgs contains sub.
func transcriptHasText(msgs []llm.Message, sub string) bool {
	for _, m := range msgs {
		for _, b := range m.Content {
			if strings.Contains(b.Text, sub) {
				return true
			}
		}
	}
	return false
}

// announceElapse configures the timer worker id used by the rate-limit backoff.
func announceElapse(w *BaseReasonWorker, id string) {
	w.timerWorkerID = id
}

// TestLastAttemptSurvivesSnapshot verifies the failure fact (and the 429 retry
// timer state) survives a snapshot/restore: a retryable failure stays
// retryable after a restart, the armed rate-limit timer still matches, and a
// mid-round in_progress attempt restores as interrupted.
func TestLastAttemptSurvivesSnapshot(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.mu.Lock()
	w.lastAttempt = lastAttempt{outcome: attemptFailed, retryable: true}
	w.rateLimit = rateLimitState{attempts: 2, retry: timerTicket{id: "niq_rl_1_2", provider: "timer"}}
	w.mu.Unlock()

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	fresh.mu.Lock()
	la := fresh.lastAttempt
	attempts := fresh.rateLimit.attempts
	timerID := fresh.rateLimit.retry.id
	timerProvider := fresh.rateLimit.retry.provider
	waiting := fresh.rateLimit.waiting()
	remaining := fresh.rateLimit.remaining()
	canRetry := fresh.canRetryLocked()
	fresh.mu.Unlock()

	if la.outcome != attemptFailed || !la.retryable {
		t.Fatalf("restored lastAttempt = %+v, want failed retryable", la)
	}
	if !canRetry {
		t.Fatal("a restored retryable failure must admit worker.retry")
	}
	if attempts != 2 || timerID != "niq_rl_1_2" || timerProvider != "timer" || !waiting || remaining != maxRateLimitRetries-2 {
		t.Fatalf("restored rate-limit state = attempts:%d timer:%q provider:%q waiting:%v remaining:%d", attempts, timerID, timerProvider, waiting, remaining)
	}

	// A snapshot taken mid-round records in_progress; a restarted worker has
	// no such round, so restore normalizes it to interrupted (not retryable).
	w2 := newTestWorker(&staticProvider{}, nil)
	w2.mu.Lock()
	w2.lastAttempt = lastAttempt{outcome: attemptInProgress}
	w2.mu.Unlock()
	blob, err = w2.Snapshot()
	if err != nil {
		t.Fatalf("snapshot 2: %v", err)
	}
	fresh2 := newTestWorker(&staticProvider{}, nil)
	if err := fresh2.Restore(blob); err != nil {
		t.Fatalf("restore 2: %v", err)
	}
	fresh2.mu.Lock()
	la2 := fresh2.lastAttempt
	canRetry2 := fresh2.canRetryLocked()
	fresh2.mu.Unlock()
	if la2.outcome != attemptInterrupted || la2.retryable {
		t.Fatalf("in_progress restored as %+v, want interrupted (not retryable)", la2)
	}
	if canRetry2 {
		t.Fatal("a restarted mid-round attempt must not admit a retry")
	}
}

// streamAbortOnceProvider aborts the first stream with a generic error (no
// tokens emitted) and answers successfully on later calls.
type streamAbortOnceProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *streamAbortOnceProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	es := llm.NewEventStream()
	if n == 1 {
		es.Abort(fmt.Errorf("connection reset"))
		return es, nil
	}
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}

func (p *streamAbortOnceProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *streamAbortOnceProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

// TestRetryableFailureAndRetry verifies the core retry contract: a retryable
// terminal failure records lastAttempt=failed{retryable:true}, advertises
// meta.retryable on the error response and writes nothing to the transcript;
// worker.retry (user source) then re-runs the same transcript and succeeds;
// after a success worker.retry is a no-op.
func TestRetryableFailureAndRetry(t *testing.T) {
	w, ch, _ := startBaseWorker(t, &streamAbortOnceProvider{})

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 1
	}, "error response")

	resp := ch.eventsOf(TypeReasonResponse)[0]
	if stop, _ := resp.Payload["stop_reason"].(string); stop != "error" {
		t.Fatalf("stop_reason = %q, want error", stop)
	}
	meta, _ := resp.Payload["meta"].(map[string]any)
	if meta["retryable"] != true {
		t.Fatalf("error meta = %v, want retryable=true", meta)
	}
	if !endHasRetryable(ch, true) {
		t.Fatal("reason.end(error) must carry meta.retryable=true")
	}
	w.mu.Lock()
	la := w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptFailed || !la.retryable {
		t.Fatalf("lastAttempt = %+v, want failed retryable", la)
	}
	if transcriptHasText(w.transcript.Render(), "connection reset") {
		t.Fatal("failure must not write the error into the transcript")
	}
	for _, m := range w.transcript.Render() {
		if m.Role == llm.RoleAssistant {
			t.Fatal("a failed round must not leave an assistant message")
		}
	}

	// A user retry has no timer id and no retry_source: it is admitted because
	// the last attempt was a retryable failure and nothing else is queued.
	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 2
	}, "retried round succeeds")

	resp2 := ch.eventsOf(TypeReasonResponse)[1]
	if stop, _ := resp2.Payload["stop_reason"].(string); stop != "stop" {
		t.Fatalf("retried stop_reason = %q, want stop", stop)
	}
	w.mu.Lock()
	la = w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptSucceeded {
		t.Fatalf("lastAttempt = %+v, want succeeded", la)
	}

	// After a success the retry admission is closed: worker.retry is a no-op.
	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	time.Sleep(80 * time.Millisecond)
	if got := len(ch.eventsOf(TypeReasonResponse)); got != 2 {
		t.Fatalf("retry after success must be a no-op: responses=%d, want 2", got)
	}
}

// authFailProvider always fails with a permanent classification error.
type authFailProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *authFailProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return nil, &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "invalid api key"}
}

func (p *authFailProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "invalid api key"}
}

func (p *authFailProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

// TestPermanentFailureIsNotRetryable verifies a classification-permanent
// failure (auth) records retryable=false, advertises it on the response and is
// not admitted by worker.retry; a new input still starts a fresh round.
func TestPermanentFailureIsNotRetryable(t *testing.T) {
	prov := &authFailProvider{}
	w, ch, _ := startBaseWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 1
	}, "error response")

	resp := ch.eventsOf(TypeReasonResponse)[0]
	meta, _ := resp.Payload["meta"].(map[string]any)
	if meta["retryable"] != false {
		t.Fatalf("error meta = %v, want retryable=false", meta)
	}
	if !endHasRetryable(ch, false) {
		t.Fatal("reason.end(error) must carry meta.retryable=false")
	}
	w.mu.Lock()
	la := w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptFailed || la.retryable {
		t.Fatalf("lastAttempt = %+v, want failed non-retryable", la)
	}

	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	time.Sleep(80 * time.Millisecond)
	prov.mu.Lock()
	calls := prov.calls
	prov.mu.Unlock()
	if calls != 1 {
		t.Fatalf("provider calls = %d after refused retry, want 1", calls)
	}

	// New input is still the normal way forward.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "try again"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 2
	}, "fresh round after new input")
}

// TestCanceledOpenSkipsProvider verifies a round whose context is already
// canceled when it opens (the abort/interrupt window that used to leak a
// request) closes as interrupted without ever calling the provider.
func TestCanceledOpenSkipsProvider(t *testing.T) {
	ch := newTestChannel()
	prov := &authFailProvider{}
	w := newTestWorker(prov, ch)
	w.mu.Lock()
	w.currentTraceID = "tr-abort"
	w.interruptReason = requesttracker.PreemptCauseAbort
	w.isReasoning = true
	w.mu.Unlock()

	reasonCtx, cancelReason := context.WithCancel(context.Background())
	cancelReason() // an abort already canceled the round's context
	w.reason(context.Background(), reasonCtx, cancelReason)

	prov.mu.Lock()
	calls := prov.calls
	prov.mu.Unlock()
	if calls != 0 {
		t.Fatalf("provider calls = %d, want 0 for a round canceled before sending", calls)
	}
	if len(ch.eventsOf(TypeReasonInterrupted)) != 1 {
		t.Fatalf("reason.interrupted events = %d, want 1", len(ch.eventsOf(TypeReasonInterrupted)))
	}
	if !ch.hasStopReason(string(StopReasonInterrupted)) {
		t.Fatal("expected reason.end interrupted")
	}
	w.mu.Lock()
	la := w.lastAttempt
	reasoning := w.isReasoning
	w.mu.Unlock()
	if reasoning {
		t.Fatal("a canceled round must release the reasoning gate")
	}
	if la.outcome != attemptInterrupted {
		t.Fatalf("lastAttempt = %+v, want interrupted", la)
	}
}

// TestUserRetrySkipsRateLimitWait verifies a user worker.retry during a 429
// backoff cancels the armed timer, leaves the waiting state, keeps the spent
// attempts budget and enqueues a round.
func TestUserRetrySkipsRateLimitWait(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}
	if err := w.scheduleRateLimitBackoff("tr", cause); !errors.Is(err, errRateLimitBackoff) {
		t.Fatalf("schedule backoff: %v", err)
	}
	w.mu.Lock()
	// The round exit records the 429 outcome (endRoundLocked); simulate it so
	// the retry admission has its fact.
	w.setLastAttemptLocked(attemptRateLimited, true)
	timerID := w.rateLimit.retry.id
	w.handleRetry(event.New(event.TypeWorkerRetry, "webui", map[string]any{}))
	attempts := w.rateLimit.attempts
	waiting := w.rateLimit.waiting()
	remaining := w.rateLimit.remaining()
	newTimer := w.rateLimit.retry.id
	unhandled := w.unhandledCount
	w.mu.Unlock()

	if newTimer != "" || waiting || remaining != 0 {
		t.Fatalf("after user retry: timerID=%q waiting=%v remaining=%d, want cleared", newTimer, waiting, remaining)
	}
	if attempts != 1 {
		t.Fatalf("rateLimitAttempts=%d after user retry, want 1 (budget kept)", attempts)
	}
	if unhandled != 1 {
		t.Fatalf("unhandled=%d after user retry, want 1 (enqueued)", unhandled)
	}
	cancels := ch.eventsOf(event.TypeRequestCancel)
	if len(cancels) != 1 {
		t.Fatalf("request.cancel events = %d, want 1", len(cancels))
	}
	if got := cancels[0].Payload["timer_id"]; got != timerID {
		t.Fatalf("cancel timer_id = %v, want %q", got, timerID)
	}
}
