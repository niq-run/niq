package worker

import (
	"context"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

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
