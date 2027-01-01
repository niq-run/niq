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
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/helper"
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
	ID  string
	Bus corebus.WorkerSideChannel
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
		BaseWorker:       baseworker.NewBaseWorker(cfg.ID, cfg.Bus),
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

// TryReason asks the mechanism to schedule the next reasoning round after the
// worker has finished a context edit. The rewrite is model-unseen content, so
// it is queued as unhandled work; the gate decides when a round can start.
func (w *BaseReasonWorker) TryReason(ctx context.Context) {
	w.mu.Lock()
	w.enqueue()
	w.mu.Unlock()
	w.tryReason(ctx)
}

// Start begins the event watch. It returns an error if the worker is already
// started. Provided by the base so embedding reason-family workers inherit
// the lifecycle without reimplementing it.
func (w *BaseReasonWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.started {
		return fmt.Errorf("reason %s: already started", w.ID())
	}

	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancelRun = cancelFn
	w.runCtx = runCtx
	w.stopping = false
	w.activationID++

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		w.cancelRun = nil
		w.runCtx = nil
		return err
	}
	w.started = true
	if w.Restored() {
		w.beginPreloadLocked(runCtx)
	}
	go w.watch(runCtx, inbox)
	// The durable-change signal (baseworker) delivers the persistence
	// callback off the event loop; no goroutine when nothing is installed.
	w.StartDurableLoop(runCtx)

	// Presence only: who else is online is learned on demand, not by a
	// startup broadcast.
	w.AnnounceReady()

	return nil
}

// watch is the reason event loop: the shared baseworker loop gates restore
// before each event; the handler starts deferred preload and runs the
// reasoning gate after dispatch.
func (w *BaseReasonWorker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeDeliveries(ctx, inbox, func(ctx context.Context, d coreworker.Delivery) {
		w.processDelivery(ctx, d)
	})
}

// processDelivery is the unified process entry for mailbox deliveries. External
// bus events go through the restored-state gate and ordinary handler dispatch;
// internal self-inbound events go through their dedicated branch. Both Ack
// only after the handler returns.
func (w *BaseReasonWorker) processDelivery(ctx context.Context, d coreworker.Delivery) {
	if d.Internal != nil {
		w.processInternal(ctx, *d.Internal)
		return
	}
	if !w.PrepareEvent(d.Event) {
		return
	}
	w.ensurePreload()
	w.process(ctx, d.Event)
	w.tryReason(ctx)
}

// tryReason is the decision gate. It is called after every process() in the
// watch loop, and at the end of every reason(). A round opens when there is
// unhandled work and nothing is still awaited; urgent work opens one even with
// tools Pending (prepareReasoning parks them). While a round is running the
// gate holds: arrivals are queued and re-evaluated when it ends.
func (w *BaseReasonWorker) tryReason(ctx context.Context) {
	var (
		roundCtx  context.Context
		cancel    context.CancelFunc
		attemptID string
	)
	w.mu.Lock()
	if !w.Restored() || ctx.Err() != nil || w.stopping {
		w.mu.Unlock()
		return
	}
	canStart := true
	if w.preloadStarted && !w.preloaded {
		canStart = false
	}
	if w.isReasoning {
		canStart = false
	}
	if canStart && !w.hasUnhandled() && !w.hasUrgent() {
		canStart = false
	}
	if canStart && !w.hasUrgent() && !w.requestTracker.Resolved() {
		canStart = false
	}
	if !canStart {
		w.refreshActivityLocked()
		w.mu.Unlock()
		return
	}

	w.isReasoning = true
	w.cancelRateLimitRetryTimerLocked()
	w.clearRateLimitWaitLocked()
	w.setLastAttemptLocked(attemptInProgress, false)
	roundCtx, cancel = context.WithCancel(ctx)
	w.cancelReason = cancel
	attemptID = w.beginAttemptLocked(outboundReason, cancel)
	w.roundAttemptID = attemptID
	w.refreshActivityLocked()
	w.mu.Unlock()

	w.prepareAndLaunchReason(ctx, roundCtx, cancel, attemptID)
}

