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
	"github.com/niq-run/niq/core/workers/reason/compactor"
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
	if w.stopping {
		return false, true
	}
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
	w.tasks.Add(1)
	go func() {
		defer w.tasks.Done()
		w.runCompactionTask(taskCtx, parent, actID, attemptID, task)
	}()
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
	if c == nil || c.attemptID != attemptID || !w.attemptActiveLocked(attemptID) {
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

// programDigestHint keeps the digest from becoming a second, stale copy of the
// worker's programs. Those live out of band, in the system prompt (instructions
// in full, playbooks by reference), so the summary should not reproduce them —
// except a change that so far exists only as a [system] note in the transcript:
// that note may not have reached the prompt yet (the fold happens only when a
// compression really rewrites the transcript), so its essentials must survive.
const programDigestHint = "\n\nThe worker's mounted programs live in the system prompt, supplied out of band: " +
	"do not reproduce their text in the summary. Exception: a program change recorded only " +
	"as a [system] note in the transcript may not have reached the system prompt yet — keep " +
	"the essentials of such a note (the rule it states), without copying long text verbatim."

// workspaceDigestHint mirrors programDigestHint for the workspace guides. They
// are rendered at the front of the transcript by the fold itself, so the
// summary must not carry a second copy; an attach still waiting at the tail is
// likewise re-rendered at the fold. A detach leaves no message, and the head
// re-render is the only place its removal appears.
const workspaceDigestHint = "\n\nThe worker's mounted workspaces are rendered at the front of the transcript " +
	"out of band: do not reproduce their guide messages in the summary. A workspace change recorded as a " +
	"[system] note may not have reached that head yet; keep only the fact of the change, not the guide text."

// compactionReason says why a compaction was requested. It travels WITH the
// compaction: in its request, out through its outcome's notes. It is never
// worker state — once a compaction is started, the worker does not care why,
// it only applies what the outcome says.
type compactionReason string

const (
	// ReasonModel: the model called the context_compress tool.
	ReasonModel compactionReason = "model"
	// ReasonBudget: a completed round reported usage at or above the hard line.
	ReasonBudget compactionReason = "budget"
	// ReasonPreflight: the request about to be sent does not fit the window.
	ReasonPreflight compactionReason = "preflight"
	// ReasonOverflow: the provider rejected the request with ErrorContextLength.
	ReasonOverflow compactionReason = "overflow"
	// ReasonManual: a human/UI command asked the worker to compact.
	ReasonManual compactionReason = "manual"
)

// compactionRequest is one ask to shrink the transcript.
type compactionRequest struct {
	reason    compactionReason
	directive string
	traceID   string
	// callID is the model's tool-call id when the model asked (ReasonModel);
	// empty for a system-triggered compaction (no tool pair exists).
	callID string
}

// compactionOutcome is what one compaction did and what should happen next.
// The compaction itself decides all of it — the worker applies the notes and
// obeys wake/fatal without knowing the reason.
type compactionOutcome struct {
	applied bool
	failed  bool
	cut     int
	kept    int
	// notes are [system] lines appended to the transcript, already worded for
	// the reason that requested the compaction.
	notes []string
	// wake asks for a reasoning round after the notes are applied: the
	// transcript changed (or the model asked and must learn the outcome).
	wake bool
	// fatal is a terminal, user-visible failure: the request cannot be made to
	// fit and nothing else will retry it.
	fatal string
	// errText carries the failure text for the observation event.
	errText string
	// projectionLevel / promptTokens record which rung of the projection ladder
	// the summarizer prompt was built at and its estimated size — for logs and
	// the observation event.
	projectionLevel string
	promptTokens    int
}

// ── notes ──
//
// They are the only in-context record of an auto compaction (there is no tool
// pair to carry the outcome), and the notification the model is promised by the
// "started" ack on the model-invoked path.

const compactionStartedNote = "[system] context compaction started: older history is being summarized in the " +
	"background. Work continues meanwhile; a [system] note will report the outcome."

const compactionStartedAck = "[system] context compaction started: older history is being summarized in the " +
	"background. You do not need to wait — continue with other work or handle new events; a [system] note " +
	"will report the outcome when it completes."

const compactionAlreadyAck = "[system] a context compaction is already running; this call was not started. " +
	"The running compaction's [system] note will report the outcome."

const compactionJoinedNote = "[system] a context compaction is already running; this request was joined to it " +
	"and will be covered when it completes."

const compactionUnavailableAck = "[system] context compaction is unavailable: recent attempts failed. " +
	"This call was not started; continue without compaction, or report the failure."

const autoCompressDoneNote = "[system] context compaction completed: %d older messages were folded into a " +
	"digest; the %d most recent messages were kept. Continue the task with the recent context."

func compactionSkippedNote(usedTokens, tailTokens int) string {
	return fmt.Sprintf("[system] context compaction was skipped: the transcript is ~%d tokens, within the "+
		"%d-token tail budget, so nothing was folded.", usedTokens, tailTokens)
}

const compactionStaleNote = "[system] a context compaction finished but its result was discarded: the " +
	"transcript had been rewritten in the meantime."

func compactionFailedNote(err error) string {
	return fmt.Sprintf("[system] context compaction failed: %v. The transcript is unchanged.", err)
}

func compactionFatalNote(contextWindow, usedTokens, tailTokens int) string {
	if contextWindow <= 0 {
		return fmt.Sprintf("the context cannot be shrunk enough to fit: the transcript is ~%d tokens and the "+
			"retained tail budget is %d, so compression has nothing left to fold",
			usedTokens, tailTokens)
	}
	return fmt.Sprintf("the context cannot be shrunk enough to fit the selected model's %d-token window: the "+
		"transcript is ~%d tokens and the retained tail budget is %d, so compression has nothing left to "+
		"fold; switch to a model with a larger context window (or lower tail_tokens)",
		contextWindow, usedTokens, tailTokens)
}

// Algorithm aliases live in the compactor subpackage; these root aliases keep
// worker-facing compaction code and tests concise.
const FallbackCompactDirective = compactor.FallbackCompactDirective
const digestPrefix = compactor.DigestPrefix
const compactionSummarizerPreamble = compactor.SummarizerPreamble

var compactionProjectionLadder = compactor.ProjectionLadder

func (w *BaseReasonWorker) compactionPromptBudgetTokens() int {
	return compactor.PromptBudget(w.contextWindow, w.budgetHard)
}

func compactionPromptTokens(systemPrompt, userPrompt string) int {
	return compactor.PromptTokens(systemPrompt, userPrompt)
}

func summarize(ctx context.Context, prov llm.LLMProvider, meta *llm.RequestMeta, projection, directive, previousDigest string) (string, error) {
	return compactor.Summarize(ctx, prov, meta, projection, directive, previousDigest)
}

func projectTranscript(msgs []llm.Message, level compactor.Profile) string {
	return compactor.ProjectTranscript(msgs, level)
}

func digestMessage(digest string) llm.Message { return compactor.DigestMessage(digest) }
func digestHeadIndex(msgs []llm.Message) int  { return compactor.DigestHeadIndex(msgs) }
func currentDigest(msgs []llm.Message) string { return compactor.CurrentDigest(msgs) }

func executeCompactionTask(ctx context.Context, task compactionTask) compactionTaskResult {
	res := compactor.Execute(ctx, compactor.Task{
		WorkerID:       task.workerID,
		SessionID:      task.sessionID,
		TraceID:        task.traceID,
		Directive:      task.req.directive,
		Fork:           task.fork,
		Providers:      task.providers,
		StaticProvider: task.staticProvider,
		ContextWindow:  task.contextWindow,
		BudgetHard:     task.budgetHard,
	})
	return compactionTaskResult{
		digest:          res.Digest,
		projectionLevel: res.ProjectionLevel,
		promptTokens:    res.PromptTokens,
		err:             res.Err,
	}
}

type compactionTask struct {
	workerID       string
	sessionID      string
	traceID        string
	req            compactionRequest
	fork           transcript.Fork
	providers      llm.Binding
	staticProvider llm.LLMProvider
	contextWindow  int
	budgetHard     float64
}

func (w *BaseReasonWorker) newCompactionTaskLocked(c *compaction) compactionTask {
	return compactionTask{
		workerID:       w.ID(),
		sessionID:      w.sessionID,
		traceID:        c.req.traceID,
		req:            c.req,
		fork:           c.fork,
		providers:      w.providers,
		staticProvider: w.staticProvider,
		contextWindow:  w.contextWindow,
		budgetHard:     w.budgetHard,
	}
}

// applyCompactionTaskResultLocked computes the public outcome and folds a
// successful digest into the live transcript. Caller holds w.mu.
func (w *BaseReasonWorker) applyCompactionTaskResultLocked(c *compaction, res compactionTaskResult) compactionOutcome {
	req := c.req
	if res.err != nil {
		out := w.failedOutcomeLocked(req, res.err)
		if res.projectionLevel != "" {
			out.projectionLevel = res.projectionLevel
			out.promptTokens = res.promptTokens
		}
		return out
	}
	used := w.transcript.EstimatedTokens()
	fold := w.foldCompactedTranscriptLocked(c.fork, res.digest)
	if fold.Stale {
		log.Printf("[reason %s] compaction result discarded: the transcript was rewritten mid-flight", w.ID())
		return compactionOutcome{notes: []string{compactionStaleNote}, kept: fold.Kept, projectionLevel: res.projectionLevel, promptTokens: res.promptTokens}
	}
	if !fold.Applied {
		out := compactionOutcome{
			notes:           []string{compactionSkippedNote(used, w.tailTokens)},
			kept:            fold.Kept,
			wake:            req.reason == ReasonModel,
			projectionLevel: res.projectionLevel,
			promptTokens:    res.promptTokens,
		}
		if req.reason == ReasonPreflight || req.reason == ReasonOverflow {
			out.fatal = compactionFatalNote(w.contextWindow, used, w.tailTokens)
		}
		return out
	}
	log.Printf("[reason %s] transcript compacted (tailTokens=%d, digest=%d chars, cut=%d, kept=%d, reason=%s, projection=%s, prompt_tokens~%d)",
		w.ID(), w.tailTokens, len(res.digest), fold.Cut, fold.Kept, req.reason, res.projectionLevel, res.promptTokens)
	return compactionOutcome{
		applied:         true,
		cut:             fold.Cut,
		kept:            fold.Kept,
		notes:           []string{fmt.Sprintf(autoCompressDoneNote, fold.Cut, fold.Kept)},
		wake:            req.reason != ReasonManual,
		projectionLevel: res.projectionLevel,
		promptTokens:    res.promptTokens,
	}
}

// failedOutcome classifies a failed (or timed-out) compaction. A model-triggered
// failure wakes the worker so the model learns its call did not succeed; an
// auto-triggered one stays quiet (a failing summarizer must not drive a retry
// loop). A request that was never sent (preflight/overflow) ends in a fatal
// note, because nothing else will ever retry it.
func (w *BaseReasonWorker) failedOutcome(req compactionRequest, err error) compactionOutcome {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failedOutcomeLocked(req, err)
}

func (w *BaseReasonWorker) failedOutcomeLocked(req compactionRequest, err error) compactionOutcome {
	out := compactionOutcome{
		failed:  true,
		notes:   []string{compactionFailedNote(err)},
		errText: err.Error(),
		wake:    req.reason == ReasonModel,
	}
	if req.reason == ReasonPreflight || req.reason == ReasonOverflow {
		out.fatal = compactionFatalNote(w.contextWindow, w.transcript.EstimatedTokens(), w.tailTokens)
	}
	return out
}

// foldTranscript folds a fork into the live transcript and, when the fold
// actually rewrote the front, records the prompt-cache reset it pays for: the
// front of the transcript is gone, so the round that follows is also where the
// program ledger reaches the system prompt. A no-op fold changes no bytes and
// therefore arms nothing.
func (w *BaseReasonWorker) foldTranscript(fork transcript.Fork, head []llm.Message) transcript.FoldResult {
	res := w.transcript.FoldHead(fork, head, w.tailTokens)
	if res.Applied && len(head) > 0 {
		w.mu.Lock()
		w.programs.ApplyPending = true
		w.mu.Unlock()
	}
	return res
}

// foldCompactedTranscript is the compaction path's fold: it settles the
// workspace ledger and renders every effective workspace guide at the very
// front, followed by the digest. The ledger is only committed when the fold
// really rewrites the transcript; a no-op leaves pending attach/detach (and the
// warm prompt cache) untouched.
func (w *BaseReasonWorker) foldCompactedTranscript(fork transcript.Fork, digest string) transcript.FoldResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.foldCompactedTranscriptLocked(fork, digest)
}

func (w *BaseReasonWorker) foldCompactedTranscriptLocked(fork transcript.Fork, digest string) transcript.FoldResult {
	applied := w.workspaces.Effective()
	head := workspaceGuideMessagesFor(applied)
	head = append(head, digestMessage(digest))
	res := w.transcript.FoldHead(fork, head, w.tailTokens)
	if res.Applied {
		w.workspaces.Apply()
		w.programs.ApplyPending = true
	}
	return res
}
