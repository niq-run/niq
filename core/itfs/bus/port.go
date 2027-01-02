package bus

import (
	"context"

	"github.com/niq-run/niq/core/itfs/event"
)

// WorkerEgressPort is the transport-neutral outbound bus capability injected into
// a worker. It carries logical Send/Broadcast operations only: no connection
// identity, no inbound stream and no connection lifecycle.
type WorkerEgressPort interface {
	// Send delivers a directed event to the named target workers.
	Send(ctx context.Context, evt event.Event, targets ...string) error

	// Broadcast publishes an event to every worker whose effective subscription
	// matches it.
	Broadcast(ctx context.Context, evt event.Event) error
}

// BusIngressPort is the bus-side semantic entry for routing events sent by an
// authenticated worker or external caller. It is transport-neutral: ACL,
// effective-subscription matching and target resolution live in the bus, while
// delivery/queue/wake orchestration belongs to the deployment's inbound
// dispatcher.
//
// from is the authenticated sender identity; transport adapters must derive it
// from credentials rather than trusting event.WorkerId.
type BusIngressPort interface {
	Send(ctx context.Context, from string, evt event.Event, targets ...string) error
	Broadcast(ctx context.Context, from string, evt event.Event) error
}
