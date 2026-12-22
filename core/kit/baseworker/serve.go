package baseworker

// The worker's bus loop: the part every worker repeats — connect, consume the
// event stream, resolve the replies to its own requests, hand its own tools to
// the extension registry, and notify whoever registered interest.
//
// A worker is not only a service ("answer what is addressed to me"): it is also
// a participant ("ask a peer and wait for the answer"). Both directions need the
// same single read loop, because only the side holding the stream can pair a
// reply with its request. That is why Request (request.go) and the loop live
// together here rather than in each worker.

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// DefaultRequestTimeout is how long Request waits for a reply when the caller
// does not set one. Lifecycle and LLM-backed tools can be slow, but a request
// with no answer by then is a failure the caller has to see.
const DefaultRequestTimeout = 30 * time.Second

// busState is the shared runtime of one worker's bus participation: the
// pending-request table (who is waiting for which reply), the inbound
// subscriptions, and the serve lifecycle. It is held behind a pointer for the
// same reason as the extension registry: BaseWorker stays copyable by value and
// copies share one loop.
type busState struct {
	mu      sync.Mutex
	pending map[string]chan event.Event
	subs    map[*subscription]struct{}
	timeout time.Duration

	// closed is set once StopServing ran: Request refuses and new subscriptions
	// are inert until StartServing resets it, so a suspended worker can serve
	// again on resume. A worker that has not started yet is not closed, so
	// OnEvent works in the constructor (interest is registered before serving).
	closed bool
	// stopCh is closed when the loop stops, so in-flight requests fail with a
	// clear error instead of waiting out their timeout. It is separate from the
	// pending channels on purpose: closing those would race with a late reply.
	stopCh chan struct{}

	serving bool
	cancel  context.CancelFunc
}

func (w *BaseWorker) bus() *busState {
	if w.busRuntime == nil {
		w.busRuntime = &busState{
			pending: make(map[string]chan event.Event),
			subs:    make(map[*subscription]struct{}),
			timeout: DefaultRequestTimeout,
			closed:  false,
			stopCh:  make(chan struct{}),
		}
	}
	return w.busRuntime
}

// SetRequestTimeout changes how long Request waits for a reply.
func (w *BaseWorker) SetRequestTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	b := w.bus()
	b.mu.Lock()
	b.timeout = d
	b.mu.Unlock()
}

// ── Outbound verbs ──

// Send delivers evt to the named targets only.
func (w *BaseWorker) Send(ctx context.Context, evt event.Event, targets ...string) error {
	if len(targets) == 0 {
		return fmt.Errorf("baseworker: %s: send needs at least one target (use Broadcast for everyone)", w.ID())
	}
	if w.Channel == nil {
		return fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	return w.Channel.Send(ctx, evt, targets...)
}

// Broadcast publishes evt to every identity subscribing to its type.
func (w *BaseWorker) Broadcast(ctx context.Context, evt event.Event) error {
	if w.Channel == nil {
		return fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	return w.Channel.Broadcast(ctx, evt)
}

// ── Serving ──

// Serve consumes the event stream in the calling goroutine until ctx is done or
// the bus closes it. Every event goes through Step.
func (w *BaseWorker) Serve(ctx context.Context) error {
	if w.Channel == nil {
		return fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	ch, err := w.Channel.Receive(ctx)
	if err != nil {
		return fmt.Errorf("baseworker: %s receive: %w", w.ID(), err)
	}
	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				return nil
			}
			w.Step(evt)
		case <-ctx.Done():
			return nil
		}
	}
}

