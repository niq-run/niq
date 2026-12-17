package workers

import (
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
	lazy := ctx.LoadStateSnapshot != nil
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		w := reason.NewWorker(reason.Config{
			ID:                in.id,
			SessionID:         in.sessionID,
			Providers:         in.providers,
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
		})
		wireRestoreTrigger(ctx, in.id, w)
		return w
	}
	cfg.Type = "reason"
	return coreworker.SpawnSpec{Config: cfg, LazyRestore: lazy, Connect: connect, Build: build}, nil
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
