package reason

import "fmt"

// unhandledItem is one transcript change the model has not handled yet:
// external input, a tool result, a late result, an async dispatch, a budget
// reminder or a context edit. urgent marks the items that asked to preempt the
// current wait; only those explain a park, because a gentle item waits for
// Resolved() instead of parking in-flight work.
type unhandledItem struct {
	label  string
	urgent bool
}

// maxUnhandledDetail bounds how many labels are retained. Overflow still
// counts (the queue and urgency stay exact), but the labels are dropped.
const maxUnhandledDetail = 8

// enqueue records one unhandled change that may wait for a safe point.
// Caller holds w.mu.
func (w *BaseReasonWorker) enqueue(label string) {
	w.enqueueItem(label, false)
}

// enqueueUrgent records one unhandled change that must preempt the current
// wait: the gate opens a round even with tools Pending, and that round parks
// them. Caller holds w.mu.
func (w *BaseReasonWorker) enqueueUrgent(label string) {
	w.enqueueItem(label, true)
}

func (w *BaseReasonWorker) enqueueItem(label string, urgent bool) {
	if urgent {
		w.urgentCount++
	}
	if len(w.unhandled) < maxUnhandledDetail {
		w.unhandled = append(w.unhandled, unhandledItem{label: label, urgent: urgent})
		return
	}
	w.unhandledExtra++
}

// hasUnhandled reports whether anything is waiting to be handled.
func (w *BaseReasonWorker) hasUnhandled() bool {
	return len(w.unhandled) > 0 || w.unhandledExtra > 0
}

// hasUrgent reports whether anything asked to preempt the current wait.
func (w *BaseReasonWorker) hasUrgent() bool {
	return w.urgentCount > 0
}

// urgentLabels returns the labels of the urgent items, with an overflow entry
// when the detail cap hid some of them. Only these explain a park; gentle
// items in the same queue did not cause it.
func (w *BaseReasonWorker) urgentLabels() []string {
	labels := make([]string, 0, w.urgentCount)
	for _, item := range w.unhandled {
		if item.urgent {
			labels = append(labels, item.label)
		}
	}
	if n := w.urgentCount - len(labels); n > 0 {
		labels = append(labels, fmt.Sprintf("and %d more", n))
	}
	return labels
}

// clearUnhandled consumes the queue: labels, overflow and urgency. It is
// called after the round's request snapshot is rendered, so anything arriving
// later is queued for the next gate evaluation.
func (w *BaseReasonWorker) clearUnhandled() {
	w.unhandled = nil
	w.unhandledExtra = 0
	w.urgentCount = 0
}
