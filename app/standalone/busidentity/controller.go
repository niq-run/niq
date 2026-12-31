// Package busidentity is the standalone deployment's local implementation of
// bus.IdentityController. It owns the durable identity record (identity + ACL)
// and the live runtime projection together inside one in-process critical
// section. Credentials are not part of identity: they live in the gateway auth
// module.
package busidentity

import (
	"fmt"
	"sync"

	"github.com/niq-run/niq/app/standalone/store/identity"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// Controller implements bus.IdentityController over the standalone identity
// file and the runtime IdentityTable. One mutex serializes durable + live
// updates; callers never see a separate Store or Registry.
type Controller struct {
	mu      sync.Mutex
	store   *identity.Store
	runtime eventbus.IdentityTable
}

// New wires a local identity controller.
func New(store *identity.Store, runtime eventbus.IdentityTable) *Controller {
	return &Controller{store: store, runtime: runtime}
}

var _ corebus.IdentityController = (*Controller)(nil)

// Register records a new durable identity and projects it onto the runtime
// table when it is routable immediately.
func (c *Controller) Register(id corebus.Identity) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id.WorkerID == "" {
		return fmt.Errorf("busidentity: identity has no worker id")
	}
	if _, ok, err := c.store.Load(id.WorkerID); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("busidentity: identity %s already registered", id.WorkerID)
	}
	if err := c.store.Save(id.WorkerID, id); err != nil {
		return err
	}
	if err := c.projectLocked(id); err != nil {
		_ = c.store.Delete(id.WorkerID)
		return err
	}
	return nil
}

// SeedIdentity ensures id exists in the identity module, resolving the initial
// ACL from the type defaults overridden by the creation seed. An existing
// durable record keeps its non-nil grants (including an explicit deny-all);
// only legacy nil grant fields are filled once. The live runtime projection is
// refreshed in both cases, and created reports whether a new record was written.
func (c *Controller) SeedIdentity(id corebus.Identity, defaults, seed corebus.IdentitySeed) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id.WorkerID == "" {
		return false, fmt.Errorf("busidentity: identity has no worker id")
	}
	resolved := corebus.ResolveIdentitySeed(defaults, seed)
	cur, ok, err := c.store.Load(id.WorkerID)
	if err != nil {
		return false, err
	}
	if !ok {
		idt := id
		if len(resolved.PublishAllow) > 0 {
			idt.PublishAllow = resolved.PublishAllow
		}
		if len(resolved.SubscribeAllow) > 0 {
			idt.SubscribeAllow = resolved.SubscribeAllow
		}
		if len(resolved.AcceptFrom) > 0 {
			idt.AcceptFrom = resolved.AcceptFrom
		}
		if err := c.store.Save(id.WorkerID, idt); err != nil {
			return false, err
		}
		if err := c.projectLocked(idt); err != nil {
			_ = c.store.Delete(id.WorkerID)
			return false, err
		}
		return true, nil
	}
	prev := cur
	changed := false
	if cur.PublishAllow == nil && len(resolved.PublishAllow) > 0 {
		cur.PublishAllow = resolved.PublishAllow
		changed = true
	}
	if cur.SubscribeAllow == nil && len(resolved.SubscribeAllow) > 0 {
		cur.SubscribeAllow = resolved.SubscribeAllow
		changed = true
	}
	if changed {
		if err := c.store.Save(cur.WorkerID, cur); err != nil {
			return false, err
		}
	}
	if err := c.projectLocked(cur); err != nil {
		if changed {
			_ = c.store.Save(prev.WorkerID, prev)
		}
		return false, err
	}
	return false, nil
}

// Unregister removes the durable identity and every live projection. An unknown
// id is a no-op.
func (c *Controller) Unregister(workerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok, err := c.store.Load(workerID); err != nil {
		return err
	} else if ok {
		if err := c.store.Delete(workerID); err != nil {
			return err
		}
	}
	if c.runtime != nil {
		if _, ok := c.runtime.Lookup(workerID); ok {
			return c.runtime.Revoke(workerID)
		}
	}
	return nil
}

// UpdateACL replaces the identity's publish/subscribe grants and re-projects
// the change for routable identities.
func (c *Controller) UpdateACL(workerID string, publish []event.PublishPattern, subscribe []event.EventPattern) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idt, ok, err := c.store.Load(workerID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	prev := idt
	idt.PublishAllow = publish
	idt.SubscribeAllow = subscribe
	if err := c.store.Save(workerID, idt); err != nil {
		return err
	}
	if err := c.projectLocked(idt); err != nil {
		_ = c.store.Save(prev.WorkerID, prev)
		return err
	}
	return nil
}

// Lookup returns the public identity view.
func (c *Controller) Lookup(workerID string) (corebus.Identity, bool) {
	idt, ok, err := c.store.Load(workerID)
	if err != nil {
		return corebus.Identity{}, false
	}
	return idt, ok
}

// List returns all durable identities sorted by worker id.
func (c *Controller) List() []corebus.Identity {
	ids, err := c.store.All()
	if err != nil {
		return nil
	}
	return ids
}

// Seed projects every durable identity onto the runtime table at startup,
// skipping archived workers.
func (c *Controller) Seed(exclude []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	skip := make(map[string]bool, len(exclude))
	for _, id := range exclude {
		skip[id] = true
	}
	ids, err := c.store.All()
	if err != nil {
		return err
	}
	for _, idt := range ids {
		if skip[idt.WorkerID] {
			continue
		}
		if err := c.projectLocked(idt); err != nil {
			return fmt.Errorf("busidentity: seed %s: %w", idt.WorkerID, err)
		}
	}
	return nil
}

// Project re-applies one durable identity to the runtime table (for restore
// paths after a projection was deliberately dropped).
func (c *Controller) Project(workerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idt, ok, err := c.store.Load(workerID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	return c.projectLocked(idt)
}

// projectLocked makes the runtime table match id. Caller holds c.mu.
func (c *Controller) projectLocked(id corebus.Identity) error {
	if c.runtime == nil {
		return nil
	}
	if cur, ok := c.runtime.Lookup(id.WorkerID); ok {
		if cur.Type != id.Type || cur.Remote != id.Remote {
			if err := c.runtime.Revoke(id.WorkerID); err != nil {
				return err
			}
			return c.runtime.Register(id)
		}
		return c.runtime.Update(id.WorkerID, id.PublishAllow, id.SubscribeAllow)
	}
	return c.runtime.Register(id)
}
