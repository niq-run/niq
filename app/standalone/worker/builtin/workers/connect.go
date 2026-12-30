package workers

import (
	"context"
	"fmt"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/runtime/transport/inprocess"
)

// specConnect builds a Connect closure: re-projects the durable bus identity
// (seeded by the creation/recovery path) and creates a fresh, connected
// in-process worker-side channel. ACL defaults live in the type table, not in
// this closure.
func specConnect(ctx builtin.BuildContext, id, typ string) func() (corebus.WorkerSideChannel, error) {
	return func() (corebus.WorkerSideChannel, error) {
		if err := builtin.ProjectIdentity(ctx.Bus, corebus.Identity{WorkerID: id, Type: typ}); err != nil {
			return nil, err
		}
		ch := inprocess.NewWorkerSide(id, ctx.Listener)
		if err := ch.Connect(context.Background(), "inproc://niq"); err != nil {
			return nil, err
		}
		return ch, nil
	}
}

// directConnect opens only the in-process channel. Direct builtins have their
// code-owned identity refreshed by the assembly before start, so there is no
// identity projection in this closure.
func directConnect(ctx builtin.BuildContext, id string) func() (corebus.WorkerSideChannel, error) {
	return func() (corebus.WorkerSideChannel, error) {
		if ctx.Listener == nil {
			return nil, fmt.Errorf("worker %s: no in-process listener", id)
		}
		ch := inprocess.NewWorkerSide(id, ctx.Listener)
		if err := ch.Connect(context.Background(), "inproc://niq"); err != nil {
			return nil, err
		}
		return ch, nil
	}
}
