package workers

import (
	"log"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/coding"
	"github.com/niq-run/niq/core/workers/reason"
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

	// Mechanism A: capability schema by worker id, fetched live at startup. The
	// program and directory workers are always preloaded; the bound workspace
	// (if any) is too.
	preload := []string{"program", "directory"}
	if workspaceID != "" {
		preload = append(preload, workspaceID)
	}

	connect := specConnect(ctx, in.id, "coding", cfg, in.pubAllow, in.subAllow)
	// Same cheap activity path as the generic reason worker (see reason.go).
	var onActive func(time.Time)
	if ctx.RecordActivity != nil {
		onActive = func(at time.Time) { ctx.RecordActivity(in.id, at) }
	}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return coding.NewWorker(coding.Config{
			ID:               in.id,
			Provider:         in.providerSources.Default(),
			ProviderSources:  in.providerSources,
			ProviderName:     in.pname,
			ProviderModel:    in.pmodel,
			ReasoningEffort:  in.reasoningEffort,
			Programs:         in.programs,
			EventConverters:  in.events,
			Bus:              ch,
			BudgetSoft:       in.budgetSoft,
			BudgetHard:       in.budgetHard,
			TailTokens:       in.tailTokens,
			CompactDirective: in.compactDirective,
			Whoami:           in.whoami,
			Focus:            in.focus,
			PatchConfig:      in.patchConfig,
			// Mechanism A: live capability schema fetched at startup.
			PreloadTargets: preload,
			// Mechanism B: static workspace seed — bound workspace id + project dir.
			WorkspaceGuide:  reason.WorkspaceGuideSeed{WorkerID: workspaceID, Cwd: cwd},
			Collaborators:   in.collaborators,
			TimerWorkerID:   "timer",
			ProgramWorkerID: "program",
			MaxPayloadBytes: 20 * 1024,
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
	{Name: "programs", Type: "array", Group: "prompt"},
	{Name: "events", Type: "array", Group: "attention"},
	{Name: "whoami", Type: "string", Group: "identity"},
	{Name: "focus", Type: "string", Group: "identity"},
	{Name: "provider", Type: "string", Group: "model"},
	{Name: "model", Type: "string", Group: "model"},
	{Name: "reasoning_effort", Type: "string", Group: "model"},
	{Name: "collaborators", Type: "array", Group: "collaboration"},
	{Name: "budget_soft", Type: "number", Group: "budget"},
	{Name: "budget_hard", Type: "number", Group: "budget"},
	{Name: "tail_tokens", Type: "number", Group: "budget"},
	{Name: "compact_directive", Type: "string", Group: "budget"},
	{Name: "workspace", Type: "string", Group: "workspace"},
	{Name: "cwd", Type: "string", Group: "workspace"},
}

func registerCoding(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("coding", spawnParamsCoding, ctx, buildCodingSpec)
}
