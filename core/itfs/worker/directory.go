package worker

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNoRuntime reports that no live runtime is registered for placement.
	ErrNoRuntime = errors.New("directory: no runtime available")
	// ErrNoOwner reports that the worker has no active owner lease.
	ErrNoOwner = errors.New("directory: worker has no owner")
	// ErrEpochMismatch reports that an owner mutation named a stale epoch.
	ErrEpochMismatch = errors.New("directory: owner epoch mismatch")
)

// Owner is the active ownership lease of a worker: which runtime holds its
// activation lease. It exists only while the worker is active; sleeping and
// archived workers have no Owner. Runtime address and placement metadata live
// in RuntimeInfo, not here — Endpoint is resolved by Directory.Runtime.
type Owner struct {
	WorkerID  string    `json:"worker_id"`
	RuntimeID string    `json:"runtime_id"`
	Epoch     uint64    `json:"epoch"`
	ExpiresAt time.Time `json:"expires_at"`
}

// RuntimeInfo is one worker-runtime's registration in the directory.
type RuntimeInfo struct {
	RuntimeID string            `json:"runtime_id"`
	Endpoint  string            `json:"endpoint"`
	Labels    map[string]string `json:"labels,omitempty"`
	Capacity  int               `json:"capacity,omitempty"`
	LastSeen  time.Time         `json:"last_seen,omitempty"`
}

// Directory is the worker-directory contract: active location lookup, owner
// lease arbitration (single activation) and runtime membership/placement. It
// is the distributed counterpart of standalone's in-process lock + map.
type Directory interface {
	// Lookup returns the current active owner, if any and if its lease is valid.
	Lookup(ctx context.Context, workerID string) (Owner, bool, error)
	// Runtime returns the registered runtime info for runtimeID. RuntimeInfo is
	// the single source of truth for Endpoint; Owner carries only RuntimeID.
	Runtime(ctx context.Context, runtimeID string) (RuntimeInfo, bool, error)

	// EnsureOwner guarantees there is exactly one valid owner for workerID. If
	// none exists, the directory selects a runtime (placement policy), writes
	// the owner entry with a new epoch, and returns it; if a valid owner already
	// exists, it returns that owner. Concurrent calls yield a single winner.
	EnsureOwner(ctx context.Context, workerID string, ttl time.Duration) (Owner, error)
	// RenewOwner extends the lease only if epoch still matches the recorded owner.
	RenewOwner(ctx context.Context, workerID string, epoch uint64, ttl time.Duration) error
	// ReleaseOwner deletes the owner entry only if epoch still matches.
	ReleaseOwner(ctx context.Context, workerID string, epoch uint64) error

	// RegisterRuntime records/refreshes a worker-runtime pod and its endpoint.
	RegisterRuntime(ctx context.Context, info RuntimeInfo) error
	// HeartbeatRuntime refreshes liveness (and optionally capacity) of a runtime.
	HeartbeatRuntime(ctx context.Context, runtimeID string, capacity int) error
	// Runtimes lists currently live runtimes (for placement / ops).
	Runtimes(ctx context.Context) ([]RuntimeInfo, error)
}
