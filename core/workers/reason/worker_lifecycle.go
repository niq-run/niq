package reason

import (
	"context"
	"fmt"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Start begins the event watch. It returns an error if the worker is already
// started. Provided by the base so embedding reason-family workers inherit
// the lifecycle without reimplementing it.
func (w *BaseReasonWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.started {
		return fmt.Errorf("reason %s: already started", w.ID())
	}

	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancelRun = cancelFn
	w.runCtx = runCtx
	w.stopping = false
	w.activationID++

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		w.cancelRun = nil
		w.runCtx = nil
		return err
	}
	w.started = true
	if w.Restored() {
		w.beginPreloadLocked(runCtx)
	}
	go w.watch(runCtx, inbox)
	// The durable-change signal (baseworker) delivers the persistence
	// callback off the event loop; no goroutine when nothing is installed.
	w.StartDurableLoop(runCtx)

	// Presence only: who else is online is learned on demand, not by a
	// startup broadcast.
	w.AnnounceReady()

	return nil
}

// watch is the reason event loop: the shared baseworker loop gates restore
// before each event; the handler starts deferred preload and runs the
// reasoning gate after dispatch.
func (w *BaseReasonWorker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeDeliveries(ctx, inbox, func(ctx context.Context, d coreworker.Delivery) {
		w.processDelivery(ctx, d)
	})
}

// Idle reports whether this activation is idle: the reason worker owns no
// reasoning round, queued/urgent work, tracked tool call, compaction,
// rate-limit wait or unfinished preload, AND its current mailbox has no queued
// or unacknowledged delivery. The mailbox implements the delivery half
// internally; the control plane sees this single generic fact.
func (w *BaseReasonWorker) Idle() bool {
	w.mu.Lock()
	idle := w.semanticIdleLocked()
	w.mu.Unlock()
	return idle && w.MailboxIdle()
}

// semanticIdleLocked reports the reason-owned half of Idle. Caller holds w.mu.
func (w *BaseReasonWorker) semanticIdleLocked() bool {
	facts := w.activityFactsLocked()
	if facts.Reasoning || facts.Unhandled > 0 || facts.Urgent > 0 ||
		facts.Compacting || facts.RateLimitPending || len(facts.TrackedTools) > 0 {
		return false
	}
	if w.preloadStarted && !w.preloaded || len(w.attempts) > 0 {
		return false
	}
	return true
}

// Stop cancels the worker's event watch.
func (w *BaseReasonWorker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.started {
		return nil
	}
	w.stopping = true
	w.cancelRun()
	w.cancelRun = nil
	w.started = false

	return nil
}

// touchActive records that an event reached the worker. The stamp itself is
// baseworker's (all workers have it); this only decides what counts as use.
//
// Presence is excluded deliberately. "Last active" answers "when did this
// worker last do something", not "when did the bus last mention it" — a peer
// coming online must not jump an idle worker to the top of the list.
//
// Read-only queries are excluded too. The UI asks selected workers for their
// provider list and context status on render (and observers poll activity or
// read readmes); those requests inspect state without asking the worker to do
// anything, so they must not stamp it as recently used. Only work — input,
// tool results, control actions, or a real capability call — moves the stamp.
//
// Called under w.mu (from process); the sink must be a short write.
func (w *BaseReasonWorker) touchActive(t event.EventType) {
	switch t {
	case event.TypeWorkerReady, event.TypeWorkerGone, event.TypeWorkerHealth, event.TypeWorkerDiscover:
		return
	case event.TypeWorkerReadme,
		TypeProviderList, TypeProviderCurrent,
		TypeContextStatus, TypeWorkerActivityStatus, TypeProgramQuery:
		return
	}
	w.TouchActive()
}
