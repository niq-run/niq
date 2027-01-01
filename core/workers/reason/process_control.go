package reason

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// handleAbort cancels the current LLM call, parks all pending tools (so late
// results can still be contextualized), best-effort recalls them, and records
// the abort in the transcript. The unhandled queue is cleared so no new round
// starts until a new input arrives; the abort note itself is not queued (it is
// a control fact, not work the model must act on).
func (w *BaseReasonWorker) handleAbort(_ event.Event) {
	w.interruptReason = requesttracker.PreemptCauseAbort
	// An abort parks the worker until new input. A compaction that completes
	// afterwards must not start a round on its own; the note still lands, so the
	// transcript explains what happened.
	w.suppressWake = true

	// Broadcast reason end
	hadReasoning := w.cancelReason != nil
	if !hadReasoning {
		// No reasoning round is in flight to publish the interrupt lifecycle, so
		// the abort itself records the attempt fact (an in-flight round writes
		// interrupted when it exits via endRoundLocked).
		w.setLastAttemptLocked(attemptInterrupted, false)
		w.broadcastReasonEnd(w.currentTraceID, StopReasonAborted, nil)
	}

	// Cancel current running reason
	if w.cancelReason != nil {
		w.cancelReason()
		w.cancelReason = nil
	}

	// Park and recall tool calls
	tcs := w.parkPending(requesttracker.PreemptCauseAbort)
	w.recallToolCalls(tcs)

	// Record the abort in the working transcript so the LLM
	// knows what happened when the next round starts.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: fmt.Sprintf("[system] reasoning was aborted. %d tool call(s) parked.", len(tcs))}},
	}}})

	w.clearUnhandled()
	w.cancelRateLimitRetryTimerLocked()
	w.rateLimit = rateLimitState{}
	w.immediateReasoningCause = ""
}

// handleRetry serves worker.retry: a control request to run the same
// transcript again, either from a client/peer (retry_source absent or "user")
// or from the timer armed for a 429 backoff (retry_source="rate_limit_timer",
// carrying the timer_id it was scheduled under). It never writes the
// transcript: the source branch validates the request, the derived admission
// (canRetryLocked) decides whether there is still a failed attempt to retry,
// and then enqueue() lets the watch loop's gate open the round.
func (w *BaseReasonWorker) handleRetry(evt event.Event) {
	source, _ := evt.Payload["retry_source"].(string)

	switch source {
	case "", "user":
		// A user/UI retry needs no id check. If a rate-limit retry timer is
		// still armed, cancel it; leave the waiting state but keep the spent
		// attempts budget (the next 429 is attempt N+1).
		w.cancelRateLimitRetryTimerLocked()
		w.clearRateLimitWaitLocked()
	case "rate_limit_timer":
		// The timer source must match the one currently armed; anything else
		// (cancelled late, replaced by a newer 429, stale) is dropped without
		// touching any field.
		timerID, _ := evt.Payload["timer_id"].(string)
		if timerID == "" || timerID != w.rateLimit.retry.id {
			log.Printf("[reason %s] worker.retry ignored: timer_id %q does not match %q",
				w.ID(), timerID, w.rateLimit.retry.id)
			return
		}
		w.clearRateLimitWaitLocked() // consumed
	default:
		log.Printf("[reason %s] worker.retry ignored: unknown retry_source %q", w.ID(), source)
		return
	}

	if !w.canRetryLocked() {
		return
	}
	w.enqueue()
}

// handleTimeout processes a timer.timeout event (from timeout).
// Records a system message and schedules a fresh reasoning round.
// Stale timers (cancelled or prior batch) are silently discarded.
func (w *BaseReasonWorker) handleTimeout(evt event.Event) {
	timerID, _ := evt.Payload[timerIDField].(string)

	// Only the current round's timer is meaningful; an orphaned timer from a
	// prior round (whose call_id no longer matches) is silently discarded.
	if w.activeTimeout.armed() && timerID == w.activeTimeout.id {
		w.captureTraceID(evt)
		msg := llm.Message{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "[system] tool call timeout"}},
		}
		w.appendInput([]llm.Message{msg}, requesttracker.PreemptCauseTimeout)
	}
}

// cancelTimeout cancels the current round's active timeout timer by sending a
// request.cancel event to the worker that set it. Called when all tools have
// resolved — the timeout is no longer needed.
func (w *BaseReasonWorker) cancelTimeout() {
	if !w.activeTimeout.armed() {
		return
	}
	// Cancel goes to the worker that set the active timeout (captured in the
	// ticket at set time) — not re-looked-up, so it is correct even with
	// multiple providers.
	if w.activeTimeout.provider == "" {
		return
	}
	timerID := w.activeTimeout.id
	evt := event.New(event.TypeRequestCancel, w.ID(), map[string]any{
		timerIDField: timerID,
	})
	evt.RequestId = timerID + "-cancel"
	// A round watchdog's arm is mechanism bookkeeping (see armRoundWatchdog), so
	// its cancellation is too: delivered live, not persisted. A model-armed timer's
	// cancellation stays durable alongside its arm.
	evt.Transient = strings.HasPrefix(timerID, watchdogCallIDPrefix)
	_ = w.Channel.Send(context.Background(), evt, w.activeTimeout.provider)

	w.activeTimeout = timerTicket{}
}
