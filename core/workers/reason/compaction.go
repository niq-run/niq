// The compaction coordinator: one in-flight compaction per worker, its outcome
// handling, and the safety rails around a long off-transcript summarization.
//
// The rules it implements (see doc/design/reason_worker/side-compaction.md):
//
//   - At most one compaction runs at a time. A trigger that arrives while one
//     is running joins it; it never starts a second summary. The flight is
//     registered under w.mu in the same critical section that inspects it, so
//     the answer is deterministic even for several triggers in one round.
//   - The compaction never freezes the transcript: it forks a read-only view
//     (pinning the prefix), summarizes off-lock, then folds the summarized
//     prefix back in. Inputs, tool results and round outputs that arrive
//     meanwhile are preserved by the fold.
//   - A compaction is bounded: a timeout turns a hung summarizer into one
//     failed attempt (a permanently-live flight would keep the flight — and
//     therefore compaction — stuck forever), a recover turns a panic into one
//     failed attempt, and a failure streak blocks new flights for a backoff
//     window so a broken summarizer cannot drive a retry loop.
//   - The reason a compaction was requested travels with the request and comes
//     back in the outcome (notes/wake/fatal). The worker applies the outcome
//     without knowing why.
package reason

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// compactionTimeout bounds one summarization. It is also the longest a round
// that yielded to the compaction can wait. A hung provider call would otherwise
// leave the worker unable to compact for the rest of its life.
//
// A var so a test can shorten it; nothing in production writes it.
var compactionTimeout = 3 * time.Minute

// maxCompactionFailures is the consecutive-failure streak that starts blocking
// new flights; compactionBackoff is the window for each failure in the streak.
const maxCompactionFailures = 3

var compactionBackoff = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}

// compaction is one in-flight compaction: the request it serves and the
// transcript fork it will fold.
type compaction struct {
	req       compactionRequest
	fork      transcript.Fork
	attemptID string
}

// beginCompactionLocked starts a compaction unless one is already running or
// the failure backoff is in effect. It reports which of the two happened; the
// caller words its ack/note accordingly. Caller holds w.mu.
func (w *BaseReasonWorker) beginCompactionLocked(req compactionRequest) (started, refused bool) {
	if w.compaction != nil {
		return false, false
	}
	if w.compactionFailures >= maxCompactionFailures && time.Now().Before(w.compactionCooldown) {
		return false, true
	}
	writeAt := -1
	if w.isReasoning && w.roundAnchor {
		writeAt = w.roundCursor
	}
	parent := w.runCtx
	if parent == nil {
		parent = context.Background()
	}
	taskCtx, cancel := context.WithTimeout(parent, compactionTimeout)
	attemptID := w.beginAttemptLocked(outboundCompaction, cancel)
	c := &compaction{req: req, fork: w.transcript.Fork(writeAt), attemptID: attemptID}
	task := w.newCompactionTaskLocked(c)
	w.compaction = c
	actID := w.activationID
	go w.runCompactionTask(taskCtx, parent, actID, attemptID, task)
	return true, false
}

// runCompactionTask executes one summarization flight and returns its result
// through self-inbound. It never mutates worker state.
func (w *BaseReasonWorker) runCompactionTask(taskCtx context.Context, submitCtx context.Context, actID uint64, attemptID string, task compactionTask) {
	res := executeCompactionTaskSafe(taskCtx, task)
	w.submitInternal(submitCtx, coreworker.InternalEvent{
		Kind:         internalCompactionCompleted,
		ActivationID: actID,
		AttemptID:    attemptID,
		Correlation:  task.traceID,
		Payload:      res,
	})
}

func executeCompactionTaskSafe(ctx context.Context, task compactionTask) (res compactionTaskResult) {
	defer func() {
		if r := recover(); r != nil {
			res = compactionTaskResult{err: fmt.Errorf("compaction panicked: %v", r)}
		}
	}()
	return executeCompactionTask(ctx, task)
}

// finishCompaction records the outcome: apply the notes, retire the flight,
// update the failure ledger, and wake the worker when the outcome asks for it.
func (w *BaseReasonWorker) finishCompaction(c *compaction, out compactionOutcome) {
	w.mu.Lock()
	wakeCtx, wake := w.finishCompactionStateLocked(c, out)
	w.mu.Unlock()
	w.afterCompaction(c, out, wakeCtx, wake)
}

// completeCompaction applies a summarizer result on the process internal branch.
func (w *BaseReasonWorker) completeCompaction(ctx context.Context, attemptID string, res compactionTaskResult) {
	w.mu.Lock()
	c := w.compaction
	if c == nil || c.attemptID != attemptID {
		w.mu.Unlock()
		return
	}
	out := w.applyCompactionTaskResultLocked(c, res)
	wakeCtx, wake := w.finishCompactionStateLocked(c, out)
	w.mu.Unlock()
	w.afterCompaction(c, out, wakeCtx, wake)
}

