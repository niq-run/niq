package bus

import "github.com/niq-run/niq/core/itfs/event"

// IdentityController is the single authoritative control plane for bus
// identities and ACL grants. It is a closed-loop service contract: the
// implementation owns both durable state and its live state and is responsible
// for keeping them consistent inside one transaction/commit point. There is
// deliberately no public Store, IdentityRegistry or IdentityReader split; read
// caches belong to the consuming runtime, not to this contract.
//
// Credentials are not part of this contract. Worker connection credentials are
// owned by the ingress gateway (standalone gateway; distributed bus-gateway),
// which authenticates the caller before the bus sees an authenticated worker
// principal.
type IdentityController interface {
	// Register records a new identity. An id that already exists is an error.
	Register(id Identity) error
	// Unregister removes the identity and its live projection. Unknown ids are
	// no-ops so destroy/cleanup paths can call it unconditionally.
	Unregister(workerID string) error
	// SeedIdentity ensures id exists with ACL resolved from defaults overridden
	// by seed. An existing durable identity keeps its non-nil grants; only nil
	// grant fields may be filled once. It re-projects the identity into the live
	// runtime table and reports whether a new durable record was created.
	SeedIdentity(id Identity, defaults, seed IdentitySeed) (created bool, err error)
	// UpdateACL replaces an identity's publish/subscribe grants. Both lists are
	// written: "what this worker may do" is a complete statement, not a patch.
	// An unknown id is an error.
	UpdateACL(workerID string, publish []event.PublishPattern, subscribe []event.EventPattern) error
	// Lookup returns the public identity view for workerID.
	Lookup(workerID string) (Identity, bool)
	// List returns every identity, sorted by worker id.
	List() []Identity
}
