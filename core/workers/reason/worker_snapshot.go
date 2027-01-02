package reason

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// reasonState is the persisted runtime state of a reason worker.
//
// The transcript and the request tracker are carried as raw blobs because their
// shape belongs to the transcript / the tracker, not to us. Provider is the
// provider/model the worker is currently using, so a worker switched at runtime
// (provider.switch) resumes on that choice instead of silently
// falling back to the configured default — without it, a switch would be lost
// on every restart.
type reasonState struct {
	Transcript json.RawMessage `json:"transcript"`
	// ReasoningEffort is the desired thinking intensity (canonical string). It is
	// always persisted so a runtime provider.switch effort survives a restart and
	// overrides the config seed — the same "runtime edits win over config" rule
	// the self-description follows.
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	// Whoami / Focus are the worker's self-description. Both are always
	// persisted; an empty whoami falls back to the worker type in presence.
	Whoami string `json:"whoami,omitempty"`
	Focus  string `json:"focus,omitempty"`
	// Requests is the tracker's blob: the tool calls still in flight when the
	// snapshot was taken. Both halves of one wait (the transcript's placeholder
	// and the tracker's entry) are captured together, so a [pending] message is
	// never restored without its request.
	Requests json.RawMessage `json:"requests,omitempty"`
	// ToolCallSeq is the id counter behind synthesized tool-call ids. Its
	// uniqueness domain is the whole transcript (every id it has ever seen),
	// not just the calls currently tracked: resetting it on restart would
	// re-mint an id still present in the restored history, and a result would
	// then patch that old message instead of the new call's placeholder.
	ToolCallSeq uint64 `json:"tool_call_seq"`
	// ContextUsage is the last completed round's context accounting. It rides in
	// the snapshot because the provider's numbers cannot be re-derived from the
	// restored transcript — without it, context.status would report nothing
	// until the worker's next round.
	ContextUsage *contextUsage `json:"context_usage,omitempty"`
	// LastAttempt / LastAttemptRetryable preserve the most recent round's
	// outcome fact across a restart: a retryable failure must still be
	// retryable (worker.retry admitted) after the process restarts. A snapshot
	// taken mid-round stores in_progress; restore turns that into interrupted
	// (the round did not survive).
	LastAttempt          attemptOutcome `json:"last_attempt,omitempty"`
	LastAttemptRetryable bool           `json:"last_attempt_retryable,omitempty"`
	// RateLimitRetryTimerID / RateLimitAttempts keep a 429 backoff coherent
	// across a restart: the timer worker persists its timers, so the id it will
	// fire with must survive here too, and the spent budget stays bounded. The
	// waiting/remaining projections are re-derived on restore.
	RateLimitRetryTimerID       string `json:"rate_limit_retry_timer_id,omitempty"`
	RateLimitRetryTimerProvider string `json:"rate_limit_retry_timer_provider,omitempty"`
	RateLimitAttempts           int    `json:"rate_limit_attempts,omitempty"`
	// Unhandled / Urgent preserve queued work that has not started a round
	// yet. Restore clamps Urgent to Unhandled.
	Unhandled int `json:"unhandled,omitempty"`
	Urgent    int `json:"urgent,omitempty"`
}

