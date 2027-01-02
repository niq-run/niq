package worker

import (
	"context"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// Worker is the contract for built-in Go workers running inside the
// lifecycle.Controller. External workers connect to the bus via UDS/WS and are
// not constrained by this interface.
type Worker interface {
	// ID returns the unique identifier of this Worker.
	ID() string

	// Start enters the Worker's idle loop, waiting for events.
	Start(ctx context.Context) error
}

// ManagedWorker extends Worker with Snapshot / Restore to support
// suspend-resume and crash recovery. Implementations serialize their
// full execution state and rehydrate it from a blob.
type ManagedWorker interface {
	Worker

	// Stop terminates the Worker and releases resources. It is kept for
	// callers that do not need a timeout-bounded graceful shutdown; lifecycle
	// transitions should call Shutdown(ctx) instead.
	Stop() error

	// Shutdown performs the activation's graceful shutdown: stop accepting
	// inbound, cancel and wait for tracked outbound work, drain accepted
	// deliveries, close the mailbox and release activation-local references.
	// It returns ctx.Err() or another error when the worker could not stop in
	// time; callers must not treat the worker as stopped in that case.
	Shutdown(ctx context.Context) error

	// Snapshot captures the worker's current execution state as an opaque blob.
	// The blob may be persisted and later passed to Restore to resume the
	// worker from the same state — enabling suspend / resume and recovery.
	Snapshot() ([]byte, error)

	// Restore rehydrates the worker from a blob previously returned by
	// Snapshot. Called after construction and before Start.
	Restore(state []byte) error
}

// WorkerState is the lifecycle state of a managed worker.
type WorkerState string

const (
	// StateRunning means the worker is started and listening on the bus.
	StateRunning WorkerState = "running"
	// StateSuspended means the worker's goroutine is stopped, its bus
	// connection is released, and it is not listening. It can be resumed
	// manually (or, later, by a configured wake event).
	StateSuspended WorkerState = "suspended"
)

// WorkerManifest is the complete declaration of a worker: construction
// identity, display metadata, runtime subscription, placement and launch
// fields. It is the single serializable model used for declarations and for
// rebuilding an instance; unlike SpawnSpec it contains no closures.
type WorkerManifest struct {
	// ID is the worker's unique identifier.
	ID string `json:"id"`
	// Type is the worker type label (reason, workspace, ...).
	Type string `json:"type"`
	// Params holds type-specific construction parameters.
	Params map[string]any `json:"params,omitempty"`

	// Placement defaults to PlacementInProcess when empty.
	Placement Placement `json:"placement,omitempty"`
	// Command is the argv of a managed-process worker (required for that
	// placement, rejected for the others).
	Command []string `json:"command,omitempty"`
	// Cwd is the child's working directory for a managed-process worker.
	Cwd string `json:"cwd,omitempty"`

	// Tags are slash-path hierarchy labels used to group the worker in the
	// WebUI's selector (e.g. "ops/backup"). Purely display metadata — not
	// handed to builders.
	Tags []string `json:"tags,omitempty"`
	// Description is a short human-readable purpose note for the worker.
	// Display metadata only, not a construction param.
	Description string `json:"description,omitempty"`
	// Label is the worker's display name: what the UI shows instead of the id.
	// Display metadata only — the id stays the identity on the bus.
	Label string `json:"label,omitempty"`

	// Subscribe is the worker's runtime subscription (its "attention"): the
	// event patterns its mailbox matches and wakes on. Empty means NO extra
	// narrowing: the effective subscription is the identity's SubscribeAllow.
	// Non-empty narrows it (effective = Subscribe ∩ SubscribeAllow). It is a
	// runtime preference, editable at runtime, NOT a bus ACL grant.
	Subscribe []event.EventPattern `json:"subscribe,omitempty"`
}

// SpawnSpec describes how to construct and connect a managed worker.
// It decouples the worker instance from its bus connection so a worker can
// be suspended (stop + disconnect) and later resumed (reconnect + start).
//
// Connect/Build are closures provided by the assembly layer; they are not
// persisted. Only Manifest is serialized — on restart the assembly
// re-materializes Connect/Build from Manifest.
type SpawnSpec struct {
	// Manifest is the single source of truth for the worker's identity (ID,
	// Type), declaration fields and construction params. It is persisted for
	// resumability.
	Manifest WorkerManifest

	// LazyRestore means the built worker loads its own persisted snapshot on
	// first use (through an assembly-injected callback) instead of receiving it
	// before Start. Recovery therefore neither loads nor replays the snapshot and
	// must not overwrite the persisted state before the worker has restored it.
	LazyRestore bool

	// Connect creates and connects a fresh direct-transport worker-side
	// channel. Legacy direct-connection seam; ignored when BuildRuntime is set.
	Connect func() (corebus.WorkerSideChannel, error)
	// Build constructs a worker instance bound to the given channel. Legacy
	// direct-connection seam; ignored when BuildRuntime is set.
	Build func(ch corebus.WorkerSideChannel) ManagedWorker
	// BuildRuntime constructs a worker already wired to the deployment's own
	// transport-neutral egress port and activation mailbox opener (for example
	// standalone's internal inbound dispatcher). When set, Connect/Build are not
	// called and the lifecycle entry has no transport channel to close.
	BuildRuntime func() ManagedWorker
}

// ID returns the worker's unique identifier.
func (s SpawnSpec) ID() string { return s.Manifest.ID }

// Type returns the worker type label.
func (s SpawnSpec) Type() string { return s.Manifest.Type }
