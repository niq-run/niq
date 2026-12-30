package builtin

import (
	"fmt"

	corebus "github.com/niq-run/niq/core/itfs/bus"
)

// ProjectIdentity re-applies an existing durable bus identity to the runtime
// identity table. It is the connect-time entry point: identity creation and
// ACL seeding belong to the bus/identity module during creation or recovery,
// so the connect path only projects the already-owned grants (for example after
// an archived worker's runtime projection was dropped).
func ProjectIdentity(control corebus.IdentityController, id corebus.Identity) error {
	if control == nil {
		return fmt.Errorf("worker %s: no bus control plane", id.WorkerID)
	}
	cur, ok := control.Lookup(id.WorkerID)
	if !ok {
		return fmt.Errorf("worker %s: bus identity is not initialized", id.WorkerID)
	}
	return control.UpdateACL(cur.WorkerID, cur.PublishAllow, cur.SubscribeAllow)
}
