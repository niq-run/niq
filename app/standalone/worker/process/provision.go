// Bus identity and credential provisioning for third-party workers.
//
//   - ProvisionManagedProcess: a child the host launches. Its grants are durable
//     (they survive restarts and ACL edits), but its credential is minted per
//     launch and registered only in the temporary runtime tier.
//   - ProvisionUnmanagedProcess: a worker that dials in on its own. Its grants
//     and credential are durable, so it can reconnect across restarts.
//
// Both write identity/ACL through bus.IdentityController — the single owner of
// identity data — and return the credential to hand to the child. It does not
// supervise anything; process lifecycle lives in supervisor.go.
package process

import (
	"fmt"
	"strings"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// ── identity and credential provisioning ──

// BuildRemoteIdentity assembles the remotable identity record for a
// third-party worker. Remote is set so the transport authenticates it: this is
// a worker that is allowed (indeed expected) to connect over the HTTP bus,
// unlike an in-process worker whose id must never be claimable there.
func BuildRemoteIdentity(spec *IdentitySpec) corebus.Identity {
	publish, subscribe := defaultRemoteGrants(spec.Type)
	if len(spec.Subscriptions) > 0 {
		subscribe = spec.Subscriptions
	}
	if len(spec.Publish) > 0 {
		publish = spec.Publish
	}
	return corebus.Identity{
		WorkerID:       spec.ID,
		Type:           spec.Type,
		PublishAllow:   publish,
		SubscribeAllow: subscribe,
		AcceptFrom:     spec.AcceptFrom,
		Remote:         true,
	}
}

// defaultRemoteGrants is the type default for a worker that connects over the
// remote bus. Empty grants fall back to "*"; a niq link gets only the grants
// its bridge needs so it cannot relay unrelated traffic from the far side.
func defaultRemoteGrants(typ string) (publish []event.PublishPattern, subscribe []event.EventPattern) {
	if typ == "niq" {
		return []event.PublishPattern{
				event.NewPublishPattern("worker.input"),
				event.NewPublishPattern("request.*"),
				event.NewPublishPattern("worker.ready"),
			},
			[]event.EventPattern{
				event.NewPattern(event.TypeWorkerInput),
				event.NewPattern("worker.health"),
				event.NewPattern("worker.discover"),
			}
	}
	return []event.PublishPattern{event.NewPublishPattern("*")},
		[]event.EventPattern{event.NewPattern("*")}
}

// DefaultIdentitySeed returns the default bus ACL for a remote worker type.
func DefaultIdentitySeed(typ string) corebus.IdentitySeed {
	publish, subscribe := defaultRemoteGrants(typ)
	return corebus.IdentitySeed{PublishAllow: publish, SubscribeAllow: subscribe}
}

// tempTokenTTL is the fixed backstop lifetime of a managed-process worker's
// token. The credential is in-memory only and dies with the process; the TTL is
// deliberately NOT configurable — its real lifetime is the child's lifetime.
const tempTokenTTL = 30 * 24 * time.Hour

// ProvisionManagedProcess provisions a child the host itself launches. The
// durable identity record carries the grants (so an ACL edit survives a
// restart) without a durable credential; a fresh token is minted per launch and
// registered in the temporary tier, which is where the transport authenticates
// it. The token is returned for the child's environment.
func ProvisionManagedProcess(registry eventbus.IdentityTable, signer *eventbus.TokenSigner, control corebus.IdentityController, spec IdentitySpec) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("provision %s: no token signer configured", spec.ID)
	}
	if control == nil {
		return "", fmt.Errorf("provision %s: no bus control plane", spec.ID)
	}
	idt := corebus.Identity{WorkerID: spec.ID, Type: spec.Type, Remote: true, AcceptFrom: spec.AcceptFrom}
	seed := corebus.IdentitySeed{PublishAllow: spec.Publish, SubscribeAllow: spec.Subscriptions, AcceptFrom: spec.AcceptFrom}
	if _, err := control.SeedIdentity(idt, DefaultIdentitySeed(spec.Type), seed); err != nil {
		return "", err
	}
	live, ok := control.Lookup(spec.ID)
	if !ok {
		return "", fmt.Errorf("provision %s: identity missing after seed", spec.ID)
	}
	live.Remote = true
	tok, err := signer.Mint(spec.ID, tempTokenTTL)
	if err != nil {
		return "", err
	}
	if err := RegisterTempIdentity(registry, live); err != nil {
		return "", err
	}
	return tok, nil
}

// credentialReader is a standalone-only capability of the local identity
// controller: return the currently stored durable credential without rotating
// it. Distributed controllers may omit it; provisioning then issues a fresh
// credential.
type credentialReader interface {
	Credential(workerID string) (string, bool)
}

// ProvisionUnmanagedProcess provisions a remotely-connected worker — one the
// host did NOT launch (a third party dials in on its own) — with a durable
// identity and a long-lived signed credential. The controller owns credential
// generation; this function only asks for/reuses one and returns it.
func ProvisionUnmanagedProcess(control corebus.IdentityController, spec IdentitySpec) (string, error) {
	if control == nil {
		return "", fmt.Errorf("provision %s: no bus control plane", spec.ID)
	}
	idt := corebus.Identity{WorkerID: spec.ID, Type: spec.Type, Remote: true, AcceptFrom: spec.AcceptFrom}
	seed := corebus.IdentitySeed{PublishAllow: spec.Publish, SubscribeAllow: spec.Subscriptions, AcceptFrom: spec.AcceptFrom}
	created, err := control.SeedIdentity(idt, DefaultIdentitySeed(spec.Type), seed)
	if err != nil {
		return "", err
	}
	if created {
		return control.IssueCredential(spec.ID)
	}
	if r, ok := control.(credentialReader); ok {
		if credential, ok := r.Credential(spec.ID); ok && credential != "" {
			return credential, nil
		}
	}
	return control.IssueCredential(spec.ID)
}

// RegisterTempIdentity registers a temporary (process-lifetime) identity. It
// prefers the in-memory tier of a LayeredRegistry so the id dies with the main
// process; if the registry has no temp tier it falls back to a durable
// registration so an unlayered registry still works in isolation. A stale temp
// entry for the same id (from a prior provision before a respawn) is replaced
// so re-provisioning is idempotent.
func RegisterTempIdentity(registry eventbus.IdentityTable, id corebus.Identity) error {
	if lyr, ok := registry.(*eventbus.LayeredRegistry); ok {
		if err := lyr.RegisterTemp(id); err == nil {
			return nil
		}
		lyr.RevokeTemp(id.WorkerID)
		return lyr.RegisterTemp(id)
	}
	return RegisterIdentity(registry, id)
}

// RegisterIdentity registers id with a plain runtime identity table, treating a
// pre-existing identity as a re-run to refresh rather than an error. Used by
// tests and unlayered tables; production goes through the bus control plane.
func RegisterIdentity(registry eventbus.IdentityTable, id corebus.Identity) error {
	err := registry.Register(id)
	if err == nil {
		return nil
	}
	if !strings.Contains(err.Error(), "already registered") {
		return err
	}
	existing, ok := registry.Lookup(id.WorkerID)
	if !ok {
		return err
	}
	if existing.Type != id.Type || existing.Remote != id.Remote {
		if err := registry.Revoke(id.WorkerID); err != nil {
			return err
		}
		return registry.Register(id)
	}
	return registry.Update(id.WorkerID, id.PublishAllow, id.SubscribeAllow)
}
