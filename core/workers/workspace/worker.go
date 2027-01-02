package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Mode controls which tools the WorkspaceWorker registers.
type Mode int

const (
	ModeFull     Mode = iota // all tools
	ModeReadOnly             // read, ls, grep, find only
	ModeSafe                 // read, write, edit, ls, grep, find (no bash)
)

// Config holds the configuration for a WorkspaceWorker.
type Config struct {
	ID      string
	Bus     corebus.WorkerEgressPort
	Backend any
	Mode    Mode
	// Approver is the worker ID that receives boundary-expansion elicitations
	// are sent to when a tool path escapes every mount. Empty disables the
	// approval flow — escapes fail immediately. It is configuration
	// (params.approver) seeded at construction; a runtime handover
	// (approver.set) patches that same param, so the declaration stays the one
	// durable home and the snapshot carries no copy.
	Approver string
	// PatchConfig writes a merge patch back to this worker's own declaration.
	// The mount set and the approval role are configuration: runtime mount.add /
	// mount.remove / approver.set patch params.mounts / params.approver through
	// this, so the declaration and the live worker stay one source of truth.
	// Nil leaves the declaration unreachable (a test backend, or a host with no
	// control plane).
	PatchConfig func(map[string]any) error
	// OnDurableChange is invoked when the worker changed state that must
	// survive a restart (the approval inbox, the mode, the approver). Baseworker
	// machinery; nil leaves signalling off.
	OnDurableChange func()

	// MCPServers is the declared baseline of local stdio MCP servers
	// (params.mcp_servers). Runtime mcp.server.add/remove/update patch the
	// declaration and mutate the live client set.
	MCPServers []MCPServerConfig
}

// WorkspaceWorker is a worker.ManagedWorker that provides file, command,
// and directory operations. It delegates I/O to a shared Backend and
// controls tool availability through its Mode.
type WorkspaceWorker struct {
	baseworker.BaseWorker
	backend   any
	mode      Mode
	handlers  map[string]worker.ToolFunc
	started   bool
	cancelRun context.CancelFunc
	runCtx    context.Context
	mu        sync.Mutex

	// bashProgressWindow overrides the default 3s progress aggregation window
	// in tests; zero means use the default.
	bashProgressWindow time.Duration

	activeCallsMu sync.Mutex
	activeCalls   map[string]*activeToolCall

	// approver receives elicitation.request events for boundary expansion; it is
	// reassignable at runtime (approver.set), so it is guarded by mu — tool
	// dispatch and Snapshot both read it off the event loop.
	// pendingApprovals parks the tool calls awaiting a decision (keyed by the
	// approval event's ID). Guarded by pendingMu; the event loop is single, so
	// the mutex mainly serializes against Snapshot.
	approver         string
	pendingMu        sync.Mutex
	pendingApprovals map[string]*pendingApproval

	// Local stdio MCP servers (mcp.go). mcpMu guards the client/cache maps;
	// each client guards its own session/process. Tool calls and handler
	// goroutines read them concurrently with runtime add/update/remove.
	mcpMu          sync.Mutex
	mcpClients     map[string]*stdioMCPClient
	mcpTools       map[string][]mcpToolInfo
	mcpToolsExpiry map[string]time.Time
}

func New(cfg Config) *WorkspaceWorker {
	w := &WorkspaceWorker{
		BaseWorker:       baseworker.NewBaseWorker(cfg.ID, cfg.Bus),
		backend:          cfg.Backend,
		mode:             cfg.Mode,
		approver:         cfg.Approver,
		pendingApprovals: make(map[string]*pendingApproval),
		activeCalls:      make(map[string]*activeToolCall),
		mcpClients:       make(map[string]*stdioMCPClient),
		mcpTools:         make(map[string][]mcpToolInfo),
		mcpToolsExpiry:   make(map[string]time.Time),
	}
	for _, sc := range cfg.MCPServers {
		valid, err := validateMCPServerConfig(sc)
		if err != nil {
			log.Printf("[workspace %s] ignoring invalid MCP server %q: %v", cfg.ID, sc.Name, err)
			continue
		}
		if _, exists := w.mcpClients[valid.Name]; exists {
			log.Printf("[workspace %s] ignoring duplicate MCP server %q", cfg.ID, valid.Name)
			continue
		}
		w.mcpClients[valid.Name] = w.newMCPClient(valid)
	}
	// Durable-change signalling is the base's machinery (baseworker); the
	// mechanism only decides when to raise it (see handleModeSet /
	// handleApproverSet / requestApproval). Mounts go to the declaration
	// instead (PatchConfig).
	w.SetOnDurableChange(cfg.OnDurableChange)
	if cfg.PatchConfig != nil {
		w.SetConfigPatcher(cfg.PatchConfig)
	}
	w.SetPresence(baseworker.Presence{
		Type:        "workspace",
		Description: "Filesystem and terminal environment: read, write, edit, glob, grep, bash, and skill discovery.",
	})
	return w
}

// ── Lifecycle ──

func (w *WorkspaceWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started {
		return fmt.Errorf("workspace %s: already started", w.ID())
	}
	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancelRun = cancelFn
	w.runCtx = runCtx

	w.buildHandlers()
	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		return err
	}
	go w.watch(runCtx, inbox)
	// The durable-change signal (baseworker) delivers the persistence
	// callback off the event loop; no goroutine when nothing is installed.
	w.StartDurableLoop(runCtx)
	w.AnnounceReady()
	w.started = true
	return nil
}

