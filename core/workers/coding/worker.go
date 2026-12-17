// Package coding provides the coding reason worker — a reason-family worker
// that runs PARALLEL to the generic reason worker (same shared mechanism
// core/workers/reason, its own composition), tuned for coding work.
//
// The tool surface and every mechanism are the reason worker's: message /
// request, the same dispatch, budget, prompt and lifecycle. Coding adds
// only policy:
//
//   - compaction keeps a coding working set (the files already edited) in the
//     carried digest;
//   - bound workspace workers are seeded as transcript guide messages, so a
//     task worker does not spend its first rounds discovering what it was
//     given.
//
// Everything else is inherited from reason.BaseReasonWorker.
package coding

import (
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/workers/reason"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// Config holds the configuration for a coding reason worker.
type Config struct {
	ID              string
	SessionID       string // stable observability session; forwarded to reason.Config
	EventConverters []reason.EventConverter
	Provider        llm.LLMProvider
	Providers       llm.Binding
	ProviderName    string
	ProviderModel   string
	Programs        []program.Program
	Bus             corebus.WorkerSideChannel
	ReasoningEffort *llm.ReasoningEffort

	OnDurableChange func()
	// OnActive is the cheap last-active persistence hook (see
	// reason.Config.OnActive). Forwarded unchanged.
	OnActive func(time.Time)

	Transcript transcript.Transcript

	BudgetSoft       float64
	BudgetHard       float64
	TailTokens       int
	CompactDirective string

	MaxPayloadBytes int
	SeedMessages    []llm.Message

	// Whoami / Focus seed worker.readme ("who I am" / "what I am working on").
	// Runtime updates live in the worker's snapshot and override these on
	// restore.
	Whoami string
	Focus  string

	// PatchConfig writes a partial edit to this worker's own declaration. The
	// assembly injects it; nil means no declaration store.
	PatchConfig func(map[string]any) error

	// PreloadTargets are peer worker ids whose live capability schema is fetched
	// (worker.discover) and seeded into the transcript before the first round.
	// Mechanism A: schema-by-id. Independent of the static guide (mechanism B).
	PreloadTargets []string

	// WorkspaceGuides is the static workspace seed list; runtime
	// workspace.attach / workspace.detach mutate the same set (see
	// reason.Config.WorkspaceGuides).
	WorkspaceGuides []reason.WorkspaceGuideSeed

	// Collaborators is the reason-worker collaboration whitelist: nil (default)
	// means every reason peer is visible, a non-nil slice is an allowlist (empty
	// = none). See reason.Config.Collaborators.
	Collaborators []string

	// TimerWorkerID / ProgramWorkerID are the configured targets of the timer
	// and run conventions (see reason.Config).
	TimerWorkerID   string
	ProgramWorkerID string
}

// Worker is the coding reason worker: it embeds the shared reasoning mechanism.
type Worker struct {
	*reason.BaseReasonWorker
}

// NewWorker assembles a coding reason worker.
func NewWorker(cfg Config) *Worker {
	compactDirective := compactionDirective(cfg.CompactDirective)

	base := reason.NewBaseReasonWorker(reason.Config{
		ID:               cfg.ID,
		SessionID:        cfg.SessionID,
		Bus:              cfg.Bus,
		Provider:         cfg.Provider,
		Providers:        cfg.Providers,
		ProviderName:     cfg.ProviderName,
		ProviderModel:    cfg.ProviderModel,
		Programs:         cfg.Programs,
		EventConverters:  cfg.EventConverters,
		Transcript:       cfg.Transcript,
		ReasoningEffort:  cfg.ReasoningEffort,
		OnDurableChange:  cfg.OnDurableChange,
		OnActive:         cfg.OnActive,
		BudgetSoft:       cfg.BudgetSoft,
		BudgetHard:       cfg.BudgetHard,
		TailTokens:       cfg.TailTokens,
		MaxPayloadBytes:  cfg.MaxPayloadBytes,
		SeedMessages:     cfg.SeedMessages,
		Whoami:           cfg.Whoami,
		Focus:            cfg.Focus,
		AllowLabelUpdate: true, // coding display names track the task
		PatchConfig:      cfg.PatchConfig,
		Collaborators:    cfg.Collaborators,
		TimerWorkerID:    cfg.TimerWorkerID,
		ProgramWorkerID:  cfg.ProgramWorkerID,
		PreloadTargets:   cfg.PreloadTargets,
		WorkspaceGuides:  cfg.WorkspaceGuides,
		ToolListBuilder:  reason.DefaultToolListBuilder,
		// Announce as "coding" (not the default "reason") so peers, the
		// directory and the control plane see the accurate type.
		WorkerType: "coding",
	})

	// Reuse the default reason-family toolkit (message / request /
	// context.compress / program.*) — coding shares the baseline.
	reason.RegisterDefaultExtensions(base, compactDirective)
	// Workspace attach/detach are data-plane meta-extensions specific to the
	// workspace-bound coding worker (see reason/workspaces_ledger.go).
	reason.RegisterWorkspaceExtensions(base)

	return &Worker{BaseReasonWorker: base}
}

// compactionDirective resolves the summarizer prompt and appends the coding
// working-set addendum. The addendum is appended AFTER the caller's override,
// so a custom compact_directive cannot silently drop it.
func compactionDirective(override string) string {
	if override == "" {
		override = reason.FallbackCompactDirective
	}
	return override + compactionAddendum
}

// compactionAddendum is appended to the summarizer directive so a compacted
// coding transcript keeps its working set.
const compactionAddendum = `

This is a CODING session. In the digest, always preserve:
- the exact list of files already created or edited (absolute paths), with a one-line note of what changed in each;
- the current task state and the next concrete step;
- any failed commands/tests and why, so they are not retried blindly.`
