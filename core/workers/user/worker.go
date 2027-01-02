// Package user provides the user worker: the bus identity the end user speaks
// as, whichever surface they are on (the WebUI, a terminal, a menubar notifier).
//
// It is an ordinary worker with two jobs: publishing the user's input on the bus
// (the surface does that through the embedded BaseWorker's Send/Request) and
// holding the unified elicitation inbox — parking what a peer asks a user to
// decide, fill in, or authorize, and answering with the user's response.
// Everything that faces a person sits outside, next to the surface that renders
// the inbox, and installs this worker as its bus handle.
package user

import (
	"context"
	"fmt"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Config describes the user worker.
type Config struct {
	// ID is the identity on the bus (default "user" in the assembly).
	ID string
	// Type is the presence label (e.g. "user").
	Type string
	// Description is the one-line presence text.
	Description string
	// Bus is the worker-side channel, provided by the assembly.
	Bus corebus.WorkerSideChannel
	// OnDurableChange is invoked when durable elicitations changed and must
	// survive a restart. Nil leaves signalling off.
	OnDurableChange func()
}

// Worker is the user worker: the unified elicitation inbox plus the bus
// participation every worker gets from baseworker.
type Worker struct {
	baseworker.BaseWorker
	elicitations *elicitationInbox
}

// New builds the worker. It does not touch the bus: Start does.
func New(cfg Config) *Worker {
	typ := cfg.Type
	if typ == "" {
		typ = "user"
	}
	desc := cfg.Description
	if desc == "" {
		desc = "Human interface worker: WebUI input, elicitations, and conversation."
	}
	w := &Worker{elicitations: newElicitationInbox()}
	w.BaseWorker = baseworker.NewBaseWorker(cfg.ID, cfg.Bus)
	w.SetPresence(baseworker.Presence{Type: typ, Description: desc})
	if cfg.OnDurableChange != nil {
		w.SetOnDurableChange(cfg.OnDurableChange)
	}
	// The user answers elicitations here: the worker declares the capability in
	// its watch contract and parks requests for the surface to render.
	w.registerElicitationExtensions()
	return w
}

// Start joins the bus and serves until Stop.
func (w *Worker) Start(ctx context.Context) error {
	return w.StartServing(ctx)
}

// Stop leaves the bus.
func (w *Worker) Stop() error {
	_ = w.StopServing()
	if w.Channel != nil {
		return w.Channel.Close()
	}
	return nil
}

// Snapshot captures what must survive a restart: durable elicitations (and
// their decided history). Ephemeral credential prompts are deliberately absent.
func (w *Worker) Snapshot() ([]byte, error) {
	return w.elicitations.snapshot()
}

// Restore rehydrates durable elicitations. Called after construction, before
// Start, so a request parked before restart is still answerable. Ephemeral
// prompts are never restored.
func (w *Worker) Restore(state []byte) error {
	if err := w.elicitations.restore(state); err != nil {
		return fmt.Errorf("user: restore elicitations: %w", err)
	}
	return nil
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *Worker) Shutdown(context.Context) error { return w.Stop() }
