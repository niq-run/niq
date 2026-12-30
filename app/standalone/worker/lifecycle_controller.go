package worker

import (
	"context"
	"fmt"
	"github.com/niq-run/niq/app/standalone/worker/process"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// suspend / resume are the placement switchboards shared by the exported
// lifecycle methods and by Archive, which must not re-take the id lock.
func (b *lifecycleController) suspend(id string) error {
	m, err := b.manifest(id)
	if err != nil {
		if b.manager != nil && b.manager.Has(id) {
			return b.manager.Suspend(id)
		}
		return err
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("worker %s: no process supervisor", id)
		}
		return b.supervisor.Stop(id)
	case coreworker.PlacementUnmanagedProcess:
		return nil // nothing local to stop
	default:
		if b.manager == nil || !b.manager.Has(id) {
			return nil // declared but not instantiated
		}
		return b.manager.Suspend(id)
	}
}

func (b *lifecycleController) resume(ctx context.Context, id string) error {
	m, err := b.manifest(id)
	if err != nil {
		return err
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("worker %s: no process supervisor", id)
		}
		credential, err := process.ProvisionManagedProcess(b.registry, b.signer, b.bus, identityFromManifest(*m))
		if err != nil {
			return err
		}
		return b.supervisor.Start(b.launchSpec(*m, credential))
	case coreworker.PlacementUnmanagedProcess:
		_, err := process.ProvisionUnmanagedProcess(b.bus, identityFromManifest(*m))
		return err
	default:
		if b.manager == nil {
			return fmt.Errorf("worker %s: no instance manager", id)
		}
		if b.manager.Has(id) {
			return b.manager.Resume(ctx, id)
		}
		_, err := b.manager.Create(ctx, SpawnConfig(*m))
		return err
	}
}

func (b *lifecycleController) EnsureActive(ctx context.Context, id string, _ coreworker.WakeReason) (coreworker.Activation, error) {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	b.ephemeralMu.Lock()
	eph := b.ephemeral[id]
	b.ephemeralMu.Unlock()
	if eph {
		return coreworker.Activation{WorkerID: id}, nil
	}
	if b.isBuiltin(id) && b.managerRunning(id) {
		return coreworker.Activation{WorkerID: id}, nil
	}
	m, err := b.manifest(id)
	if err != nil {
		return coreworker.Activation{}, err
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor != nil {
			if st, ok := b.supervisor.Get(id); ok && st.State == "running" {
				return coreworker.Activation{WorkerID: id}, nil
			}
		}
	case coreworker.PlacementInProcess:
		if b.managerRunning(id) {
			return coreworker.Activation{WorkerID: id}, nil
		}
	case coreworker.PlacementUnmanagedProcess:
		// Provisioning below re-ensures/reuses the durable remote identity.
	}
	if err := b.resume(ctx, id); err != nil {
		return coreworker.Activation{}, err
	}
	return coreworker.Activation{WorkerID: id}, nil
}

func (b *lifecycleController) managerRunning(id string) bool {
	if b.manager == nil {
		return false
	}
	for _, wi := range b.manager.List("") {
		if wi.ID == id {
			return wi.State == string(coreworker.StateRunning)
		}
	}
	return false
}

func (b *lifecycleController) Deactivate(_ context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	b.ephemeralMu.Lock()
	eph := b.ephemeral[id]
	b.ephemeralMu.Unlock()
	if eph {
		return nil
	}
	m, err := b.manifest(id)
	if err != nil {
		if b.manager != nil && b.manager.Has(id) {
			return b.manager.Suspend(id)
		}
		return nil
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor != nil {
			return b.supervisor.Stop(id)
		}
	case coreworker.PlacementUnmanagedProcess:
		return nil
	default:
		if b.manager != nil && b.manager.Has(id) {
			return b.manager.Suspend(id)
		}
	}
	return nil
}

func (b *lifecycleController) Checkpoint(_ context.Context, id string) error {
	if b.manager == nil {
		return fmt.Errorf("worker %s: no instance manager", id)
	}
	return b.manager.Checkpoint(id)
}

