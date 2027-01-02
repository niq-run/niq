package runtimegateway

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type fakeBusHost struct {
	mu       sync.Mutex
	requests []capturedRequest
}

type capturedRequest struct {
	from string
	req  corebus.Request
}

func (f *fakeBusHost) HandleRequest(_ context.Context, req corebus.Request, from string) {
	f.mu.Lock()
	f.requests = append(f.requests, capturedRequest{from: from, req: req})
	f.mu.Unlock()
}

func take(t *testing.T, l *Lease) coreworker.ExternalDelivery {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d, err := l.Take(ctx)
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	return d
}

func TestEventSenderDelegatesToRouter(t *testing.T) {
	host := &fakeBusHost{}
	g := New(host, nil)
	p := g.EventSender("w1")
	if p == nil {
		t.Fatal("nil event sender")
	}
	evt := event.New("x", "w1", nil)
	if err := p.Send(context.Background(), evt, "w2"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := p.Broadcast(context.Background(), evt); err != nil {
		t.Fatalf("Broadcast: %v", err)
	}
	if err := p.Send(context.Background(), evt); err == nil {
		t.Fatal("Send without target succeeded")
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(host.requests))
	}
	if host.requests[0].from != "w1" || host.requests[0].req.Type != corebus.RequestSend || len(host.requests[0].req.Targets) != 1 {
		t.Fatalf("send request = %+v", host.requests[0])
	}
	if host.requests[1].req.Type != corebus.RequestBroadcast {
		t.Fatalf("broadcast request = %+v", host.requests[1])
	}
}

func TestLeaseFIFOAndAck(t *testing.T) {
	host := &fakeBusHost{}
	gone := 0
	g := New(host, func(string) { gone++ })
	l, err := g.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Epoch() != 1 {
		t.Fatalf("epoch = %d, want 1", l.Epoch())
	}
	if !g.Online("w1") {
		t.Fatal("worker not online with active lease")
	}
	for _, typ := range []string{"one", "two"} {
		if err := g.Deliver(context.Background(), "w1", event.New(event.EventType(typ), "a", nil)); err != nil {
			t.Fatalf("deliver %s: %v", typ, err)
		}
	}
	first := take(t, l)
	second := take(t, l)
	if first.Event.Type != "one" || second.Event.Type != "two" {
		t.Fatalf("order = %s,%s, want one,two", first.Event.Type, second.Event.Type)
	}
	if g.Pending("w1") != 2 {
		t.Fatalf("pending = %d, want 2 in-flight", g.Pending("w1"))
	}
	if err := l.Ack(context.Background(), first.MessageID); err != nil {
		t.Fatal(err)
	}
	if err := l.Ack(context.Background(), first.MessageID); err != nil {
		t.Fatalf("duplicate Ack: %v", err)
	}
	if err := l.Ack(context.Background(), second.MessageID); err != nil {
		t.Fatal(err)
	}
	if g.Pending("w1") != 0 {
		t.Fatalf("pending after ack = %d, want 0", g.Pending("w1"))
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if gone != 1 {
		t.Fatalf("gone callbacks = %d, want 1", gone)
	}
	if g.Online("w1") {
		t.Fatal("worker still online after lease close")
	}
	if err := g.Deliver(context.Background(), "w1", event.New("late", "a", nil)); !errors.Is(err, ErrInactive) {
		t.Fatalf("deliver after close = %v, want ErrInactive", err)
	}
}

func TestLeaseReplacementFencesOldAndRequeuesInFlight(t *testing.T) {
	host := &fakeBusHost{}
	gone := 0
	g := New(host, func(string) { gone++ })
	old, err := g.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"one", "two"} {
		if err := g.Deliver(context.Background(), "w1", event.New(event.EventType(typ), "a", nil)); err != nil {
			t.Fatal(err)
		}
	}
	first := take(t, old)
	fresh, err := g.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Epoch() != 2 {
		t.Fatalf("fresh epoch = %d, want 2", fresh.Epoch())
	}
	if _, err := old.Take(context.Background()); !errors.Is(err, ErrLeaseRevoked) {
		t.Fatalf("old Take = %v, want ErrLeaseRevoked", err)
	}
	if err := old.Ack(context.Background(), first.MessageID); !errors.Is(err, ErrLeaseRevoked) {
		t.Fatalf("old Ack = %v, want ErrLeaseRevoked", err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if gone != 0 {
		t.Fatalf("old lease Close fired gone %d times, want 0", gone)
	}
	if !g.Online("w1") {
		t.Fatal("fresh lease endpoint not online")
	}
	gotOne := take(t, fresh)
	gotTwo := take(t, fresh)
	if gotOne.Event.Type != "one" || gotTwo.Event.Type != "two" {
		t.Fatalf("fresh order = %s,%s, want one,two", gotOne.Event.Type, gotTwo.Event.Type)
	}
}

func TestQueueCapacity(t *testing.T) {
	host := &fakeBusHost{}
	g := New(host, nil)
	g.capacity = 1
	l, err := g.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := g.Deliver(context.Background(), "w1", event.New("one", "a", nil)); err != nil {
		t.Fatal(err)
	}
	if err := g.Deliver(context.Background(), "w1", event.New("two", "a", nil)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second deliver = %v, want ErrQueueFull", err)
	}
}
