// ControlPlane is the complete worker control plane for the standalone
// deployment form: it owns every worker's lifecycle, its manifest, and the
// state of the app-hosted interface worker, and it exposes stable exits for the
// host worker and the WebUI.
//
// It is self-closed. The assembly injects storage providers once; from then on
// recovery reads the manifest store itself, shutdown is an explicit Stop, and
// nothing outside decides which workers exist.
package worker

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/app/standalone/worker/builtin/workers"
	"github.com/niq-run/niq/app/standalone/worker/directoryregistry"
	"github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/runtime/lifecycle"
)

// Config is everything the control plane needs from the deployment form. Every
// storage boundary is an interface the project implements; every mechanism
// (instance manager, process supervisor) is a library this package assembles.
type Config struct {
	ProjectID   string
	Manifests   ManifestStore
	StateStore  lifecycle.WorkerStore
	Registry    eventbus.IdentityTable
	Directory   *directoryregistry.Registry
	Bus         corebus.IdentityController
	Credentials WorkerCredentialManager
	Router      *eventbus.Router
	Supervisor  *process.Supervisor
	// Protect lists ids that may never be suspended, restarted, archived or
	// destroyed (the host, the WebUI's interface worker).
	Protect []string
	Logf    func(string, ...any)
	// Secrets resolves credential references when a managed process's params
	// become its environment. Optional: nil means the default env/file provider.
	Secrets credentials.Resolver
}

// ControlPlane owns the worker subsystem for one project.
type ControlPlane struct {
	local        *localState
	manifestCtl  *manifestController
	lifecycleCtl *lifecycleController
	manager      *lifecycle.Controller
	types        *builtin.Registry
	manifests    ManifestStore
	state        lifecycle.WorkerStore
	supervisor   *process.Supervisor
	protect      []string
	logf         func(string, ...any)

	// Direct builtins are injected by the assembly rather than declared in a
	// manifest. The manager's builder resolves them by id before asking the
	// declarative type registry; the local state mirrors the descriptors into the
	// read-only roster.
	builtinMu   sync.RWMutex
	builtins    []builtin.Direct
	builtinByID map[string]builtin.Direct
}

var _ coreworker.WorkerCreator = (*ControlPlane)(nil)

// New wires a control plane. It installs the manager's spawn hook: a worker
// created at runtime records its manifest from the config the builder actually
// produced, which is what makes a runtime spawn survive a restart.
func New(cfg Config) *ControlPlane {
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	types := builtin.NewRegistry()
	cp := &ControlPlane{
		manifests:   cfg.Manifests,
		state:       cfg.StateStore,
		supervisor:  cfg.Supervisor,
		protect:     cfg.Protect,
		logf:        logf,
		types:       types,
		builtinByID: map[string]builtin.Direct{},
	}
	manager := lifecycle.New(lifecycle.Config{Store: cfg.StateStore, Build: cp.build})
	cp.manager = manager
	cp.local = newLocalState(localConfig{
		ProjectID:   cfg.ProjectID,
		Manager:     manager,
		Types:       types,
		Manifests:   cfg.Manifests,
		Supervisor:  cfg.Supervisor,
		Registry:    cfg.Registry,
		Directory:   cfg.Directory,
		Credentials: cfg.Credentials,
		Bus:         cfg.Bus,
		Router:      cfg.Router,
		Logf:        logf,
		Secrets:     cfg.Secrets,
	})
	cp.manifestCtl = &manifestController{localState: cp.local}
	cp.lifecycleCtl = &lifecycleController{localState: cp.local}
	manager.SetSpawnHook(func(conf coreworker.WorkerManifest) error {
		m := cp.local.manifestFromSpec(conf)
		if _, ok, err := cp.manifests.Get(m.ID); err != nil || ok {
			return err
		}
		return cp.manifests.Add(&m)
	})
	return cp
}

// build resolves direct builtins by id before falling through to the
// declarative type registry. Direct specs are fixed at registration and never
// written to a manifest; the manager's spawn hook is only reached by Create,
// not recovery.
func (c *ControlPlane) build(cfg coreworker.WorkerManifest) (coreworker.SpawnSpec, error) {
	c.builtinMu.RLock()
	d, ok := c.builtinByID[cfg.ID]
	c.builtinMu.RUnlock()
	if ok && cfg.Type == d.Type {
		spec := d.Spec
		spec.Manifest = cfg
		return spec, nil
	}
	return c.types.Build(cfg)
}

