// Bus identity provisioning for process workers.
//
// Credentials belong to the gateway auth module, not to the bus identity
// module. A local managed child connects to the project's loopback bus and is
// trusted there; an external dial-in worker obtains a worker credential from
// the gateway and authenticates at /p/<project>/bus/*. This file therefore
// only ensures the bus identity/ACL exists and is projected into the runtime
// registry.
package process

import (
	"fmt"
	"strings"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// BuildRemoteIdentity assembles the identity record for a process worker.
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

// defaultRemoteGrants is the type default for a worker that connects over a
// remote transport. Empty grants fall back to "*"; a niq link gets only the
// grants its bridge needs so it cannot relay unrelated traffic from the far side.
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

// ProvisionManagedProcess ensures a host-launched child has its durable bus
// identity. It does not mint a credential: the child connects to the project's
// loopback bus (or presents a gateway credential when configured externally).
func ProvisionManagedProcess(control corebus.IdentityController, spec IdentitySpec) error {
	return ensureRemoteIdentity(control, spec)
}

// ProvisionUnmanagedProcess ensures a self-started worker has its durable bus
// identity. Its connection credential is issued separately through the gateway
// control interface.
func ProvisionUnmanagedProcess(control corebus.IdentityController, spec IdentitySpec) error {
	return ensureRemoteIdentity(control, spec)
}

func ensureRemoteIdentity(control corebus.IdentityController, spec IdentitySpec) error {
	if control == nil {
		return fmt.Errorf("provision %s: no bus identity control plane", spec.ID)
	}
	idt := BuildRemoteIdentity(&spec)
	seed := corebus.IdentitySeed{
		PublishAllow:   spec.Publish,
		SubscribeAllow: spec.Subscriptions,
		AcceptFrom:     spec.AcceptFrom,
	}
	if _, err := control.SeedIdentity(idt, DefaultIdentitySeed(spec.Type), seed); err != nil {
		return err
	}
	return nil
}

// RegisterTempIdentity registers a temporary (process-lifetime) identity. It
// prefers the in-memory tier of a LayeredRegistry so the id dies with the main
// process; if the registry has no temp tier it falls back to a durable
// registration so an unlayered registry still works in isolation.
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
