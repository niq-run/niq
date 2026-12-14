// Package user provides the user worker: the bus identity the end user speaks
// as, whichever surface they are on (the WebUI, a terminal, a menubar notifier).
//
// It is an ordinary worker with two jobs: publishing the user's input on the bus
// (the surface does that through the embedded BaseWorker's Send/Request) and
// serving approvals — parking what a peer asks a user to confirm, and answering
// with the user's decision. Everything that faces a person sits outside, next
// to the surface that renders it, and installs this worker as its bus handle.
package user

import (
	"context"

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
	// OnDurableChange is invoked when the approval inbox changed and must
	// survive a restart. Nil leaves signalling off.
	OnDurableChange func()
}

// Worker is the user worker: approvals plus the bus participation every worker
// gets from baseworker.
type Worker struct {
	baseworker.BaseWorker
}

// New builds the worker. It does not touch the bus: Start does.
func New(cfg Config) *Worker {
	typ := cfg.Type
	if typ == "" {
		typ = "user"
	}
	desc := cfg.Description
	if desc == "" {
		desc = "Human interface worker: WebUI input, approvals, and conversation."
	}
	w := &Worker{}
	w.BaseWorker = baseworker.NewBaseWorker(cfg.ID, cfg.Bus)
	w.SetPresence(baseworker.Presence{Type: typ, Description: desc})
	// The user answers approvals here: the worker declares the capability in
	// its watch contract and parks requests for the surface to render.
	w.EnableApprovals()
	if cfg.OnDurableChange != nil {
		w.SetOnDurableChange(cfg.OnDurableChange)
	}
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

// Snapshot captures what must survive a restart: the approval inbox.
func (w *Worker) Snapshot() ([]byte, error) {
	return w.SnapshotApprovals()
}

// Restore rehydrates the approval inbox. Called after construction, before
// Start, so a request parked before the restart is still answerable.
func (w *Worker) Restore(state []byte) error {
	return w.RestoreApprovals(state)
}