// RegisterBuiltins installs the assembly-injected infrastructure workers.
// Registration happens before Recover: ids, types and descriptors are
// code-owned, must not collide with a project declaration, and appear in the
// read-only roster as builtin+protected entries.
func (c *ControlPlane) RegisterBuiltins(specs []builtin.Direct) error {
	activeArchived := map[string]bool{}
	archived, err := c.manifests.List(true)
	if err != nil {
		return fmt.Errorf("builtins: list archived manifests: %w", err)
	}
	for _, m := range archived {
		activeArchived[m.ID] = true
	}
	active, err := c.manifests.List(false)
	if err != nil {
		return fmt.Errorf("builtins: list manifests: %w", err)
	}
	existingManifest := map[string]bool{}
	for _, m := range active {
		existingManifest[m.ID] = true
	}
	c.builtinMu.Lock()
	defer c.builtinMu.Unlock()
	seen := make(map[string]bool, len(specs))
	for _, d := range specs {
		if d.ID == "" || d.Type == "" {
			return fmt.Errorf("builtin: id and type are required")
		}
		if d.Spec.Manifest.ID != d.ID || d.Spec.Manifest.Type != d.Type {
			return fmt.Errorf("builtin %s: spec config is %s/%s, want %s/%s", d.ID, d.Spec.Manifest.ID, d.Spec.Manifest.Type, d.ID, d.Type)
		}
		if d.Spec.BuildRuntime == nil && (d.Spec.Connect == nil || d.Spec.Build == nil) {
			return fmt.Errorf("builtin %s: spec needs BuildRuntime or Connect+Build", d.ID)
		}
		if seen[d.ID] {
			return fmt.Errorf("builtin %s declared twice", d.ID)
		}
		if _, dup := c.builtinByID[d.ID]; dup {
			return fmt.Errorf("builtin %s already registered", d.ID)
		}
		if existingManifest[d.ID] {
			return fmt.Errorf("builtin %s collides with an active worker declaration", d.ID)
		}
		if activeArchived[d.ID] {
			return fmt.Errorf("builtin %s collides with an archived worker declaration", d.ID)
		}
		seen[d.ID] = true
	}
	for _, d := range specs {
		c.builtins = append(c.builtins, d)
		c.builtinByID[d.ID] = d
		cfg := d.Spec.Manifest
		c.local.addBuiltin(coreworker.WorkerInfo{
			ID:          d.ID,
			Type:        d.Type,
			Placement:   coreworker.PlacementInProcess,
			Builtin:     true,
			Protected:   d.Protected,
			Label:       cfg.Label,
			Tags:        append([]string(nil), cfg.Tags...),
			Description: cfg.Description,
		}, false)
	}
	return nil
}

// RegisterHostedBuiltin adds an app-hosted worker (the credential broker or
// the WebUI's user worker) to the read-only builtin roster. Its lifecycle is
// joined by the assembly rather than driven through the instance manager, so
// the local state only records it as protected metadata.
func (c *ControlPlane) RegisterHostedBuiltin(id, typ, description string) error {
	if id == "" || typ == "" {
		return fmt.Errorf("hosted builtin: id and type are required")
	}
	c.builtinMu.Lock()
	defer c.builtinMu.Unlock()
	if _, dup := c.builtinByID[id]; dup {
		return fmt.Errorf("builtin %s already registered", id)
	}
	if m, ok, err := c.manifests.Get(id); err != nil {
		return err
	} else if ok && m != nil {
		return fmt.Errorf("builtin %s collides with an active worker declaration", id)
	}
	if archived, err := c.manifests.List(true); err != nil {
		return err
	} else {
		for _, m := range archived {
			if m.ID == id {
				return fmt.Errorf("builtin %s collides with an archived worker declaration", id)
			}
		}
	}
	c.local.addBuiltin(coreworker.WorkerInfo{
		ID:          id,
		Type:        typ,
		Placement:   coreworker.PlacementInProcess,
		Builtin:     true,
		Protected:   true,
		Description: description,
	}, true)
	return nil
}

func (c *ControlPlane) directBuiltins() []builtin.Direct {
	c.builtinMu.RLock()
	defer c.builtinMu.RUnlock()
	return append([]builtin.Direct(nil), c.builtins...)
}

// TypeSpecs returns one built-in worker type's spawn-parameter contract.
func (c *ControlPlane) TypeSpecs(typ string) ([]builtin.ParamSpec, bool) {
	return c.types.Specs(typ)
}

// TypeNames lists every registered built-in type.
func (c *ControlPlane) TypeNames() []string { return c.types.Types() }

// RegisterBuilders registers one builder per known worker type.
func (c *ControlPlane) RegisterBuilders(ctx builtin.BuildContext) { workers.Register(ctx, c.types) }

