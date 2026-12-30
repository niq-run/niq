package worker

import (
	"context"
	"fmt"

	"github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// creationController owns the unified worker creation transaction: validate and
// resolve the declaration, seed its bus identity through the bus/identity
// module, write the manifest, activate it, and compensate on failure. It is the
// only logic that composes ManifestController, LifecycleController and the
// identity module for a create.
type creationController struct {
	*localState
	manifest  *manifestController
	lifecycle *lifecycleController
}

var _ coreworker.WorkerCreator = (*creationController)(nil)

// CreateWorker implements worker.WorkerCreator. A single per-worker id lock
// spans identity seeding, manifest write, activation and rollback so two
// creates for the same id cannot partially interleave.
func (c *creationController) CreateWorker(ctx context.Context, spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	if opts.Ephemeral {
		return c.createEphemeral(spec, opts)
	}
	resolved, err := c.manifest.resolveCreate(spec)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	placement := placementOfSpec(resolved)
	switch placement {
	case coreworker.PlacementManagedProcess:
		if c.supervisor == nil {
			return coreworker.WorkerInfo{}, fmt.Errorf("placement managed-process needs a bus: no process supervisor configured")
		}
	case coreworker.PlacementUnmanagedProcess:
		if c.bus == nil || c.signer == nil {
			return coreworker.WorkerInfo{}, fmt.Errorf("placement unmanaged-process needs a bus identity control plane")
		}
	}
	l := c.idLock(resolved.ID)
	l.Lock()
	defer l.Unlock()
	created, err := c.seedIdentity(resolved, placement, opts.Identity)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	info, err := c.manifest.createLocked(resolved)
	if err != nil {
		c.rollbackIdentity(resolved.ID, created)
		return coreworker.WorkerInfo{}, err
	}
	if _, err := c.lifecycle.ensureActiveLocked(ctx, resolved.ID, coreworker.WakeReason{Kind: coreworker.WakeControl, Note: "spawn"}); err != nil {
		// deleteLocked removes the declaration and its durable identity; the
		// instance manager/process supervisor rolls back any partial activation
		// inside its own create/start path.
		if derr := c.manifest.deleteLocked(resolved.ID); derr != nil {
			c.logf("[worker %s] rollback create %s: %v", c.projectID, resolved.ID, derr)
		}
		return coreworker.WorkerInfo{}, err
	}
	if got, ok, gerr := c.manifest.Get(resolved.ID); gerr == nil && ok {
		return got, nil
	}
	return info, nil
}

// seedIdentity asks the bus identity module to create the worker's first
// identity from the type/placement defaults overridden by the creation seed. An
// already-existing durable identity is a conflict for a create transaction.
func (c *creationController) seedIdentity(spec coreworker.WorkerManifest, placement coreworker.Placement, seed corebus.IdentitySeed) (bool, error) {
	if c.bus == nil {
		return false, fmt.Errorf("worker %s: no bus identity control plane", spec.ID)
	}
	defaults := c.defaultIdentitySeed(spec, placement)
	idt := corebus.Identity{
		WorkerID: spec.ID,
		Type:     spec.Type,
		Remote:   placement != coreworker.PlacementInProcess,
	}
	created, err := c.bus.SeedIdentity(idt, defaults, seed)
	if err != nil {
		return false, err
	}
	if !created {
		return false, fmt.Errorf("worker %s already exists", spec.ID)
	}
	return true, nil
}

func (c *creationController) defaultIdentitySeed(spec coreworker.WorkerManifest, placement coreworker.Placement) corebus.IdentitySeed {
	if placement == coreworker.PlacementInProcess {
		if seed, ok := c.types.DefaultIdentity(spec.Type); ok {
			return seed
		}
		return corebus.IdentitySeed{}
	}
	return process.DefaultIdentitySeed(spec.Type)
}

func (c *creationController) rollbackIdentity(id string, created bool) {
	if !created || c.bus == nil {
		return
	}
	if err := c.bus.Unregister(id); err != nil {
		c.logf("[worker %s] rollback identity %s: %v", c.projectID, id, err)
	}
}

// createEphemeral handles a session-scoped worker: no manifest and no durable
// identity are written; a temporary runtime identity and in-memory credential
// live until the connection / worker.gone cleanup.
func (c *creationController) createEphemeral(spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	if spec.ID == "" {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker requires an id")
	}
	placement := placementOfSpec(spec)
	if err := c.manifest.validateCreate(spec, placement); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := c.manifest.checkParamRefs(spec.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if spec.Placement != "" && spec.Placement != coreworker.PlacementUnmanagedProcess {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s must use unmanaged-process", spec.ID)
	}
	if c.signer == nil {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s: no token signer configured", spec.ID)
	}
	l := c.idLock(spec.ID)
	l.Lock()
	defer l.Unlock()
	if c.bus != nil {
		if _, ok := c.bus.Lookup(spec.ID); ok {
			return coreworker.WorkerInfo{}, fmt.Errorf("worker %s already exists", spec.ID)
		}
	}
	tok, err := c.signer.Mint(spec.ID, 0) // no expiry: lifetime is the connection
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	r, ok := c.bus.(interface {
		RememberEphemeral(workerID, credential string) error
	})
	if !ok {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s: bus identity controller cannot hold ephemeral credentials", spec.ID)
	}
	if err := r.RememberEphemeral(spec.ID, tok); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	idt := process.BuildRemoteIdentity(&process.IdentitySpec{
		ID:            spec.ID,
		Type:          spec.Type,
		Publish:       opts.Identity.PublishAllow,
		Subscriptions: opts.Identity.SubscribeAllow,
		AcceptFrom:    opts.Identity.AcceptFrom,
	})
	if err := process.RegisterTempIdentity(c.registry, idt); err != nil {
		if f, ok := c.bus.(interface{ ForgetEphemeral(string) }); ok {
			f.ForgetEphemeral(spec.ID)
		}
		return coreworker.WorkerInfo{}, err
	}
	c.ephemeralMu.Lock()
	c.ephemeral[spec.ID] = true
	c.ephemeralMu.Unlock()
	return coreworker.WorkerInfo{
		ID:        spec.ID,
		Type:      spec.Type,
		Placement: coreworker.PlacementUnmanagedProcess,
		State:     "running",
	}, nil
}
