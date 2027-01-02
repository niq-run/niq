package reason

import (
	"context"
	"time"

	"github.com/niq-run/niq/core/workers/reason/requesttracker"
)

// This file groups BaseReasonWorker's scheduling facts by lifetime and
// ownership. They are embedded in BaseReasonWorker (so call sites keep reading
// w.isReasoning / w.unhandledCount), but each group states which facts belong
// together and when they are written / cleared. Everything here is guarded by
// BaseReasonWorker.mu unless noted otherwise.

// timerTicket identifies a timer this worker asked a peer to arm: the id it
// will fire with, and the worker that owns it. The provider is captured when
// the timer is armed (not re-looked-up at cancel time), so a later config
// change cannot send the cancellation to the wrong worker. The zero value
// means no timer is armed.
type timerTicket struct {
	id       string
	provider string
}

func (t timerTicket) armed() bool { return t.id != "" }

// rateLimitState is the 429 backoff bookkeeping. The waiting/remaining
// projections are derived from attempts + the armed retry timer, so there are
// no separate flags that can disagree with the counters.
type rateLimitState struct {
	attempts int         // 429s consumed in the current backoff chain (bounded by maxRateLimitRetries)
	retry    timerTicket // pending timer that will deliver worker.retry{rate_limit_timer}; zero = none
}

// waiting reports whether a 429 backoff is in progress (a retry timer is armed).
func (r rateLimitState) waiting() bool { return r.retry.armed() }

// remaining is how many retries are left after the currently armed one; 0
// while no backoff wait is active (idle and retry-in-progress both read 0).
func (r rateLimitState) remaining() int {
	if !r.retry.armed() {
		return 0
	}
	rem := maxRateLimitRetries - r.attempts
	if rem < 0 {
		return 0
	}
	return rem
}

// pendingWork is the queue of transcript changes the model has not handled yet.
// A round consumes the snapshot present when its request is built
// (prepareReasoning); arrivals during a round stay queued for the next gate
// evaluation. urgentCount is the subset that asked to preempt the current
// wait (append/interrupt input, reminders, timeouts) and opens a round even
// with tools Pending.
type pendingWork struct {
	unhandledCount int
	urgentCount    int
}

// roundState is the scheduling state of the reasoning round:
//
//   - whether a round is running and how to cancel it (`isReasoning`,
//     `cancelReason`); `cancelReason` is installed by tryReason at the moment
//     the round opens, so abort/interrupt can always cancel it.
//   - where its output belongs (`roundCursor` / `roundGen` / `roundAnchor`): the
//     output is inserted at that transcript position so it lands before any
//     events that arrived while the round was in flight.
//   - why the in-flight round was interrupted (`interruptReason`) and why the
//     next round is being triggered (`immediateReasoningCause`).
//   - the last attempt outcome fact (`lastAttempt`), written only via
//     setLastAttemptLocked (open, endRoundLocked, idle abort).
//   - the abort quiet latch (`suppressWake`).
type roundState struct {
	isReasoning  bool
	cancelReason context.CancelFunc
	// roundAttemptID identifies the current outbound reasoning attempt; the
	// completion event must match it before mutating state.
	roundAttemptID string

	roundCursor        int
	roundGen           uint64
	roundCompactionGen uint64
	roundAnchor        bool

	// interruptReason is the cause of the CURRENT round's interruption
	// (abort or interrupt input): set by handleAbort / interruptInput, consumed
	// exactly once by the interrupted exit (finishInterruptedLocked), which
	// clears it so it cannot leak into a later round.
	interruptReason requesttracker.PreemptCause
	// immediateReasoningCause is the cause the NEXT round should use when it
	// parks leftover pending tools (append/interrupt input, timeout…). Set by
	// the input handlers, consumed once by prepareReasoning, which clears it.
	// Distinct from interruptReason: this one is about the next round's park
	// cause, the other is about cancelling the in-flight one.
	immediateReasoningCause requesttracker.PreemptCause

	// currentTraceID is the trace carried onto this worker's broadcasts; an
	// incoming event with a trace_id updates it (captureTraceID).
	currentTraceID string

	// lastAttempt is the fact "how the most recent attempt ended" (see
	// llmerror.go). The gate never reads it; only worker.retry admission does.
	lastAttempt lastAttempt

	// suppressWake keeps an automatic wakeup (a compaction completing) from
	// starting a round after an abort: abort parks the worker until new input,
	// and a new input clears it. Distinct from lastAttempt=interrupted: an
	// interrupt input also ends a round as interrupted but leaves automatic
	// wakes enabled; only abort raises this latch.
	suppressWake bool
}

// preloadState is the one-time, prefix-stable seeding of capability schemas
// into the transcript before the first round (see preload.go). preloaded gates
// the first reasoning round until the seed is in the transcript; preloadPending
// / preloadEntries track discover replies in flight.
type preloadState struct {
	preloadTargets []string
	preloadPending map[string]string           // requestID -> targetID while in flight; nil when done
	preloadEntries map[string][]map[string]any // targetID -> responds_to collected
	preloadStarted bool                        // preload has been kicked off (Start)
	preloaded      bool                        // preload finished (seed is in the transcript)
	preloadTimer   *time.Timer                 // pending preload timeout, guarded by w.mu
}

// compactionState is the compaction slot plus its failure gate. At most one
// flight runs at a time; compactionFailures counts consecutive failed attempts
// and a streak blocks new flights until compactionCooldown expires.
type compactionState struct {
	compaction         *compaction
	compactionFailures int
	compactionCooldown time.Time
	// compactionGen advances each time a compaction fold is applied. Usage
	// snapshots carry the generation of the request that produced them; older
	// generations are ignored by pre-flight budget checks.
	compactionGen uint64
}

// unhandledCount is the number of transcript changes the model has not handled
// yet: external input, a tool result, a late result, an async dispatch, a
// budget reminder or a context edit. The gate opens a round when it is
// non-zero and no tool call is still Pending.
//
// urgentCount is the subset that asked to preempt the current wait
// (append/interrupt input, reminders, timeouts). Those open a round even with
// tools Pending; that round parks them. The park note explains the cause, and
// the transcript places the round's output before updates that arrived while
// it was in flight, so the queue does not need to carry per-item labels.
//
// Both are guarded by w.mu.

// enqueue records one unhandled change that may wait for a safe point.
// Caller holds w.mu.
func (w *BaseReasonWorker) enqueue() {
	w.unhandledCount++
}

// enqueueUrgent records one unhandled change that must preempt the current
// wait. Caller holds w.mu.
func (w *BaseReasonWorker) enqueueUrgent() {
	w.unhandledCount++
	w.urgentCount++
}

// hasUnhandled reports whether anything is waiting to be handled.
func (w *BaseReasonWorker) hasUnhandled() bool {
	return w.unhandledCount > 0
}

// hasUrgent reports whether anything asked to preempt the current wait.
func (w *BaseReasonWorker) hasUrgent() bool {
	return w.urgentCount > 0
}

// clearUnhandled consumes the queue. It is called after the round's request
// snapshot is rendered, so anything arriving later is queued for the next gate
// evaluation.
func (w *BaseReasonWorker) clearUnhandled() {
	w.unhandledCount = 0
	w.urgentCount = 0
}
