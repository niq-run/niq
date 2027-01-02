// Package reason provides the reasoning mechanism shared by reason-family
// workers: the reasoning round (an LLM call + lifecycle broadcasts), event
// dispatch, the context-window pressure that fires the context.compress
// convention, capability discovery and announcement over the bus, provider
// management, and system-prompt construction.
//
// The package also carries the generic reason worker itself (Worker /
// NewWorker) and the default extension toolkit that worker layers on top of
// the mechanism (send_message / request / context.compress). A reason-family
// worker therefore has one package to look at for both halves — the mechanism
// it inherits and the generic worker's own composition.
//
// Two self-contained sub-domains live in subpackages: the transcript
// construction core (core/workers/reason/transcript) and the outgoing
// request tracker (core/workers/reason/requesttracker). The generic
// worker base and its extension registry live in core/kit/baseworker.
//
// Every reason-family worker is one actor over one data structure: an event
// arrives, the handler edits the transcript, the gate decides whether a round
// may run, the round calls the model and writes the answer back, and events go
// out. The transcript is its only semantic state; everything else is a wait for
// something the worker sent, a scheduling latch, or configuration.
//
// There are two long-running outbound actions, and both follow the unified
// actor model: process prepares immutable input and starts a pure executor;
// the executor never mutates worker state and returns a result through
// self-inbound; process validates AttemptID/activation and applies the state
// change. One action is a reasoning round (decided by tryReason), the other a
// maintenance compaction (decided by its own trigger and single-flight).
// Handlers never call the reasoning model directly and never start a round;
// every exit path closes the round through endRoundLocked. See README.md
// ("The model") for the invariants.
//
// This package deliberately contains no notion of *what* the worker is
// attending to. The split is:
//   - mechanism (here): how a reasoning node reasons — invokes the LLM, manages
//     its working notes, watches the context window (emitting the
//     context.compress convention under pressure), discovers and dispatches
//     tools, renders its system prompt. Any reasoning node needs these, no
//     matter what it is pointed at.
//   - attention (the embedding worker): what the node subscribes to, what its
//     extensions are, what its event converters produce, what its programs
//     tell it to preserve when it shrinks its transcript. These reflect a
//     specific goal.
//
// An embedding worker composes one goal-specific attention onto this shared
// mechanism.
package reason