func (w *WorkspaceWorker) Stop() error {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return nil
	}
	cancel := w.cancelRun
	w.cancelRun = nil
	w.runCtx = nil
	w.started = false
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.CloseInbox()
	// Terminate stdio MCP child processes off the lock: Close waits for each
	// process to exit (briefly) and may signal its process group.
	w.stopMCPClients()
	return nil
}

// workspaceState is the worker's durable execution state: the read/write mode
// and the tool calls parked awaiting approval. The mount set and the approver
// are NOT here: both are configuration (params.mounts / params.approver),
// written through PatchConfig by the events that own them, so the declaration is
// each one's single durable home. Older snapshots still carry a "mounts" or
// "approver" field; the store migration moves them into the declaration and
// Restore ignores them.
type workspaceState struct {
	Mode             string            `json:"mode,omitempty"`
	PendingApprovals []pendingApproval `json:"pending_approvals,omitempty"`
}

// Snapshot captures the worker's durable execution state. Configuration (the
// mount set, the approver) is deliberately absent: a second copy here would
// override a params edit on the next restore. State lives behind the worker's
// pendingMu (approvals), so this is safe to call from the durable goroutine
// while the event loop is running.
func (w *WorkspaceWorker) Snapshot() ([]byte, error) {
	w.mu.Lock()
	mode := modeName(w.mode)
	w.mu.Unlock()
	state := workspaceState{
		Mode:             mode,
		PendingApprovals: w.parkedApprovals(),
	}
	return json.Marshal(state)
}

// Restore rehydrates the worker from a Snapshot blob, re-applying the mode and
// the parked approvals. Mounts and the approver are configuration and are
// already in effect from params; an older snapshot's "mounts"/"approver" fields
// are ignored here (the store migration moves them into the declaration first).
//
//	Called after construction and before Start.
func (w *WorkspaceWorker) Restore(state []byte) error {
	var s workspaceState
	if err := json.Unmarshal(state, &s); err != nil {
		return fmt.Errorf("workspace restore: %w", err)
	}
	if s.Mode != "" {
		switch s.Mode {
		case ModeNameReadOnly:
			w.mode = ModeReadOnly
		case ModeNameReadWrite:
			w.mode = ModeFull
		default:
			log.Printf("[workspace %s] restore: unknown mode %q ignored", w.ID(), s.Mode)
		}
	}
	w.restoreParkedApprovals(s.PendingApprovals)
	log.Printf("[workspace %s] restore: mode %s, approver %q, %d pending approval(s)",
		w.ID(), modeName(w.mode), w.approverID(), len(s.PendingApprovals))
	return nil
}

// ── Event loop ──

func (w *WorkspaceWorker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, w.process)
}

func (w *WorkspaceWorker) process(ctx context.Context, evt event.Event) {
	// An approval request the bus could not deliver comes back as a failure for
	// that request id. Resolve the parked operation first: nothing else will,
	// and the call would otherwise wait forever.
	if w.failUndeliveredApproval(evt) {
		return
	}
	// A human-worker acknowledgement of our elicitation.request is not a tool
	// reply; the real answer arrives later as elicitation.response.
	if evt.Type == event.TypeRequestCompleted {
		if _, ok := evt.Payload["elicitation_id"]; ok {
			return
		}
	}
	switch evt.Type {
	case event.TypeRequestCancel:
		callID := evt.RequestId
		if active := w.cancelActiveCall(callID); active != nil {
			log.Printf("[workspace %s] cancelled %s", w.ID(), callID)
			return
		}
		// A call parked on an approval has left the handler goroutine but is still
		// owned by this worker; stop it and tell its original caller.
		w.pendingMu.Lock()
		var pending *pendingApproval
		for id, p := range w.pendingApprovals {
			if p.CallID == callID {
				pending = p
				delete(w.pendingApprovals, id)
				break
			}
		}
		w.pendingMu.Unlock()
		if pending != nil {
			w.NotifyDurableChange()
			w.ReplyCanceled(pending.CallerID, callID, map[string]any{"status": "canceled"}, pending.TraceID)
			log.Printf("[workspace %s] cancelled parked approval call %s", w.ID(), callID)
			return
		}
		log.Printf("[workspace %s] cancel requested for %s: no active call", w.ID(), callID)
		// The cancel may have come from the WebUI rather than the original
		// caller. If the UI supplied the original caller, report the terminal
		// state there so that caller does not hang forever on a lost call.
		if callerID := baseworker.ArgString(evt.Payload, "caller_id"); callerID != "" {
			traceID := baseworker.ArgString(evt.Payload, "trace_id")
			w.ReplyCanceled(callerID, callID, map[string]any{"status": "not_active"}, traceID)
		}
	default:
		// elicitation.response arrives here too: it is a registered extension (the
		// answering side of the protocol is a discoverable capability, so an
		// automated approver can call it like any other tool).
		if !w.DispatchExtension(evt) {
			log.Printf("[workspace %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *WorkspaceWorker) Shutdown(context.Context) error { return w.Stop() }
