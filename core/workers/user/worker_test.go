package user

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// fakeChannel is the bus side of the worker: what it sends is recorded, and what
// the test pushes into `in` is delivered to its loop.
type fakeChannel struct {
	mu      sync.Mutex
	sent    []event.Event
	targets [][]string
	in      chan event.Event
}

func newFakeChannel() *fakeChannel { return &fakeChannel{in: make(chan event.Event, 16)} }

func (c *fakeChannel) ID() string { return "user" }
func (c *fakeChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	c.targets = append(c.targets, append([]string(nil), targets...))
	c.mu.Unlock()
	return nil
}
func (c *fakeChannel) Broadcast(_ context.Context, evt event.Event) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	c.targets = append(c.targets, nil)
	c.mu.Unlock()
	return nil
}
func (c *fakeChannel) Receive(context.Context) (<-chan event.Event, error) { return c.in, nil }
func (c *fakeChannel) Close() error                                        { return nil }

func (c *fakeChannel) find(pred func(event.Event) bool) (event.Event, []string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, evt := range c.sent {
		if pred(evt) {
			return evt, c.targets[i], true
		}
	}
	return event.Event{}, nil, false
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestServesApprovalsAndSurvivesARestart covers the user worker's whole job: it
// joins as the user's identity, declares the approval capability, parks a
// request, sends the decision back to the requester, and snapshots the inbox so
// a restart can still answer what was parked.
func TestServesApprovalsAndSurvivesARestart(t *testing.T) {
	ch := newFakeChannel()
	w := New(Config{ID: "user", Type: "user", Bus: ch})
	if got := w.PresenceInfo().Type; got != "user" {
		t.Fatalf("presence type = %q, want user", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })

	// Presence: worker.ready carries the type, self-excluded and transient.
	ready, targets, ok := ch.find(func(e event.Event) bool { return e.Type == event.TypeWorkerReady })
	if !ok {
		t.Fatal("worker.ready was not announced")
	}
	if ready.Payload["type"] != "user" || !ready.Transient || ready.ExcludeWorkerID != "user" {
		t.Fatalf("worker.ready = %+v", ready)
	}
	if len(targets) != 0 {
		t.Fatalf("worker.ready targets = %v, want a broadcast", targets)
	}

	// The capability is declared in the roster contract.
	declared := false
	for _, ext := range w.Extensions() {
		if ext.Event == event.TypeApprovalRequest {
			declared = true
		}
	}
	if !declared {
		t.Fatal("approval.request is not declared")
	}

	// A peer parks an approval; the user answers it.
	req := event.New(event.TypeApprovalRequest, "ws.0", map[string]any{
		"action": "mount.add",
		"path":   "/etc",
	})
	req.RequestId = "approve-1"
	req.TraceID = "trace-1"
	ch.in <- req

	waitFor(t, "the parked approval", func() bool { return len(w.Inbox().Pending()) == 1 })
	pending := w.Inbox().Pending()[0]
	if pending.RequestID != "approve-1" || pending.Action != "mount.add" || pending.Path != "/etc" {
		t.Fatalf("pending = %+v", pending)
	}

	if err := w.Inbox().Decide(context.Background(), "approve-1", true, "ok"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	decision, targets, ok := ch.find(func(e event.Event) bool {
		return e.Type == event.TypeApprovalDecision && e.RequestId == "approve-1"
	})
	if !ok {
		t.Fatal("approval.decision was not sent")
	}
	if len(targets) != 1 || targets[0] != "ws.0" {
		t.Fatalf("decision targets = %v, want the requester", targets)
	}
	if decision.Payload["approved"] != true || decision.TraceID != "trace-1" {
		t.Fatalf("decision = %+v", decision)
	}

	// The inbox survives a snapshot/restore cycle (what a restart does).
	blob, err := w.Snapshot()
	if err != nil || len(blob) == 0 {
		t.Fatalf("Snapshot = %v, %v", blob, err)
	}
	restored := New(Config{ID: "user", Type: "user", Bus: newFakeChannel()})
	if err := restored.Restore(blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(restored.Inbox().Pending()) != 0 || len(restored.Inbox().Decided()) != 1 {
		t.Fatalf("restored inbox: pending=%d decided=%d",
			len(restored.Inbox().Pending()), len(restored.Inbox().Decided()))
	}
	if got := restored.Inbox().Decided()[0].Decision; got == nil || !got.Approved {
		t.Fatalf("restored decision = %+v", got)
	}
}