// RegisterBuilder registers a single type. It is the seam tests and
// out-of-tree worker types use; the built-in set goes through RegisterBuilders.
func (c *ControlPlane) RegisterBuilder(typ string, b lifecycle.Builder, check func(map[string]any) error) {
	c.types.RegisterBuilder(typ, b, check)
}

// Types returns the registered worker type labels, sorted.
func (c *ControlPlane) Types() []string { return c.types.Types() }

// Manager exposes the instance manager to the assembly: builders use it to
// checkpoint a worker whose durable state changed at runtime.
func (c *ControlPlane) Manager() *lifecycle.Controller { return c.manager }

// ManifestController is the declaration exit the host worker and display layer
// consume.
func (c *ControlPlane) ManifestController() coreworker.ManifestController { return c.manifestCtl }

// Manifest is kept as the concise display-layer spelling.
func (c *ControlPlane) Manifest() coreworker.ManifestController { return c.manifestCtl }

// ConfigPatcher returns the per-worker self-service declaration writer backed
// by this deployment's ManifestController.
func (c *ControlPlane) ConfigPatcher(workerID string) coreworker.ConfigPatcher {
	return builtin.NewConfigPatcher(c.manifestCtl, workerID)
}

// LifecycleController is the runtime lifecycle exit the host worker drives.
func (c *ControlPlane) LifecycleController() coreworker.LifecycleController { return c.lifecycleCtl }

// Creator is the unified creation exit: it composes declaration, identity,
// activation and rollback in one transaction.
func (c *ControlPlane) Creator() coreworker.WorkerCreator { return c }

// Recover restores the whole active manifest set. In-process workers are
// recovered first (through the instance manager and their persisted snapshots),
// then process workers are resumed, so the bus-facing workers exist before a
// child connects.
func (c *ControlPlane) Recover(ctx context.Context) error {
	direct := c.directBuiltins()
	protect := append([]string(nil), c.protect...)
	for _, d := range direct {
		// Direct builtins own their grants in code: refresh them on every
		// start, before any channel connects. There is no stored ACL to edit.
		if err := builtin.RefreshIdentity(c.local.bus, d.Identity()); err != nil {
			return fmt.Errorf("recover: builtin %s identity: %w", d.ID, err)
		}
		if d.Protected {
			protect = append(protect, d.ID)
		}
	}
	c.local.markProtected(protect)

	manifests, err := c.manifests.List(false)
	if err != nil {
		return fmt.Errorf("recover: list manifests: %w", err)
	}
	for _, m := range manifests {
		c.local.syncDirectoryProfile(coreworker.WorkerInfo{ID: m.ID, Type: m.Type, Description: m.Description})
	}
	inProc := make([]coreworker.WorkerManifest, 0, len(direct)+len(manifests))
	// Direct infrastructure starts first so the declarative workers can call
	// host/directory/timer/program during their own start.
	for _, d := range direct {
		inProc = append(inProc, d.Spec.Manifest)
	}
	for _, m := range manifests {
		if PlacementOf(*m) == coreworker.PlacementInProcess {
			if c.local.bus != nil {
				defaults, _ := c.types.DefaultIdentity(m.Type)
				if _, err := c.local.bus.SeedIdentity(corebus.Identity{WorkerID: m.ID, Type: m.Type}, defaults, corebus.IdentitySeed{}); err != nil {
					return fmt.Errorf("recover: seed identity %s: %w", m.ID, err)
				}
			}
			inProc = append(inProc, *m)
		}
	}
	if err := c.manager.RecoverAll(ctx, inProc, protect); err != nil {
		return err
	}
	// Core builtins are required and always run. A legacy persisted "suspended"
	// state is healed here instead of leaving infrastructure offline.
	for _, d := range direct {
		if !c.manager.Has(d.ID) {
			return fmt.Errorf("recover: required builtin %s failed to start", d.ID)
		}
		if c.managerState(d.ID) == string(coreworker.StateSuspended) {
			if err := c.manager.Resume(ctx, d.ID); err != nil {
				return fmt.Errorf("recover: resume builtin %s: %w", d.ID, err)
			}
		}
	}
	for _, m := range manifests {
		if PlacementOf(*m) == coreworker.PlacementInProcess {
			continue
		}
		if PlacementOf(*m) == coreworker.PlacementManagedProcess && len(m.Command) == 0 {
			c.logf("[worker %s] managed-process %s: empty command, skipping", c.local.projectID, m.ID)
			continue
		}
		if err := c.lifecycleCtl.Resume(ctx, m.ID); err != nil {
			c.logf("[worker %s] resume %s: %v", c.local.projectID, m.ID, err)
		}
	}
	return nil
}

