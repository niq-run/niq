package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"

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
	Bus     corebus.WorkerSideChannel
	Backend any
	Mode    Mode
	// Approver is the worker ID boundary-expansion requests (approval.request)
	// are sent to when a tool path escapes every mount. Empty disables the
	// approval flow — escapes fail immediately. It seeds the runtime role: the
	// approver may hand it over via approver.set, and the current value is what
	// the Snapshot carries.
	Approver string
	// PatchConfig writes a merge patch back to this worker's own declaration.
	// The mount set is configuration: runtime mount.add / mount.remove patch
	// params.mounts through this, so the declaration and the live boundary stay
	// one set instead of two copies. Nil leaves the declaration unreachable
	// (a test backend, or a host with no control plane).
	PatchConfig func(map[string]any) error
	// OnDurableChange is invoked when the worker changed state that must
	// survive a restart (the approval inbox, the mode, the approver). Baseworker
	// machinery; nil leaves signalling off.
	OnDurableChange func()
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
	mu        sync.Mutex

	// approver receives approval.request events for boundary expansion; it is
	// reassignable at runtime (approver.set), so it is guarded by mu — tool
	// dispatch and Snapshot both read it off the event loop.
	// pendingApprovals parks the tool calls awaiting a decision (keyed by the
	// approval event's ID). Guarded by pendingMu; the event loop is single, so
	// the mutex mainly serializes against Snapshot.
	approver         string
	pendingMu        sync.Mutex
	pendingApprovals map[string]*pendingApproval
}

func New(cfg Config) *WorkspaceWorker {
	w := &WorkspaceWorker{
		BaseWorker:       baseworker.NewBaseWorker(cfg.ID, cfg.Bus),
		backend:          cfg.Backend,
		mode:             cfg.Mode,
		approver:         cfg.Approver,
		pendingApprovals: make(map[string]*pendingApproval),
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

	w.buildHandlers()
	busCh, _ := w.Channel.Receive(runCtx)
	go w.watch(runCtx, busCh)
	// The durable-change signal (baseworker) delivers the persistence
	// callback off the event loop; no goroutine when nothing is installed.
	w.StartDurableLoop(runCtx)
	w.AnnounceReady()
	w.started = true
	return nil
}

func (w *WorkspaceWorker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.started {
		return nil
	}
	w.cancelRun()
	w.cancelRun = nil
	w.started = false
	return nil
}

// workspaceState is the worker's durable execution state: the read/write mode,
// the approver and the tool calls parked awaiting approval. The mount set is
// NOT here: it is configuration (params.mounts), written through PatchConfig by
// mount.add / mount.remove / an approved boundary expansion, so the declaration
// is its single durable home. Older snapshots still carry a "mounts" field; the
// store migration moves it into the declaration and Restore ignores it.
//
// Approver is a pointer so an explicit empty approver ("no approver", set via
// approver.set) is distinguishable from a field absent in an older snapshot —
// the former must persist, the latter must leave config standing.
type workspaceState struct {
	Mode             string            `json:"mode,omitempty"`
	Approver         *string           `json:"approver,omitempty"`
	PendingApprovals []pendingApproval `json:"pending_approvals,omitempty"`
}

// Snapshot captures the worker's durable execution state. The mount set is
// deliberately absent: it lives in the declaration (params.mounts), and a
// second copy here would override a param edit on the next restore. State lives
// behind the worker's pendingMu (approvals), so this is safe to call from the
// durable goroutine while the event loop is running.
func (w *WorkspaceWorker) Snapshot() ([]byte, error) {
	w.mu.Lock()
	mode := modeName(w.mode)
	approver := w.approver
	w.mu.Unlock()
	state := workspaceState{
		Mode:             mode,
		Approver:         &approver,
		PendingApprovals: w.parkedApprovals(),
	}
	return json.Marshal(state)
}

// Restore rehydrates the worker from a Snapshot blob, re-applying the mode,
// the approver and the parked approvals. Mounts are configuration and are
// already on the backend from params; an older snapshot's "mounts" field is
// ignored here (the store migration moves it into the declaration first).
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
	if s.Approver != nil {
		w.mu.Lock()
		w.approver = *s.Approver
		w.mu.Unlock()
	}
	w.restoreParkedApprovals(s.PendingApprovals)
	log.Printf("[workspace %s] restore: mode %s, approver %q, %d pending approval(s)",
		w.ID(), modeName(w.mode), w.approverID(), len(s.PendingApprovals))
	return nil
}

// ── Event loop ──

func (w *WorkspaceWorker) watch(ctx context.Context, busCh <-chan event.Event) {
	for {
		select {
		case evt, ok := <-busCh:
			if !ok {
				return
			}
			w.process(ctx, evt)
		case <-ctx.Done():
			return
		}
	}
}

func (w *WorkspaceWorker) process(ctx context.Context, evt event.Event) {
	switch evt.Type {
	case event.TypeRequestCancel:
		callID := evt.RequestId
		log.Printf("[workspace %s] cancel requested for %s (best-effort)", w.ID(), callID)
	default:
		// approval.decision arrives here too: it is a registered extension (the
		// approving side of the protocol is a discoverable capability, so an
		// automated approver can call it like any other tool).
		if !w.DispatchExtension(evt) {
			log.Printf("[workspace %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}
