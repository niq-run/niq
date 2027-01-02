package inbox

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
	mu         sync.Mutex
	requests   []capturedRequest
	endpoints  map[string]func(context.Context, event.Event) error
	connects   int
	disconnect int
}

type capturedRequest struct {
	from string
	req  corebus.Request
}

func newFakeBusHost() *fakeBusHost {
	return &fakeBusHost{endpoints: make(map[string]func(context.Context, event.Event) error)}
}

func (f *fakeBusHost) HandleRequest(_ context.Context, req corebus.Request, from string) {
	f.mu.Lock()
	f.requests = append(f.requests, capturedRequest{from: from, req: req})
	f.mu.Unlock()
}

func (f *fakeBusHost) ConnectEndpoint(workerID string, deliver func(context.Context, event.Event) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endpoints[workerID] = deliver
	f.connects++
	return nil
}

func (f *fakeBusHost) DisconnectEndpoint(workerID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.endpoints[workerID]; ok {
		delete(f.endpoints, workerID)
		f.disconnect++
	}
}

func (f *fakeBusHost) deliver(t *testing.T, workerID string, evt event.Event) error {
	t.Helper()
	f.mu.Lock()
	deliver := f.endpoints[workerID]
	f.mu.Unlock()
	if deliver == nil {
		return ErrInactive
	}
	return deliver(context.Background(), evt)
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

func TestEgressPortDelegatesToBus(t *testing.T) {
	host := newFakeBusHost()
	d := New(host)
	p := d.EgressPort("w1")
	if p == nil {
		t.Fatal("nil egress port")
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
	host := newFakeBusHost()
	d := New(host)
	l, err := d.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Epoch() != 1 {
		t.Fatalf("epoch = %d, want 1", l.Epoch())
	}
	for _, typ := range []string{"one", "two"} {
		if err := host.deliver(t, "w1", event.New(event.EventType(typ), "a", nil)); err != nil {
			t.Fatalf("deliver %s: %v", typ, err)
		}
	}
	first := take(t, l)
	second := take(t, l)
	if first.Event.Type != "one" || second.Event.Type != "two" {
		t.Fatalf("order = %s,%s, want one,two", first.Event.Type, second.Event.Type)
	}
	if d.Pending("w1") != 2 {
		t.Fatalf("pending = %d, want 2 in-flight", d.Pending("w1"))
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
	if d.Pending("w1") != 0 {
		t.Fatalf("pending after ack = %d, want 0", d.Pending("w1"))
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if host.disconnect != 1 {
		t.Fatalf("disconnect = %d, want 1", host.disconnect)
	}
	if err := host.deliver(t, "w1", event.New("late", "a", nil)); !errors.Is(err, ErrInactive) {
		t.Fatalf("deliver after close = %v, want ErrInactive", err)
	}
}

func TestLeaseReplacementFencesOldAndRequeuesInFlight(t *testing.T) {
	host := newFakeBusHost()
	d := New(host)
	old, err := d.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"one", "two"} {
		if err := host.deliver(t, "w1", event.New(event.EventType(typ), "a", nil)); err != nil {
			t.Fatal(err)
		}
	}
	first := take(t, old)
	// Leave the second queued and the first in-flight, then replace the lease.
	fresh, err := d.OpenLease("w1")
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
	// Old Close must not disconnect the fresh lease's endpoint.
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if host.disconnect != 0 {
		t.Fatalf("old lease Close disconnected fresh endpoint: %d", host.disconnect)
	}
	// Requeued in-flight first + still-pending second arrive in original order.
	gotOne := take(t, fresh)
	gotTwo := take(t, fresh)
	if gotOne.Event.Type != "one" || gotTwo.Event.Type != "two" {
		t.Fatalf("fresh order = %s,%s, want one,two", gotOne.Event.Type, gotTwo.Event.Type)
	}
}

func TestQueueCapacity(t *testing.T) {
	host := newFakeBusHost()
	d := New(host)
	d.capacity = 1
	l, err := d.OpenLease("w1")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := host.deliver(t, "w1", event.New("one", "a", nil)); err != nil {
		t.Fatal(err)
	}
	if err := host.deliver(t, "w1", event.New("two", "a", nil)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second deliver = %v, want ErrQueueFull", err)
	}
}
