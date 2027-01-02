package reason

import (
	"context"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// TryReason asks the mechanism to schedule the next reasoning round after the
// worker has finished a context edit. The rewrite is model-unseen content, so
// it is queued as unhandled work; the gate decides when a round can start.
func (w *BaseReasonWorker) TryReason(ctx context.Context) {
	w.mu.Lock()
	w.enqueue()
	w.mu.Unlock()
	w.tryReason(ctx)
}

// tryReason is the decision gate. It is called after every process() in the
// watch loop, and at the end of every reason(). A round opens when there is
// unhandled work and nothing is still awaited; urgent work opens one even with
// tools Pending (prepareReasoning parks them). While a round is running the
// gate holds: arrivals are queued and re-evaluated when it ends.
func (w *BaseReasonWorker) tryReason(ctx context.Context) {
	var (
		roundCtx  context.Context
		cancel    context.CancelFunc
		attemptID string
	)
	w.mu.Lock()
	if !w.Restored() || ctx.Err() != nil || w.stopping {
		w.mu.Unlock()
		return
	}
	canStart := true
	if w.preloadStarted && !w.preloaded {
		canStart = false
	}
	if w.isReasoning {
		canStart = false
	}
	if canStart && !w.hasUnhandled() && !w.hasUrgent() {
		canStart = false
	}
	if canStart && !w.hasUrgent() && !w.requestTracker.Resolved() {
		canStart = false
	}
	if !canStart {
		w.refreshActivityLocked()
		w.mu.Unlock()
		return
	}

	w.isReasoning = true
	w.cancelRateLimitRetryTimerLocked()
	w.clearRateLimitWaitLocked()
	w.setLastAttemptLocked(attemptInProgress, false)
	roundCtx, cancel = context.WithCancel(ctx)
	w.cancelReason = cancel
	attemptID = w.beginAttemptLocked(outboundReason, cancel)
	w.roundAttemptID = attemptID
	w.refreshActivityLocked()
	w.mu.Unlock()

	w.prepareAndLaunchReason(ctx, roundCtx, cancel, attemptID)
}

// prepareAndLaunchReason performs all stateful preparation in the serial
// process context and then launches the I/O-only reasoning executor. Its
// result returns through self-inbound and is applied by handleReasonCompleted.
func (w *BaseReasonWorker) prepareAndLaunchReason(ctx context.Context, roundCtx context.Context, cancel context.CancelFunc, attemptID string) {
	if roundCtx.Err() != nil {
		cancel()
		w.finishCanceledBeforeStart(ctx, w.CurrentTraceID())
		return
	}
	traceID, req := w.prepareReasoning()
	if req == nil {
		cancel()
		return
	}
	if roundCtx.Err() != nil {
		cancel()
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}
	w.mu.Lock()
	if w.stopping || roundCtx.Err() != nil {
		w.mu.Unlock()
		cancel()
		return
	}
	w.tasks.Add(1)
	w.mu.Unlock()
	w.broadcastReasonStart(traceID)
	input := w.reasonTaskInput(req, traceID, attemptID)
	go func() {
		defer w.tasks.Done()
		res := executeReasonTask(roundCtx, input)
		cancel()
		w.submitInternal(input.submitCtx, coreworker.InternalEvent{
			Kind:         internalReasonCompleted,
			ActivationID: input.activationID,
			AttemptID:    attemptID,
			Correlation:  traceID,
			Payload:      res,
		})
	}()
}

// endRoundLocked closes the in-flight round. It is the single place that clears
// isReasoning and records the round's outcome in the lastAttempt fact, so a
// round has one lifecycle: opened by tryReason, closed by whichever terminal
// path the round took. wake decides whether the gate is re-evaluated
// immediately; a round that yielded to a mechanism (429 backoff, compaction)
// leaves the waking to that mechanism. Caller holds w.mu.
func (w *BaseReasonWorker) endRoundLocked(ctx context.Context, wake bool, outcome attemptOutcome, retryable bool) {
	w.setLastAttemptLocked(outcome, retryable)
	w.isReasoning = false
	w.endAttemptLocked(w.roundAttemptID)
	w.roundAttemptID = ""
	w.cancelReason = nil
	w.refreshActivityLocked()
	w.mu.Unlock()
	if wake {
		w.tryReason(ctx)
	}
}

// setLastAttemptLocked is the one writer of the lastAttempt fact. Its three
// call sites cover every transition: opening a round (in_progress via
// tryReason), closing a round (outcome via endRoundLocked), and an abort with
// no round in flight (interrupted via handleAbort). Caller holds w.mu.
func (w *BaseReasonWorker) setLastAttemptLocked(outcome attemptOutcome, retryable bool) {
	w.lastAttempt = lastAttempt{outcome: outcome, retryable: retryable}
}

// roundInsertAt returns the transcript position the in-flight round's output
// belongs at: the cursor its request was built from. nil means append — no
// anchor, or the transcript was rewritten since (compaction), where appending
// is the safe fallback. Caller holds w.mu.
func (w *BaseReasonWorker) roundInsertAt() *int {
	if !w.roundAnchor {
		return nil
	}
	n, gen := w.transcript.Mark()
	if gen != w.roundGen || w.roundCursor > n {
		return nil
	}
	at := w.roundCursor
	return &at
}

// reason is the synchronous compatibility entry for direct tests/embedded
// callers. Production tryReason uses prepareAndLaunchReason: stateful prep runs
// in process, executeReasonTask performs I/O only, and its result returns via
// mailbox self-inbound to processInternal. This helper runs the same task and
// feeds the result directly into processInternal on the calling goroutine.
func (w *BaseReasonWorker) reason(ctx context.Context, reasonCtx context.Context, cancel context.CancelFunc) {
	defer cancel()
	if reasonCtx.Err() != nil {
		w.mu.Lock()
		traceID := w.currentTraceID
		w.mu.Unlock()
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}
	traceID, req := w.prepareReasoning()
	if req == nil {
		return
	}
	if reasonCtx.Err() != nil {
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}
	w.broadcastReasonStart(traceID)
	w.mu.Lock()
	attemptID := w.roundAttemptID
	actID := w.activationID
	w.mu.Unlock()
	input := w.reasonTaskInput(req, traceID, attemptID)
	res := executeReasonTask(reasonCtx, input)
	w.processInternal(ctx, coreworker.InternalEvent{
		Kind:         internalReasonCompleted,
		ActivationID: actID,
		AttemptID:    attemptID,
		Correlation:  traceID,
		Payload:      res,
	})
}
