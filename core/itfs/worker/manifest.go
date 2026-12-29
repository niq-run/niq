package worker

import (
	"context"

	"github.com/niq-run/niq/core/itfs/event"
)

// Placement is where a worker runs and who owns its lifecycle. It replaces the
// old managed / external / remote spelling, which conflated two questions:
// "does the host manage it" and "does it run in the host process". The first
// two placements below are both host-managed; only the last one is not.
type Placement string

const (
	// PlacementInProcess is a worker built by a type builder and running inside
	// the host process. The host owns the full lifecycle: create, suspend
	// (snapshot + stop), resume, restart and destroy.
	PlacementInProcess Placement = "in-process"

	// PlacementManagedProcess is a third-party OS process the host launches and
	// supervises: crash restart with backoff, start/stop/restart, group kill on
	// shutdown. Durability of what happens inside the process belongs to the
	// third party (it receives a persistent NIQ_STATE_DIR).
	PlacementManagedProcess Placement = "managed-process"

	// PlacementUnmanagedProcess is a third-party worker that starts itself and
	// dials the bus. The host only declares it and issues (or reuses) its bus
	// identity and credential; it launches and supervises nothing.
	PlacementUnmanagedProcess Placement = "unmanaged-process"
)

// WorkerSpec is the declaration input of ManifestController.Create: everything
// needed to declare a worker, in either placement. Config carries the identity,
// display metadata and type-specific construction params; the remaining fields
// are the launch spec of a managed-process worker (ignored otherwise).
//
// PublishAllow / SubscribeAllow are a SEED for the worker's bus identity, not
// part of its manifest: the bus control plane owns the durable grants, and an
// identity that already exists keeps them.
type WorkerSpec struct {
	WorkerConfig
	// Placement defaults to PlacementInProcess when empty.
	Placement Placement `json:"placement,omitempty"`
	// Command is the argv of a managed-process worker (required for that
	// placement, rejected for the others).
	Command []string `json:"command,omitempty"`
	// Cwd is the child's working directory for a managed-process worker.
	Cwd string `json:"cwd,omitempty"`
	// AcceptFrom is an inbound allowlist for this worker's identity: when set,
	// only those worker ids may directed-send to it. Empty means unrestricted.
	AcceptFrom []string `json:"accept_from,omitempty"`
	// Ephemeral makes an unmanaged worker's identity process-memory only: no
	// manifest, no durable identity; its credential is minted at create and the
	// identity is revoked when the connection closes. Used for session-scoped
	// workers that must not accumulate.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// WorkerPatch is a partial edit of the DECLARED half of a worker: what it is
// called, how it is built. Every field is optional; a nil pointer, nil slice or
// nil map means "leave unchanged".
//
// Params MERGES: only the given keys are written, and a nil value clears that
// key (JSON null). An empty map is therefore a no-op, not "clear everything" —
// send each key as nil to remove it. Merge is the safe default for a patch that
// names one field: omission must not delete the rest.
//
// ACL is deliberately absent. Publish/subscribe grants are bus identity data,
// owned by the bus control plane — editing them belongs to the bus, not to a
// worker's lifecycle backend.
type WorkerPatch struct {
	Label       *string        `json:"label,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Description *string        `json:"description,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
	// Subscribe replaces the worker's runtime subscription list when non-nil;
	// nil leaves it unchanged and a non-nil empty slice clears it (back to "no
	// extra narrowing"). This is runtime interest, not the bus ACL.
	Subscribe []event.EventPattern `json:"subscribe,omitempty"`
}

// WorkerInfo is the single read view of a worker: identity, where it runs, the
// state its owner reports, and the display metadata a UI renders. There is no
// second "declaration" view — a display layer reads the same record the
// lifecycle returns.
type WorkerInfo struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Placement Placement `json:"placement"`
	// State is "running", "suspended" or "stopped" (declared, not instantiated).
	State string `json:"state"`
	// Archived reports which set the worker belongs to. The ACTIVE views return
	// false; List(true) returns the archived set with true.
	Archived bool `json:"archived,omitempty"`
	// Builtin marks an assembly-injected worker with no declaration. Its id,
	// type, grants and construction are owned by the binary, so the read-only
	// roster shows it but lifecycle edits do not apply.
	Builtin bool `json:"builtin,omitempty"`
	// Protected marks an id whose lifecycle is owned by the assembly: it may
	// not be suspended, restarted, archived, edited or destroyed.
	Protected   bool           `json:"protected,omitempty"`
	Label       string         `json:"label,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Description string         `json:"description,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
	// Subscribe is the worker's runtime subscription (empty = no extra
	// narrowing; see WorkerConfig.Subscribe).
	Subscribe []event.EventPattern `json:"subscribe,omitempty"`
}

// ManifestController is the declaration/metadata control plane: it owns what a
// worker is, not whether/how it is running. It carries no lifecycle execution,
// placement routing, process supervision or bus ACL editing.
type ManifestController interface {
	// Get returns one active worker. An archived worker reports ok=false.
	Get(id string) (WorkerInfo, bool, error)
	// List returns the manifests of one set. archived=false is the active set,
	// archived=true the archived set.
	List(archived bool) []WorkerInfo
	// Create records a new declaration. It does not start an instance; callers
	// compose activation through LifecycleController.EnsureActive.
	Create(ctx context.Context, spec WorkerSpec) (WorkerInfo, error)
	// Update applies a partial edit to the declared half.
	Update(ctx context.Context, id string, patch WorkerPatch) (WorkerInfo, error)
	// Archive moves a worker in or out of the archived set. The caller stops a
	// live worker through LifecycleController before archiving it.
	Archive(ctx context.Context, id string, archived bool) error
	// Delete removes the declaration. It does not stop runtime instances or
	// unregister bus identities; callers compose those through
	// LifecycleController.Destroy and IdentityController.Unregister.
	Delete(ctx context.Context, id string) error
	// Protected reports whether id may never be suspended, restarted, archived,
	// edited or destroyed (the host itself, the WebUI's interface worker,
	// whatever the assembly marks essential).
	Protected(id string) bool
}