// prepareAndLaunchReason performs all stateful preparation in the serial
// process context and then launches the I/O-only reasoning executor. Its
// result returns through self-inbound and is applied by handleReasonCompleted.
func (w *BaseReasonWorker) prepareAndLaunchReason(ctx context.Context, roundCtx context.Context, cancel context.CancelFunc, attemptID string) {
	if roundCtx.Err() != nil {
		cancel()
		w.finishCanceledBeforeStart(ctx, w.CurrentTraceID())
		return
	}
	traceID, req := w.prepareReasoning()
	if req == nil {
		cancel()
		return
	}
	if roundCtx.Err() != nil {
		cancel()
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}
	w.broadcastReasonStart(traceID)
	input := w.reasonTaskInput(req, traceID, attemptID)
	go func() {
		res := executeReasonTask(roundCtx, input)
		cancel()
		w.submitInternal(input.submitCtx, coreworker.InternalEvent{
			Kind:         internalReasonCompleted,
			ActivationID: input.activationID,
			AttemptID:    attemptID,
			Correlation:  traceID,
			Payload:      res,
		})
	}()
}

// endRoundLocked closes the in-flight round. It is the single place that clears
// isReasoning and records the round's outcome in the lastAttempt fact, so a
// round has one lifecycle: opened by tryReason, closed by whichever terminal
// path the round took. wake decides whether the gate is re-evaluated
// immediately; a round that yielded to a mechanism (429 backoff, compaction)
// leaves the waking to that mechanism. Caller holds w.mu.
func (w *BaseReasonWorker) endRoundLocked(ctx context.Context, wake bool, outcome attemptOutcome, retryable bool) {
	w.setLastAttemptLocked(outcome, retryable)
	w.isReasoning = false
	w.endAttemptLocked(w.roundAttemptID)
	w.roundAttemptID = ""
	w.cancelReason = nil
	w.refreshActivityLocked()
	w.mu.Unlock()
	if wake {
		w.tryReason(ctx)
	}
}

// setLastAttemptLocked is the one writer of the lastAttempt fact. Its three
// call sites cover every transition: opening a round (in_progress via
// tryReason), closing a round (outcome via endRoundLocked), and an abort with
// no round in flight (interrupted via handleAbort). Caller holds w.mu.
func (w *BaseReasonWorker) setLastAttemptLocked(outcome attemptOutcome, retryable bool) {
	w.lastAttempt = lastAttempt{outcome: outcome, retryable: retryable}
}

// roundInsertAt returns the transcript position the in-flight round's output
// belongs at: the cursor its request was built from. nil means append — no
// anchor, or the transcript was rewritten since (compaction), where appending
// is the safe fallback. Caller holds w.mu.
func (w *BaseReasonWorker) roundInsertAt() *int {
	if !w.roundAnchor {
		return nil
	}
	n, gen := w.transcript.Mark()
	if gen != w.roundGen || w.roundCursor > n {
		return nil
	}
	at := w.roundCursor
	return &at
}

// Idle reports whether this activation is idle: the reason worker owns no
// reasoning round, queued/urgent work, tracked tool call, compaction,
// rate-limit wait or unfinished preload, AND its current mailbox has no queued
// or unacknowledged delivery. The mailbox implements the delivery half
// internally; the control plane sees this single generic fact.
func (w *BaseReasonWorker) Idle() bool {
	w.mu.Lock()
	idle := w.semanticIdleLocked()
	w.mu.Unlock()
	return idle && w.MailboxIdle()
}