// StartServing joins the bus in the background: it announces presence and runs
// the event loop on a goroutine of its own, returning once the stream is
// established. A worker that owns the full lifecycle (a managed worker) calls
// this from Start; StopServing leaves the bus.
//
// Presence is announced here, after the stream is open, because the bus only
// accepts publishes from an open session. A worker with state to restore should
// restore it before calling this, so the first reply already reflects it.
func (w *BaseWorker) StartServing(ctx context.Context) error {
	b := w.bus()
	b.mu.Lock()
	if b.serving {
		b.mu.Unlock()
		return fmt.Errorf("baseworker: %s is already serving", w.ID())
	}
	b.mu.Unlock()

	if w.Channel == nil {
		return fmt.Errorf("baseworker: %s has no bus channel", w.ID())
	}
	runCtx, cancel := context.WithCancel(ctx)
	ch, err := w.Channel.Receive(runCtx)
	if err != nil {
		cancel()
		return fmt.Errorf("baseworker: %s receive: %w", w.ID(), err)
	}

	b.mu.Lock()
	if b.closed {
		// Resuming a stopped worker: a fresh stop channel wakes requests that
		// will be issued against the new loop.
		b.closed = false
		b.stopCh = make(chan struct{})
	}
	b.serving = true
	b.cancel = cancel
	b.mu.Unlock()

	w.AnnounceReady()
	// Presence catch-up is a request now: responders answer with
	// request.completed + {type, description}. This worker does not consume the
	// answers (the directory owns presence); the probe is a nudge for peers that
	// started before this worker subscribed.
	probe := event.New(event.TypeWorkerHealth, w.ID(), map[string]any{})
	probe.RequestId = probe.ID
	probe.ExcludeWorkerID = w.ID()
	probe.Transient = true // presence: live-only, not durable history
	_ = w.Channel.Broadcast(runCtx, probe)

	// The durable-change loop rides the same run context, so a stopped (or
	// suspended) worker stops signalling with its loop.
	w.StartDurableLoop(runCtx)

	go w.serveLoop(runCtx, ch)
	return nil
}

func (w *BaseWorker) serveLoop(ctx context.Context, ch <-chan event.Event) {
	defer func() {
		b := w.bus()
		b.mu.Lock()
		b.serving = false
		b.cancel = nil
		b.mu.Unlock()
	}()
	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				return
			}
			w.Step(evt)
		case <-ctx.Done():
			return
		}
	}
}

