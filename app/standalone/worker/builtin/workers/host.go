package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/host"
)

// directHost builds the lifecycle control-plane worker. It is injected by the
// assembly at a fixed id: there is no manifest, no spawn contract and no
// custom grant list. The host itself is protected so nothing can replace or
// remove the lifecycle authority.
func directHost(ctx builtin.BuildContext) builtin.Direct {
	id := builtin.DefaultHostWorkerID
	pub := []event.PublishPattern{
		event.NewPublishPattern("request.*"),
		event.NewPublishPattern("worker.ready"),
	}
	sub := []event.EventPattern{event.NewPattern("worker.health")}

	// Spawn contracts by type, from the declarative registry, projected onto
	// the neutral worker.SpawnParam shape for the host worker (spawn.<type> docs
	// + pre-check). Direct builtins are not spawnable and therefore not listed.
	var contracts map[string][]coreworker.SpawnParam
	if ctx.TypeNames != nil && ctx.TypeSpecs != nil {
		names := ctx.TypeNames()
		contracts = make(map[string][]coreworker.SpawnParam, len(names))
		for _, typ := range names {
			specs, ok := ctx.TypeSpecs(typ)
			if !ok {
				continue
			}
			ps := make([]coreworker.SpawnParam, 0, len(specs))
			for _, s := range specs {
				ps = append(ps, coreworker.SpawnParam{
					Name: s.Name, Type: s.Type, Required: s.Required,
					Default: s.Default, Group: s.Group,
				})
			}
			contracts[typ] = ps
		}
	}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return host.New(host.Config{ID: id, Bus: ch, Manifest: ctx.Manifest, Lifecycle: ctx.Lifecycle, Creator: ctx.Creator, Params: nil, SpawnContracts: contracts})
	}
	return builtin.Direct{
		ID:             id,
		Type:           "host",
		Protected:      true,
		PublishAllow:   pub,
		SubscribeAllow: sub,
		Spec: coreworker.SpawnSpec{
			Manifest: coreworker.WorkerManifest{
				ID:          id,
				Type:        "host",
				Description: "Worker lifecycle control plane: spawn, suspend, resume, restart, destroy, update and archive.",
			},
			Connect: directConnect(ctx, id),
			Build:   build,
		},
	}
}
