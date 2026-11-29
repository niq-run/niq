package reason

import (
	reasonBase "github.com/niq-run/niq/core/impl/reason"
	"github.com/niq-run/niq/core/impl/reason/transcript"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
)

// Config holds the configuration for a generic "reason" worker.
type Config struct {
	ID              string
	EventConverters []reasonBase.EventConverter
	Provider        llm.LLMProvider
	ProviderSources reasonBase.ProviderSources
	// ProviderName / ProviderModel record the initially active provider for
	// status reporting (provider.current carries the current choice). Empty
	// when unknown.
	ProviderName    string
	ProviderModel   string
	Programs        []program.Program
	Bus             corebus.WorkerSideChannel
	ReasoningEffort *string

	// OnDurableChange is called after a runtime provider switch so the
	// embedding layer can persist it (see reasonBase.Config). nil disables it.
	OnDurableChange func()

	// Transcript is the worker's context construction core. nil uses the
	// default accumulate implementation.
	Transcript transcript.Transcript

	// Context budget (see handleContextBudget in pkg/reason/reason.go).
	// The window is derived from the selected model (provider.json's per-model
	// context_window or the provider API), never configured here. BudgetSoft/
	// BudgetHard are occupancy ratios; TailTokens is the token budget of recent
	// transcript retained after a compaction (pairing-preserved);
	// CompactDirective overrides the worker's own fallback summarizer prompt (the
	// mechanism never sees it).
	BudgetSoft       float64
	BudgetHard       float64
	TailTokens       int
	CompactDirective string

	// MaxPayloadBytes caps a single text payload folded into the transcript
	// (see reasonBase.Config). 0 uses the default.
	MaxPayloadBytes int

	// SeedMessages are applied to the transcript at construction: the
	// spawner's handover brief (goal goes to Programs instead). nil for a
	// fresh worker.
	SeedMessages []llm.Message

	// Whoami / Focus seed worker.readme ("who I am" / "what I am working on").
	// Runtime updates live in the worker's snapshot and override these on
	// restore.
	Whoami string
	Focus  string

	// AllowLabelUpdate lets worker.readme.update write the declaration's label
	// (the WebUI display name). Coding enables it; a task-oriented reason worker
	// can later.
	AllowLabelUpdate bool

	// PatchConfig writes a partial edit to this worker's own declaration. The
	// assembly injects it; nil means no declaration store.
	PatchConfig func(map[string]any) error

	// TimerWorkerID / ProgramWorkerID are the configured targets of the timer
	// and run conventions (see reasonBase.Config).
	TimerWorkerID   string
	ProgramWorkerID string

	// Collaborators is the reason-worker collaboration whitelist: nil (default)
	// means every reason peer is visible, a non-nil slice is an allowlist (empty
	// = none). See reasonBase.Config.Collaborators.
	Collaborators []string
}

// Worker is the generic reason-family worker: it embeds the shared reasoning
// mechanism BaseReasonWorker (the reasoning round, budget, tool dispatch,
// system prompt, lifecycle) and is registered as a "reason" worker, layering
// on the built-in subscriptions and converters.
//
// Start/Stop/Snapshot/Restore and the whole reasoning behavior are inherited
// from BaseReasonWorker; this worker only assembles a Worker from Config.
type Worker struct {
	*reasonBase.BaseReasonWorker
}

// Re-exports for callers (swarm) that import the generic reason worker by
// its package name.
type EventConverter = reasonBase.EventConverter

// DefaultConverter formats an event as a plain-text user message.
var DefaultConverter = reasonBase.DefaultConverter

// NewWorker creates a generic reason Worker from the given configuration.
func NewWorker(cfg Config) *Worker {
	// Built-in subscriptions plus the custom converters' patterns.

	base := reasonBase.NewBaseReasonWorker(reasonBase.Config{
		ID:               cfg.ID,
		Bus:              cfg.Bus,
		Provider:         cfg.Provider,
		ProviderSources:  cfg.ProviderSources,
		ProviderName:     cfg.ProviderName,
		ProviderModel:    cfg.ProviderModel,
		Programs:         cfg.Programs,
		EventConverters:  cfg.EventConverters,
		Transcript:       cfg.Transcript,
		ReasoningEffort:  cfg.ReasoningEffort,
		OnDurableChange:  cfg.OnDurableChange,
		BudgetSoft:       cfg.BudgetSoft,
		BudgetHard:       cfg.BudgetHard,
		TailTokens:       cfg.TailTokens,
		MaxPayloadBytes:  cfg.MaxPayloadBytes,
		SeedMessages:     cfg.SeedMessages,
		Whoami:           cfg.Whoami,
		Focus:            cfg.Focus,
		AllowLabelUpdate: cfg.AllowLabelUpdate,
		PatchConfig:      cfg.PatchConfig,
		Collaborators:    cfg.Collaborators,
		TimerWorkerID:    cfg.TimerWorkerID,
		ProgramWorkerID:  cfg.ProgramWorkerID,
		// The default tool surface is the shared Own whitelist
		// (message / request / run); everything else is request-only.
		ToolListBuilder: reasonBase.DefaultToolListBuilder,
	})

	// The default worker layers its own toolkit on top of the base
	// extensions: send_message / request / context.compress. The context op is
	// this worker's own strategy — it responds to the context.compress
	// convention event by editing its transcript directly (see compact.go), not
	// by installing a compactor object into the mechanism. The compaction
	// directive override is this worker's own config, not the mechanism's.
	registerDefaultExtensions(base, cfg.CompactDirective)

	return &Worker{BaseReasonWorker: base}
}
