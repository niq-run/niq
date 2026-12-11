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
			ID:                in.id,
			Provider:          in.providerSources.Default(),
			ProviderSources:   in.providerSources,
			ProviderName:      in.pname,
			ProviderModel:     in.pmodel,
			ReasoningEffort:   in.reasoningEffort,
			Programs:          in.programs,
			EventConverters:   in.events,
			Bus:               ch,
			BudgetSoft:        in.budgetSoft,
			BudgetHard:        in.budgetHard,
			TailTokens:        in.tailTokens,
			CompactDirective:  in.compactDirective,
			Whoami:            in.whoami,
			Focus:             in.focus,
			AllowLabelUpdate:  in.allowLabelUpdate,
			PatchConfig:       in.patchConfig,
			Collaborators:     in.collaborators,
			TimerWorkerID:     "timer",
			ProgramWorkerID:   "program",
			DirectoryWorkerID: "directory",
			// Fixed per-message payload cap for tool results / inputs.
			MaxPayloadBytes: 20 * 1024,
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
	{Name: "programs", Type: "array", Group: "prompt"},
	{Name: "events", Type: "array", Group: "attention"},
	{Name: "whoami", Type: "string", Group: "identity"},
	{Name: "focus", Type: "string", Group: "identity"},
	{Name: "allow_label_update", Type: "boolean", Group: "identity"},
	{Name: "provider", Type: "string", Group: "model"},
	{Name: "model", Type: "string", Group: "model"},
	{Name: "reasoning_effort", Type: "string", Group: "model"},
	{Name: "collaborators", Type: "array", Group: "collaboration"},
	{Name: "budget_soft", Type: "number", Group: "budget"},
	{Name: "budget_hard", Type: "number", Group: "budget"},
	{Name: "tail_tokens", Type: "number", Group: "budget"},
	{Name: "compact_directive", Type: "string", Group: "budget"},
}

func registerReason(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("reason", spawnParamsReason, ctx, buildReasonSpec)
}
