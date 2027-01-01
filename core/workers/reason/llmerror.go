// LLM error handling policy: each structured error type is answered with a
// specific recovery action instead of a blind retry.
//
//	context overflow (ErrorContextLength) → request a compression
//	rate limit (ErrorRateLimit)          → schedule a retry timer (backoff)
//	auth / bad request (4xx permanent)   → fail the round (not retryable)
//	everything else                      → retry with backoff
//
// The policy dispatcher is decideLLMError, called from openStream's retry
// loop. Both recovery actions are event-driven through the bus
// (context.compress for compression, a timer delivering worker.retry for rate
// limits) so they stay auditable and never block the reason goroutine with a
// synchronous sleep.
//
// Failures are kept as a scheduling fact (lastAttempt), never written into
// the transcript: the retried request is byte-identical to the failed attempt.
// The gate (tryReason) never reads the fact; it is consulted only by the
// worker.retry admission (canRetryLocked).
package reason

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// attemptOutcome records how the most recent reasoning attempt against the
// current transcript state ended. It is a scheduling fact, not a mode: no
// handler branches on it except the retry admission.
type attemptOutcome string

const (
	attemptNone        attemptOutcome = ""
	attemptInProgress  attemptOutcome = "in_progress"
	attemptSucceeded   attemptOutcome = "succeeded"
	attemptFailed      attemptOutcome = "failed"
	attemptRateLimited attemptOutcome = "rate_limited"
	attemptCompacting  attemptOutcome = "compacting"
	attemptInterrupted attemptOutcome = "interrupted"
)

// lastAttempt is the fact "what happened to the most recent completed round".
// retryable only carries meaning for attemptFailed: it is the terminal
// error's classification (auth failed / bad request / unshrinkable window are
// permanent; transient 5xx, timeouts, network and unclassified errors, and an
// exhausted 429 budget, are retryable).
type lastAttempt struct {
	outcome   attemptOutcome
	retryable bool
}

// decideLLMError classifies a failed LLM call and returns whether to retry it
// (with backoff) or to surface err as terminal. It may schedule recovery work
// as a side effect: a compression request for context overflows, or a
// timer-based backoff for rate limits.
func (w *BaseReasonWorker) decideLLMError(reasonCtx context.Context, traceID string, callErr error) (retry bool, err error) {
	var llmErr *llm.LLMError
	if !errors.As(callErr, &llmErr) {
		// Unclassified: not enough to judge, treat as transient.
		return true, callErr
	}

	switch llmErr.Type {
	case llm.ErrorContextLength:
		// Context is over the hard limit: retrying cannot help. Ask the
		// worker to compress via the convention event (single auditable
		// path), and end the round quietly: this round yields to the
		// compaction, which wakes the worker when it finishes. A new round
		// now would only overflow again and burn another provider call.
		w.invokeContextCompress(reasonCtx, ReasonOverflow)
		return false, errCompactionDeferred
	case llm.ErrorRateLimit:
		// Decide here, at 429 detection time, whether more retries remain: if
		// the budget is exhausted no timer is scheduled and the round fails;
		// otherwise a timer delivers a worker.retry later (see below).
		return false, w.scheduleRateLimitBackoff(traceID, callErr)
	case llm.ErrorAuthFailed, llm.ErrorBadRequest:
		// Permanent: a retry cannot change the outcome.
		return false, callErr
	default:
		// Timeouts, provider-side blips and other transient LLM errors all
		// deserve a few backoff attempts.
		return true, callErr
	}
}

// retryableFailure reports whether a terminal failure is worth offering a
// retry for: permanent classification errors are not; transient errors,
// exhausted retry budgets and unclassified errors are.
func retryableFailure(err error) bool {
	var llmErr *llm.LLMError
	if !errors.As(err, &llmErr) {
		return true
	}
	switch llmErr.Type {
	case llm.ErrorAuthFailed, llm.ErrorBadRequest, llm.ErrorContextLength:
		return false
	default:
		return true
	}
}

// ---------------------------------------------------------------------------
// Rate-limit (HTTP 429) backoff
// ---------------------------------------------------------------------------

const (
	// maxRateLimitRetries is how many times a 429 is re-attempted via a
	// scheduled retry timer before the round gives up.
	maxRateLimitRetries = 5
	// rateLimitBackoffDuration is the delay before each retry.
	rateLimitBackoffDuration = time.Minute
)

// errRateLimitBackoff ends the current round quietly: a retry timer has
// been scheduled, and reasoning resumes when it fires worker.retry.
var errRateLimitBackoff = fmt.Errorf("rate limit: backoff scheduled")

// errCompactionDeferred ends the current round quietly: the request overflowed
// the model window and a compaction is now running. This round yields to it —
// the compaction's completion wakes the worker, so no round is scheduled here
// (a new one would only overflow again on the same transcript).
var errCompactionDeferred = fmt.Errorf("context overflow: compaction in progress")