func (c *ControlPlane) managerState(id string) string {
	for _, wi := range c.manager.List("") {
		if wi.ID == id {
			return wi.State
		}
	}
	return ""
}

// Stop releases everything the control plane owns: snapshot live workers while
// they are still alive, stop the in-process ones, then reap third-party
// processes. It never blocks waiting for a signal — process liveness belongs to
// the assembly.
func (c *ControlPlane) Stop(context.Context) error {
	c.manager.SnapshotAll()
	c.manager.StopAll()
	if c.supervisor != nil {
		c.supervisor.Shutdown()
	}
	return nil
}

// SaveState persists an app-hosted worker's snapshot (the WebUI's approval
// inbox goes through here). An empty snapshot is a no-op, not a state write.
func (c *ControlPlane) SaveState(id string, snapshot []byte) error {
	if c.state == nil || len(snapshot) == 0 {
		return nil
	}
	return c.state.SaveState(id, coreworker.StateRunning, snapshot)
}

// stateLoader is the point-read extension to lifecycle.WorkerStore: a store
// can serve one worker's persisted record without scanning every worker's
// file. It is optional so any store implementing only WorkerStore still works.
type stateLoader interface {
	LoadState(id string) (lifecycle.StateRecord, bool, error)
}

// State returns the persisted snapshot for an app-hosted worker. A store that
// supports point reads serves only that worker's file; otherwise fall back to
// the whole-store scan.
func (c *ControlPlane) State(id string) ([]byte, bool, error) {
	if c.state == nil {
		return nil, false, nil
	}
	if loader, ok := c.state.(stateLoader); ok {
		rec, ok, err := loader.LoadState(id)
		if err != nil {
			return nil, false, fmt.Errorf("load state: %w", err)
		}
		if !ok || len(rec.Snapshot) == 0 {
			return nil, false, nil
		}
		return rec.Snapshot, true, nil
	}
	recs, err := c.state.LoadAll()
	if err != nil {
		return nil, false, fmt.Errorf("load state: %w", err)
	}
	for _, rec := range recs {
		if rec.ID == id && len(rec.Snapshot) > 0 {
			return rec.Snapshot, true, nil
		}
	}
	return nil, false, nil
}

// CheckDeliverable reports whether an inactive worker may accept queued mail and
// be woken by the WorkerGateway. Internal in-process workers and builtins are
// wakeable; archived, unknown and external legacy workers are not.
func (c *ControlPlane) CheckDeliverable(id string) error {
	if id == "" {
		return fmt.Errorf("worker id is required")
	}
	b := c.local
	b.ephemeralMu.Lock()
	eph := b.ephemeral[id]
	b.ephemeralMu.Unlock()
	if eph {
		return fmt.Errorf("worker %s is not an in-process worker", id)
	}
	if b.isArchived(id) {
		return fmt.Errorf("worker %s is archived", id)
	}
	if _, ok := b.builtin(id); ok {
		return nil
	}
	m, err := b.manifest(id)
	if err != nil {
		return err
	}
	if PlacementOf(*m) != coreworker.PlacementInProcess {
		return fmt.Errorf("worker %s is not an in-process worker", id)
	}
	return nil
}

// CreateWorker implements worker.WorkerCreator. A single per-worker id lock
// spans identity seeding, manifest write, activation and rollback so two
// creates for the same id cannot partially interleave.
func (c *ControlPlane) CreateWorker(ctx context.Context, spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	if opts.Ephemeral {
		return c.createEphemeral(spec, opts)
	}
	resolved, err := c.manifestCtl.resolveCreate(spec)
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
		if c.local.bus == nil {
			return coreworker.WorkerInfo{}, fmt.Errorf("placement unmanaged-process needs a bus identity control plane")
		}
	}
	l := c.local.idLock(resolved.ID)
	l.Lock()
	defer l.Unlock()
	created, err := c.seedIdentity(resolved, placement, opts.Identity)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	info, err := c.manifestCtl.createLocked(resolved)
	if err != nil {
		c.rollbackIdentity(resolved.ID, created)
		return coreworker.WorkerInfo{}, err
	}
	if _, err := c.lifecycleCtl.ensureActiveLocked(ctx, resolved.ID, coreworker.WakeReason{Kind: coreworker.WakeControl, Note: "spawn"}); err != nil {
		// deleteLocked removes the declaration and its durable identity; the
		// instance manager/process supervisor rolls back any partial activation
		// inside its own create/start path.
		if derr := c.manifestCtl.deleteLocked(resolved.ID); derr != nil {
			c.logf("[worker %s] rollback create %s: %v", c.local.projectID, resolved.ID, derr)
		}
		return coreworker.WorkerInfo{}, err
	}
	if got, ok, gerr := c.manifestCtl.Get(resolved.ID); gerr == nil && ok {
		return got, nil
	}
	return info, nil
}