// semanticIdleLocked reports the reason-owned half of Idle. Caller holds w.mu.
func (w *BaseReasonWorker) semanticIdleLocked() bool {
	facts := w.activityFactsLocked()
	if facts.Reasoning || facts.Unhandled > 0 || facts.Urgent > 0 ||
		facts.Compacting || facts.RateLimitPending || len(facts.TrackedTools) > 0 {
		return false
	}
	if w.preloadStarted && !w.preloaded || len(w.attempts) > 0 {
		return false
	}
	return true
}

// Stop cancels the worker's event watch.
func (w *BaseReasonWorker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.started {
		return nil
	}
	w.stopping = true
	w.cancelRun()
	w.cancelRun = nil
	w.started = false

	return nil
}

// reasonState is the persisted runtime state of a reason worker.
//
// The transcript and the request tracker are carried as raw blobs because their
// shape belongs to the transcript / the tracker, not to us. Provider is the
// provider/model the worker is currently using, so a worker switched at runtime
// (provider.switch) resumes on that choice instead of silently
// falling back to the configured default — without it, a switch would be lost
// on every restart.
type reasonState struct {
	Transcript json.RawMessage `json:"transcript"`
	// ReasoningEffort is the desired thinking intensity (canonical string). It is
	// always persisted so a runtime provider.switch effort survives a restart and
	// overrides the config seed — the same "runtime edits win over config" rule
	// the self-description follows.
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	// Whoami / Focus are the worker's self-description. Both are always
	// persisted; an empty whoami falls back to the worker type in presence.
	Whoami string `json:"whoami,omitempty"`
	Focus  string `json:"focus,omitempty"`
	// Requests is the tracker's blob: the tool calls still in flight when the
	// snapshot was taken. Both halves of one wait (the transcript's placeholder
	// and the tracker's entry) are captured together, so a [pending] message is
	// never restored without its request.
	Requests json.RawMessage `json:"requests,omitempty"`
	// ToolCallSeq is the id counter behind synthesized tool-call ids. Its
	// uniqueness domain is the whole transcript (every id it has ever seen),
	// not just the calls currently tracked: resetting it on restart would
	// re-mint an id still present in the restored history, and a result would
	// then patch that old message instead of the new call's placeholder.
	ToolCallSeq uint64 `json:"tool_call_seq"`
	// ContextUsage is the last completed round's context accounting. It rides in
	// the snapshot because the provider's numbers cannot be re-derived from the
	// restored transcript — without it, context.status would report nothing
	// until the worker's next round.
	ContextUsage *contextUsage `json:"context_usage,omitempty"`
	// LastAttempt / LastAttemptRetryable preserve the most recent round's
	// outcome fact across a restart: a retryable failure must still be
	// retryable (worker.retry admitted) after the process restarts. A snapshot
	// taken mid-round stores in_progress; restore turns that into interrupted
	// (the round did not survive).
	LastAttempt          attemptOutcome `json:"last_attempt,omitempty"`
	LastAttemptRetryable bool           `json:"last_attempt_retryable,omitempty"`
	// RateLimitRetryTimerID / RateLimitAttempts keep a 429 backoff coherent
	// across a restart: the timer worker persists its timers, so the id it will
	// fire with must survive here too, and the spent budget stays bounded. The
	// waiting/remaining projections are re-derived on restore.
	RateLimitRetryTimerID       string `json:"rate_limit_retry_timer_id,omitempty"`
	RateLimitRetryTimerProvider string `json:"rate_limit_retry_timer_provider,omitempty"`
	RateLimitAttempts           int    `json:"rate_limit_attempts,omitempty"`
}

