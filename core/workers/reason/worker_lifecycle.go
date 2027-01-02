package reason

import (
	"context"
	"fmt"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Start begins the event watch. It returns an error if the worker is already
// started. Provided by the base so embedding reason-family workers inherit
// the lifecycle without reimplementing it.
func (w *BaseReasonWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return fmt.Errorf("reason %s: already started", w.ID())
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	inboxCtx, cancelInbox := context.WithCancel(ctx)
	w.cancelRun = cancelRun
	w.runCtx = runCtx
	w.cancelInbox = cancelInbox
	w.inboxCtx = inboxCtx
	w.stopping = false
	w.shutdownComplete = false
	w.tasks = sync.WaitGroup{}
	w.activationID++

	inbox, err := w.OpenInbox(inboxCtx)
	if err != nil {
		cancelRun()
		cancelInbox()
		w.cancelRun = nil
		w.runCtx = nil
		w.cancelInbox = nil
		w.inboxCtx = nil
		w.mu.Unlock()
		return err
	}
	w.inbox = inbox
	w.started = true
	if w.Restored() {
		w.beginPreloadLocked(runCtx)
	}
	watchDone := make(chan struct{})
	w.watchDone = watchDone
	go func() {
		defer close(watchDone)
		w.watch(inboxCtx, inbox)
	}()
	// The durable-change signal (baseworker) delivers the persistence
	// callback off the event loop; no goroutine when nothing is installed.
	w.StartDurableLoopTracked(runCtx, &w.tasks)

	// Presence only: who else is online is learned on demand, not by a
	// startup broadcast.
	w.AnnounceReady()
	restored := w.Restored()
	w.mu.Unlock()
	if restored {
		// A restored snapshot may carry pending work queued before shutdown;
		// preload completion (or the synchronous zero-target path above) may
		// leave a round ready to start without a new inbound event.
		w.tryReason(ctx)
	}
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

// Shutdown runs the single graceful shutdown sequence for one activation:
// stop accepting inbound, cancel in-flight outbound work, wait for executors,
// drain accepted deliveries while the event loop keeps acknowledging them,
// close the mailbox, and release activation-local references. The caller owns
// context timeout; a timeout returns an error and leaves finalization to the
// caller so it does not pretend the worker stopped.
func (w *BaseReasonWorker) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	w.mu.Lock()
	if w.shutdownComplete {
		w.mu.Unlock()
		return nil
	}
	if !w.started && !w.stopping {
		w.mu.Unlock()
		return nil
	}
	w.stopping = true
	timer := w.preloadTimer
	w.preloadTimer = nil
	inbox := w.inbox
	watchDone := w.watchDone
	w.cancelRateLimitRetryTimerLocked()
	w.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if inbox != nil {
		inbox.CloseInbound()
	}

	w.mu.Lock()
	w.cancelTimeout()
	w.cancelAllAttemptsLocked()
	if w.cancelReason != nil {
		w.cancelReason()
	}
	if w.cancelRun != nil {
		w.cancelRun()
	}
	w.mu.Unlock()

	if err := waitGroupContext(ctx, &w.tasks); err != nil {
		return fmt.Errorf("reason %s: shutdown wait executors: %w", w.ID(), err)
	}

	if inbox != nil {
		if err := inbox.Drain(ctx); err != nil {
			return fmt.Errorf("reason %s: shutdown drain inbox: %w", w.ID(), err)
		}
	}
	if watchDone != nil {
		select {
		case <-watchDone:
		case <-ctx.Done():
			return fmt.Errorf("reason %s: shutdown watch loop: %w", w.ID(), ctx.Err())
		}
	}
	if inbox != nil {
		if err := inbox.Close(); err != nil {
			return fmt.Errorf("reason %s: shutdown close mailbox: %w", w.ID(), err)
		}
		w.DetachInbox(inbox)
	}

	w.mu.Lock()
	if w.cancelInbox != nil {
		w.cancelInbox()
	}
	w.inbox = nil
	w.watchDone = nil
	w.inboxCtx = nil
	w.cancelInbox = nil
	w.runCtx = nil
	w.cancelRun = nil
	w.attempts = nil
	w.roundAttemptID = ""
	w.cancelReason = nil
	w.isReasoning = false
	w.compaction = nil
	w.roundBreakdown = nil
	w.preloadPending = nil
	w.preloadEntries = nil
	if !w.preloaded {
		w.preloadStarted = false
	}
	w.started = false
	w.shutdownComplete = true
	w.mu.Unlock()
	return nil
}

// Stop performs the graceful shutdown with a background context. It is kept
// for callers/tests that do not need a timeout-bounded Shutdown.
func (w *BaseReasonWorker) Stop() error {
	return w.Shutdown(context.Background())
}

func waitGroupContext(ctx context.Context, wg *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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
