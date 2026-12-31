// Package bus abstracts the event transport used by event-router. The
// skeleton ships an in-memory implementation; a LiteTopic adapter can be
// added later without changing the services.
package bus

import (
	"context"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

// Transport is the ingress/egress primitive behind Publish and Subscribe.
type Transport interface {
	// Publish delivers an event to targets, or to all subscribers when empty.
	Publish(ctx context.Context, evt contract.EventView, targets ...string) error
	// Subscribe registers a worker and returns its event channel plus a cancel.
	Subscribe(ctx context.Context, workerID string) (<-chan contract.EventView, func(), error)
	Close() error
}
