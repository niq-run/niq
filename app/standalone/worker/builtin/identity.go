package builtin

import (
	"fmt"

	corebus "github.com/niq-run/niq/core/itfs/bus"
)

// EnsureIdentity makes id present in the durable identity store and projected
// onto the runtime registry. It is the connect-time entry point: a worker that
// is already declared and running must reuse the grants already on disk, while
// a first connect seeds the record with the type's default grant.
func EnsureIdentity(control corebus.IdentityController, id corebus.Identity) error {
	if control == nil {
		return fmt.Errorf("worker %s: no bus control plane", id.WorkerID)
	}
	cur, ok := control.Lookup(id.WorkerID)
	if !ok {
		return control.Register(id)
	}
	// Identity-defining fields changed (type, remote flag): replace the record,
	// keeping the stored grants when the caller has none.
	if cur.Type != id.Type || cur.Remote != id.Remote {
		if id.PublishAllow == nil && id.SubscribeAllow == nil {
			id.PublishAllow, id.SubscribeAllow = cur.PublishAllow, cur.SubscribeAllow
		}
		if err := control.Unregister(id.WorkerID); err != nil {
			return err
		}
		return control.Register(id)
	}
	// A stored grant is authoritative per field. Seed only a nil list (never
	// seeded); an explicit empty list is "deny all" and is preserved.
	publish, subscribe := cur.PublishAllow, cur.SubscribeAllow
	if publish == nil && id.PublishAllow != nil {
		publish = id.PublishAllow
	}
	if subscribe == nil && id.SubscribeAllow != nil {
		subscribe = id.SubscribeAllow
	}
	if (cur.PublishAllow == nil && publish != nil) || (cur.SubscribeAllow == nil && subscribe != nil) {
		return control.UpdateACL(id.WorkerID, publish, subscribe)
	}
	// Re-project through UpdateACL: the durable record may exist while the live
	// projection was deliberately dropped (an archived worker being restored).
	return control.UpdateACL(id.WorkerID, cur.PublishAllow, cur.SubscribeAllow)
}
