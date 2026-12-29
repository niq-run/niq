package runtimehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestActivationUsesMailboxWindow(t *testing.T) {
	received := make(chan event.Event, 4)
	release := make(chan struct{})
	c := New(Config{
		RuntimeID: "rt-1",
		Endpoint:  "127.0.0.1:9001",
		HandlerFor: func(string, coreworker.WorkerSpec) Handler {
			return HandlerFunc(func(_ context.Context, evt event.Event) {
				received <- evt
				if evt.Type == "first" {
					<-release
				}
			})
		},
		Logf: func(string, ...any) {},
	})
	defer c.Shutdown()

	info, err := c.Activate(context.Background(), "w1", coreworker.WorkerSpec{WorkerConfig: coreworker.WorkerConfig{ID: "w1", Type: "reason"}}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if info.RuntimeID != "rt-1" || info.Endpoint != "127.0.0.1:9001" || info.Epoch != 7 {
		t.Fatalf("activation = %+v", info)
	}

	if err := c.Deliver(context.Background(), "w1", event.New("first", "caller", nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case evt := <-received:
		if evt.Type != "first" {
			t.Fatalf("first = %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("first event not delivered")
	}

	if err := c.Deliver(context.Background(), "w1", event.New("second", "caller", nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case evt := <-received:
		t.Fatalf("second event %s delivered before handler returned/Ack", evt.Type)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	select {
	case evt := <-received:
		if evt.Type != "second" {
			t.Fatalf("second = %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("second event not delivered after Ack")
	}
}

func TestDeactivateAndIdempotentActivate(t *testing.T) {
	c := New(Config{RuntimeID: "rt", Endpoint: "ep", Logf: func(string, ...any) {}})
	defer c.Shutdown()
	spec := coreworker.WorkerSpec{WorkerConfig: coreworker.WorkerConfig{ID: "w1", Type: "reason"}}
	a, err := c.Activate(context.Background(), "w1", spec, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Activate(context.Background(), "w1", spec, 1)
	if err != nil || a != b {
		t.Fatalf("idempotent activate = %+v,%v want %+v", b, err, a)
	}
	if got := c.List(); len(got) != 1 || got[0].WorkerID != "w1" {
		t.Fatalf("list = %+v", got)
	}
	if err := c.Deactivate(context.Background(), "w1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get("w1"); ok {
		t.Fatal("worker still active after deactivate")
	}
	if err := c.Deliver(context.Background(), "w1", event.New("x", "a", nil)); !errors.Is(err, ErrNotActive) {
		t.Fatalf("deliver after deactivate = %v, want ErrNotActive", err)
	}
	if err := c.Deactivate(context.Background(), "w1"); err != nil {
		t.Fatalf("second deactivate: %v", err)
	}
}