import (
	"context"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"strings"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/prompt"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// EventConverter pairs an event pattern with a conversion function that
// transforms matching events into LLM messages. The embedding worker supplies
// its own converters (which events become which input to the model).
type EventConverter struct {
	Pattern   event.EventPattern
	Converter func(evt event.Event) []llm.Message
}

const (
	DefaultBudgetSoft = 0.85
	DefaultBudgetHard = 0.97
	DefaultTailTokens = 10000
)

// Config holds the inputs to a reason worker: the pieces a reasoning node
// needs, shared by NewBaseReasonWorker (the mechanism alone) and NewWorker
// (the mechanism plus the generic worker's default toolkit). An embedding
// worker assembles a Config with its own goals, programs, converters and
// transcript, then calls NewBaseReasonWorker.
type Config struct {
	ID     string
	Events coreworker.Outbox
	// SessionID is the stable, header-safe session identity providers attach
	// to model requests (x-session-id / x-niq-session-id). Optional: when
	// empty the mechanism derives one from ID via helper.SessionID so embedded
	// workers still carry a stable session. The standalone assembly supplies a
	// project-scoped value.
	SessionID       string
	Programs        []program.Program
	EventConverters []EventConverter
	Transcript      transcript.Transcript

	// Provider is a single static provider (tests, embedded workers). Providers
	// is the runtime binding over the global catalog; when set it wins, and each
	// LLM request builds a fresh client from it.
	Provider  llm.LLMProvider
	Providers llm.Binding
	// ProviderName / ProviderModel record the initially active provider for
	// status reporting (provider.current carries the current choice). Empty
	// when unknown.
	ProviderName  string
	ProviderModel string
	// ReasoningEffort is the initial thinking intensity (canonical, see
	// llm.ReasoningEffort). Nil means "use the default" (llm.DefaultReasoningEffort).
	ReasoningEffort *llm.ReasoningEffort

	// ContextWindow is the worker's selected context-window cap in tokens.
	// 0 (the default) uses the model's declared maximum; a positive value caps
	// the effective window at min(model max, cap). Persisted in the worker
	// declaration as params.context_window.
	ContextWindow int

	// OnDurableChange, when set, is called after the worker changes state it
	// must survive a restart (a runtime provider switch), so the embedding
	// layer can persist it — the mechanism itself has no store. Signalling is
	// baseworker's: coalesced, and delivered off the event loop so the
	// callback is free to Snapshot() (see baseworker's durable.go).
	OnDurableChange func()

	// OnActive, when set, is called with the moment the worker received an event
	// that asked something of it. It is the cheap persistence path: the embedding
	// layer records just that stamp (see store.Activity), so a worker list can
	// order by "last active" without rewriting a transcript-sized snapshot on
	// every event.
	//
	// The mechanism is baseworker's (SetOnActive / TouchActive); this config
	// field only forwards the sink, because a reason worker's builder constructs
	// it in one step. Activity deliberately does NOT raise the durable-change
	// signal: that would make every received event rewrite the transcript.
	OnActive func(time.Time)

	BudgetSoft float64
	BudgetHard float64
	TailTokens int

	// CompactDirective overrides the summarizer prompt the generic worker's
	// compaction uses (see compactor.go). It is the worker's own context
	// strategy, not the mechanism's: NewBaseReasonWorker ignores it and only
	// NewWorker passes it to the default toolkit.
	CompactDirective string

	// MaxPayloadBytes caps a single text payload (tool result, external input
	// message) folded into the transcript; oversized payloads are truncated to
	// the head with a truncation note. 0 uses the default. Only applies to the
	// default AccumulateTranscript; a custom Transcript implements its own cap.
	MaxPayloadBytes int

	SeedMessages []llm.Message

	// Whoami is the one-line identity this worker uses as its presence
	// description ("who I am"); Focus is the longer Markdown note about what it
	// is working on. Together they render worker.readme. Runtime updates live in
	// the snapshot and override these seeds on restore.
	Whoami string
	Focus  string

	// AllowLabelUpdate enables the label field of worker.readme.update. It
	// routes through PatchConfig, so the worker can rename itself in the
	// declaration (the WebUI's display name). Off by default: only workers
	// whose display name tracks their task should turn it on.
	AllowLabelUpdate bool

	// PatchConfig writes a partial edit to this worker's own declaration. The
	// assembly injects it; nil means no declaration store (embedded use). For a
	// reason worker the only supported key is "label".
	PatchConfig func(map[string]any) error

	// WorkerType is the type label this worker announces in its presence
	// (worker.ready payload, and the baseworker AnnounceReady type). Defaults to
	// "reason"; an embedding worker sets its own so peers and the directory see
	// the accurate type.
	WorkerType string

	// ToolListBuilder is the LLM tool-list policy (what the model sees). nil
	// uses DefaultToolListBuilder (the default Own whitelist). A reason-family
	// worker supplies its own to change the surface.
	ToolListBuilder ToolListBuilder

	// TimerWorkerID is the worker that serves the elapse/timeout conventions.
	// Empty disables mechanism reminders and the round watchdog.
	TimerWorkerID string
	// ProgramWorkerID is the worker that serves run. Empty makes run fail.
	ProgramWorkerID string
	// DirectoryWorkerID is the worker that serves the fleet roster (search /
	// discover). It is preloaded alongside the program worker by default so
	// the model can find peers without a discovery round. Empty omits it.
	DirectoryWorkerID string

	// PreloadTargets are the peer worker ids whose capability schemas this worker
	// fetches once (via worker.discover) and seeds into the transcript before the
	// first reasoning round, so the model starts knowing their tools without a
	// discovery round. The worker's own schema is always included. Empty seeds only
	// the worker's own schema. The seed is a one-time, prefix-stable action (see
	// preload.go).
	PreloadTargets []string

	// WorkspaceGuides are the independent static workspace seeds (mechanism B):
	// every bound workspace is seeded at the front of the transcript in order.
	// Runtime workspace.attach/detach appends to this set; the durable list
	// lives in params.workspaces.
	WorkspaceGuides []WorkspaceGuideSeed

	// Collaborators, when non-nil, is the whitelist of reason-family workers
	// this worker may collaborate with. nil (the default) means every reason
	// worker is visible; an empty non-nil slice means none. A reason peer outside
	// the list is dropped at discovery, so this worker never learns it, and a
	// directed call to it is refused. Capability workers are unaffected: the
	// scope says who thinks with you, not which capabilities you may call.
	Collaborators []string
}

// initialWorkspaces deduplicates the static workspace guide list while
// preserving order.
func initialWorkspaces(many []WorkspaceGuideSeed) []WorkspaceGuideSeed {
	out := make([]WorkspaceGuideSeed, 0, len(many))
	seen := map[string]bool{}
	for _, g := range many {
		id := strings.TrimSpace(g.WorkerID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		g.WorkerID = id
		out = append(out, g)
	}
	return out
}

// sessionIDFor returns the configured session identity or derives a stable
// worker-scoped fallback for embedded/test workers with no project context.
func sessionIDFor(cfg Config) string {
	if cfg.SessionID != "" {
		return cfg.SessionID
	}
	return helper.SessionID("", cfg.ID)
}

// reasonNeedsRestore decides whether an inbound event must load the persisted
// snapshot before running. Durable stateful events already say yes; the extra
// cases are transient read-only/write requests that still depend on restored
// state. worker.activity.status is deliberately absent: activity is live-only
// and intentionally does not force every lazy worker to restore.
func reasonNeedsRestore(evt event.Event) bool {
	if baseworker.NeedsRestore(evt) {
		return true
	}
	switch evt.Type {
	case TypeContextStatus,
		TypeProviderList, TypeProviderCurrent, TypeProviderSwitch,
		event.TypeWorkerReadme, TypeReadmeUpdate:
		return true
	}
	return false
}

// NewBaseReasonWorker assembles a BaseReasonWorker from a Config: applies
// budget defaults, initializes the empty tool-call tracker, and seeds the
// transcript with any handover brief.
func NewBaseReasonWorker(cfg Config) *BaseReasonWorker {
	if cfg.Transcript == nil {
		cfg.Transcript = transcript.NewAccumulateTranscript(transcript.WithMaxPayloadBytes(cfg.MaxPayloadBytes))
	}
	if cfg.BudgetSoft <= 0 {
		cfg.BudgetSoft = DefaultBudgetSoft
	}
	if cfg.BudgetHard <= 0 {
		cfg.BudgetHard = DefaultBudgetHard
	}
	if cfg.TailTokens <= 0 {
		cfg.TailTokens = DefaultTailTokens
	}
	if cfg.ReasoningEffort == nil {
		d := llm.DefaultReasoningEffort
		cfg.ReasoningEffort = &d
	}

	toolListBuilder := DefaultToolListBuilder
	if cfg.ToolListBuilder != nil {
		toolListBuilder = cfg.ToolListBuilder
	}

	// A nil slice means unrestricted; a non-nil one (even empty) is a whitelist.
	var collaborators map[string]bool
	if cfg.Collaborators != nil {
		collaborators = make(map[string]bool, len(cfg.Collaborators))
		for _, id := range cfg.Collaborators {
			collaborators[id] = true
		}
	}

	w := &BaseReasonWorker{
		BaseWorker:       baseworker.NewBaseWorker(cfg.ID, cfg.Events),
		sessionID:        sessionIDFor(cfg),
		staticProvider:   cfg.Provider,
		providers:        cfg.Providers,
		providerName:     cfg.ProviderName,
		providerModel:    cfg.ProviderModel,
		transcript:       cfg.Transcript,
		eventConverters:  cfg.EventConverters,
		programs:         programState{Applied: cfg.Programs},
		workspaces:       workspaceState{Applied: initialWorkspaces(cfg.WorkspaceGuides)},
		requestTracker:   requesttracker.NewRequestTracker(),
		toolListBuilder:  toolListBuilder,
		budgetSoft:       cfg.BudgetSoft,
		budgetHard:       cfg.BudgetHard,
		tailTokens:       cfg.TailTokens,
		reasoningEffort:  cfg.ReasoningEffort,
		contextWindowCap: cfg.ContextWindow,
		whoami:           cfg.Whoami,
		focus:            cfg.Focus,
		allowLabelUpdate: cfg.AllowLabelUpdate,
		workerType:       workerTypeOrDefault(cfg.WorkerType),
		collaborators:    collaborators,
		excludedPeers:    make(map[string]bool),
		peers:            make(map[string]string),
		timerWorkerID:    cfg.TimerWorkerID,
		programWorkerID:  cfg.ProgramWorkerID,
		preloadState:     preloadState{preloadTargets: cfg.PreloadTargets},
	}
	// Activity is the base's machinery (baseworker): the mechanism only decides
	// which events count as "use" (see touchActive).
	w.SetOnActive(cfg.OnActive)
	// Durable-change signalling is the base's machinery (baseworker); the
	// mechanism only decides when to raise it (see handleSetLLMProvider).
	w.SetOnDurableChange(cfg.OnDurableChange)
	// Lazy restore normally skips transient events because they never reach
	// durable history. Read-only queries are transient but several of them
	// still read persisted reason state (context accounting, effort, readme);
	// they must restore the snapshot first, or after a restart context.status
	// answers from a blank worker and the detail panel loses its last round.
	w.SetNeedsRestore(reasonNeedsRestore)
	if cfg.PatchConfig != nil {
		w.SetConfigPatcher(cfg.PatchConfig)
	}
	w.SetPresence(baseworker.Presence{Type: w.workerType, Description: w.identityLine()})
	if msgs := workspaceGuideMessagesFor(w.workspaces.Applied); len(msgs) > 0 {
		w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	}
	if len(cfg.SeedMessages) > 0 {
		w.transcript.Apply(transcript.InputPatch{Messages: cfg.SeedMessages})
	}

	// Register the base extensions (provider switch/status). The extension
	// registry is the extension point; reason-family workers call Register to
	// add or replace extensions, and the default worker (pkg/worker/reason)
	// adds its own toolkit on top.
	w.registerBaseExtensions()

	// Resolve the context window for the selected provider/model so the budget
	// thresholds use the real size (API-reported or configured) instead of the
	// manual fallback (0 = disabled), and the model's output cap so requests
	// are not silently held to an adapter default.
	w.resolveContextWindow()
	w.resolveMaxOutput()

	return w
}

// ── Mechanism accessors for embedding workers ───────────────────────────────
//
// These expose the mechanism's operations to reason-family workers so their
// extension handlers can be implemented outside core/workers/reason without reaching
// into unexported state. The default worker's toolkit (send_message, request,
// context.compress) lives in pkg/worker/reason and is built on exactly
// these.

// requestMeta builds the caller identity and causal context for one model
// invocation. traceID is the round/compaction's captured trace snapshot (never
// the live currentTraceID, which can change while a request is in flight).
func (w *BaseReasonWorker) requestMeta(traceID, kind string) *llm.RequestMeta {
	return &llm.RequestMeta{
		WorkerID:    w.ID(),
		SessionID:   w.sessionID,
		TraceID:     traceID,
		RequestKind: kind,
	}
}

// CurrentTraceID returns the trace id of the event currently being processed.
func (w *BaseReasonWorker) CurrentTraceID() string { return w.currentTraceID }

// Transcript returns the worker's transcript for in-place editing. The context
// strategy (e.g. the default worker's context.compress handler) forks it to
// summarize off-lock and folds the summarized prefix back in (see compactor.go).
func (w *BaseReasonWorker) Transcript() transcript.Transcript { return w.transcript }

// TailTokens returns the token budget the default context strategy retains from
// the tail of the transcript when compressing (the worker's own policy; the
// mechanism does not use it).
func (w *BaseReasonWorker) TailTokens() int { return w.tailTokens }

// ContextWindow returns the resolved context window of the currently selected
// model (0 = unknown/disabled). It takes the lock: a provider switch can change
// it while a compaction is wording its notes.
func (w *BaseReasonWorker) ContextWindow() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.contextWindow
}

// Messages returns the current working transcript for reading (e.g. the
// embedding worker observing its own state). Callers must not mutate it.
func (w *BaseReasonWorker) Messages() []llm.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.transcript.Render()
}

