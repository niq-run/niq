package worker

import (
	"fmt"
	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/app/standalone/worker/directoryregistry"
	"github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/runtime/lifecycle"
	"log"
	"sync"
)

// localConfig is everything the local controllers need. Every dependency is
// an interface or a value the assembly layer owns; the controllers decide
// nothing about where the project file or the event bus live.
type localConfig struct {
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
	// Registry holds live identities, including process-worker projections.
	Registry eventbus.IdentityTable
	// Directory is the local activation/lease registry and roster backend.
	Directory *directoryregistry.Registry
	// Bus is the durable identity control plane. Required.
	Bus corebus.IdentityController
	// Credentials is the gateway credential module client used to revoke a
	// destroyed worker's credentials. Optional in isolated unit tests.
	Credentials WorkerCredentialManager
	// Router is used to drop a destroyed worker's live bus channel (which also
	// broadcasts worker.gone). Optional.
	Router *eventbus.Router
	// Logf defaults to log.Printf.
	Logf func(string, ...any)
	// Secrets resolves `env:` / `file:` (and, later, `vault:`) references when a
	// managed process's params become its environment. Optional: nil means the
	// default env/file provider.
	Secrets credentials.Resolver
}

// localState holds the dependencies and shared low-level state used by the
// local ManifestController and LifecycleController. It is an implementation
// detail shared through embedding, not a public facade.
type localState struct {
	projectID   string
	manager     *lifecycle.Controller
	types       *builtin.Registry
	manifests   ManifestStore
	supervisor  *process.Supervisor
	registry    eventbus.IdentityTable
	directory   *directoryregistry.Registry
	bus         corebus.IdentityController
	credentials WorkerCredentialManager
	engine      *eventbus.Router
	logf        func(string, ...any)
	secrets     credentials.Resolver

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

// newLocalState wires the shared low-level state for the local controllers.
func newLocalState(cfg localConfig) *localState {
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	secrets := cfg.Secrets
	if secrets == nil {
		secrets = credentials.Fallback{}
	}
	return &localState{
		projectID:   cfg.ProjectID,
		manager:     cfg.Manager,
		types:       cfg.Types,
		manifests:   cfg.Manifests,
		supervisor:  cfg.Supervisor,
		registry:    cfg.Registry,
		directory:   cfg.Directory,
		bus:         cfg.Bus,
		credentials: cfg.Credentials,
		engine:      cfg.Router,
		logf:        logf,
		secrets:     secrets,
		protected:   map[string]bool{},
		locks:       map[string]*sync.Mutex{},
		builtins:    map[string]builtinEntry{},
		ephemeral:   map[string]bool{},
	}
}

// idLock returns the per-worker mutex for id.
func (b *localState) idLock(id string) *sync.Mutex {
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
func (b *localState) markProtected(ids []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		b.protected[id] = true
	}
}

func (b *localState) isProtected(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.protected[id]
}

// addBuiltin records a synthetic roster entry for an assembly-provided worker.
// A protected builtin is also added to the local protected set, so host
// lifecycle verbs refuse it even before the first recovery pass.
func (b *localState) addBuiltin(info coreworker.WorkerInfo, hosted bool) {
	info.Builtin = true
	info.Placement = coreworker.PlacementInProcess
	b.builtinsMu.Lock()
	if _, exists := b.builtins[info.ID]; !exists {
		b.builtinList = append(b.builtinList, info.ID)
	}
	b.builtins[info.ID] = builtinEntry{info: info, hosted: hosted}
	b.builtinsMu.Unlock()
	b.syncDirectoryProfile(info)
	if info.Protected {
		b.markProtected([]string{info.ID})
	}
}

// syncDirectoryProfile keeps the roster metadata projection in the local
// Directory up to date. Activation state is intentionally left to the owner
// lease (EnsureOwner/ReleaseOwner), never to declaration state.
func (b *localState) syncDirectoryProfile(info coreworker.WorkerInfo) {
	if b.directory == nil || info.ID == "" {
		return
	}
	b.directory.SetProfile(directoryregistry.Profile{
		WorkerID:    info.ID,
		Type:        info.Type,
		Description: info.Description,
	})
}

func (b *localState) builtin(id string) (builtinEntry, bool) {
	b.builtinsMu.RLock()
	defer b.builtinsMu.RUnlock()
	e, ok := b.builtins[id]
	return e, ok
}

func (b *localState) isBuiltin(id string) bool {
	_, ok := b.builtin(id)
	return ok
}

func (b *localState) builtinInfo(e builtinEntry) coreworker.WorkerInfo {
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

func (b *localState) builtinInfos() []coreworker.WorkerInfo {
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
func placementOfSpec(spec coreworker.WorkerManifest) coreworker.Placement {
	if spec.Placement == "" {
		return coreworker.PlacementInProcess
	}
	return spec.Placement
}

// dropRuntimeIdentity removes a worker's live bus channel and runtime registry
// projection, keeping the durable identity and its grants intact. Used when an
// archived worker leaves the running swarm; EnsureActive re-projects it.
func (b *localState) dropRuntimeIdentity(id string) {
	if b.engine != nil && b.engine.Online(id) {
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

func (b *localState) manifest(id string) (*Manifest, error) {
	m, ok, err := b.manifests.Get(id)
	if err != nil {
		return nil, err
	}
	if ok {
		return m, nil
	}
	return nil, fmt.Errorf("worker %s is not declared", id)
}

// isArchived reports whether id is in the archived file.
func (b *localState) isArchived(id string) bool {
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
