package baseworker

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// loopChannel is a WorkerSideChannel double: what the worker sends is recorded,
// and what the test pushes into `in` is delivered to the serve loop.
type loopChannel struct {
	mu      sync.Mutex
	sent    []event.Event
	targets [][]string
	in      chan event.Event
}

func newLoopChannel() *loopChannel { return &loopChannel{in: make(chan event.Event, 32)} }

func (c *loopChannel) ID() string { return "w1" }
func (c *loopChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	c.targets = append(c.targets, append([]string(nil), targets...))
	c.mu.Unlock()
	return nil
}
func (c *loopChannel) Broadcast(context.Context, event.Event) error        { return nil }
func (c *loopChannel) Receive(context.Context) (<-chan event.Event, error) { return c.in, nil }
func (c *loopChannel) Close() error                                        { return nil }

// waitFor polls until cond holds or the deadline passes.
func (c *loopChannel) waitFor(t *testing.T, what string, cond func([]event.Event) bool) []event.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		sent := append([]event.Event(nil), c.sent...)
		c.mu.Unlock()
		if cond(sent) {
			return sent
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
	return nil
}

func (c *loopChannel) sentOfType(typ event.EventType) (event.Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, evt := range c.sent {
		if evt.Type == typ {
			return evt, true
		}
	}
	return event.Event{}, false
}