// BaseReasonWorker is the reasoning mechanism shared by all reason-family
// workers: it embeds baseworker.BaseWorker (id/subs/channel) and owns the working
// notes, the LLM call, budget and the run flags of one reasoning
// round. It knows how to reason, not what to attend to.
type BaseReasonWorker struct {
	baseworker.BaseWorker
	mu sync.Mutex

	sessionID       string
	staticProvider  llm.LLMProvider
	providers       llm.Binding
	providerName    string // active provider name (status reporting)
	providerModel   string // active provider model (status reporting)
	transcript      transcript.Transcript
	toolListBuilder ToolListBuilder // LLM tool list policy (extension point)

	// peers is the presence table learned from worker.ready: worker id -> type.
	// It exists for collaboration-scope decisions, not for capabilities.
	// Guarded by mu (written from process()).
	peers map[string]string

	// timerWorkerID / programWorkerID are the configured targets of the
	// mechanism's timer and run conventions; empty disables them.
	timerWorkerID   string
	programWorkerID string

	// Preload: one-time, prefix-stable seeding of capability schemas into the
	// transcript before the first round (see preload.go). Grouped in
	// preloadState (state.go).
	preloadState

	// Collaboration scope. collaborators is nil when unrestricted; excludedPeers
	// accumulates reason peers that announced outside it, so a later directed
	// send can be refused. scopeMu guards both and is separate from mu because
	// MayAddress is called from paths that do not hold the event-loop lock.
	scopeMu       sync.RWMutex
	collaborators map[string]bool
	excludedPeers map[string]bool
	workerType    string // announced presence type (default "reason")
	// programs is the worker's program attribute: the applied set (what the
	// system prompt renders) plus the ledger of operations not applied yet.
	// See programs.go for why the two are kept apart.
	programs programState

	// workspaces is the workspace guide attribute: the set rendered at the
	// transcript head plus the runtime attach/detach ledger (see
	// workspaces_ledger.go).
	workspaces workspaceState
	// promptSent records that a request carrying this worker's system prompt has
	// already gone out, so a program change must wait for a cache reset boundary
	// instead of being rendered immediately. Runtime only: a restored transcript
	// implies a sent prompt (see Restore).
	promptSent       bool
	whoami           string // one-line identity (presence description)
	focus            string // Markdown note about current work (readme body)
	allowLabelUpdate bool   // worker.readme.update may write the declaration label
	requestTracker   *requesttracker.RequestTracker
	// toolCallSeq mints globally-unique tool-call ids for calls whose model
	// omitted one. It must be monotonic across rounds (not per-turn) because the
	// tracker persists pending calls between rounds — a per-turn "call_0" would
	// collide with a still-pending call_0 from a previous round and mispair.
	toolCallSeq uint64

	eventConverters []EventConverter

	reasoningEffort *llm.ReasoningEffort

	started bool
	// stopping marks an activation that has been stopped; completions from
	// its async executors must be discarded even if no inbox remains.
	stopping bool
	// activationID changes on every Start, rejecting late results from an
	// earlier activation.
	activationID uint64
	// attemptSeq/attempts are the reason-local outbound operation tracker.
	attemptSeq uint64
	attempts   map[string]*outboundAttempt

	// Scheduling facts, grouped by lifetime/ownership (see state.go):
	//   roundState      — execution slot, cancel handle, round anchors, causes, lastAttempt
	//   pendingWork     — unhandled/urgent queue counters
	//   compactionState — single-flight compaction + failure backoff
	// They are embedded so call sites read w.isReasoning / w.unhandledCount.
	roundState
	pendingWork
	compactionState

	// activeTimeout is the current round's tool-call timeout (armed by the
	// model, request.timeout, or the watchdog): the timer id and the worker
	// that owns it, captured at arm time. Zero = none.
	activeTimeout timerTicket

	// rateLimit is the 429 backoff state: attempts consumed + the armed retry
	// timer (id + owner). waiting()/remaining() are derived projections.
	rateLimit rateLimitState

	// runCtx is the worker's work context (set by Start), the parent of the
	// compaction timeout and durable loop. nil for a worker used without Start
	// (tests, embedded).
	runCtx context.Context
	// inboxCtx is the context passed to the mailbox and ServeDeliveries. It is
	// kept alive across shutdown cancellation so accepted deliveries can drain.
	inboxCtx context.Context
	// inbox is the current activation inbox, retained so Shutdown can close and
	// drain it explicitly.
	inbox *baseworker.Inbox
	// watchDone closes when the event-loop goroutine exits.
	watchDone chan struct{}
	// tasks tracks outbound executors and the durable loop so Shutdown can wait
	// for them before draining and closing the inbox.
	tasks sync.WaitGroup
	// shutdownComplete distinguishes a finished Shutdown from an unstarted worker.
	shutdownComplete bool

	// Activity facts bookkeeping; guarded by w.mu. lastActivity is the last
	// snapshot broadcast as worker.activity.changed.
	activityKnown bool
	lastActivity  ActivityFacts

	cancelRun   context.CancelFunc
	cancelInbox context.CancelFunc

	// Context budget state; guarded by w.mu
	// contextWindow is the effective window of the currently selected model, always
	// derived (constructor and every provider switch call resolveContextWindow).
	// 0 means the model reports no window: budget handling stays disabled rather
	// than guessing a size — declaring one is provider.json's job, not the worker's.
	contextWindow int
	// modelContextWindow is the selected model's own declared maximum (0 =
	// unknown), kept alongside the effective window so status can explain how
	// a worker cap was applied.
	modelContextWindow int
	// contextWindowCap is the worker-selected cap (params.context_window);
	// 0 means use modelContextWindow. Effective contextWindow is
	// min(modelContextWindow, contextWindowCap) when both are known.
	contextWindowCap int
	// maxOutput is the selected model's declared cap on generated tokens
	// (0 = unknown). Applied as Context.MaxTokens, so a model that reports a
	// large cap is no longer silently held to an adapter default.
	maxOutput       int
	budgetSoft      float64
	budgetHard      float64
	tailTokens      int
	lastUsageTokens int
	// lastUsageCompactionGen is the compaction generation of the request that
	// produced lastUsageTokens. An applied compaction advances compactionGen,
	// invalidating older usage for pre-flight decisions without discarding the
	// recorded value.
	lastUsageCompactionGen uint64
	budgetReminded         bool

	// roundBreakdown is the current round's prompt composition, estimated in
	// prepareReasoning from the exact request that was sent and carried on the
	// round's reason.response (see contextbreakdown.go). Guarded by w.mu.
	roundBreakdown []contextSection
	// contextUsage is the last completed round's accounting, carried into the
	// snapshot so the state survives a restart (see contextstatus.go). Guarded
	// by w.mu.
	contextUsage *contextUsage
}