// scheduleRateLimitBackoff records one more 429. Nothing is written to the
// transcript (the retried request keeps the same prompt prefix). If the retry
// budget remains, a timer is armed to deliver worker.retry with
// retry_source=rate_limit_timer and recorded in rateLimit.retry (id + owning
// provider); errRateLimitBackoff is returned so the round pauses and its exit
// records lastAttempt=rate_limited. If the budget is exhausted, no timer is
// scheduled and the original error is returned so the round fails (as a
// retryable terminal failure).
// rateLimitRetryTimerPrefix marks the mechanism timer that wakes a worker
// after a 429 backoff. Like the watchdog prefix it is bookkeeping (the sidebar
// surfaces the dedicated rate-limit status instead), so timer observers filter
// it out rather than showing a scheduled-timer tag.
const rateLimitRetryTimerPrefix = "niq_rl_"

// IsRateLimitRetryTimerID reports whether id names the 429 retry backoff timer.
func IsRateLimitRetryTimerID(id string) bool {
	return strings.HasPrefix(id, rateLimitRetryTimerPrefix)
}

func (w *BaseReasonWorker) scheduleRateLimitBackoff(traceID string, callErr error) error {
	w.mu.Lock()
	w.rateLimit.attempts++
	attempt := w.rateLimit.attempts
	provider := w.timerWorkerID // captured at arm time, like activeTimeout
	exhausted := attempt > maxRateLimitRetries
	w.mu.Unlock()

	if exhausted {
		log.Printf("[reason %s] rate limit retries exhausted (%d), giving up", w.ID(), attempt)
		w.resetRateLimitBackoff()
		return callErr
	}

	log.Printf("[reason %s] rate limited (%d/%d), retrying in %s",
		w.ID(), attempt, maxRateLimitRetries, rateLimitBackoffDuration)
	// Ask the timer to deliver worker.retry after the backoff. The timer id
	// (callID) is both the handle to cancel it and the id the retry event
	// carries back, so a stale timer can be told apart from the current one.
	callID := fmt.Sprintf(rateLimitRetryTimerPrefix+"%d_%d", time.Now().UnixNano(), attempt)
	if !w.invokeRateLimitRetryTimer(provider, rateLimitBackoffDuration.Milliseconds(),
		fmt.Sprintf("API rate limit (HTTP 429) hit; retrying after %s, attempt %d/%d",
			rateLimitBackoffDuration, attempt, maxRateLimitRetries), callID, traceID) {
		// No timer could be scheduled: surface the error instead of pausing
		// forever with nothing to wake the worker.
		log.Printf("[reason %s] rate limit retry could not be scheduled; failing the round", w.ID())
		w.resetRateLimitBackoff()
		return callErr
	}
	w.mu.Lock()
	w.rateLimit.retry = timerTicket{id: callID, provider: provider}
	w.mu.Unlock()
	return errRateLimitBackoff
}

// resetRateLimitBackoff clears the rate-limit state after a successful call or
// when the budget is exhausted (or abort): the attempt counter starts over and
// no retry timer is pending.
func (w *BaseReasonWorker) resetRateLimitBackoff() {
	w.mu.Lock()
	w.rateLimit = rateLimitState{}
	w.mu.Unlock()
}

// clearRateLimitWaitLocked leaves the "waiting for the backoff timer" state
// without touching the consumed attempts budget: the worker is retrying now,
// so no timer is pending, but the budget stays spent (the next 429 is attempt
// N+1). Caller holds w.mu.
func (w *BaseReasonWorker) clearRateLimitWaitLocked() {
	w.rateLimit.retry = timerTicket{}
}

// cancelRateLimitRetryTimerLocked cancels the timer that would deliver the
// next 429 retry (if any) and forgets it. It cancels at the provider captured
// when the timer was armed (not the current config). Best-effort: a timer
// that already fired is rejected later by the id check in handleRetry. Caller
// holds w.mu.
func (w *BaseReasonWorker) cancelRateLimitRetryTimerLocked() {
	ticket := w.rateLimit.retry
	if !ticket.armed() {
		return
	}
	w.rateLimit.retry = timerTicket{}
	if ticket.provider == "" || w.Channel == nil {
		return
	}
	evt := event.New(event.TypeRequestCancel, w.ID(), map[string]any{
		timerIDField: ticket.id,
	})
	evt.RequestId = ticket.id + "-cancel"
	_ = w.Channel.Send(context.Background(), evt, ticket.provider)
}

// canRetryLocked is the derived admission for worker.retry: the last attempt
// must be a retryable failure (or a rate-limit backoff wait) and the worker
// must have nothing else queued or in flight. Caller holds w.mu.
func (w *BaseReasonWorker) canRetryLocked() bool {
	if w.isReasoning || w.unhandledCount > 0 || w.urgentCount > 0 {
		return false
	}
	switch w.lastAttempt.outcome {
	case attemptFailed:
		return w.lastAttempt.retryable
	case attemptRateLimited:
		return true
	default:
		return false
	}
}
