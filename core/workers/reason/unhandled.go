package reason

import "fmt"

// unhandledItem is one transcript change the model has not handled yet:
// external input, a tool result, a late result, an async dispatch, a budget
// reminder or a context edit. The scheduling decision only needs the queue to
// be non-empty; the label is what explains a park to the model.
type unhandledItem struct {
	label string
}

// maxUnhandledDetail bounds how many labels are retained for the park
// explanation. unhandledExtra counts the rest so the queue still reads as
// non-empty (and the note can say how many were omitted).
const maxUnhandledDetail = 8

// enqueue records one unhandled change. Caller holds w.mu.
func (w *BaseReasonWorker) enqueue(label string) {
	if len(w.unhandled) < maxUnhandledDetail {
		w.unhandled = append(w.unhandled, unhandledItem{label: label})
		return
	}
	w.unhandledExtra++
}

// hasUnhandled reports whether anything is waiting to be handled.
func (w *BaseReasonWorker) hasUnhandled() bool {
	return len(w.unhandled) > 0 || w.unhandledExtra > 0
}

// unhandledLabels returns the labels for the park note, with an overflow entry
// when the detail cap was hit.
func (w *BaseReasonWorker) unhandledLabels() []string {
	labels := make([]string, 0, len(w.unhandled)+1)
	for _, item := range w.unhandled {
		labels = append(labels, item.label)
	}
	if w.unhandledExtra > 0 {
		labels = append(labels, fmt.Sprintf("and %d more", w.unhandledExtra))
	}
	return labels
}

// clearUnhandled consumes the queue. It is called after the round's request
// snapshot is rendered: everything present at that point is in the request, so
// anything arriving later is queued for the next gate evaluation.
func (w *BaseReasonWorker) clearUnhandled() {
	w.unhandled = nil
	w.unhandledExtra = 0
}