// workerTypeOrDefault returns the worker's announced type, defaulting to the
// generic reason worker's label.
func workerTypeOrDefault(t string) string {
	if t == "" {
		return "reason"
	}
	return t
}

// NewWorker creates a generic reason Worker from the given configuration.
//
// The generic worker is the shared mechanism plus the default extension
// toolkit (send_message / request / context.compress). The context op is this
// worker's own strategy — it responds to the context.compress convention event
// by forking its transcript, summarizing off-lock and folding the summarized
// prefix back in (see compactor.go / compaction.go), not by installing a
// compactor object into the mechanism. The compaction directive override is
// this worker's own config, not the mechanism's.
func NewWorker(cfg Config) *Worker {
	// Default: preload the program and directory workers' schemas alongside our
	// own, so the model starts knowing how to run code and find peers without a
	// discovery round (see preload.go). A caller can override via
	// Config.PreloadTargets.
	if len(cfg.PreloadTargets) == 0 {
		for _, id := range []string{cfg.ProgramWorkerID, cfg.DirectoryWorkerID} {
			if id != "" {
				cfg.PreloadTargets = append(cfg.PreloadTargets, id)
			}
		}
	}
	base := NewBaseReasonWorker(cfg)
	registerDefaultExtensions(base, cfg.CompactDirective)
	// Workspace attach/detach is a base reason-worker capability: any reason
	// worker may mount workspace workers at runtime (and is seeded with its
	// bound workspaces through Config.WorkspaceGuides).
	registerWorkspaceExtensions(base)
	return &Worker{BaseReasonWorker: base}
}

// Worker is the generic reason-family worker: it embeds the shared reasoning
// mechanism BaseReasonWorker (the reasoning round, budget, tool dispatch,
// system prompt, lifecycle) and is registered as a "reason" worker, layering
// on the built-in subscriptions and converters.
//
// Start/Stop/Snapshot/Restore and the whole reasoning behavior are inherited
// from BaseReasonWorker; this worker only assembles a Worker from Config.
type Worker struct {
	*BaseReasonWorker
}

// WorkspaceGuideSeed is kept as a root-package alias for Config and the
// workspace ledger; the prompt subpackage owns the rendering.
type WorkspaceGuideSeed = prompt.WorkspaceGuideSeed

func workspaceGuideMessages(g WorkspaceGuideSeed) []llm.Message {
	return prompt.WorkspaceGuideMessages(g)
}

func workspaceGuideMessagesFor(list []WorkspaceGuideSeed) []llm.Message {
	return prompt.WorkspaceGuideMessagesFor(list)
}

func isWorkspaceGuideMessage(m llm.Message) bool {
	return prompt.IsWorkspaceGuideMessage(m)
}

func (w *BaseReasonWorker) buildInstruction() string {
	return prompt.RenderWorker(w.ID(), w.programs.Applied)
}
