package builtin

import (
	"time"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/worker/directoryregistry"
	"github.com/niq-run/niq/app/standalone/worker/workergateway"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/secret"
	"github.com/niq-run/niq/core/runtime/lifecycle"
	"github.com/niq-run/niq/core/runtime/transport/inprocess"
)

// BuildContext is everything a builder needs from the assembly: the world it
// wires a worker into. It is filled once, by the project assembly, and bound
// into each type's builder at registration — which is why a builder takes it as
// an argument instead of reaching for a global, a config path or a listener.
//
// A field belongs here only if some builder reads it. The bus and the listener
// connect the worker; the manager lets a worker whose durable state changed ask
// for a checkpoint; the rest are the inputs a particular type builds against
// (provider config, the programs root, the event store) and the lifecycle
// controller the host worker drives.
type BuildContext struct {
	// ProjectID scopes built-in workers to the project being assembled. It is
	// used to derive a globally stable observability session identity
	// (project + worker) for model requests.
	ProjectID string
	// Bus is the bus identity control plane: a worker's connect path registers
	// its identity through it.
	Bus corebus.IdentityController
	// Listener is the legacy in-process transport used by the legacy fallback
	// path in tests; production in-process workers use Inbox instead.
	Listener *inprocess.InProcListener
	// WorkerRuntime is the standalone WorkerGateway. When non-nil, in-process
	// workers are built on the new transport-neutral runtime path.
	WorkerRuntime *workergateway.WorkerGateway
	// Directory is the local activation/lease registry. DirectoryWorker reads its
	// active roster view from this single authority.
	Directory *directoryregistry.Registry
	// Outbox returns the worker-facing outbound event capability bound to a
	// worker id. The assembly wires it over the authenticated router; workers
	// never receive a router or connection handle.
	Outbox func(workerID string) corebus.EventSender
	// Manager is the instance manager, for a builder that persists state at
	// runtime (`Checkpoint`).
	Manager *lifecycle.Controller
	// NewProviderBinding builds one reason worker's binding over the global
	// provider catalog. The binding holds the worker's selection and reads
	// metadata from the assembly's Manager; it never reads provider.json itself.
	NewProviderBinding func(name, model string) (llm.Binding, error)
	// ProgramsRoot is the default mount for a project's programs.
	ProgramsRoot string
	// Store is the history a worker reads back (`history`).
	Store event.Store
	// Manifest, Lifecycle and Creator are the shared control-plane contracts the
	// host worker drives. Self-service config patches go through Manifest too.
	Manifest  coreworker.ManifestController
	Lifecycle coreworker.LifecycleController
	Creator   coreworker.WorkerCreator
	// Credentials is the credential capability handed to every worker. It is the
	// same handle for all of them: the store is global (a user resource, shared
	// across projects), and there is no per-worker scoping yet. A worker reads on
	// its own timing and never sees the store itself.
	Credentials baseworker.Credentials
	// Secrets is the structured secret store view (same underlying store as
	// Credentials). Workers that need token/oauth entries read through the
	// secret.Reader view; only the credential worker and management APIs write.
	Secrets secret.Store
	// RecordActivity persists a worker's "last active" stamp — a small index
	// write, not a state snapshot. Any worker type may call it when it considers
	// itself used; nil means the stamp stays in memory until some other snapshot
	// persists it.
	RecordActivity func(id string, at time.Time)
	// LoadStateSnapshot reads one worker's persisted snapshot by id through the
	// assembly's state store. When wired, reason-family builders inject it as
	// their lazy-restore trigger and mark their SpawnSpec LazyRestore; nil keeps
	// eager recovery.
	LoadStateSnapshot func(id string) ([]byte, bool, error)

	// TypeNames lists the registered built-in worker types; TypeSpecs returns one
	// type's spawn-parameter contract. Injected by the assembly so the host worker
	// can document and pre-validate spawn params without importing the app registry.
	TypeNames func() []string
	TypeSpecs func(typ string) ([]ParamSpec, bool)
}

// Resolver returns the credential handle, defaulting to the env/file fallback
// when the host wired none (tests, embedded use). Builders use this instead of
// reading Credentials directly, so a worker never has to fork on "is there a
// store".
func (ctx BuildContext) Resolver() baseworker.Credentials {
	if ctx.Credentials != nil {
		return ctx.Credentials
	}
	return credentials.Fallback{}
}
