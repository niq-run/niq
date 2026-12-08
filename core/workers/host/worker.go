// Package host provides the HostWorker — the bus-facing worker that owns other
// workers' lifecycles. It serves the generic worker.readme capability; the
// capability catalogue (worker.discover) is protocol-level in BaseWorker.
//
// HostWorker is deliberately thin: it handles the bus protocol (tool
// invocation events and replies) and forwards lifecycle operations to a
// worker.Backend. It holds no knowledge of how specific worker types are
// built, where manifests live, or how a third-party process is launched — that
// is the backend the deployment form supplies.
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
	ID  string
	Bus corebus.WorkerSideChannel // data-plane client
	// Engine is the worker control plane: the full lifecycle + manifest surface.
	// It carries no ACL editing — identity writes belong to the bus control
	// plane, not to the bus event world.
	Engine worker.Backend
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
	engine         worker.Backend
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
		BaseWorker:     baseworker.NewBaseWorker(id, cfg.Bus),
		engine:         cfg.Engine,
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

	busCh, _ := w.Channel.Receive(runCtx)
	go w.watch(runCtx, busCh)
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

// Snapshot has no host state to persist: lifecycle state lives in the backend.
func (w *HostWorker) Snapshot() ([]byte, error) { return nil, nil }

// Restore is a no-op for the host; the backend owns recovered lifecycle state.
func (w *HostWorker) Restore([]byte) error { return nil }

// ── Event loop ──

func (w *HostWorker) watch(ctx context.Context, busCh <-chan event.Event) {
	for {
		select {
		case evt, ok := <-busCh:
			if !ok {
				return
			}
			w.process(evt)
		case <-ctx.Done():
			return
		}
	}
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
