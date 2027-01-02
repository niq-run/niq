// Package host provides the HostWorker — the bus-facing worker that owns other
// workers' lifecycles. It serves the generic worker.readme capability; the
// capability catalogue (worker.discover) is protocol-level in BaseWorker.
//
// HostWorker is deliberately thin: it handles the bus protocol (tool
// invocation events and replies) and composes the shared worker contracts:
// ManifestController for declarations and LifecycleController for runtime
// lifecycle. It holds no knowledge of how specific worker types are built,
// where manifests live, or how a third-party process is launched.
//
// Lifecycle operations are host's ONLY job. The fleet roster (who exists, with
// what tools) deliberately lives on the separate directory worker — a reason
// worker must not be led to think host can enumerate capabilities, nor that
// host's knowledge is limited to workers it spawned.
package host

import (
	"context"
	"fmt"
	"log"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Config holds the configuration for a HostWorker.
type Config struct {
	ID     string
	Events corebus.EventSender // data-plane client
	// Manifest and Lifecycle are the two shared control-plane contracts. Host
	// worker composes them for operations that span declaration + runtime
	// (spawn/destroy/archive); it does not depend on a mixed Backend.
	Manifest  worker.ManifestController
	Lifecycle worker.LifecycleController
	Creator   worker.WorkerCreator
	// Params is the manifest's construction params, read only for the optional
	// readme/readme_append guide customization.
	Params map[string]any
	// SpawnContracts maps worker type -> its spawn-parameter contract, injected by
	// the assembly. Used to document spawn.<type> and pre-validate spawn params.
	SpawnContracts map[string][]worker.SpawnParam
}

// HostWorker is a bus-facing worker that manages other worker lifecycles.
// It subscribes to its tool events and worker.discover, and exposes
// spawn/suspend/resume/restart/destroy/update/archive on the bus. Actual
// operations are delegated to the backend; the host adds only the bus protocol
// (validation, protected ids, reply shaping).
//
// There is deliberately no ACL tool: what a worker may publish or subscribe to
// is identity data, owned by the bus control plane and edited from the WebUI.
// The agent's world manages worker lifecycles, not permissions.
type HostWorker struct {
	baseworker.BaseWorker
	manifest       worker.ManifestController
	lifecycle      worker.LifecycleController
	creator        worker.WorkerCreator
	params         map[string]any
	spawnContracts map[string][]worker.SpawnParam
	started        bool
	cancel         context.CancelFunc
	mu             sync.Mutex
}

// New creates a HostWorker that delegates lifecycle operations to engine.
func New(cfg Config) *HostWorker {
	id := cfg.ID
	if id == "" {
		id = "host"
	}
	w := &HostWorker{
		BaseWorker:     baseworker.NewBaseWorker(id, cfg.Events),
		manifest:       cfg.Manifest,
		lifecycle:      cfg.Lifecycle,
		creator:        cfg.Creator,
		params:         cfg.Params,
		spawnContracts: cfg.SpawnContracts,
	}
	w.SetPresence(baseworker.Presence{
		Type:        "host",
		Description: "Worker lifecycle and declarations: spawn, suspend, resume, restart, destroy, update, archive.",
	})
	w.registerExtensions()
	w.registerSpawnContracts()
	w.registerReadme()
	w.registerNotes()
	return w
}

// Start subscribes to the bus and begins watching for tool calls.
func (w *HostWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.started {
		return fmt.Errorf("host: already started")
	}

	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancel = cancelFn

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		return err
	}
	go w.watch(runCtx, inbox)
	w.AnnounceReady()

	w.started = true
	log.Println("[host] started")

	return nil
}

// Stop shuts down the host worker.
func (w *HostWorker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.started {
		return nil
	}

	w.cancel()
	w.cancel = nil
	w.started = false
	log.Println("[host] stopped")

	return nil
}

// Snapshot has no host state to persist: lifecycle state lives in the controllers.
func (w *HostWorker) Snapshot() ([]byte, error) { return nil, nil }

// Restore is a no-op for the host; the controllers own recovered lifecycle state.
func (w *HostWorker) Restore([]byte) error { return nil }

// ── Event loop ──

func (w *HostWorker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, func(_ context.Context, evt event.Event) { w.process(evt) })
}

func (w *HostWorker) process(evt event.Event) {
	switch evt.Type {
	case event.TypeRequestCancel:
		callID := evt.RequestId
		log.Printf("[host %s] cancel requested for %s (best-effort)", w.ID(), callID)
	default:
		if !w.DispatchExtension(evt) {
			log.Printf("[host %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *HostWorker) Shutdown(context.Context) error { return w.Stop() }