// seedIdentity asks the bus identity module to create the worker's first
// identity from the type/placement defaults overridden by the creation seed. An
// already-existing durable identity is a conflict for a create transaction.
func (c *ControlPlane) seedIdentity(spec coreworker.WorkerManifest, placement coreworker.Placement, seed corebus.IdentitySeed) (bool, error) {
	if c.local.bus == nil {
		return false, fmt.Errorf("worker %s: no bus identity control plane", spec.ID)
	}
	defaults := c.defaultIdentitySeed(spec, placement)
	idt := corebus.Identity{
		WorkerID: spec.ID,
		Type:     spec.Type,
		Remote:   placement != coreworker.PlacementInProcess,
	}
	created, err := c.local.bus.SeedIdentity(idt, defaults, seed)
	if err != nil {
		return false, err
	}
	if !created {
		return false, fmt.Errorf("worker %s already exists", spec.ID)
	}
	return true, nil
}

func (c *ControlPlane) defaultIdentitySeed(spec coreworker.WorkerManifest, placement coreworker.Placement) corebus.IdentitySeed {
	if placement == coreworker.PlacementInProcess {
		if seed, ok := c.types.DefaultIdentity(spec.Type); ok {
			return seed
		}
		return corebus.IdentitySeed{}
	}
	return process.DefaultIdentitySeed(spec.Type)
}

func (c *ControlPlane) rollbackIdentity(id string, created bool) {
	if !created || c.local.bus == nil {
		return
	}
	if err := c.local.bus.Unregister(id); err != nil {
		c.logf("[worker %s] rollback identity %s: %v", c.local.projectID, id, err)
	}
}

// createEphemeral handles a session-scoped worker: no manifest and no durable
// identity are written; a temporary runtime identity lives until the
// connection / worker.gone cleanup. Its credential is issued by the gateway.

func (c *ControlPlane) createEphemeral(spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	if spec.ID == "" {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker requires an id")
	}
	placement := placementOfSpec(spec)
	if err := c.manifestCtl.validateCreate(spec, placement); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := c.manifestCtl.checkParamRefs(spec.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if spec.Placement != "" && spec.Placement != coreworker.PlacementUnmanagedProcess {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s must use unmanaged-process", spec.ID)
	}
	l := c.local.idLock(spec.ID)
	l.Lock()
	defer l.Unlock()
	if c.local.bus != nil {
		if _, ok := c.local.bus.Lookup(spec.ID); ok {
			return coreworker.WorkerInfo{}, fmt.Errorf("worker %s already exists", spec.ID)
		}
	}
	// The connection credential is issued by the gateway when the caller needs
	// it (project API / client); here we only register the process-lifetime
	// runtime identity so the worker can attach through the bus.
	idt := process.BuildRemoteIdentity(&process.IdentitySpec{
		ID:            spec.ID,
		Type:          spec.Type,
		Publish:       opts.Identity.PublishAllow,
		Subscriptions: opts.Identity.SubscribeAllow,
		AcceptFrom:    opts.Identity.AcceptFrom,
	})
	if err := process.RegisterTempIdentity(c.local.registry, idt); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	c.local.ephemeralMu.Lock()
	c.local.ephemeral[spec.ID] = true
	c.local.ephemeralMu.Unlock()
	return coreworker.WorkerInfo{
		ID:        spec.ID,
		Type:      spec.Type,
		Placement: coreworker.PlacementUnmanagedProcess,
		State:     "running",
	}, nil
}

// IsEphemeral reports whether id is a session-scoped unmanaged worker that has
// no manifest and no durable identity. The assembly uses it on worker.gone to
// revoke the gateway credential without touching durable unmanaged workers.
func (c *ControlPlane) IsEphemeral(id string) bool {
	c.local.ephemeralMu.Lock()
	defer c.local.ephemeralMu.Unlock()
	return c.local.ephemeral[id]
}

// ForgetEphemeral drops the ephemeral marker after worker.gone cleanup.
func (c *ControlPlane) ForgetEphemeral(id string) {
	c.local.ephemeralMu.Lock()
	delete(c.local.ephemeral, id)
	c.local.ephemeralMu.Unlock()
}