// Snapshot captures the worker's durable execution state: the transcript, the
// tool calls it is still awaiting, and the context accounting. Configuration
// (provider/model, programs) is not state and stays in the declaration.
func (w *BaseReasonWorker) Snapshot() ([]byte, error) {
	if err := w.EnsureRestored(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	transcript, err := w.transcript.State()
	if err != nil {
		return nil, err
	}
	state := reasonState{Transcript: transcript}
	// The tracker rides along in whatever snapshot is taken (suspend,
	// checkpoint, shutdown) — it raises no durable-change signal of its own,
	// because a pending call only means something together with the transcript
	// placeholder it belongs to.
	requests, err := w.requestTracker.State()
	if err != nil {
		return nil, err
	}
	state.Requests = requests
	state.ToolCallSeq = w.toolCallSeq
	state.ContextUsage = w.contextUsage
	state.LastAttempt = w.lastAttempt.outcome
	state.LastAttemptRetryable = w.lastAttempt.retryable
	state.RateLimitRetryTimerID = w.rateLimit.retry.id
	state.RateLimitRetryTimerProvider = w.rateLimit.retry.provider
	state.RateLimitAttempts = w.rateLimit.attempts
	state.Unhandled = w.unhandledCount
	state.Urgent = w.urgentCount
	// Thinking intensity is always persisted (see reasonState.ReasoningEffort).
	if w.reasoningEffort != nil {
		s := string(*w.reasoningEffort)
		state.ReasoningEffort = &s
	}
	// Self-description: always persist the current value, including empty (the
	// worker may have deliberately cleared its identity or focus).
	state.Whoami = w.whoami
	state.Focus = w.focus
	return json.Marshal(state)
}

// Restore rehydrates the worker from a Snapshot blob, restoring the transcript
// and the tool calls it was awaiting. Provider/model and programs are
// configuration now (params), so they are not part of the snapshot.
//
// A restored wait is always parked: the invocation was issued by a worker
// instance that no longer exists, and in practice its target does not have it
// either (a restarted peer has forgotten it, and nothing reaps a pending call
// on worker.gone). Waiting on it would be a wait that can never end — and one
// that now survives restarts, since Resolved() gates schedule-mode input.
// Parking keeps the tracker and the transcript in step: the placeholder is
// rewritten with the explanation, and a result that still arrives is matched as
// a late result instead of being dropped.
//
//	Called after construction and before Start.
func (w *BaseReasonWorker) Restore(state []byte) error {
	w.mu.Lock()
	started := w.started
	w.mu.Unlock()
	if err := w.restoreState(state); err != nil {
		return err
	}
	w.MarkRestored()
	if started {
		w.AnnounceReady()
	}
	return nil
}

func (w *BaseReasonWorker) restoreState(state []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var s reasonState
	if err := json.Unmarshal(state, &s); err != nil {
		return fmt.Errorf("reason restore: %w", err)
	}
	if err := w.transcript.Restore(s.Transcript); err != nil {
		return err
	}
	w.toolCallSeq = s.ToolCallSeq
	w.contextUsage = s.ContextUsage
	// Restore the failure fact and the 429 retry state. An in_progress attempt
	// cannot survive a restart (the round is gone): normalize it to interrupted,
	// which keeps the fact truthful and the retry admission closed.
	w.setLastAttemptLocked(s.LastAttempt, s.LastAttemptRetryable)
	if w.lastAttempt.outcome == attemptInProgress {
		// The round did not survive the restart: record it as interrupted so
		// the fact stays truthful and the retry admission stays closed.
		w.setLastAttemptLocked(attemptInterrupted, false)
	}
	w.rateLimit = rateLimitState{attempts: s.RateLimitAttempts}
	w.unhandledCount = s.Unhandled
	w.urgentCount = s.Urgent
	if w.unhandledCount < 0 {
		w.unhandledCount = 0
	}
	if w.urgentCount < 0 {
		w.urgentCount = 0
	}
	if w.urgentCount > w.unhandledCount {
		w.urgentCount = w.unhandledCount
	}
	if s.RateLimitRetryTimerID != "" {
		provider := s.RateLimitRetryTimerProvider
		if provider == "" {
			provider = w.timerWorkerID
		}
		w.rateLimit.retry = timerTicket{id: s.RateLimitRetryTimerID, provider: provider}
	}
	// The tracker is bookkeeping, not memory: a corrupt blob must not keep the
	// daemon from starting (Restore's error fails project recovery), and losing
	// it only means late results go unmatched. The transcript is the opposite:
	// its failure is still fatal above.
	if err := w.requestTracker.Restore(s.Requests); err != nil {
		log.Printf("[reason %s] restore: %v; tool results for those calls will not be matched", w.ID(), err)
	}
	// Park after the transcript is restored — the patches rewrite placeholders
	// that Restore just brought back. No request.cancel here (unlike
	// parkPending): nothing has been sent on this instance's channel yet.
	w.parkRequests(requesttracker.PreemptCauseRestart)
	// Asynchronous calls parked before the restart cannot be assumed to still be
	// running in this process. Keep them matchable for late results but mark
	// them restart-interrupted, so activity/UI no longer advertises stale
	// background tasks from an old process.
	for _, tr := range w.requestTracker.ReclassifyParked(requesttracker.PreemptCauseAsync, requesttracker.PreemptCauseRestart) {
		w.transcript.Apply(transcript.ToolParkedPatch{
			CallID: tr.CallID, Name: tr.Name, Cause: string(requesttracker.PreemptCauseRestart),
		})
	}
	// A restored transcript means a prompt may already be cached at the provider,
	// so a program change recorded here must wait for a reset boundary rather than
	// be rendered on the first round after the restart.
	w.promptSent = len(w.transcript.Render()) > 0
	// A self-description updated by the worker itself wins over the config
	// seed. Older snapshots carry no whoami/focus: the identity falls back to
	// the worker type, and the seed is migrated into the declaration by hand
	// (this change is deliberately breaking; see the design note).
	w.whoami = s.Whoami
	w.focus = s.Focus
	w.SetDescription(w.identityLine())
	// Thinking intensity: a restored value overrides the config seed. A value
	// written by an older build (or hand-edited) that is not canonical is ignored
	// with a note, keeping the config seed in place.
	if s.ReasoningEffort != nil {
		if e, ok := llm.ParseReasoningEffort(*s.ReasoningEffort); ok {
			w.reasoningEffort = &e
		} else {
			log.Printf("[reason %s] restore: unknown reasoning effort %q; keeping default", w.ID(), *s.ReasoningEffort)
		}
	}
	return nil
}
