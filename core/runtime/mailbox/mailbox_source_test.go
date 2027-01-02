package mailbox

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
)

// fakeExternalSource is a pullable source for asserting the Source path of the
// mailbox: deliveries are injected explicitly, Ack records settlement, and Close
// unblocks a pending Take through ctx cancellation.

type fakeExternalSource struct {
	deliveries chan worker.ExternalDelivery
	acked      chan string
	closed     chan struct{}
	once       sync.Once
}

func newFakeExternalSource() *fakeExternalSource {
	return &fakeExternalSource{
		deliveries: make(chan worker.ExternalDelivery, 8),
		acked:      make(chan string, 8),
		closed:     make(chan struct{}),
	}
}

func (s *fakeExternalSource) Take(ctx context.Context) (worker.ExternalDelivery, error) {
	select {
	case d := <-s.deliveries:
		return d, nil
	case <-ctx.Done():
		return worker.ExternalDelivery{}, ctx.Err()
	case <-s.closed:
		return worker.ExternalDelivery{}, context.Canceled
	}
}

func (s *fakeExternalSource) Ack(_ context.Context, messageID string) error {
	s.acked <- messageID
	return nil
}

func (s *fakeExternalSource) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func TestSourceFeedsMailboxAndAckSettles(t *testing.T) {
	src := newFakeExternalSource()
	m, err := New(Config{WorkerID: "w", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	src.deliveries <- worker.ExternalDelivery{
		MessageID: "msg-1",
		Event:     event.New("one", "a", nil),
	}
	d := takeWithin(t, m)
	if d.Event.Type != "one" || d.Seq != 1 {
		t.Fatalf("delivery = %+v, want one seq 1", d)
	}
	m.Ack(d.Seq)
	select {
	case got := <-src.acked:
		if got != "msg-1" {
			t.Fatalf("source ack = %q, want msg-1", got)
		}
	case <-time.After(time.Second):
		t.Fatal("source was not acknowledged after local Ack")
	}
}

func TestSourceCloseIsCalledAfterMailboxClose(t *testing.T) {
	src := newFakeExternalSource()
	m, err := New(Config{WorkerID: "w", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-src.closed:
	default:
		t.Fatal("mailbox Close did not close the ExternalSource")
	}
}