// StopServing stops the loop, unblocks in-flight requests and detaches every
// subscription. It is idempotent. Closing the channel is the embedding worker's
// call, because the assembly owns how the connection was opened.
func (w *BaseWorker) StopServing() error {
	b := w.bus()
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	close(b.stopCh)
	subs := make([]*subscription, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.subs = make(map[*subscription]struct{})
	b.mu.Unlock()

	for _, s := range subs {
		s.Close()
	}
	return nil
}

// restoreState is the shared lazy-restore gate. It lives behind a pointer so
// BaseWorker stays copyable by value and copies share one state, like the
// extension registry, durability channel and activity stamp.
type restoreState struct {
	mu             sync.Mutex
	restored       atomic.Bool
	triggerRestore func() error
	// needsRestore optionally overrides the generic NeedsRestore filter for
	// worker types whose transient read-only queries still depend on restored
	// persisted state (the reason worker's context.status is the canonical one).
	needsRestore func(event.Event) bool
}

// SetRestoreTrigger injects the assembly-supplied restore trigger. A non-nil
// trigger leaves the worker unrestored: the first stateful event calls
// triggerRestore once, synchronously, and the trigger itself invokes the
// worker's normal Restore method with the snapshot it loaded. A nil trigger
// keeps the worker eager (already restored).
func (w *BaseWorker) SetRestoreTrigger(triggerRestore func() error) {
	r := w.restoreGate()
	r.mu.Lock()
	r.triggerRestore = triggerRestore
	r.restored.Store(triggerRestore == nil)
	r.mu.Unlock()
}

// SetNeedsRestore installs an optional worker-specific restore filter. It runs
// instead of NeedsRestore, so a worker can require its snapshot to be loaded
// before a transient request that reads persisted state (event history
// transience and state dependency are different questions). Call before Start.
func (w *BaseWorker) SetNeedsRestore(needs func(event.Event) bool) {
	r := w.restoreGate()
	r.mu.Lock()
	r.needsRestore = needs
	r.mu.Unlock()
}

// EnsureRestored runs the injected restore trigger at most once. It is safe to
// call from the event loop and from Snapshot concurrently.
func (w *BaseWorker) EnsureRestored() error {
	r := w.restoreGate()
	if r.restored.Load() {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restored.Load() {
		return nil
	}
	if r.triggerRestore == nil {
		r.restored.Store(true)
		return nil
	}
	if err := r.triggerRestore(); err != nil {
		return err
	}
	r.restored.Store(true)
	return nil
}

// MarkRestored records that the worker's persisted state is now in memory.
// Concrete Restore implementations call it after applying a snapshot.
func (w *BaseWorker) MarkRestored() { w.restoreGate().restored.Store(true) }

// Restored reports whether the worker's state is loaded (always true for eager
// workers; false for an untouched lazy worker).
func (w *BaseWorker) Restored() bool { return w.restoreGate().restored.Load() }

// NeedsRestore reports whether an inbound event can need the worker's persisted
// state. Presence/health/discovery and transient live-only events are answered
// without state, so the startup broadcast burst does not force every lazy
// worker to load its snapshot.
func NeedsRestore(evt event.Event) bool {
	switch evt.Type {
	case event.TypeWorkerReady, event.TypeWorkerGone,
		event.TypeWorkerHealth, event.TypeWorkerDiscover:
		return false
	}
	return !evt.Transient
}

// EnsureRestoredFor applies the event-level filter and then the restore gate.
func (w *BaseWorker) EnsureRestoredFor(evt event.Event) error {
	r := w.restoreGate()
	r.mu.Lock()
	filter := r.needsRestore
	r.mu.Unlock()
	if filter != nil {
		if !filter(evt) {
			return nil
		}
	} else if !NeedsRestore(evt) {
		return nil
	}
	return w.EnsureRestored()
}

// PrepareEvent is the event-loop entry check: before a worker handles any
// event, this verifies its state is restored (skipping state-free presence and
// transient events) and answers a failed restore to a waiting request. Returns
// false when the event must be dropped.
func (w *BaseWorker) PrepareEvent(evt event.Event) bool {
	if err := w.EnsureRestoredFor(evt); err != nil {
		logf("%s: lazy restore: %v", w.ID(), err)
		if evt.RequestId != "" {
			w.ReplyFailed(evt.WorkerId, evt.RequestId, "restore persisted state: "+err.Error(), evt.TraceID)
		}
		return false
	}
	return true
}

func (w *BaseWorker) restoreGate() *restoreState {
	if w.restore == nil {
		w.restore = &restoreState{}
		w.restore.restored.Store(true)
	}
	return w.restore
}

// ServeEvents is the shared event loop for workers with a custom handler:
// it consumes busCh until the channel closes or ctx is done, runs the lazy
// restore gate before each event (dropping events whose restore failed), and
// hands the event synchronously to handle. Workers that only need the standard
// Step flow can use Serve / StartServing instead.
func (w *BaseWorker) ServeEvents(ctx context.Context, busCh <-chan event.Event, handle func(context.Context, event.Event)) {
	for {
		select {
		case evt, ok := <-busCh:
			if !ok {
				return
			}
			if !w.PrepareEvent(evt) {
				continue
			}
			handle(ctx, evt)
		case <-ctx.Done():
			return
		}
	}
}

// Step routes one inbound event through the three consumers, in this order:
//
//  1. a reply to something this worker asked resolves it (and is then offered
//     to subscribers, which may want to render the conversation);
//  2. an event the worker has no tool for but a subscriber wants belongs to the
//     subscriber — a forwarded message is not an unknown tool;
//  3. everything else goes to the extension registry, which answers protocol
//     events, runs the registered handler, or answers request.failed.
func (w *BaseWorker) Step(evt event.Event) {
	if !w.PrepareEvent(evt) {
		return
	}
	if w.resolveReply(evt) {
		w.publish(evt)
		return
	}
	if !w.serves(evt.Type) && w.publish(evt) {
		return
	}
	w.DispatchExtension(evt)
}

// serves reports whether the extension registry handles this event type.
func (w *BaseWorker) serves(typ event.EventType) bool {
	for _, ext := range w.Extensions() {
		if ext.Event == typ {
			return true
		}
	}
	return false
}

// logf is the package's single logging seam, so tests stay quiet.
func logf(format string, args ...any) {
	log.Printf("[baseworker] "+format, args...)
}
