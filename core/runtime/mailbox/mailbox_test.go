package mailbox

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
)

type fakeChannel struct {
	mu     sync.Mutex
	in     chan event.Event
	sent   []sentEvent
	closed bool
	closeN int
}

type sentEvent struct {
	evt     event.Event
	targets []string
}

func newFakeChannel(buf int) *fakeChannel {
	return &fakeChannel{in: make(chan event.Event, buf)}
}

func (f *fakeChannel) ID() string       { return "conn" }
func (f *fakeChannel) WorkerID() string { return "w" }
func (f *fakeChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentEvent{evt: evt, targets: append([]string(nil), targets...)})
	return nil
}
func (f *fakeChannel) Broadcast(context.Context, event.Event) error { return nil }
func (f *fakeChannel) Receive(context.Context) (<-chan event.Event, error) {
	return f.in, nil
}
func (f *fakeChannel) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeN++
	if !f.closed {
		f.closed = true
		close(f.in)
	}
	return nil
}
func (f *fakeChannel) sentEvents() []sentEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentEvent(nil), f.sent...)
}
func (f *fakeChannel) closedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeN
}

var _ corebus.WorkerSideChannel = (*fakeChannel)(nil)

type recordingPatcher struct {
	patch map[string]any
	err   error
}

func (p *recordingPatcher) PatchConfig(_ context.Context, patch map[string]any) error {
	p.patch = patch
	return p.err
}

func recvWithin(t *testing.T, ch <-chan worker.Delivery) worker.Delivery {
	t.Helper()
	select {
	case d, ok := <-ch:
		if !ok {
			t.Fatal("delivery channel closed")
		}
		return d
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for delivery")
		return worker.Delivery{}
	}
}

func TestWindowOneAndFIFO(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, err := m.Receive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ch.in <- event.New("one", "a", nil)
	ch.in <- event.New("two", "a", nil)

	first := recvWithin(t, deliveries)
	if first.Event.Type != "one" || first.Seq != 1 {
		t.Fatalf("first = %+v, want one seq 1", first)
	}
	select {
	case d := <-deliveries:
		t.Fatalf("second delivery %+v released before Ack", d)
	case <-time.After(80 * time.Millisecond):
	}
	m.Ack(first.Seq)
	second := recvWithin(t, deliveries)
	if second.Event.Type != "two" || second.Seq != 2 {
		t.Fatalf("second = %+v, want two seq 2", second)
	}
	m.Ack(999) // unknown seq is ignored
	m.Ack(second.Seq)
}

