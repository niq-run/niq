// The worker lifecycle backend: one place that owns every worker's lifecycle,
// whatever its placement. It is what the host worker calls over the bus, and
// what the control plane drives at startup and shutdown — so a spawn from an
// agent, a start button in the WebUI and a recovery on boot all walk the same
// code path.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"unicode"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/runtime/lifecycle"
)

// backendConfig is everything the lifecycle needs. Every dependency is an
// interface or a value the assembly layer owns; the backend itself decides
// nothing about where the project file or the event bus live.
type backendConfig struct {
	// ProjectID labels lifecycle log lines when several projects share one
	// process log.
	ProjectID string
	// Manager runs live worker instances. Required.
	Manager *lifecycle.Controller
	// Types resolves worker type → builder. Required.
	Types *builtin.Registry
	// Manifests is the manifest store. Required.
	Manifests ManifestStore
	// Supervisor supervises managed-process workers. Optional: when nil,
	// placement managed-process is rejected (a project without an HTTP bus has
	// nothing for a child to connect to).
	Supervisor *process.Supervisor
	// Registry and Signer provision third-party identities. Required for the
	// two process placements.
	Registry eventbus.IdentityTable
	Signer   *eventbus.TokenSigner
	// Bus is the durable identity control plane. Required.
	Bus corebus.IdentityController
	// Engine is used to drop a destroyed worker's live bus channel (which also
	// broadcasts worker.gone). Optional.
	Engine *eventbus.Engine
	// Logf defaults to log.Printf.
	Logf func(string, ...any)
	// Secrets resolves `env:` / `file:` (and, later, `vault:`) references when a
	// managed process's params become its environment. Optional: nil means the
	// default env/file provider.
	Secrets credentials.Resolver
}

// workerHostBackend implements core worker.Backend over the instance manager,
// the process supervisor, the manifest store and the bus control plane.
type workerHostBackend struct {
	projectID  string
	manager    *lifecycle.Controller
	types      *builtin.Registry
	manifests  ManifestStore
	supervisor *process.Supervisor
	registry   eventbus.IdentityTable
	bus        corebus.IdentityController
	signer     *eventbus.TokenSigner
	engine     *eventbus.Engine
	logf       func(string, ...any)
	secrets    credentials.Resolver

	mu        sync.Mutex
	protected map[string]bool
	// locks serializes lifecycle operations per worker id, so a create/destroy
	// race cannot leave two live instances or resurrect a deleted worker.
	locks map[string]*sync.Mutex

	// Assembly-injected builtins are read-only roster entries, not manifests.
	builtinsMu  sync.RWMutex
	builtinList []string
	builtins    map[string]builtinEntry

	// ephemeral contains session-scoped unmanaged workers that were provisioned
	// without a manifest. They exist only for the current process/connection.
	ephemeralMu sync.Mutex
	ephemeral   map[string]bool
}

// builtinEntry is one synthetic roster record. Hosted builtins (credential,
// user) are started by the assembly outside the instance manager, so their
// state is reported as running; managed direct builtins report the manager's
// live state.
type builtinEntry struct {
	info   coreworker.WorkerInfo
	hosted bool
}

// newBackend wires a lifecycle backend.
func newBackend(cfg backendConfig) *workerHostBackend {
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	secrets := cfg.Secrets
	if secrets == nil {
		secrets = credentials.Fallback{}
	}
	return &workerHostBackend{
		projectID:  cfg.ProjectID,
		manager:    cfg.Manager,
		types:      cfg.Types,
		manifests:  cfg.Manifests,
		supervisor: cfg.Supervisor,
		registry:   cfg.Registry,
		bus:        cfg.Bus,
		signer:     cfg.Signer,
		engine:     cfg.Engine,
		logf:       logf,
		secrets:    secrets,
		protected:  map[string]bool{},
		locks:      map[string]*sync.Mutex{},
		builtins:   map[string]builtinEntry{},
		ephemeral:  map[string]bool{},
	}
}

// idLock returns the per-worker mutex for id.
func (b *workerHostBackend) idLock(id string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.locks[id]
	if !ok {
		l = &sync.Mutex{}
		b.locks[id] = l
	}
	return l
}

