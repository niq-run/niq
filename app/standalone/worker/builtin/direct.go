package builtin

import (
	"fmt"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Direct is one assembly-injected worker. Unlike a declarative type, it has a
// fixed id/type, no manifest and no spawn contract: the assembly owns its
// construction, grants and lifecycle, so adding or removing it is a code edit
// and an upgrade never has to rewrite a project's workers.json.
type Direct struct {
	ID             string
	Type           string
	Protected      bool
	PublishAllow   []event.PublishPattern
	SubscribeAllow []event.EventPattern
	// Spec is the ready-built lifecycle spec. Its Manifest carries the display
	// metadata and fixed ID/Type; Connect/Build are process-local closures.
	Spec coreworker.SpawnSpec
}

// Identity is the code-owned bus identity for d. Direct builtins refresh it on
// every start instead of seeding once: their ACL is not user-editable state.
func (d Direct) Identity() corebus.Identity {
	return corebus.Identity{
		WorkerID:       d.ID,
		Type:           d.Type,
		PublishAllow:   append([]event.PublishPattern(nil), d.PublishAllow...),
		SubscribeAllow: append([]event.EventPattern(nil), d.SubscribeAllow...),
	}
}

// RefreshIdentity makes control's durable identity exactly match id's type and
// grants. It is for assembly-owned builtins whose ACL is declared in code;
// declarative workers use the bus identity module's SeedIdentity at creation
// and recovery so an operator-edited grant stays authoritative. Changing
// identity-defining fields replaces the record.
func RefreshIdentity(control corebus.IdentityController, id corebus.Identity) error {
	if control == nil {
		return fmt.Errorf("worker %s: no bus control plane", id.WorkerID)
	}
	cur, ok := control.Lookup(id.WorkerID)
	if !ok {
		return control.Register(id)
	}
	if cur.Type != id.Type || cur.Remote != id.Remote {
		if err := control.Unregister(id.WorkerID); err != nil {
			return err
		}
		return control.Register(id)
	}
	return control.UpdateACL(id.WorkerID, id.PublishAllow, id.SubscribeAllow)
}
