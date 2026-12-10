package reason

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