// markProtected records the ids that may never be suspended, restarted,
// archived or destroyed.
func (b *workerHostBackend) markProtected(ids []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		b.protected[id] = true
	}
}

// Protected implements worker.Lifecycle.
func (b *workerHostBackend) Protected(id string) bool { return b.isProtected(id) }

func (b *workerHostBackend) isProtected(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.protected[id]
}

// addBuiltin records a synthetic roster entry for an assembly-provided worker.
// A protected builtin is also added to the backend's protected set, so host
// lifecycle verbs refuse it even before the first recovery pass.
func (b *workerHostBackend) addBuiltin(info coreworker.WorkerInfo, hosted bool) {
	info.Builtin = true
	info.Placement = coreworker.PlacementInProcess
	b.builtinsMu.Lock()
	if _, exists := b.builtins[info.ID]; !exists {
		b.builtinList = append(b.builtinList, info.ID)
	}
	b.builtins[info.ID] = builtinEntry{info: info, hosted: hosted}
	b.builtinsMu.Unlock()
	if info.Protected {
		b.markProtected([]string{info.ID})
	}
}

func (b *workerHostBackend) builtin(id string) (builtinEntry, bool) {
	b.builtinsMu.RLock()
	defer b.builtinsMu.RUnlock()
	e, ok := b.builtins[id]
	return e, ok
}

func (b *workerHostBackend) isBuiltin(id string) bool {
	_, ok := b.builtin(id)
	return ok
}

func (b *workerHostBackend) builtinInfo(e builtinEntry) coreworker.WorkerInfo {
	vi := e.info
	vi.Builtin = true
	vi.Placement = coreworker.PlacementInProcess
	if e.hosted {
		vi.State = string(coreworker.StateRunning)
		return vi
	}
	vi.State = "stopped"
	if b.manager != nil {
		for _, wi := range b.manager.List("") {
			if wi.ID == vi.ID {
				vi.State = wi.State
				break
			}
		}
	}
	return vi
}

func (b *workerHostBackend) builtinInfos() []coreworker.WorkerInfo {
	b.builtinsMu.RLock()
	list := append([]string(nil), b.builtinList...)
	b.builtinsMu.RUnlock()
	out := make([]coreworker.WorkerInfo, 0, len(list))
	for _, id := range list {
		if e, ok := b.builtin(id); ok {
			out = append(out, b.builtinInfo(e))
		}
	}
	return out
}

// placementOfSpec resolves a spec's placement, defaulting to in-process.
func placementOfSpec(spec coreworker.WorkerSpec) coreworker.Placement {
	if spec.Placement == "" {
		return coreworker.PlacementInProcess
	}
	return spec.Placement
}

// ── Create ──

// Create records a declaration for a worker. It does not start an instance or
// provision a credential; callers compose activation through EnsureActive.
func (b *workerHostBackend) Create(ctx context.Context, spec coreworker.WorkerSpec) (coreworker.WorkerInfo, error) {
	placement := placementOfSpec(spec)
	if err := b.validateCreate(spec, placement); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.checkParamRefs(spec.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if spec.ID != "" {
		l := b.idLock(spec.ID)
		l.Lock()
		defer l.Unlock()
	}
	if spec.Ephemeral {
		info, err := b.createEphemeral(spec)
		if err == nil {
			b.ephemeralMu.Lock()
			b.ephemeral[spec.ID] = true
			b.ephemeralMu.Unlock()
		}
		return info, err
	}
	if placement == coreworker.PlacementInProcess && spec.ID == "" {
		// The builder may derive the id (e.g. a workspace from its path). Resolve it
		// before writing the declaration so the manifest and reply use the same id.
		resolved, err := b.types.Build(spec.WorkerConfig)
		if err != nil {
			return coreworker.WorkerInfo{}, err
		}
		spec.WorkerConfig = resolved.Config
		if err := b.validateCreate(spec, placement); err != nil {
			return coreworker.WorkerInfo{}, err
		}
	}
	m := b.manifestFromSpec(spec)
	m.Placement = placement
	if err := b.manifests.Add(&m); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	return b.infoFor(&m), nil
}

// validateWorkerID accepts any name that can serve as a bus identity and an
// event map key. Only characters that would make the id unaddressable or
// ambiguous are rejected: whitespace, path separators, '@' (the mention
// prefix), control characters, and the two relative-path names.
func validateWorkerID(id string) error {
	if id == "." || id == ".." {
		return fmt.Errorf("id %q is reserved", id)
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' || r == '@' {
			return fmt.Errorf("id must not contain whitespace, slashes, '@' or control characters")
		}
	}
	return nil
}

