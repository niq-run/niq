// Package lifecycle implements the distributed worker.LifecycleController
// adapter. It composes directory owner placement with worker-runtime calls:
// EnsureActive obtains a single owner lease, resolves the owner runtime's
// endpoint from the directory and asks that runtime to host the activation.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// ErrNotSupported marks lifecycle operations the distributed skeleton has not
// defined yet. Keeping them explicit avoids pretending a no-op satisfied the
// contract.
var ErrNotSupported = errors.New("distributed lifecycle: operation not supported")

// RuntimeClient is the runtime activation transport. The cluster HTTP client
// implements it; tests use a fake.
type RuntimeClient interface {
	Activate(ctx context.Context, endpoint, workerID string, spec coreworker.WorkerSpec, epoch uint64) (coreworker.Activation, error)
	Deactivate(ctx context.Context, endpoint, workerID string) error
}

// Config parameterizes the distributed lifecycle adapter.
//
// Spec resolves the worker's current manifest into a WorkerSpec. In a full
// deployment this is the Manifest service client; in the skeleton it can be
// any store adapter.
type Config struct {
	Directory coreworker.Directory
	Runtimes  RuntimeClient
	Spec      func(ctx context.Context, workerID string) (coreworker.WorkerSpec, bool, error)
	TTL       time.Duration
}

// Controller implements coreworker.LifecycleController over the distributed
// control plane.
type Controller struct {
	dir      coreworker.Directory
	runtimes RuntimeClient
	spec     func(ctx context.Context, workerID string) (coreworker.WorkerSpec, bool, error)
	ownerTTL time.Duration
}

var _ coreworker.LifecycleController = (*Controller)(nil)

// New creates the adapter.
func New(cfg Config) *Controller {
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	return &Controller{dir: cfg.Directory, runtimes: cfg.Runtimes, spec: cfg.Spec, ownerTTL: ttl}
}

// EnsureActive obtains (or reuses) the single owner lease for workerID, finds
// the owner runtime's endpoint, and asks that runtime to activate the worker.
func (c *Controller) EnsureActive(ctx context.Context, workerID string, _ coreworker.WakeReason) (coreworker.Activation, error) {
	if c.dir == nil || c.runtimes == nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: directory and runtime client are required")
	}
	if c.spec == nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: manifest resolver is required")
	}
	if workerID == "" {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: worker id is required")
	}
	spec, ok, err := c.spec(ctx, workerID)
	if err != nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: resolve manifest %s: %w", workerID, err)
	}
	if !ok {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: worker %s is not declared", workerID)
	}
	owner, err := c.dir.EnsureOwner(ctx, workerID, c.ownerTTL)
	if err != nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: ensure owner %s: %w", workerID, err)
	}
	rt, ok, err := c.dir.Runtime(ctx, owner.RuntimeID)
	if err != nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: runtime %s: %w", owner.RuntimeID, err)
	}
	if !ok {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: owner runtime %s is not registered", owner.RuntimeID)
	}
	if rt.Endpoint == "" {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: runtime %s has no endpoint", owner.RuntimeID)
	}
	if _, err := c.runtimes.Activate(ctx, rt.Endpoint, workerID, spec, owner.Epoch); err != nil {
		return coreworker.Activation{}, fmt.Errorf("distributed lifecycle: activate %s on %s: %w", workerID, owner.RuntimeID, err)
	}
	return coreworker.Activation{
		WorkerID:  workerID,
		RuntimeID: owner.RuntimeID,
		Endpoint:  rt.Endpoint,
		Epoch:     owner.Epoch,
	}, nil
}

// Deactivate asks the owner runtime to stop the worker and releases the owner
// lease. It is a no-op when the worker has no active owner.
func (c *Controller) Deactivate(ctx context.Context, workerID string) error {
	if c.dir == nil || c.runtimes == nil {
		return fmt.Errorf("distributed lifecycle: directory and runtime client are required")
	}
	owner, ok, err := c.dir.Lookup(ctx, workerID)
	if err != nil {
		return fmt.Errorf("distributed lifecycle: lookup owner %s: %w", workerID, err)
	}
	if !ok {
		return nil
	}
	rt, ok, err := c.dir.Runtime(ctx, owner.RuntimeID)
	if err != nil {
		return fmt.Errorf("distributed lifecycle: runtime %s: %w", owner.RuntimeID, err)
	}
	if ok && rt.Endpoint != "" {
		if err := c.runtimes.Deactivate(ctx, rt.Endpoint, workerID); err != nil {
			return fmt.Errorf("distributed lifecycle: deactivate %s on %s: %w", workerID, owner.RuntimeID, err)
		}
	}
	if err := c.dir.ReleaseOwner(ctx, workerID, owner.Epoch); err != nil {
		return fmt.Errorf("distributed lifecycle: release owner %s: %w", workerID, err)
	}
	return nil
}

// Suspend is not defined for the distributed skeleton yet. In-process
// snapshotting belongs to a future worker-runtime state API.
func (c *Controller) Suspend(context.Context, string) error { return ErrNotSupported }

// Resume wakes a sleeping worker through the same placement path as activation.
func (c *Controller) Resume(ctx context.Context, workerID string) error {
	_, err := c.EnsureActive(ctx, workerID, coreworker.WakeReason{Kind: coreworker.WakeResume, Note: "resume"})
	return err
}

// Restart releases the current activation then ensures it again from the
// current manifest.
func (c *Controller) Restart(ctx context.Context, workerID string) error {
	if err := c.Deactivate(ctx, workerID); err != nil {
		return err
	}
	_, err := c.EnsureActive(ctx, workerID, coreworker.WakeReason{Kind: coreworker.WakeControl, Note: "restart"})
	return err
}

// Checkpoint is not defined for the distributed skeleton yet.
func (c *Controller) Checkpoint(context.Context, string) error { return ErrNotSupported }

// Destroy tears down the runtime activation and releases ownership. Removing
// the declaration and bus identity are composed by the caller.
func (c *Controller) Destroy(ctx context.Context, workerID string) error {
	return c.Deactivate(ctx, workerID)
}
