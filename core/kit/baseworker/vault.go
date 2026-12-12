package baseworker

// Vault is a worker's read capability for the host's credential store. It is
// injected by the assembly at construction (SetVault), never reached for
// globally, and the same instance is shared by every worker: the store is a
// user-level resource, with no per-worker scoping yet.
//
// The interface is deliberately read-only. Creating a credential is an explicit
// management action (the secret UI/API), not a side effect of a worker doing its
// job; a write capability can be added when something actually needs it.
//
// A worker decides WHEN to resolve: a per-request transport resolves on every
// call (a rotated entry then applies without a restart), a per-dial path
// resolves once. The vault is a capability, not a policy.
type Vault interface {
	// Resolve expands a credential reference (`vault://NAME`, `env://NAME`,
	// `file://///path`) or an inline `${...}` placeholder containing one, returning
	// the secret. A literal passes through unchanged. Call it at the moment the
	// value is needed, not at construction, when rotation must apply.
	Resolve(value string) string
}

// SetVault injects the credential handle. Called by the assembly at
// construction, before Start; it is not meant to change afterwards.
func (w *BaseWorker) SetVault(v Vault) { w.vault = v }

// Vault returns the injected credential handle, or nil when the host wired
// none (tests, embedded workers).
func (w *BaseWorker) Vault() Vault { return w.vault }
