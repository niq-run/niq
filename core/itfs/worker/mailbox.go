package worker

import (
	"context"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// Delivery is one routed event handed to a worker through its Mailbox.
type Delivery struct {
	// Event is the delivered event. The mailbox has already filtered events
	// whose ExpiresAt is in the past; a worker may re-check before applying it.
	Event event.Event `json:"event"`
	// Seq is a per-mailbox monotonically increasing sequence number used by
	// Ack. It is local to the mailbox and has no meaning on the bus.
	Seq uint64 `json:"seq"`
	// ReceivedAt is when the mailbox accepted the event for delivery.
	ReceivedAt time.Time `json:"received_at,omitempty"`
}

// Mailbox is the runtime-owned receive endpoint of one worker activation.
//
// It is scoped to the activation, not to the worker identity: a sleeping worker
// has no mailbox, and a wake builds a fresh one from the worker's config. The
// mailbox owns the bounded buffer, expiry filtering, the single-in-flight window
// and delivery accounting; the worker owns the event loop and state transitions.
type Mailbox interface {
	// Idle reports the delivery half of the idle facts: no queued event and
	// no delivered-but-unacknowledged delivery. It is not a suspend request;
	// the control plane combines it with the worker's Idle and lifecycle state.
	IdleReporter

	// Receive returns the channel of deliveries for this activation. Only one
	// consumer may call it; the channel stays open until the context is
	// cancelled or the mailbox is detached/closed.
	//
	// The default window is one unacknowledged delivery at a time: after a
	// Delivery is handed out, the mailbox releases the next one only after
	// Ack(seq). Events arriving while the buffer is full are dropped (best
	// effort) and counted; if a dropped event was a request (has RequestId),
	// the runtime answers request.rejected on the worker's behalf.
	Receive(ctx context.Context) (<-chan Delivery, error)

	// Ack marks the delivery with seq as processed and lets the mailbox release
	// the next one. It is local flow control and a completion boundary only:
	// it is not sent on the bus, does not imply redelivery or an offset, and
	// acknowledging an unknown or already-acknowledged seq is ignored.
	Ack(seq uint64)

	// Subscribe replaces the worker's runtime subscription list (its attention).
	// The runtime validates that every pattern is covered by the identity's
	// SubscribeAllow (helper.EventPatternCovers), persists the list to the worker config
	// first, then hot-applies it to the active mailbox. It does not restart the
	// worker or change the bus ACL. An empty list means "no extra narrowing".
	Subscribe(ctx context.Context, patterns []event.EventPattern) error
}
