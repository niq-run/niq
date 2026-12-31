package eventbus

import (
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// IdentityTable is the eventbus runtime's local identity projection. It is a
// runtime-internal contract, not the bus authority: durable identity, ACL and
// credential management belongs to the ingress gateway auth module. The eventbus table
// holds the live view used by routing and transport (and, in standalone, may
// be projected from the local identity controller).
type IdentityTable interface {
	Register(id corebus.Identity) error
	Update(workerID string, pubAllow []event.PublishPattern, subAllow []event.EventPattern) error
	Revoke(workerID string) error
	Lookup(workerID string) (corebus.Identity, bool)
	List() []corebus.Identity
}
