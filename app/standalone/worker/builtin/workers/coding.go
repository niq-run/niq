package workers

import (
	"strings"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/coding"
	"github.com/niq-run/niq/core/workers/reason"
)

// codingWorkspaceIDs reads the coding worker's bound workspace list from its
// declaration params.workspaces, deduplicated. Runtime attach/detach patches
// the same key.
func codingWorkspaceIDs(p map[string]any) []string {
	out := make([]string, 0, 2)
	seen := map[string]bool{}
	for _, raw := range pStrings(p, "workspaces") {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ── coding reason worker ──

func buildCodingSpec(ctx builtin.BuildContext, cfg coreworker.WorkerConfig) (coreworker.SpawnSpec, error) {
	in, err := resolveReasonFamily(ctx, cfg, "coding")
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	p := cfg.Params
	workspaceIDs := codingWorkspaceIDs(p)

	// Mechanism A: capability schema by worker id, fetched live at startup. The
	// program and directory workers are always preloaded; every bound workspace
	// (if any) is too.
	preload := []string{"program", "directory"}
	preload = append(preload, workspaceIDs...)

	// Mechanism B: static workspace guides (one per bound workspace, in order).
	// The workspace's own mounts/cwd stay on the workspace worker and are
	// discovered through its mount.list/readme events, not copied here.
	guides := make([]reason.WorkspaceGuideSeed, 0, len(workspaceIDs))
	for _, id := range workspaceIDs {
		guides = append(guides, reason.WorkspaceGuideSeed{WorkerID: id})
	}

	connect := specConnect(ctx, in.id, "coding", cfg, in.pubAllow, in.subAllow)
	lazy := ctx.LoadStateSnapshot != nil
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		w := coding.NewWorker(coding.Config{
			ID:               in.id,
			SessionID:        in.sessionID,
			Providers:        in.providers,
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
			// Mechanism B: static workspace seeds — bound workspace ids.
			WorkspaceGuides: guides,
			Collaborators:   in.collaborators,
			TimerWorkerID:   "timer",
			ProgramWorkerID: "program",
			MaxPayloadBytes: 20 * 1024,
		})
		wireRestoreTrigger(ctx, in.id, w)
		return w
	}
	cfg.Type = "coding"
	return coreworker.SpawnSpec{Config: cfg, LazyRestore: lazy, Connect: connect, Build: build}, nil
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
	{Name: "workspaces", Type: "array", Group: "workspace"},
}

func registerCoding(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("coding", spawnParamsCoding, ctx, buildCodingSpec)
}
