package workers

import (
	"context"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/mcp"
)

// ── mcp ──

func buildMCPSpec(ctx builtin.BuildContext, cfg coreworker.WorkerConfig) (coreworker.SpawnSpec, error) {
	id := cfg.ID
	if id == "" {
		id = "mcp"
	}
	mcf, err := mcp.ParseConfig(cfg.Params)
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	// The worker's credential handle, scoped to its own vault entries. It reads
	// through the shared rule (`vault:` / `env:` / `file:` and inline `${...}`)
	// and seals a literal under <project>/<worker>/. Header values stay as
	// declared; the client resolves them per request.
	vaultHandle := ctx.Resolver()
	connect := specConnect(ctx, id, "mcp", cfg,
		[]event.PublishPattern{
			event.NewPublishPattern("request.*"),
			event.NewPublishPattern("worker.ready"),
		},
		[]event.EventPattern{
			event.NewPattern("worker.health"),
			event.NewPattern("worker.ready"),
			event.NewPattern("worker.gone"),
		})
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return mcp.New(mcp.WorkerConfig{
			ID:           id,
			Bus:          ch,
			Expose:       mcf.Expose,
			Fixed:        mcf.Fixed,
			Servers:      mcf.Servers,
			AllowedTools: mcf.AllowedTools,
			Params:       cfg.Params,
			Vault:        vaultHandle,
			// Runtime add/remove/update/expose write their result into the
			// declaration (params), not the worker's state: one source of truth,
			// and the declaration's write path seals credentials.
			PatchConfig: func(patch map[string]any) error {
				if ctx.WorkerBackend == nil {
					return baseworker.ErrConfigUnavailable
				}
				_, err := ctx.WorkerBackend.Update(context.Background(), id,
					coreworker.WorkerPatch{Params: patch})
				return err
			},
		})
	}
	cfg.ID = id
	cfg.Type = "mcp"
	return coreworker.SpawnSpec{
		Config:  cfg,
		Connect: connect,
		Build:   build,
	}, nil
}

// ── spawn contract ──
var spawnParamsMCP = []builtin.ParamSpec{
	{Name: "expose"}, {Name: "fixed"}, {Name: "servers"}, {Name: "allowed_tools"},
	{Name: "mcp"}, {Name: "readme"}, {Name: "readme_append"},
}

func registerMCP(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("mcp", spawnParamsMCP, ctx, buildMCPSpec)
}
