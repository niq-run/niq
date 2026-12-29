package worker

import (
	"context"

	"github.com/niq-run/niq/core/itfs/event"
)

// WakeKind names why an activation is being requested. There is deliberately
// no timer kind: a timer is an ordinary worker whose event wakes the target the
// same way as any other directed or subscribed event.

type WakeKind string

const (
	// WakeEventDirected is a directed event addressed to this worker.
	WakeEventDirected WakeKind = "event.directed"
	// WakeEventSubscribed is a broadcast event matching a sleeping worker's
	// effective subscription (Subscribe ∩ SubscribeAllow).
	WakeEventSubscribed WakeKind = "event.subscribed"
	// WakeResume is an explicit resume/control request for a declared worker.
	WakeResume WakeKind = "resume"
	// WakeRestore is startup/recovery of a declared active worker.
	WakeRestore WakeKind = "restore"
	// WakeControl is a control-plane request (reaper recovery, deploy, etc.).
	WakeControl WakeKind = "control"
)

// WakeReason describes a trigger passed to LifecycleController.EnsureActive.
type WakeReason struct {
	Kind WakeKind `json:"kind"`
	// Event is the triggering event when an event caused the wake; it may be
	// delivered as the first item in the new mailbox (best effort).
	Event *event.Event `json:"event,omitempty"`
	// Note is free-form diagnostic context (e.g. "reaper", "resume").
	Note string `json:"note,omitempty"`
}

// Activation identifies the activation that EnsureActive produced or found.
// In standalone RuntimeID/Endpoint are local/empty; in distributed they name
// the worker-runtime pod and its dialable internal endpoint.
type Activation struct {
	WorkerID  string `json:"worker_id"`
	RuntimeID string `json:"runtime_id,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	Epoch     uint64 `json:"epoch,omitempty"`
}

// LifecycleController is the runtime-side lifecycle control plane for one
// worker. It replaces the old Activator and covers the complete local lifecycle
// surface; implementations are deployment-specific (standalone in-process,
// or worker-runtime + directory).
type LifecycleController interface {
	// EnsureActive makes the worker active if it is not already. It is
	// idempotent for the same worker and safe to call from concurrent triggers.
	// In distributed form the implementation composes directory placement and
	// worker-runtime execution. An archived worker is refused.
	EnsureActive(ctx context.Context, workerID string, reason WakeReason) (Activation, error)
	// Deactivate stops the running instance while keeping the declaration, so
	// the worker can be woken again. It is a no-op when inactive.
	Deactivate(ctx context.Context, workerID string) error
	// Suspend snapshots and stops a running worker, waiting for Resume.
	Suspend(ctx context.Context, workerID string) error
	// Resume restores a suspended declared worker from its persisted state.
	Resume(ctx context.Context, workerID string) error
	// Restart restarts the worker instance while preserving its persisted state.
	Restart(ctx context.Context, workerID string) error
	// Checkpoint persists the worker's current runtime state.
	Checkpoint(ctx context.Context, workerID string) error
	// Destroy tears down the runtime instance and its runtime state. It does
	// not delete the declaration or unregister the bus identity.
	Destroy(ctx context.Context, workerID string) error
}

// WakeResolver finds sleeping workers whose effective subscription matches a
// broadcast event. Directed events target a worker directly and do not need
// this interface.
//
// Subscribe comes from the worker config (manifest); SubscribeAllow must be
// obtained from IdentityController, never read from a private ACL copy. Implementations
// may cache the computed match set, but the effective subscription is
// Subscribe ∩ SubscribeAllow and archived workers are excluded.
type WakeResolver interface {
	MatchSubscribed(ctx context.Context, evt event.Event) (workerIDs []string, err error)
}
