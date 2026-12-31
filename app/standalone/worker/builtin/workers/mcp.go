package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/mcp"
)

// ── mcp ──

func buildMCPSpec(ctx builtin.BuildContext, cfg coreworker.WorkerManifest) (coreworker.SpawnSpec, error) {
	id := cfg.ID
	if id == "" {
		id = "mcp"
	}
	// The approver role is configuration (params.approver), same rule as the
	// workspace worker: absent = the user worker, explicit "" = approval flow
	// disabled (persisted verbatim by approver.set).
	params := cfg.Params
	if params == nil {
		params = map[string]any{}
	}
	approver := approverParam(params)
	params["approver"] = approver
	cfg.Params = params
	mcf, err := mcp.ParseConfig(params)
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	// Credentials, activity and durable signalling are injected after
	// construction (builtin.Registry); this builder states only what is MCP's.
	connect := specConnect(ctx, id, "mcp")
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return mcp.New(mcp.WorkerConfig{
			ID:               id,
			Bus:              ch,
			Servers:          mcf.Servers,
			AllowedTools:     mcf.AllowedTools,
			Approver:         approver,
			Params:           params,
			Secrets:          ctx.Secrets,
			CredentialWorker: builtin.DefaultCredentialWorkerID,
			// Runtime add/remove/update write their result into the declaration
			// (params), not the worker's state: one source of truth, and the
			// declaration's write path validates the references.
			PatchConfig: ctx.ConfigPatch(id),
		})
	}
	cfg.ID = id
	cfg.Type = "mcp"
	return coreworker.SpawnSpec{
		Manifest: cfg,
		Connect:  connect,
		Build:    build,
	}, nil
}

// ── spawn contract ──
var spawnParamsMCP = []builtin.ParamSpec{
	{Name: "servers"}, {Name: "allowed_tools"}, {Name: "approver"},
	{Name: "mcp"}, {Name: "readme"}, {Name: "readme_append"},
}

func mcpIdentitySeed() corebus.IdentitySeed {
	return corebus.IdentitySeed{
		PublishAllow: []event.PublishPattern{
			event.NewPublishPattern("request.*"),
			event.NewPublishPattern("worker.ready"),
			// Elicitation goes to the configured responder; remote MCP events are
			// delivered directed to the subscribing worker.
			event.NewPublishPattern(event.TypeElicitationRequest),
			event.NewPublishPattern("mcp.event"),
			// Auth configs ask the credential broker for tokens/OAuth flows.
			event.NewPublishPattern("credential.ensure"),
		},
		SubscribeAllow: []event.EventPattern{
			event.NewPattern("worker.health"),
			event.NewPattern("worker.ready"),
			event.NewPattern("worker.gone"),
		},
	}
}

func registerMCP(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("mcp", spawnParamsMCP, ctx, mcpIdentitySeed(), buildMCPSpec)
}