// Snapshot captures the worker's durable execution state: the transcript, the
// tool calls it is still awaiting, and the context accounting. Configuration
// (provider/model, programs) is not state and stays in the declaration.
func (w *BaseReasonWorker) Snapshot() ([]byte, error) {
	if err := w.EnsureRestored(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	transcript, err := w.transcript.State()
	if err != nil {
		return nil, err
	}
	state := reasonState{Transcript: transcript}
	// The tracker rides along in whatever snapshot is taken (suspend,
	// checkpoint, shutdown) — it raises no durable-change signal of its own,
	// because a pending call only means something together with the transcript
	// placeholder it belongs to.
	requests, err := w.requestTracker.State()
	if err != nil {
		return nil, err
	}
	state.Requests = requests
	state.ToolCallSeq = w.toolCallSeq
	state.ContextUsage = w.contextUsage
	state.LastAttempt = w.lastAttempt.outcome
	state.LastAttemptRetryable = w.lastAttempt.retryable
	state.RateLimitRetryTimerID = w.rateLimit.retry.id
	state.RateLimitRetryTimerProvider = w.rateLimit.retry.provider
	state.RateLimitAttempts = w.rateLimit.attempts
	// Thinking intensity is always persisted (see reasonState.ReasoningEffort).
	if w.reasoningEffort != nil {
		s := string(*w.reasoningEffort)
		state.ReasoningEffort = &s
	}
	// Self-description: always persist the current value, including empty (the
	// worker may have deliberately cleared its identity or focus).
	state.Whoami = w.whoami
	state.Focus = w.focus
	return json.Marshal(state)
}

// touchActive records that an event reached the worker. The stamp itself is
// baseworker's (all workers have it); this only decides what counts as use.
//
// Presence is excluded deliberately. "Last active" answers "when did this
// worker last do something", not "when did the bus last mention it" — a peer
// coming online must not jump an idle worker to the top of the list.
//
// Read-only queries are excluded too. The UI asks selected workers for their
// provider list and context status on render (and observers poll activity or
// read readmes); those requests inspect state without asking the worker to do
// anything, so they must not stamp it as recently used. Only work — input,
// tool results, control actions, or a real capability call — moves the stamp.
//
// Called under w.mu (from process); the sink must be a short write.
func (w *BaseReasonWorker) touchActive(t event.EventType) {
	switch t {
	case event.TypeWorkerReady, event.TypeWorkerGone, event.TypeWorkerHealth, event.TypeWorkerDiscover:
		return
	case event.TypeWorkerReadme,
		TypeProviderList, TypeProviderCurrent,
		TypeContextStatus, TypeWorkerActivityStatus, TypeProgramQuery:
		return
	}
	w.TouchActive()
}

// Restore rehydrates the worker from a Snapshot blob, restoring the transcript
// and the tool calls it was awaiting. Provider/model and programs are
// configuration now (params), so they are not part of the snapshot.
//
// A restored wait is always parked: the invocation was issued by a worker
// instance that no longer exists, and in practice its target does not have it
// either (a restarted peer has forgotten it, and nothing reaps a pending call
// on worker.gone). Waiting on it would be a wait that can never end — and one
// that now survives restarts, since Resolved() gates schedule-mode input.
// Parking keeps the tracker and the transcript in step: the placeholder is
// rewritten with the explanation, and a result that still arrives is matched as
// a late result instead of being dropped.
//
//	Called after construction and before Start.
func (w *BaseReasonWorker) Restore(state []byte) error {
	w.mu.Lock()
	started := w.started
	w.mu.Unlock()
	if err := w.restoreState(state); err != nil {
		return err
	}
	w.MarkRestored()
	if started {
		w.AnnounceReady()
	}
	return nil
}

func (w *BaseReasonWorker) restoreState(state []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var s reasonState
	if err := json.Unmarshal(state, &s); err != nil {
		return fmt.Errorf("reason restore: %w", err)
	}
	if err := w.transcript.Restore(s.Transcript); err != nil {
		return err
	}
	w.toolCallSeq = s.ToolCallSeq
	w.contextUsage = s.ContextUsage
	// Restore the failure fact and the 429 retry state. An in_progress attempt
	// cannot survive a restart (the round is gone): normalize it to interrupted,
	// which keeps the fact truthful and the retry admission closed.
	w.setLastAttemptLocked(s.LastAttempt, s.LastAttemptRetryable)
	if w.lastAttempt.outcome == attemptInProgress {
		// The round did not survive the restart: record it as interrupted so
		// the fact stays truthful and the retry admission stays closed.
		w.setLastAttemptLocked(attemptInterrupted, false)
	}
	w.rateLimit = rateLimitState{attempts: s.RateLimitAttempts}
	if s.RateLimitRetryTimerID != "" {
		provider := s.RateLimitRetryTimerProvider
		if provider == "" {
			provider = w.timerWorkerID
		}
		w.rateLimit.retry = timerTicket{id: s.RateLimitRetryTimerID, provider: provider}
	}
	// The tracker is bookkeeping, not memory: a corrupt blob must not keep the
	// daemon from starting (Restore's error fails project recovery), and losing
	// it only means late results go unmatched. The transcript is the opposite:
	// its failure is still fatal above.
	if err := w.requestTracker.Restore(s.Requests); err != nil {
		log.Printf("[reason %s] restore: %v; tool results for those calls will not be matched", w.ID(), err)
	}
	// Park after the transcript is restored — the patches rewrite placeholders
	// that Restore just brought back. No request.cancel here (unlike
	// parkPending): nothing has been sent on this instance's channel yet.
	w.parkRequests(requesttracker.PreemptCauseRestart)
	// Asynchronous calls parked before the restart cannot be assumed to still be
	// running in this process. Keep them matchable for late results but mark
	// them restart-interrupted, so activity/UI no longer advertises stale
	// background tasks from an old process.
	for _, tr := range w.requestTracker.ReclassifyParked(requesttracker.PreemptCauseAsync, requesttracker.PreemptCauseRestart) {
		w.transcript.Apply(transcript.ToolParkedPatch{
			CallID: tr.CallID, Name: tr.Name, Cause: string(requesttracker.PreemptCauseRestart),
		})
	}
	// A restored transcript means a prompt may already be cached at the provider,
	// so a program change recorded here must wait for a reset boundary rather than
	// be rendered on the first round after the restart.
	w.promptSent = len(w.transcript.Render()) > 0
	// A self-description updated by the worker itself wins over the config
	// seed. Older snapshots carry no whoami/focus: the identity falls back to
	// the worker type, and the seed is migrated into the declaration by hand
	// (this change is deliberately breaking; see the design note).
	w.whoami = s.Whoami
	w.focus = s.Focus
	w.SetDescription(w.identityLine())
	// Thinking intensity: a restored value overrides the config seed. A value
	// written by an older build (or hand-edited) that is not canonical is ignored
	// with a note, keeping the config seed in place.
	if s.ReasoningEffort != nil {
		if e, ok := llm.ParseReasoningEffort(*s.ReasoningEffort); ok {
			w.reasoningEffort = &e
		} else {
			log.Printf("[reason %s] restore: unknown reasoning effort %q; keeping default", w.ID(), *s.ReasoningEffort)
		}
	}
	return nil
}

// ensurePreload kicks off the one-time capability preload once the worker is
// restored and started. A lazy worker defers preload until then so the seed
// lands in the restored transcript instead of an empty one that Restore would
// replace.
func (w *BaseReasonWorker) ensurePreload() {
	if !w.Restored() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started && !w.preloadStarted {
		w.beginPreloadLocked(w.runCtx)
	}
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

	// runCtx is the worker's run context (set by Start), the parent of the
	// compaction timeout. nil for a worker used without Start (tests, embedded).
	runCtx context.Context

	// Activity facts bookkeeping; guarded by w.mu. lastActivity is the last
	// snapshot broadcast as worker.activity.changed.
	activityKnown bool
	lastActivity  ActivityFacts

	cancelRun context.CancelFunc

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
	// toolSchemaLogged gates the once-per-process request tool schema log.
	toolSchemaLogged bool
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
