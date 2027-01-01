package baseworker

import (
	"context"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// TestInboxIdleTracksDelivery verifies the BaseWorker/Inbox exposure of the
// mailbox's generic idle fact on the pass-through fallback path.
func TestInboxIdleTracksDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newLoopChannel()
	w := NewBaseWorker("w1", ch)
	if !w.MailboxIdle() {
		t.Fatal("worker without an open inbox reported mailbox busy")
	}

	in, err := w.OpenInbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !in.Idle() || !w.MailboxIdle() {
		t.Fatal("fresh inbox is not idle")
	}

	ch.in <- event.New("ping", "a", nil)
	var seq uint64
	select {
	case d, ok := <-in.deliveries:
		if !ok {
			t.Fatal("delivery channel closed")
		}
		seq = d.Seq
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for delivery")
	}
	if in.Idle() || w.MailboxIdle() {
		t.Fatal("inbox with an unacknowledged delivery reported idle")
	}
	in.Ack(seq)
	if !in.Idle() || !w.MailboxIdle() {
		t.Fatal("inbox did not become idle after Ack")
	}
}
