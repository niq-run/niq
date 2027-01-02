package outbox

import (
	"context"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

type fakeRouter struct {
	from   string
	sent   []string
	broadc bool
	ev     event.Event
}

func (f *fakeRouter) Send(_ context.Context, from string, evt event.Event, targets ...string) error {
	f.from, f.ev, f.sent = from, evt, append([]string(nil), targets...)
	return nil
}

func (f *fakeRouter) Broadcast(_ context.Context, from string, evt event.Event) error {
	f.from, f.ev, f.broadc = from, evt, true
	return nil
}

func TestFactoryBindsWorkerIdentity(t *testing.T) {
	r := &fakeRouter{}
	o := New(r).For("w1")
	evt := event.New("ping", "ignored", nil)
	if err := o.Send(context.Background(), evt, "w2", "w3"); err != nil {
		t.Fatal(err)
	}
	if r.from != "w1" || len(r.sent) != 2 || r.sent[0] != "w2" || r.ev.Type != "ping" {
		t.Fatalf("send = from %q targets %v evt %+v", r.from, r.sent, r.ev)
	}
	if err := o.Broadcast(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	if !r.broadc || r.from != "w1" {
		t.Fatalf("broadcast = %+v", r)
	}
	if err := o.Send(context.Background(), evt); err == nil {
		t.Fatal("send without targets succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := o.Broadcast(ctx, evt); err == nil {
		t.Fatal("broadcast with canceled context succeeded")
	}
}