func (b *lifecycleController) Suspend(_ context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be suspended", id)
	}
	m, err := b.manifest(id)
	if err != nil {
		// A live worker without a manifest (transient state) still obeys its
		// owner.
		if b.manager != nil && b.manager.Has(id) {
			return b.manager.Suspend(id)
		}
		return err
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("worker %s: no process supervisor", id)
		}
		return b.supervisor.Stop(id)
	case coreworker.PlacementUnmanagedProcess:
		return fmt.Errorf("worker %s runs outside this host and cannot be suspended", id)
	default:
		return b.manager.Suspend(id)
	}
}

func (b *lifecycleController) Resume(ctx context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isBuiltin(id) {
		return fmt.Errorf("worker %s is a built-in worker and is managed by the assembly", id)
	}
	return b.resume(ctx, id)
}

func (b *lifecycleController) Restart(ctx context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be restarted", id)
	}
	m, err := b.manifest(id)
	if err != nil {
		return err
	}
	switch PlacementOf(*m) {
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("worker %s: no process supervisor", id)
		}
		if err := b.supervisor.Remove(id); err != nil {
			return err
		}
		credential, err := process.ProvisionManagedProcess(b.registry, b.signer, b.bus, identityFromManifest(*m))
		if err != nil {
			return err
		}
		return b.supervisor.Start(b.launchSpec(*m, credential))
	case coreworker.PlacementUnmanagedProcess:
		return fmt.Errorf("worker %s runs outside this host and cannot be restarted", id)
	default:
		return b.manager.Restart(ctx, SpawnConfig(*m))
	}
}

func (b *lifecycleController) Destroy(_ context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be destroyed", id)
	}
	b.ephemeralMu.Lock()
	eph := b.ephemeral[id]
	delete(b.ephemeral, id)
	b.ephemeralMu.Unlock()
	if b.manager != nil && b.manager.Has(id) {
		if err := b.manager.Destroy(id); err != nil {
			return err
		}
	} else if b.supervisor != nil {
		if err := b.supervisor.Destroy(id); err != nil {
			return err
		}
	}
	if b.engine != nil && b.engine.Channel(id) != nil {
		b.engine.Disconnect(id)
	}
	if !eph {
		b.logf("[worker %s] destroyed runtime %s", b.projectID, id)
	}
	return nil
}

// identityFromSpec lowers a spawn request into the provisioning input. The
// request's ACL is only a seed; provisioning never overwrites a stored grant.
func identityFromSpec(spec coreworker.WorkerSpec) process.IdentitySpec {
	return process.IdentitySpec{
		ID:            spec.ID,
		Type:          spec.Type,
		Subscriptions: spec.SubscribeAllow,
		Publish:       spec.PublishAllow,
		AcceptFrom:    spec.AcceptFrom,
	}
}

// identityFromManifest is the resume/restart input: no ACL (the durable record
// owns it), only identity.
func identityFromManifest(m Manifest) process.IdentitySpec {
	return process.IdentitySpec{ID: m.ID, Type: m.Type}
}

// launchSpec lowers a manifest into the supervisor's launch input. The
// credential is the freshly minted one (managed-process never persists it).
//
// Param values go through the assembly layer's secret provider: a `file:` /
// `env:` reference is expanded here, at the boundary where a declaration turns
// into a live process environment.
func (b *lifecycleController) launchSpec(m Manifest, credential string) process.Spec {
	env := make(map[string]string, len(m.Params))
	for k, v := range m.Params {
		if s, ok := v.(string); ok {
			env[k] = b.secrets.Resolve(s)
		}
	}
	return process.Spec{
		ID:         m.ID,
		Type:       m.Type,
		Command:    m.Command,
		Env:        env,
		Cwd:        m.Cwd,
		Credential: credential,
	}
}

// lifecycleController is the standalone LifecycleController implementation. It
// embeds the shared local state and owns placement-specific runtime lifecycle
// behavior directly (no forwarding facade).
type lifecycleController struct{ *localState }

var _ coreworker.LifecycleController = (*lifecycleController)(nil)
