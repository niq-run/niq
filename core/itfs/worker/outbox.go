package worker

import (
	"context"

	"github.com/niq-run/niq/core/itfs/event"
)

// Outbox is the worker-facing outbound event capability injected into a
// worker. The worker does not know about a bus, connection, router or
// transport: it only sends events to named targets or broadcasts them.
type Outbox interface {
	// Send emits a directed event to the named target workers.
	Send(ctx context.Context, evt event.Event, targets ...string) error

	// Broadcast emits an event to every subscriber matching its type/source.
	Broadcast(ctx context.Context, evt event.Event) error
}
