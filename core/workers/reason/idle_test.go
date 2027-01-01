package reason

import (
	"context"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

var (
	_ coreworker.IdleReporter = (*BaseReasonWorker)(nil)
	_ coreworker.IdleReporter = (*Worker)(nil)
)

// TestIdleFalseWhileReasoningThenTrue verifies the reason worker's generic
// idle fact during an in-flight reasoning round and after it settles.
func TestIdleFalseWhileReasoningThenTrue(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)
	if !w.Idle() {
		t.Fatal("fresh reason worker is not idle")
	}

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")
	if w.Idle() {
		t.Fatal("reason worker with a round in flight reported idle")
	}

	close(prov.release)
	waitCond(t, 2*time.Second, func() bool { return w.Idle() }, "worker to become idle after the round")
}

// TestIdleFalseForOwnedWork checks the implementation-specific facts folded
// into the generic idle answer: pending tools, queued work, compaction, a
// rate-limit wait and unfinished preload.
func TestIdleFalseForOwnedWork(t *testing.T) {
	if w := newTestWorker(nil, nil); !w.Idle() {
		t.Fatal("fresh worker is not idle")
	}

	pending := newTestWorker(nil, nil)
	seedPendingCall(pending, "c1", "bash", "workspace")
	if pending.Idle() {
		t.Fatal("worker with a tracked pending call reported idle")
	}

	queued := newTestWorker(nil, nil)
	queued.mu.Lock()
	queued.enqueue()
	queued.mu.Unlock()
	if queued.Idle() {
		t.Fatal("worker with unhandled work reported idle")
	}
	queued.mu.Lock()
	queued.clearUnhandled()
	queued.mu.Unlock()
	if !queued.Idle() {
		t.Fatal("worker did not become idle after clearing unhandled work")
	}

	compacting := newTestWorker(nil, nil)
	compacting.mu.Lock()
	compacting.compaction = &compaction{}
	compacting.mu.Unlock()
	if compacting.Idle() {
		t.Fatal("worker with an in-flight compaction reported idle")
	}

	rateLimited := newTestWorker(nil, nil)
	rateLimited.mu.Lock()
	rateLimited.rateLimit.retry = timerTicket{id: "timer-1", provider: "timer"}
	rateLimited.mu.Unlock()
	if rateLimited.Idle() {
		t.Fatal("worker waiting on a rate-limit retry reported idle")
	}

	preloading := newTestWorker(nil, nil)
	preloading.mu.Lock()
	preloading.preloadStarted = true
	preloading.preloaded = false
	preloading.mu.Unlock()
	if preloading.Idle() {
		t.Fatal("worker with unfinished preload reported idle")
	}
	preloading.mu.Lock()
	preloading.preloaded = true
	preloading.mu.Unlock()
	if !preloading.Idle() {
		t.Fatal("worker did not become idle after preload finished")
	}
}

// TestIdleIncludesMailboxDelivery verifies worker.Idle combines its own
// semantic idle with the activation mailbox: an unacknowledged delivery keeps
// the worker non-idle even when no reason work is in flight.
func TestIdleIncludesMailboxDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	withTestMailbox(w)

	in, err := w.OpenInbox(ctx)
	if err != nil {
		t.Fatalf("OpenInbox: %v", err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.ServeInbox(ctx, in, func(context.Context, event.Event) {
			close(entered)
			<-release
		})
	}()

	ch.in <- event.New("hold", "a", nil)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the held delivery")
	}
	if w.Idle() {
		t.Fatal("worker with an unacknowledged mailbox delivery reported idle")
	}
	close(release)
	waitCond(t, 2*time.Second, func() bool { return w.Idle() }, "worker to become idle after Ack")
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ServeInbox to stop")
	}
}