func (b *workerHostBackend) validateCreate(spec coreworker.WorkerSpec, placement coreworker.Placement) error {
	if spec.Type == "" {
		return fmt.Errorf("type is required")
	}
	if builtin.IsDirectBuiltinType(spec.Type) {
		return fmt.Errorf("type %q is a built-in infrastructure worker provided by the assembly and cannot be declared", spec.Type)
	}
	// An explicit id must be usable as a bus identity and an event map key. An
	// empty one is only legal where a builder can derive it (a workspace from its
	// path), so the non-in-process placements — which have no builder — require
	// it. The id is not restricted to ASCII: state and log directories encode it
	// with helper.DirName, which stays collision-free for any string.
	if spec.ID == "" {
		if placement != coreworker.PlacementInProcess {
			return fmt.Errorf("id is required for placement %s", placement)
		}
	} else if err := validateWorkerID(spec.ID); err != nil {
		return err
	}
	if spec.ID != "" && b.isBuiltin(spec.ID) {
		return fmt.Errorf("worker %s is a built-in worker provided by the assembly", spec.ID)
	}
	if err := ValidateMeta(Manifest{Label: spec.Label, Tags: spec.Tags, Description: spec.Description}); err != nil {
		return err
	}
	if spec.ID != "" {
		if _, ok, err := b.manifests.Get(spec.ID); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("worker %s already exists", spec.ID)
		}
		if b.manager != nil && b.manager.Has(spec.ID) {
			return fmt.Errorf("worker %s already exists", spec.ID)
		}
		if b.bus != nil {
			if _, ok := b.bus.Lookup(spec.ID); ok {
				return fmt.Errorf("worker %s already exists", spec.ID)
			}
		}
	}
	switch placement {
	case coreworker.PlacementInProcess:
		if len(spec.Command) > 0 || spec.Cwd != "" {
			return fmt.Errorf("placement in-process does not take command/cwd")
		}
		return b.types.Validate(spec.WorkerConfig)
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("placement managed-process needs a bus: no process supervisor configured")
		}
		if len(spec.Command) == 0 {
			return fmt.Errorf("command is required for placement managed-process")
		}
		if err := validateProcessLaunch(spec); err != nil {
			return err
		}
		return builtin.ValidateProcessParams(spec.Params)
	case coreworker.PlacementUnmanagedProcess:
		if len(spec.Command) > 0 {
			return fmt.Errorf("placement unmanaged-process must not carry a command: it starts itself")
		}
		if len(spec.Params) > 0 {
			return fmt.Errorf("placement unmanaged-process cannot carry params: the host has no channel to pass them to a self-started worker")
		}
		if b.signer == nil || b.bus == nil {
			return fmt.Errorf("placement unmanaged-process needs a bus identity control plane")
		}
		return nil
	}
	return nil
}

