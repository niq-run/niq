package baseworker

import (
	"context"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// TestOpenInboxRequiresInjectedMailbox pins the contract: BaseWorker has no
// fallback mailbox; the runtime must inject one before Start / OpenInbox.
func TestOpenInboxRequiresInjectedMailbox(t *testing.T) {
	w := NewBaseWorker("w1", newLoopChannel())
	if _, err := w.OpenInbox(context.Background()); err == nil {
		t.Fatal("OpenInbox succeeded without an injected mailbox opener")
	}
}

// TestInboxIdleTracksDelivery verifies the BaseWorker/Inbox exposure of the
// mailbox's generic idle fact with an injected test mailbox.
func TestInboxIdleTracksDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newLoopChannel()
	w := withTestMailbox(NewBaseWorker("w1", ch))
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
	deliveryCtx, cancelDelivery := context.WithTimeout(context.Background(), time.Second)
	defer cancelDelivery()
	d, err := in.Take(deliveryCtx)
	if err != nil {
		t.Fatalf("timed out waiting for delivery: %v", err)
	}
	seq := d.Seq
	if in.Idle() || w.MailboxIdle() {
		t.Fatal("inbox with an unacknowledged delivery reported idle")
	}
	in.Ack(seq)
	if !in.Idle() || !w.MailboxIdle() {
		t.Fatal("inbox did not become idle after Ack")
	}
}
