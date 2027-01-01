package worker

// IdleReporter reports a live, local fact: whether this component currently
// has no work that requires it to remain active.
//
// For a worker, Idle means it has no in-progress work or pending continuation
// of its own (a handler, a reasoning round, a background task, a scheduled
// retry, ...). For a mailbox, Idle means no queued event and no delivered but
// unacknowledged event remains. The control plane combines the worker and
// mailbox facts with the lifecycle state; Idle itself is not a suspend
// request.
//
// Implementations must be safe for concurrent use and side-effect free.
type IdleReporter interface {
	Idle() bool
}