func validateProcessLaunch(spec coreworker.WorkerSpec) error {
	if strings.TrimSpace(spec.Command[0]) == "" {
		return fmt.Errorf("command[0] is empty")
	}
	if spec.Cwd != "" {
		info, err := os.Stat(spec.Cwd)
		if err != nil {
			return fmt.Errorf("cwd %q: %w", spec.Cwd, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("cwd %q is not a directory", spec.Cwd)
		}
	}
	return nil
}

// createEphemeral declares no manifest and writes no durable identity: it mints
// a credential into the in-memory identity tier and returns. The worker
// disappears when its connection closes (the assembly revokes temp identities on
// worker.gone), so session-scoped helpers do not accumulate.
func (b *workerHostBackend) createEphemeral(spec coreworker.WorkerSpec) (coreworker.WorkerInfo, error) {
	if spec.ID == "" {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker requires an id")
	}
	if b.signer == nil {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s: no token signer configured", spec.ID)
	}
	if spec.Placement != "" && spec.Placement != coreworker.PlacementUnmanagedProcess {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s must use unmanaged-process", spec.ID)
	}
	tok, err := b.signer.Mint(spec.ID, 0) // no expiry: lifetime is the connection
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	r, ok := b.bus.(interface {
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
		Publish:       spec.PublishAllow,
		Subscriptions: spec.SubscribeAllow,
		AcceptFrom:    spec.AcceptFrom,
	})
	if err := process.RegisterTempIdentity(b.registry, idt); err != nil {
		if f, ok := b.bus.(interface{ ForgetEphemeral(string) }); ok {
			f.ForgetEphemeral(spec.ID)
		}
		return coreworker.WorkerInfo{}, err
	}
	return coreworker.WorkerInfo{
		ID:        spec.ID,
		Type:      spec.Type,
		Placement: coreworker.PlacementUnmanagedProcess,
		State:     "running",
	}, nil
}

// Update applies a partial edit to a worker's manifest. Nothing is (re)started:
// params are construction input, so a running instance follows the edit on its
// next start, and display metadata is cosmetic.
//
// `params` MERGES: only the given keys change, and a nil value removes that key
// (JSON null clears). A call that repoints one field therefore cannot clobber
// the rest by omission, which is what makes a self-service edit (a niq worker
// repointing its link) safe against a concurrent edit made elsewhere.
func (b *workerHostBackend) Update(_ context.Context, id string, patch coreworker.WorkerPatch) (coreworker.WorkerInfo, error) {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isBuiltin(id) {
		return coreworker.WorkerInfo{}, fmt.Errorf("worker %s is a built-in worker and cannot be modified", id)
	}

	m, err := b.manifest(id)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	next := *m
	if patch.Label != nil {
		next.Label = *patch.Label
	}
	if patch.Tags != nil {
		next.Tags = patch.Tags
	}
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if patch.Subscribe != nil {
		next.Subscribe = append([]event.EventPattern(nil), patch.Subscribe...)
	}
	if patch.Params != nil {
		merged := make(map[string]any, len(m.Params)+len(patch.Params))
		for k, v := range m.Params {
			merged[k] = v
		}
		for k, v := range patch.Params {
			if v == nil {
				delete(merged, k)
				continue
			}
			merged[k] = v
		}
		if len(merged) == 0 {
			next.Params = nil
		} else {
			next.Params = merged
		}
	}
	// Validate the RESULT, not the patch: metadata limits apply to the whole
	// manifest, and params are checked by the placement that consumes them.
	if err := ValidateMeta(next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.validateParams(next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.checkParamRefs(next.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if patch.Subscribe != nil {
		if err := b.validateSubscribe(id, patch.Subscribe); err != nil {
			return coreworker.WorkerInfo{}, err
		}
	}
	if err := b.manifests.Update(&next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	b.logf("[worker %s] updated %s", b.projectID, id)
	return b.infoFor(&next), nil
}

// validateSubscribe checks every runtime subscription is covered by the
// identity's durable SubscribeAllow.
func (b *workerHostBackend) validateSubscribe(id string, patterns []event.EventPattern) error {
	if b.bus == nil {
		return nil
	}
	idt, ok := b.bus.Lookup(id)
	if !ok {
		return fmt.Errorf("worker %s has no bus identity", id)
	}
	for _, want := range patterns {
		covered := false
		for _, allow := range idt.SubscribeAllow {
			if helper.EventPatternCovers(allow, want) {
				covered = true
				break
			}
		}
		if !covered {
			return fmt.Errorf("subscribe %+v is not covered by SubscribeAllow", want)
		}
	}
	return nil
}

// manifestFromSpec lowers a spec into a manifest for THIS project, resolving
// the template-layer "{project}" placeholder. Every manifest the backend writes
// goes through it, so a worker created from a form and a worker seeded from a
// template end up with identical, fully-resolved params.
func (b *workerHostBackend) manifestFromSpec(spec coreworker.WorkerSpec) Manifest {
	return Instantiate(ManifestFromSpec(spec), b.projectID)
}

// validateParams checks a manifest's params against whatever consumes them: a
// type's builder for in-process workers, the child environment for
// managed-process, and nothing at all for a self-started worker.
func (b *workerHostBackend) validateParams(m Manifest) error {
	switch PlacementOf(m) {
	case coreworker.PlacementUnmanagedProcess:
		if len(m.Params) > 0 {
			return fmt.Errorf("placement unmanaged-process cannot carry params: the host has no channel to pass them to a self-started worker")
		}
		return nil
	case coreworker.PlacementManagedProcess:
		return builtin.ValidateProcessParams(m.Params)
	default:
		if b.types == nil {
			return fmt.Errorf("worker %s: no type registry to validate params", m.ID)
		}
		return b.types.Validate(SpawnConfig(m))
	}
}

// checkParamRefs validates every credential reference in params: a `vault://`
// entry must exist, a `file:////` path must be readable. `env://` is not checked
// (the launch environment decides). Literals pass, and nothing is rewritten:
// the declaration stores exactly what the caller gave it.
//
// The walk is recursive because a credential can live inside a nested structure
// (mcp's servers[].headers). It is driven by the reference syntax itself, not by
// a per-type declaration: a schema field saying "this is secret" would have to
// be matched by every writer, and the value already says so.
func (b *workerHostBackend) checkParamRefs(params map[string]any) error {
	if b.secrets == nil || len(params) == 0 {
		return nil
	}
	var errs []error
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch node := v.(type) {
		case string:
			if err := b.secrets.Check(node); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", path, err))
			}
		case map[string]any:
			for k, child := range node {
				walk(path+"."+k, child)
			}
		case []any:
			for i, child := range node {
				walk(fmt.Sprintf("%s[%d]", path, i), child)
			}
		}
	}
	for k, v := range params {
		walk(k, v)
	}
	return errors.Join(errs...)
}

// Archive moves a declaration in or out of the archived set. It does not stop
// or start the runtime instance; callers compose LifecycleController.Deactivate
// before archiving and EnsureActive after restoring.
func (b *workerHostBackend) Archive(_ context.Context, id string, archived bool) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be archived", id)
	}
	if archived {
		if b.isArchived(id) {
			return nil
		}
		if _, err := b.manifest(id); err != nil {
			return err
		}
		if err := b.manifests.Archive(id, true); err != nil {
			return err
		}
		b.dropRuntimeIdentity(id)
		b.logf("[worker %s] archived %s", b.projectID, id)
		return nil
	}
	if !b.isArchived(id) {
		if _, err := b.manifest(id); err != nil {
			return err
		}
		return nil
	}
	if err := b.manifests.Archive(id, false); err != nil {
		return err
	}
	b.logf("[worker %s] unarchived %s", b.projectID, id)
	return nil
}

// suspend / resume are the placement switchboards shared by the exported
// lifecycle methods and by Archive, which must not re-take the id lock.
func (b *workerHostBackend) suspend(id string) error {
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

func (b *workerHostBackend) resume(ctx context.Context, id string) error {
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

// dropRuntimeIdentity removes a worker's live bus channel and runtime registry
// projection, keeping the durable identity and its grants intact. Used when an
// archived worker leaves the running swarm; EnsureActive re-projects it.
func (b *workerHostBackend) dropRuntimeIdentity(id string) {
	if b.engine != nil && b.engine.Channel(id) != nil {
		b.engine.Disconnect(id)
	}
	if b.registry != nil {
		if _, ok := b.registry.Lookup(id); ok {
			if err := b.registry.Revoke(id); err != nil {
				b.logf("[worker %s] revoke runtime identity %s: %v", b.projectID, id, err)
			}
		}
	}
}

func (b *workerHostBackend) manifest(id string) (*Manifest, error) {
	m, ok, err := b.manifests.Get(id)
	if err != nil {
		return nil, err
	}
	if ok {
		return m, nil
	}
	return nil, fmt.Errorf("worker %s is not declared", id)
}

func (b *workerHostBackend) EnsureActive(ctx context.Context, id string, _ coreworker.WakeReason) (coreworker.Activation, error) {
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

func (b *workerHostBackend) managerRunning(id string) bool {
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

func (b *workerHostBackend) Deactivate(_ context.Context, id string) error {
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

func (b *workerHostBackend) Checkpoint(_ context.Context, id string) error {
	if b.manager == nil {
		return fmt.Errorf("worker %s: no instance manager", id)
	}
	return b.manager.Checkpoint(id)
}

func (b *workerHostBackend) Suspend(_ context.Context, id string) error {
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

func (b *workerHostBackend) Resume(ctx context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isBuiltin(id) {
		return fmt.Errorf("worker %s is a built-in worker and is managed by the assembly", id)
	}
	return b.resume(ctx, id)
}

func (b *workerHostBackend) Restart(ctx context.Context, id string) error {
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

func (b *workerHostBackend) Destroy(_ context.Context, id string) error {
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

// Delete removes a declaration and unregisters its durable bus identity. The
// runtime instance must already be torn down by LifecycleController.Destroy.
func (b *workerHostBackend) Delete(_ context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be destroyed", id)
	}
	if b.isBuiltin(id) {
		return fmt.Errorf("worker %s is a built-in worker and cannot be deleted", id)
	}
	if err := b.manifests.Delete(id); err != nil {
		return err
	}
	if b.engine != nil && b.engine.Channel(id) != nil {
		b.engine.Disconnect(id)
	}
	if b.bus != nil {
		if err := b.bus.Unregister(id); err != nil {
			return err
		}
	}
	b.logf("[worker %s] deleted %s", b.projectID, id)
	return nil
}

// ── Manifest read side ──

func (b *workerHostBackend) infoFor(m *Manifest) coreworker.WorkerInfo {
	vi := coreworker.WorkerInfo{
		ID:          m.ID,
		Type:        m.Type,
		Placement:   PlacementOf(*m),
		State:       "stopped",
		Label:       m.Label,
		Tags:        m.Tags,
		Description: m.Description,
		Params:      m.Params,
		Subscribe:   append([]event.EventPattern(nil), m.Subscribe...),
		Protected:   b.isProtected(m.ID),
	}
	switch vi.Placement {
	case coreworker.PlacementManagedProcess:
		if b.supervisor != nil {
			if st, ok := b.supervisor.Get(m.ID); ok {
				vi.State = st.State
			}
		}
	case coreworker.PlacementUnmanagedProcess:
		// Nothing local to report: it is "stopped" from this host's point of
		// view (whether it is connected is the registry's business).
	default:
		if b.manager != nil {
			for _, wi := range b.manager.List("") {
				if wi.ID == m.ID {
					vi.State = wi.State
				}
			}
		}
	}
	return vi
}

// Get returns one active worker's view. An archived worker is not part of the
// active set and reports ok=false; restore it through Archive(id, false).
func (b *workerHostBackend) Get(id string) (coreworker.WorkerInfo, bool, error) {
	if e, ok := b.builtin(id); ok {
		return b.builtinInfo(e), true, nil
	}
	m, ok, err := b.manifests.Get(id)
	if err != nil {
		return coreworker.WorkerInfo{}, false, err
	}
	if ok {
		return b.infoFor(m), true, nil
	}
	// Not active. An archived worker keeps a suspended entry (archiving keeps
	// its snapshot so a restore can resume), and it must not resurface in the
	// active view.
	if b.isArchived(id) {
		return coreworker.WorkerInfo{}, false, nil
	}
	// A live worker that has no manifest yet (a spawn in flight).
	if b.manager != nil {
		for _, wi := range b.manager.List("") {
			if wi.ID == id {
				return coreworker.WorkerInfo{ID: wi.ID, Type: wi.Type, Placement: coreworker.PlacementInProcess, State: wi.State}, true, nil
			}
		}
	}
	if b.supervisor != nil {
		if st, ok := b.supervisor.Get(id); ok {
			return coreworker.WorkerInfo{ID: st.ID, Type: st.Type, Placement: coreworker.PlacementManagedProcess, State: st.State}, true, nil
		}
	}
	return coreworker.WorkerInfo{}, false, nil
}

// List returns the manifests of one set (active or archived) plus any live
// worker not (yet) declared. An archived worker is materialized in the archived
// view with Archived=true so a display layer can tell the two apart.
func (b *workerHostBackend) List(archived bool) []coreworker.WorkerInfo {
	manifests, err := b.manifests.List(archived)
	if err != nil {
		b.logf("[worker %s] list manifests: %v", b.projectID, err)
	}
	archivedIDs := map[string]bool{}
	if !archived {
		if other, err := b.manifests.List(true); err == nil {
			for _, m := range other {
				archivedIDs[m.ID] = true
			}
		}
	}
	seen := make(map[string]bool, len(manifests))
	out := make([]coreworker.WorkerInfo, 0, len(manifests))
	if !archived {
		for _, vi := range b.builtinInfos() {
			seen[vi.ID] = true
			out = append(out, vi)
		}
	}
	for _, m := range manifests {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		vi := b.infoFor(m)
		vi.Archived = archived
		out = append(out, vi)
	}
	if archived {
		return out
	}
	if b.manager != nil {
		for _, wi := range b.manager.List("") {
			if seen[wi.ID] || archivedIDs[wi.ID] {
				continue
			}
			out = append(out, coreworker.WorkerInfo{ID: wi.ID, Type: wi.Type, Placement: coreworker.PlacementInProcess, State: wi.State})
		}
	}
	if b.supervisor != nil {
		for _, st := range b.supervisor.List() {
			if seen[st.ID] || archivedIDs[st.ID] {
				continue
			}
			out = append(out, coreworker.WorkerInfo{ID: st.ID, Type: st.Type, Placement: coreworker.PlacementManagedProcess, State: st.State})
		}
	}
	return out
}

// isArchived reports whether id is in the archived file.
func (b *workerHostBackend) isArchived(id string) bool {
	manifests, err := b.manifests.List(true)
	if err != nil {
		b.logf("[worker %s] list archived: %v", b.projectID, err)
		return false
	}
	for _, m := range manifests {
		if m.ID == id {
			return true
		}
	}
	return false
}

// ── Manifest → process package inputs ──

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
func (b *workerHostBackend) launchSpec(m Manifest, credential string) process.Spec {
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

// ── Controller facades ──

// manifestController exposes only the declaration surface of the shared host
// state. The deployment wiring hands it to the host worker as
// worker.ManifestController.
type manifestController struct{ b *workerHostBackend }

func (m *manifestController) Get(id string) (coreworker.WorkerInfo, bool, error) { return m.b.Get(id) }
func (m *manifestController) List(archived bool) []coreworker.WorkerInfo         { return m.b.List(archived) }
func (m *manifestController) Create(ctx context.Context, spec coreworker.WorkerSpec) (coreworker.WorkerInfo, error) {
	return m.b.Create(ctx, spec)
}
func (m *manifestController) Update(ctx context.Context, id string, patch coreworker.WorkerPatch) (coreworker.WorkerInfo, error) {
	return m.b.Update(ctx, id, patch)
}
func (m *manifestController) Archive(ctx context.Context, id string, archived bool) error {
	return m.b.Archive(ctx, id, archived)
}
func (m *manifestController) Delete(ctx context.Context, id string) error { return m.b.Delete(ctx, id) }
func (m *manifestController) Protected(id string) bool                    { return m.b.Protected(id) }

var _ coreworker.ManifestController = (*manifestController)(nil)

// lifecycleController exposes only the runtime lifecycle surface.
type lifecycleController struct{ b *workerHostBackend }

func (l *lifecycleController) EnsureActive(ctx context.Context, workerID string, reason coreworker.WakeReason) (coreworker.Activation, error) {
	return l.b.EnsureActive(ctx, workerID, reason)
}
func (l *lifecycleController) Deactivate(ctx context.Context, workerID string) error {
	return l.b.Deactivate(ctx, workerID)
}
func (l *lifecycleController) Suspend(ctx context.Context, workerID string) error {
	return l.b.Suspend(ctx, workerID)
}
func (l *lifecycleController) Resume(ctx context.Context, workerID string) error {
	return l.b.Resume(ctx, workerID)
}
func (l *lifecycleController) Restart(ctx context.Context, workerID string) error {
	return l.b.Restart(ctx, workerID)
}
func (l *lifecycleController) Checkpoint(ctx context.Context, workerID string) error {
	return l.b.Checkpoint(ctx, workerID)
}
func (l *lifecycleController) Destroy(ctx context.Context, workerID string) error {
	return l.b.Destroy(ctx, workerID)
}

var _ coreworker.LifecycleController = (*lifecycleController)(nil)