// TestServeAnswersToolsAndResolvesRequests covers both directions through one
// loop: an inbound tool call is answered, and an outbound Request is resolved
// when its reply arrives on the stream.
func TestServeAnswersToolsAndResolvesRequests(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	w.Register(Extension{Event: "echo"}, func(evt event.Event) {
		tc := ParseToolCall(evt)
		w.ReplyCompleted(tc.CallerID, tc.CallID, tc.Args["text"], tc.TraceID)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	// Inbound: a peer calls the tool, and the reply echoes the request id.
	in := event.New("echo", "peer", map[string]any{"text": "hi"})
	in.RequestId = "call-1"
	ch.in <- in
	ch.waitFor(t, "the echo reply", func(sent []event.Event) bool {
		for _, evt := range sent {
			if evt.Type == event.TypeRequestCompleted && evt.RequestId == "call-1" {
				return true
			}
		}
		return false
	})

	// Outbound: the worker asks a peer, and its reply resolves the Request.
	done := make(chan event.Event, 1)
	errs := make(chan error, 1)
	go func() {
		reply, err := w.Request(ctx, "peer", event.New("peer.ask", "w1", map[string]any{}))
		if err != nil {
			errs <- err
			return
		}
		done <- reply
	}()

	sent := ch.waitFor(t, "the outbound request", func(sent []event.Event) bool {
		for _, evt := range sent {
			if evt.Type == "peer.ask" {
				return true
			}
		}
		return false
	})
	var ask event.Event
	for _, evt := range sent {
		if evt.Type == "peer.ask" {
			ask = evt
		}
	}
	if ask.RequestId == "" || ask.TraceID == "" {
		t.Fatalf("outbound request has no correlation ids: %+v", ask)
	}

	reply := event.New(event.TypeRequestCompleted, "peer", map[string]any{"result": "pong"})
	reply.RequestId = ask.RequestId
	ch.in <- reply

	select {
	case got := <-done:
		if got.Payload["result"] != "pong" {
			t.Fatalf("reply = %+v", got)
		}
	case err := <-errs:
		t.Fatalf("Request: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Request did not resolve")
	}
}

func TestRequestReportsFailedReply(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	errs := make(chan error, 1)
	go func() {
		_, err := w.Request(ctx, "peer", event.New("peer.ask", "w1", nil))
		errs <- err
	}()
	sent := ch.waitFor(t, "the outbound request", func(sent []event.Event) bool {
		for _, evt := range sent {
			if evt.Type == "peer.ask" {
				return true
			}
		}
		return false
	})
	var ask event.Event
	for _, evt := range sent {
		if evt.Type == "peer.ask" {
			ask = evt
		}
	}
	fail := event.New(event.TypeRequestFailed, "peer", map[string]any{"error": "nope"})
	fail.RequestId = ask.RequestId
	ch.in <- fail

	select {
	case err := <-errs:
		re, ok := err.(*ReplyError)
		if !ok || re.Message != "nope" {
			t.Fatalf("err = %v, want a ReplyError carrying the message", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Request did not resolve")
	}
}

func TestRequestTimesOut(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	w.SetRequestTimeout(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	if _, err := w.Request(ctx, "peer", event.New("peer.ask", "w1", nil)); err == nil {
		t.Fatal("Request succeeded without a reply")
	}
}

// TestSubscriptionTakesOwnershipOfAnEvent verifies a subscribed event is
// delivered to the subscriber and NOT answered as an unknown tool, even though it
// carries a request id.
func TestSubscriptionTakesOwnershipOfAnEvent(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)

	got := make(chan event.Event, 1)
	w.OnEvent(func(evt event.Event) { got <- evt }, event.TypeWorkerInput)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	in := event.New(event.TypeWorkerInput, "peer", map[string]any{"content": "hi"})
	in.RequestId = "r1"
	ch.in <- in

	select {
	case evt := <-got:
		if evt.RequestId != "r1" {
			t.Fatalf("delivered = %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the subscription was not delivered")
	}

	// Give the loop a moment to (wrongly) answer, then assert it did not.
	time.Sleep(20 * time.Millisecond)
	if _, ok := ch.sentOfType(event.TypeRequestFailed); ok {
		t.Fatalf("a subscribed message was answered as an unknown tool: %+v", ch.sent)
	}
}

func TestNotificationGetsNoReply(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	ch.in <- event.New("unknown.event", "peer", nil) // no request id: a notification
	time.Sleep(20 * time.Millisecond)
	if len(ch.sent) != 0 {
		t.Fatalf("a notification was answered: %+v", ch.sent)
	}
}

// TestApprovalsParkAndDecide covers the human-in-the-loop capability: the
// capability is declared, a request is parked, and the decision is sent back to
// the requester as approval.decision.
func TestApprovalsParkAndDecide(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("human", ch)
	w.SetPresence(Presence{Type: "user"})
	w.EnableApprovals()

	if _, ok := w.Inbox().(*approvals); !ok {
		t.Fatal("Inbox() is nil after EnableApprovals")
	}
	declared := false
	for _, ext := range w.Extensions() {
		if ext.Event == event.TypeApprovalRequest {
			declared = true
		}
	}
	if !declared {
		t.Fatal("approval.request is not in the watch contract")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}
	defer func() { _ = w.StopServing() }()

	req := event.New(event.TypeApprovalRequest, "workspace", map[string]any{"action": "mount.add", "path": "/etc"})
	req.RequestId = "approve-1"
	req.TraceID = "trace-1"
	ch.in <- req

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(w.Inbox().Pending()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	pending := w.Inbox().Pending()
	if len(pending) != 1 || pending[0].RequestID != "approve-1" || pending[0].Action != "mount.add" {
		t.Fatalf("pending = %+v", pending)
	}

	if err := w.Inbox().Decide(context.Background(), "approve-1", true, "ok"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	ch.waitFor(t, "the approval decision", func(sent []event.Event) bool {
		for _, evt := range sent {
			if evt.Type == event.TypeApprovalDecision && evt.RequestId == "approve-1" {
				return true
			}
		}
		return false
	})
	if len(w.Inbox().Pending()) != 0 || len(w.Inbox().Decided()) != 1 {
		t.Fatalf("inbox after deciding: pending=%d decided=%d", len(w.Inbox().Pending()), len(w.Inbox().Decided()))
	}

	// The inbox survives a snapshot: what was parked and what was settled.
	blob, err := w.SnapshotApprovals()
	if err != nil || len(blob) == 0 {
		t.Fatalf("SnapshotApprovals = %v, %v", blob, err)
	}
	restored := NewBaseWorker("human2", newLoopChannel())
	restored.EnableApprovals()
	if err := restored.RestoreApprovals(blob); err != nil {
		t.Fatalf("RestoreApprovals: %v", err)
	}
	if len(restored.Inbox().Decided()) != 1 {
		t.Fatalf("restored decided = %+v", restored.Inbox().Decided())
	}
}

func TestStopServingFailsInFlightRequests(t *testing.T) {
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.StartServing(ctx); err != nil {
		t.Fatalf("StartServing: %v", err)
	}

	errs := make(chan error, 1)
	go func() {
		_, err := w.Request(ctx, "peer", event.New("peer.ask", "w1", nil))
		errs <- err
	}()
	ch.waitFor(t, "the outbound request", func(sent []event.Event) bool {
		for _, evt := range sent {
			if evt.Type == "peer.ask" {
				return true
			}
		}
		return false
	})
	_ = w.StopServing()

	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("Request succeeded although the worker stopped")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StopServing did not unblock the request")
	}
}
