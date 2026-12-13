package builtin

import (
	"context"
	"log"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// ActivitySink returns the worker's activity hook for id, or nil when the host
// records no activity. It is one of the universal capabilities injected after
// construction (see Registry.RegisterType), so a builder does not repeat the
// closure.
func (ctx BuildContext) ActivitySink(id string) func(time.Time) {
	if ctx.RecordActivity == nil {
		return nil
	}
	return func(at time.Time) { ctx.RecordActivity(id, at) }
}

// DurableSink returns the worker's durable-change hook for id, or nil when the
// host keeps no checkpoints. A worker raises it after changing state that must
// survive a restart.
func (ctx BuildContext) DurableSink(id string) func() {
	if ctx.Manager == nil {
		return nil
	}
	return func() {
		if err := ctx.Manager.Checkpoint(id); err != nil {
			log.Printf("[project] checkpoint %s: %v", id, err)
		}
	}
}

// ParamsPatch returns a declaration writer for a worker that patches its own
// construction params wholesale. The control plane still owns validation,
// locking and persistence. The reason family does not use this one: it splits
// display metadata from a restricted param set before calling Update.
func (ctx BuildContext) ParamsPatch(id string) func(map[string]any) error {
	if ctx.WorkerBackend == nil {
		return nil
	}
	return func(patch map[string]any) error {
		_, err := ctx.WorkerBackend.Update(context.Background(), id, coreworker.WorkerPatch{Params: patch})
		return err
	}
}

// inject applies the capabilities every in-process worker shares, after its
// builder has constructed it: the credential handle, the activity sink and the
// durable-change sink. The mechanism lives in baseworker (SetCredentials /
// SetOnActive / SetOnDurableChange); this is the one place that decides a
// built-in worker gets it, so each builder only states what is specific to its
// type (provider binding, programs, patch semantics, …).
//
// The setters are promoted by baseworker.BaseWorker, so every built-in worker
// embedding one is covered; a type that builds something else keeps wiring what
// it needs explicitly.
func (ctx BuildContext) inject(spec coreworker.SpawnSpec) coreworker.SpawnSpec {
	build := spec.Build
	if build == nil {
		return spec
	}
	id := spec.Config.ID
	creds := ctx.Resolver()
	active := ctx.ActivitySink(id)
	durable := ctx.DurableSink(id)
	spec.Build = func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		w := build(ch)
		if w == nil {
			return nil
		}
		if x, ok := w.(interface{ SetCredentials(baseworker.Credentials) }); ok {
			x.SetCredentials(creds)
		}
		if x, ok := w.(interface{ SetOnActive(func(time.Time)) }); ok {
			x.SetOnActive(active)
		}
		if x, ok := w.(interface{ SetOnDurableChange(func()) }); ok {
			x.SetOnDurableChange(durable)
		}
		return w
	}
	return spec
}
