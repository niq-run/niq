// Package outbox provides the worker-facing outbound event capability.
//
// A worker only sees an Outbox: Send to named targets or Broadcast to
// subscribers. The assembly binds each worker's Outbox to the deployment's
// authenticated router; the worker never holds a connection, channel or bus
// handle.
package outbox

import (
	"context"
	"fmt"
	coreworker "github.com/niq-run/niq/core/itfs/worker"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// Factory binds worker ids to Outbox instances over one authenticated router.
type Factory struct {
	Router corebus.Router
}

// New creates a Factory over router.
func New(router corebus.Router) Factory { return Factory{Router: router} }

// For returns the Outbox bound to workerID.
func (f Factory) For(workerID string) coreworker.Outbox {
	return &outbox{router: f.Router, workerID: workerID}
}

type outbox struct {
	router   corebus.Router
	workerID string
}

func (o *outbox) Send(ctx context.Context, evt event.Event, targets ...string) error {
	if len(targets) == 0 {
		return fmt.Errorf("outbox: %s: send needs at least one target", o.workerID)
	}
	if o.router == nil {
		return fmt.Errorf("outbox: %s: no router configured", o.workerID)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.router.Send(ctx, o.workerID, evt, targets...)
}

func (o *outbox) Broadcast(ctx context.Context, evt event.Event) error {
	if o.router == nil {
		return fmt.Errorf("outbox: %s: no router configured", o.workerID)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.router.Broadcast(ctx, o.workerID, evt)
}