func TestCapacityCountsInFlightAndRejectsRequests(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, err := m.Receive(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ch.in <- event.New("one", "a", nil)
	first := recvWithin(t, deliveries)  // in-flight
	ch.in <- event.New("two", "a", nil) // queued, total 2
	req := event.New("call", "caller", nil)
	req.RequestId = "req-1"
	req.TraceID = "trace-1"
	ch.in <- req // dropped (capacity full)

	deadline := time.Now().Add(time.Second)
	var rejects []sentEvent
	for time.Now().Before(deadline) {
		rejects = ch.sentEvents()
		if len(rejects) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(rejects) != 1 {
		t.Fatalf("sent = %+v, want one rejection", rejects)
	}
	got := rejects[0]
	if got.evt.Type != event.TypeRequestRejected || got.evt.RequestId != "req-1" || got.evt.TraceID != "trace-1" || len(got.targets) != 1 || got.targets[0] != "caller" {
		t.Fatalf("rejection = %+v targets=%v", got.evt, got.targets)
	}
	if _, full := m.Dropped(); full != 1 {
		t.Fatalf("dropped full = %d, want 1", full)
	}

	m.Ack(first.Seq)
	second := recvWithin(t, deliveries)
	if second.Event.Type != "two" {
		t.Fatalf("second = %+v, want two", second)
	}
}

func TestNonRequestDropIsSilent(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, _ := m.Receive(context.Background())
	ch.in <- event.New("one", "a", nil)
	first := recvWithin(t, deliveries)
	ch.in <- event.New("two", "a", nil)
	time.Sleep(50 * time.Millisecond)
	if sent := ch.sentEvents(); len(sent) != 0 {
		t.Fatalf("non-request drop sent %+v", sent)
	}
	m.Ack(first.Seq)
}

func TestExpiryFiltering(t *testing.T) {
	ch := newFakeChannel(8)
	now := time.UnixMilli(1000)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 8, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, _ := m.Receive(context.Background())

	expired := event.New("old", "a", nil)
	expired.ExpiresAt = 999
	fresh := event.New("new", "a", nil)
	fresh.ExpiresAt = 1000 // exactly now is still valid
	ch.in <- expired
	ch.in <- fresh
	got := recvWithin(t, deliveries)
	if got.Event.Type != "new" {
		t.Fatalf("got %+v, want fresh event", got)
	}
	if _, expiredN := m.Dropped(); expiredN != 0 {
		t.Fatalf("full drops = %d", expiredN)
	}
	if exp, _ := m.Dropped(); exp != 1 {
		t.Fatalf("expired drops = %d, want 1", exp)
	}
}

func TestSubscribePatchesOnlyOnSuccess(t *testing.T) {
	ch := newFakeChannel(1)
	patcher := &recordingPatcher{}
	m, err := New(Config{WorkerID: "w", Channel: ch, Patcher: patcher})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	patterns := []event.EventPattern{event.NewPattern("worker.health")}
	if err := m.Subscribe(context.Background(), patterns); err != nil {
		t.Fatal(err)
	}
	if got, _ := patcher.patch["subscribe"].([]event.EventPattern); len(got) != 1 || got[0].Type != "worker.health" {
		t.Fatalf("patch = %+v", patcher.patch)
	}
	if got := m.SubscribePatterns(); len(got) != 1 || got[0].Type != "worker.health" {
		t.Fatalf("snapshot = %+v", got)
	}

	boom := errors.New("denied")
	patcher.err = boom
	if err := m.Subscribe(context.Background(), []event.EventPattern{event.NewPattern("*")}); !errors.Is(err, boom) {
		t.Fatalf("subscribe err = %v, want boom", err)
	}
	if got := m.SubscribePatterns(); len(got) != 1 || got[0].Type != "worker.health" {
		t.Fatalf("snapshot changed after failed patch: %+v", got)
	}
}

func TestSubscribeWithoutPatcher(t *testing.T) {
	ch := newFakeChannel(1)
	m, err := New(Config{WorkerID: "w", Channel: ch})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Subscribe(context.Background(), nil); !errors.Is(err, ErrConfigUnavailable) {
		t.Fatalf("err = %v, want ErrConfigUnavailable", err)
	}
}

func TestCloseClosesChannelAndStream(t *testing.T) {
	ch := newFakeChannel(1)
	m, err := New(Config{WorkerID: "w", Channel: ch})
	if err != nil {
		t.Fatal(err)
	}
	deliveries, _ := m.Receive(context.Background())
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if ch.closedCount() != 1 {
		t.Fatalf("channel close count = %d, want 1", ch.closedCount())
	}
	if _, ok := <-deliveries; ok {
		t.Fatal("delivery channel stayed open after Close")
	}
}

func TestReceiveOnlyOnce(t *testing.T) {
	ch := newFakeChannel(1)
	m, err := New(Config{WorkerID: "w", Channel: ch})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := m.Receive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Receive(context.Background()); err == nil {
		t.Fatal("second Receive succeeded")
	}
}

// TestIdleTracksQueueAndInFlight verifies the mailbox's generic idle fact:
// empty is idle, a delivery awaiting Ack is not, a queued event is not, and
// returning to empty after the last Ack makes it idle again.
func TestIdleTracksQueueAndInFlight(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, err := m.Receive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !m.Idle() {
		t.Fatal("new empty mailbox is not idle")
	}

	ch.in <- event.New("one", "a", nil)
	first := recvWithin(t, deliveries)
	if m.Idle() {
		t.Fatal("mailbox with in-flight delivery reported idle")
	}

	ch.in <- event.New("two", "a", nil)
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		queued := len(m.queue)
		m.mu.Unlock()
		if queued == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the second event to queue")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m.Idle() {
		t.Fatal("mailbox with in-flight + queued events reported idle")
	}

	m.Ack(first.Seq)
	second := recvWithin(t, deliveries)
	if m.Idle() {
		t.Fatal("mailbox with the second in-flight delivery reported idle")
	}
	m.Ack(second.Seq)
	if !m.Idle() {
		t.Fatal("mailbox did not become idle after the last Ack")
	}

	expired := event.New("old", "a", nil)
	expired.ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	ch.in <- expired
	deadline = time.Now().Add(time.Second)
	for {
		exp, _ := m.Dropped()
		if exp == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the expired event to be dropped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !m.Idle() {
		t.Fatal("dropping an expired event made the mailbox non-idle")
	}
}

func TestSubmitInternalUsesReserveWhenExternalFull(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 1, InternalReserve: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, err := m.Receive(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ch.in <- event.New("external", "a", nil)
	first := recvWithin(t, deliveries)
	if first.Event.Type != "external" {
		t.Fatalf("first = %+v, want external", first)
	}
	// External capacity is full (one in-flight) and further external traffic is
	// dropped, but a reliable internal completion still enters via reserve.
	ch.in <- event.New("external-dropped", "a", nil)
	if err := m.SubmitInternal(context.Background(), worker.InternalEvent{
		Kind: "test.completed", AttemptID: "a1", Payload: "ok",
	}); err != nil {
		t.Fatalf("SubmitInternal: %v", err)
	}
	m.Ack(first.Seq)
	second := recvWithin(t, deliveries)
	if second.Internal == nil || second.Internal.Kind != "test.completed" || second.Internal.AttemptID != "a1" {
		t.Fatalf("second = %+v, want internal completion", second)
	}
	m.Ack(second.Seq)
}

func TestSubmitInternalBestEffortMayDropWhenFull(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 1, InternalReserve: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	deliveries, _ := m.Receive(context.Background())
	ch.in <- event.New("external", "a", nil)
	first := recvWithin(t, deliveries)
	if err := m.SubmitInternal(context.Background(), worker.InternalEvent{
		Kind: "progress", AttemptID: "a1", BestEffort: true,
	}); err != nil {
		t.Fatalf("best-effort SubmitInternal: %v", err)
	}
	m.Ack(first.Seq)
	// The dropped progress must not produce a delivery; closing the mailbox
	// makes the absence observable.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if d, ok := <-deliveries; ok {
		t.Fatalf("unexpected delivery after dropped progress: %+v", d)
	}
}

func TestSubmitInternalAfterCloseReturnsClosed(t *testing.T) {
	ch := newFakeChannel(1)
	m, err := New(Config{WorkerID: "w", Channel: ch})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.SubmitInternal(context.Background(), worker.InternalEvent{Kind: "late"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("SubmitInternal after Close = %v, want ErrClosed", err)
	}
}

func TestCloseInboundDrainsAcceptedAndRejectsNewInternal(t *testing.T) {
	ch := newFakeChannel(8)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 8})
	if err != nil {
		t.Fatal(err)
	}
	deliveries, err := m.Receive(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ch.in <- event.New("one", "a", nil)
	first := recvWithin(t, deliveries)
	ch.in <- event.New("two", "a", nil)
	// Wait until the pump has accepted the second event into the queue.
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		queued := len(m.queue)
		m.mu.Unlock()
		if queued == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second event was not queued")
		}
		time.Sleep(time.Millisecond)
	}

	m.CloseInbound()
	if err := m.SubmitInternal(context.Background(), worker.InternalEvent{Kind: "late"}); !errors.Is(err, ErrInboundClosed) {
		t.Fatalf("SubmitInternal after CloseInbound = %v, want ErrInboundClosed", err)
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- m.Drain(drainCtx) }()
	select {
	case err := <-drained:
		t.Fatalf("Drain returned before in-flight Ack: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	m.Ack(first.Seq)
	second := recvWithin(t, deliveries)
	if second.Event.Type != "two" {
		t.Fatalf("second = %+v, want two", second)
	}
	select {
	case err := <-drained:
		t.Fatalf("Drain returned before second Ack: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	m.Ack(second.Seq)
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Drain did not return after queue emptied")
	}
	select {
	case _, ok := <-deliveries:
		if ok {
			t.Fatal("delivery stream remained open after drain")
		}
	case <-time.After(time.Second):
		t.Fatal("delivery stream did not close after drain")
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestCloseWaitsForRejectGoroutine(t *testing.T) {
	ch := &blockingRejectChannel{in: make(chan event.Event, 1), started: make(chan struct{})}
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 1, RejectTimeout: 80 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	deliveries, _ := m.Receive(context.Background())
	ch.in <- event.New("one", "a", nil)
	_ = recvWithin(t, deliveries)
	req := event.New("call", "caller", nil)
	req.RequestId = "req-1"
	ch.in <- req
	select {
	case <-ch.started:
	case <-time.After(time.Second):
		t.Fatal("reject send did not start")
	}
	start := time.Now()
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("Close returned in %v, before the reject goroutine finished", elapsed)
	}
}

type blockingRejectChannel struct {
	in      chan event.Event
	started chan struct{}
	once    sync.Once
}

func (c *blockingRejectChannel) ID() string       { return "conn" }
func (c *blockingRejectChannel) WorkerID() string { return "w" }
func (c *blockingRejectChannel) Send(ctx context.Context, _ event.Event, _ ...string) error {
	c.once.Do(func() { close(c.started) })
	<-ctx.Done()
	return ctx.Err()
}
func (c *blockingRejectChannel) Broadcast(context.Context, event.Event) error { return nil }
func (c *blockingRejectChannel) Receive(context.Context) (<-chan event.Event, error) {
	return c.in, nil
}
func (c *blockingRejectChannel) Close() error { return nil }

func TestDrainRequiresCloseInboundAndRespectsContext(t *testing.T) {
	ch := newFakeChannel(4)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Receive(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := m.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain before CloseInbound = %v, want deadline exceeded", err)
	}

	m.CloseInbound()
	m.CloseInbound() // idempotent
	if err := m.Drain(context.Background()); err != nil {
		t.Fatalf("Drain after CloseInbound: %v", err)
	}
	if !m.Idle() {
		t.Fatal("empty drained mailbox is not idle")
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestCloseInboundWakesCapacityWaiter(t *testing.T) {
	ch := newFakeChannel(4)
	m, err := New(Config{WorkerID: "w", Channel: ch, Capacity: 1, InternalReserve: 1})
	if err != nil {
		t.Fatal(err)
	}
	// No Receive consumer: the first external event becomes in-flight and the
	// delivery loop blocks sending it, which makes the queue budget deterministic.
	ch.in <- event.New("one", "a", nil)
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		inFlight := m.inFlight
		m.mu.Unlock()
		if inFlight {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first external event did not become in-flight")
		}
		time.Sleep(time.Millisecond)
	}

	if err := m.SubmitInternal(context.Background(), worker.InternalEvent{Kind: "queued"}); err != nil {
		t.Fatalf("first reliable internal: %v", err)
	}
	waiter := make(chan error, 1)
	go func() {
		waiter <- m.SubmitInternal(context.Background(), worker.InternalEvent{Kind: "blocked"})
	}()
	select {
	case err := <-waiter:
		t.Fatalf("second reliable internal returned before capacity freed: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	m.CloseInbound()
	select {
	case err := <-waiter:
		if !errors.Is(err, ErrInboundClosed) {
			t.Fatalf("capacity waiter err = %v, want ErrInboundClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("CloseInbound did not wake the capacity waiter")
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
