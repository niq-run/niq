package bus

import (
	"context"
	"errors"

	"github.com/niq-run/niq/core/itfs/event"
)

// ErrNotDeliverable reports that a sink does not handle the target (or the
// target currently has no deliverable activation). Router tries the next
// configured sink when it sees this error.
var ErrNotDeliverable = errors.New("bus: target not deliverable")

// EventSender is the event-facing send capability injected into a worker. The
// worker does not know about a bus, connection or transport: it only sends
// events to targets or broadcasts them.
type EventSender interface {
	// Send emits a directed event to the named target workers.
	Send(ctx context.Context, evt event.Event, targets ...string) error

	// Broadcast emits an event to every subscriber matching its type/source.
	Broadcast(ctx context.Context, evt event.Event) error
}

// Router is the authenticated EventBus operation surface. from is the
// authenticated sender identity supplied by the transport/API adapter, never
// the untrusted event.WorkerId field.
type Router interface {
	Send(ctx context.Context, from string, evt event.Event, targets ...string) error
	Broadcast(ctx context.Context, from string, evt event.Event) error
}

// EventSink is the EventBus router's outbound handoff capability. Router has
// one or more sinks (currently WorkerRuntimeGateway); each receives an already
// authorized and resolved target event. Queuing, activation/wake and final
// worker delivery belong to the sink.
type EventSink interface {
	Deliver(ctx context.Context, target string, evt event.Event) error
}
