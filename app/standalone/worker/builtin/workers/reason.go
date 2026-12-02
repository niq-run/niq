package workers

import (
	"log"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/reason"
)

// ── reason worker ──

func buildReasonSpec(ctx builtin.BuildContext, cfg coreworker.WorkerConfig) (coreworker.SpawnSpec, error) {
	in, err := resolveReasonFamily(ctx, cfg, "reason")
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	connect := specConnect(ctx, in.id, "reason", cfg, in.pubAllow, in.subAllow)
	// Activity stamp: a small index write per event, so the WebUI can order its
	// worker list by "last active" without a full checkpoint each time. Without
	// the index the stamp stays in memory (and in snapshots).
	var onActive func(time.Time)
	if ctx.RecordActivity != nil {
		onActive = func(at time.Time) { ctx.RecordActivity(in.id, at) }
	}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return reason.NewWorker(reason.Config{
			ID:               in.id,
			Provider:         in.providerSources.Default(),
			ProviderSources:  in.providerSources,
			ProviderName:     in.pname,
			ProviderModel:    in.pmodel,
			Programs:         in.programs,
			EventConverters:  in.events,
			Bus:              ch,
			BudgetSoft:       in.budgetSoft,
			BudgetHard:       in.budgetHard,
			TailTokens:       in.tailTokens,
			CompactDirective: in.compactDirective,
			Whoami:           in.whoami,
			Focus:            in.focus,
			AllowLabelUpdate: in.allowLabelUpdate,
			PatchConfig:      in.patchConfig,
			Collaborators:    in.collaborators,
			TimerWorkerID:    "timer",
			ProgramWorkerID:  "program",
			// Fixed per-message payload cap for tool results / inputs.
			MaxPayloadBytes: 20 * 1024,
			SeedMessages:    in.seedBrief,
			// A runtime provider switch must outlive this process, so the
			// worker signals it and the assembly checkpoints it.
			OnDurableChange: func() {
				if err := ctx.Manager.Checkpoint(in.id); err != nil {
					log.Printf("[project] checkpoint %s: %v", in.id, err)
				}
			},
			OnActive: onActive,
		})
	}
	cfg.Type = "reason"
	return coreworker.SpawnSpec{Config: cfg, Connect: connect, Build: build}, nil
}

// ── spawn contract ──
//
// What this type accepts. It is registered with the builder above, so the
// contract and the implementation are one edit.
var spawnParamsReason = []builtin.ParamSpec{
	{Name: "instruction"}, {Name: "goal"}, {Name: "brief"},
	{Name: "programs"}, {Name: "events"}, {Name: "whoami"}, {Name: "focus"},
	{Name: "allow_label_update"},
	{Name: "provider"}, {Name: "model"}, {Name: "collaborators"},
	{Name: "budget_soft"}, {Name: "budget_hard"},
	{Name: "tail_tokens"}, {Name: "keep_tail"}, {Name: "compact_directive"},
}

func registerReason(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("reason", spawnParamsReason, ctx, buildReasonSpec)
}
