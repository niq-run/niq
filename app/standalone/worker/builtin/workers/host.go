package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/host"
)

// ── host ──

func buildHostSpec(ctx builtin.BuildContext, cfg coreworker.WorkerConfig) (coreworker.SpawnSpec, error) {
	p := cfg.Params
	id := cfg.ID
	if id == "" {
		id = builtin.DefaultHostWorkerID
	}
	// PublishAllow: lifecycle replies (request.*) and presence. Its tool
	// events (spawn/suspend/resume/restart/destroy) are directed calls — no
	// subscription needed; request.cancel is directed too. SubscribeAllow:
	// worker.discover, so the host re-announces its tools to any worker that
	// asks (late joiners, search refresh). The fleet roster lives on the
	// directory worker, not here — host manages lifecycles and must not be
	// misread as listing or suspending arbitrary workers.
	connect := specConnect(ctx, id, "host", cfg,
		[]event.PublishPattern{
			event.NewPublishPattern("request.*"),
			event.NewPublishPattern("worker.ready"),
		},
		[]event.EventPattern{event.NewPattern("worker.health")})
	// Spawn contracts by type, from the app registry, projected onto the neutral
	// worker.SpawnParam shape for the host worker (spawn.<type> docs + pre-check).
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
					Default: s.Default, Group: s.Group, Secret: s.Secret,
				})
			}
			contracts[typ] = ps
		}
	}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return host.New(host.Config{ID: id, Bus: ch, Engine: ctx.WorkerBackend, Params: p, SpawnContracts: contracts})
	}
	cfg.ID = id
	cfg.Type = "host"
	return coreworker.SpawnSpec{
		Config:  cfg,
		Connect: connect,
		Build:   build,
	}, nil
}

// ── spawn contract ──
var spawnParamsHost = []builtin.ParamSpec{{Name: "readme"}, {Name: "readme_append"}}

func registerHost(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("host", spawnParamsHost, ctx, buildHostSpec)
}
