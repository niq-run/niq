package worker

import (
	"context"
	"errors"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// InternalEvent is a local-only event produced by an activation's own async
// executor (for example a reasoning or compaction completion). It enters the
// worker through the same mailbox delivery stream as bus events, but is never
// routed on the bus, persisted in event history, or subject to bus ACLs.
type InternalEvent struct {
	// Kind names the internal event type (for example "reason.completed").
	Kind string `json:"kind"`
	// ActivationID rejects late events produced by an older activation.
	ActivationID uint64 `json:"activation_id,omitempty"`
	// AttemptID correlates the event with the outbound operation that produced it.
	AttemptID string `json:"attempt_id,omitempty"`
	// Correlation optionally carries trace/round metadata.
	Correlation string `json:"correlation,omitempty"`
	// BestEffort marks ephemeral progress events that may be dropped under
	// backpressure. Reliable completions leave this false.
	BestEffort bool `json:"best_effort,omitempty"`
	// Payload is the self-contained result/progress value.
	Payload any `json:"payload,omitempty"`
}

// ErrMailboxClosed is returned by Mailbox.Take after the mailbox has closed and
// no delivery remains.
var ErrMailboxClosed = errors.New("worker: mailbox closed")

// Delivery is one routed event handed to a worker through its Mailbox. Exactly
// one of Event or Internal is set.
type Delivery struct {
	// Event is the delivered external event. The mailbox has already filtered
	// events whose ExpiresAt is in the past; a worker may re-check before applying it.
	Event event.Event `json:"event,omitempty"`
	// Internal is a local activation event produced by the worker's own async
	// executor. It has no bus envelope and is not persisted.
	Internal *InternalEvent `json:"internal,omitempty"`
	// Seq is a per-mailbox monotonically increasing sequence number used by
	// Ack. It is local to the mailbox and has no meaning on the bus.
	Seq uint64 `json:"seq"`
	// ReceivedAt is when the mailbox accepted the event for delivery.
	ReceivedAt time.Time `json:"received_at,omitempty"`
}

// ExternalDelivery is one external event leased from the deployment's inbound
// dispatcher to an activation mailbox. MessageID is stable across redelivery
// and is the key used by ExternalSource.Ack.
type ExternalDelivery struct {
	MessageID  string
	Event      event.Event
	ReceivedAt time.Time
}

// ExternalSource is the activation-scoped external input source injected into
// a mailbox by the deployment runtime. The mailbox takes the next external
// event and, after the worker acknowledges the resulting delivery, calls Ack
// to confirm consumption to the source (for example a local pending queue, a
// per-worker LiteTopic, or an MQ consumer).
type ExternalSource interface {
	Take(ctx context.Context) (ExternalDelivery, error)
	Ack(ctx context.Context, messageID string) error
}

// InternalSource is the activation-local self-inbound source consumed by a
// mailbox. It never crosses the bus.
type InternalSource interface {
	Take(ctx context.Context) (InternalEvent, error)
}

// InternalSink is the activation-local write side for self-inbound events
// produced by async executors (reasoning/compaction completions, progress).
type InternalSink interface {
	Submit(ctx context.Context, evt InternalEvent) error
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

	// Take claims the next delivery from this activation's mailbox. It blocks
	// until one is available, ctx ends, or the mailbox closes (ErrMailboxClosed).
	//
	// The default window is one unacknowledged delivery at a time: after a
	// Delivery is handed out, the mailbox releases the next one only after
	// Ack(seq).
	Take(ctx context.Context) (Delivery, error)

	// Ack marks the delivery with seq as processed and lets the mailbox release
	// the next one. It is local flow control; for an external delivery the
	// mailbox also acknowledges it to the injected ExternalSource. Ack is local
	// to this mailbox and does not itself route an event on the bus.
	Ack(seq uint64)

	// CloseInbound stops accepting new external and internal events while
	// preserving already queued deliveries for draining. It is idempotent.
	CloseInbound()

	// Drain waits until inbound delivery has been closed, all accepted events
	// have been acknowledged and no delivery is in flight. It returns ctx.Err()
	// if the context ends first.
	Drain(ctx context.Context) error
}