func (w *BaseReasonWorker) finishCompactionStateLocked(c *compaction, out compactionOutcome) (context.Context, bool) {
	if c.attemptID != "" {
		w.endAttemptLocked(c.attemptID)
	}
	if w.compaction == c {
		w.compaction = nil
	}
	for _, n := range out.notes {
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: n}},
		}}})
	}
	switch {
	case out.applied:
		w.compactionGen++
		w.compactionFailures = 0
		w.compactionCooldown = time.Time{}
	case out.failed:
		w.compactionFailures++
		w.compactionCooldown = time.Now().Add(compactionBackoffFor(w.compactionFailures))
		log.Printf("[reason %s] compaction failed (%d consecutive); new flights blocked for %s",
			w.ID(), w.compactionFailures, compactionBackoffFor(w.compactionFailures))
	}
	wakeCtx := w.contextOrBackground()
	wake := out.wake && !w.suppressWake && wakeCtx.Err() == nil
	if wake {
		w.enqueue()
	}
	w.refreshActivityLocked()
	return wakeCtx, wake
}

func (w *BaseReasonWorker) afterCompaction(c *compaction, out compactionOutcome, wakeCtx context.Context, wake bool) {
	if c.req.callID == "" {
		w.broadcastCompactionOutcome(c.req, out)
	}
	if out.fatal != "" {
		w.broadcastFatal(c.req.traceID, out.fatal)
	}
	if wake {
		w.tryReason(wakeCtx)
	}
}

// ackCompactionLocked answers a model-invoked context_compress call in place:
// the call is settled and its placeholder filled with the acknowledgement, so
// the transcript shows a paired tool result and the model sees it on its next
// round. It deliberately does NOT schedule a round — the acknowledgement is
// not new work; the completion note wakes the worker.
//
// The reply is still echoed on the bus for audit and for consumers that render
// tool cards; it lands on a request id the tracker no longer holds, so the
// ordinary tool-result path ignores it.
func (w *BaseReasonWorker) ackCompactionLocked(callID, text, traceID string) {
	if callID == "" {
		return
	}
	if tr := w.requestTracker.Settle(callID); tr != nil {
		w.transcript.Apply(transcript.ToolResultPatch{
			CallID:   callID,
			Name:     tr.Name,
			Content:  []llm.ContentBlock{{Type: llm.ContentText, Text: text}},
			Duration: tr.Elapsed(),
		})
	}
	w.ReplyCompleted(w.ID(), callID, text, traceID)
}

// broadcastCompactionOutcome publishes an auto compaction's result in the
// existing request.completed/request.failed shape (no request id: it is a
// notification, not a reply). reason/applied/cut/kept let a consumer explain
// what happened without parsing the transcript.
func (w *BaseReasonWorker) broadcastCompactionOutcome(req compactionRequest, out compactionOutcome) {
	typ := event.TypeRequestCompleted
	if out.failed {
		typ = event.TypeRequestFailed
	}
	payload := map[string]any{
		"reason":  string(req.reason),
		"applied": out.applied,
		"cut":     out.cut,
		"kept":    out.kept,
	}
	if out.projectionLevel != "" {
		payload["projection_level"] = out.projectionLevel
		payload["prompt_tokens"] = out.promptTokens
	}
	if out.failed {
		payload["error"] = out.errText
	}
	if out.fatal != "" {
		payload["fatal"] = out.fatal
	}
	evt := event.New(typ, w.ID(), payload)
	evt.TraceID = req.traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
}

// broadcastFatal reports a terminal failure ("the context cannot be made to
// fit") in the ordinary round shape — reason.start, an error response, then
// reason.end — so existing consumers render it without a new event type. It is
// the same shape the pre-flight "cannot shrink" branch already uses.
func (w *BaseReasonWorker) broadcastFatal(traceID, text string) {
	w.broadcastReasonStart(traceID)
	evt := event.New(TypeReasonResponse, w.ID(), map[string]any{
		"content":     []any{"Error: " + text},
		"stop_reason": "error",
	})
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
	w.broadcastReasonEnd(traceID, StopReasonError, nil)
}

// compactionBackoffFor returns the cooldown after the given consecutive
// failure count (capped at the last, longest window).
func compactionBackoffFor(failures int) time.Duration {
	if failures <= 0 {
		return 0
	}
	if failures > len(compactionBackoff) {
		failures = len(compactionBackoff)
	}
	return compactionBackoff[failures-1]
}

// contextOrBackground is the run context, or Background for a worker that was
// never started.
func (w *BaseReasonWorker) contextOrBackground() context.Context {
	if w.runCtx != nil {
		return w.runCtx
	}
	return context.Background()
}
