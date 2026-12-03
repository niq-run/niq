package workers

import (
	"log"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/coding"
	"github.com/niq-run/niq/core/workers/workspace"
)

// ── coding reason worker ──

func buildCodingSpec(ctx builtin.BuildContext, cfg coreworker.WorkerConfig) (coreworker.SpawnSpec, error) {
	in, err := resolveReasonFamily(ctx, cfg, "coding")
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	p := cfg.Params
	workspaceID, _ := p["workspace"].(string)
	cwd, _ := p["cwd"].(string)

	connect := specConnect(ctx, in.id, "coding", cfg, in.pubAllow, in.subAllow)
	// Same cheap activity path as the generic reason worker (see reason.go).
	var onActive func(time.Time)
	if ctx.RecordActivity != nil {
		onActive = func(at time.Time) { ctx.RecordActivity(in.id, at) }
	}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return coding.NewWorker(coding.Config{
			ID:                in.id,
			Provider:          in.providerSources.Default(),
			ProviderSources:   in.providerSources,
			ProviderName:      in.pname,
			ProviderModel:     in.pmodel,
			Programs:          in.programs,
			EventConverters:   in.events,
			Bus:               ch,
			BudgetSoft:        in.budgetSoft,
			BudgetHard:        in.budgetHard,
			TailTokens:        in.tailTokens,
			CompactDirective:  in.compactDirective,
			Whoami:            in.whoami,
			Focus:             in.focus,
			PatchConfig:       in.patchConfig,
			WorkspaceWorkerID: workspaceID,
			WorkspaceCwd:      cwd,
			// The guide and schema are read here, at assembly time, so the coding
			// worker does not import the workspace package: a substitute workspace
			// worker only has to serve the same bus contract.
			WorkspaceGuide:  workspace.ReadmeText,
			WorkspaceSchema: workspace.SchemaDump(),
			Collaborators:   in.collaborators,
			TimerWorkerID:   "timer",
			ProgramWorkerID: "program",
			MaxPayloadBytes: 20 * 1024,
			SeedMessages:    in.seedBrief,
			OnDurableChange: func() {
				if err := ctx.Manager.Checkpoint(in.id); err != nil {
					log.Printf("[project] checkpoint %s: %v", in.id, err)
				}
			},
			OnActive: onActive,
		})
	}
	cfg.Type = "coding"
	return coreworker.SpawnSpec{Config: cfg, Connect: connect, Build: build}, nil
}

// ── spawn contract ──
var spawnParamsCoding = []builtin.ParamSpec{
	{Name: "instruction"}, {Name: "goal"}, {Name: "brief"},
	{Name: "programs"}, {Name: "events"}, {Name: "whoami"}, {Name: "focus"},
	{Name: "provider"}, {Name: "model"}, {Name: "collaborators"},
	{Name: "budget_soft"}, {Name: "budget_hard"},
	{Name: "tail_tokens"}, {Name: "keep_tail"}, {Name: "compact_directive"},
	{Name: "workspace"}, {Name: "cwd"},
}

func registerCoding(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("coding", spawnParamsCoding, ctx, buildCodingSpec)
}
