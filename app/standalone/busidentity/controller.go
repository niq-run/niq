// Package busidentity is the standalone deployment's local implementation of
// bus.IdentityController. It owns the durable identity record and its private
// credential together with the live runtime projection, updating both inside
// one in-process critical section (the standalone counterpart of a database
// transaction in the distributed identity service).
package busidentity

import (
	"fmt"
	"sync"
	"time"

	"github.com/niq-run/niq/app/standalone/store/identity"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// PersistentCredentialTTL is the lifetime of a durable credential issued for a
// remotely connected worker. The token is signed and stored privately by this
// controller so restarts can reuse it until rotation/revocation.
const PersistentCredentialTTL = 180 * 24 * time.Hour

// Controller implements bus.IdentityController over the standalone identity
// file and the runtime IdentityTable. One mutex serializes durable + live
// updates; callers never see a separate Store or Registry.
type Controller struct {
	mu        sync.Mutex
	store     *identity.Store
	runtime   eventbus.IdentityTable
	signer    *eventbus.TokenSigner
	ephemeral map[string]string
}

// New wires a local identity controller.
func New(store *identity.Store, runtime eventbus.IdentityTable, signer *eventbus.TokenSigner) *Controller {
	return &Controller{store: store, runtime: runtime, signer: signer, ephemeral: map[string]string{}}
}

var _ corebus.IdentityController = (*Controller)(nil)

// Register records a durable identity and projects it onto the runtime table
// when it is routable immediately. A remote identity without a credential yet
// (managed child awaiting launch) is not projected until its temporary identity
// is registered by provisioning.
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
	if err := c.store.SaveRecord(identity.Record{Identity: id}); err != nil {
		return err
	}
	if err := c.projectLocked(id, ""); err != nil {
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
	rec, ok, err := c.store.LoadRecord(id.WorkerID)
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
		if err := c.store.SaveRecord(identity.Record{Identity: idt}); err != nil {
			return false, err
		}
		if err := c.projectLocked(idt, ""); err != nil {
			_ = c.store.Delete(id.WorkerID)
			return false, err
		}
		return true, nil
	}
	prev := rec
	changed := false
	if rec.PublishAllow == nil && len(resolved.PublishAllow) > 0 {
		rec.PublishAllow = resolved.PublishAllow
		changed = true
	}
	if rec.SubscribeAllow == nil && len(resolved.SubscribeAllow) > 0 {
		rec.SubscribeAllow = resolved.SubscribeAllow
		changed = true
	}
	if changed {
		if err := c.store.SaveRecord(rec); err != nil {
			return false, err
		}
	}
	if err := c.projectLocked(rec.Identity, rec.Credential); err != nil {
		if changed {
			_ = c.store.SaveRecord(prev)
		}
		return false, err
	}
	return false, nil
}

// Unregister removes the durable identity and its private credential, and
// removes any live projection (including a temporary process-lifetime identity).
// An unknown id is a no-op.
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
	c.forgetEphemeralLocked(workerID)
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
	rec, ok, err := c.store.LoadRecord(workerID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	prev := rec
	rec.PublishAllow = publish
	rec.SubscribeAllow = subscribe
	if err := c.store.SaveRecord(rec); err != nil {
		return err
	}
	if err := c.projectLocked(rec.Identity, rec.Credential); err != nil {
		_ = c.store.SaveRecord(prev)
		return err
	}
	return nil
}

// IssueCredential generates and stores a fresh signed credential, revoking the
// previous one when it is still verifiable, and projects the identity.
func (c *Controller) IssueCredential(workerID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.signer == nil {
		return "", fmt.Errorf("busidentity: no token signer configured")
	}
	rec, ok, err := c.store.LoadRecord(workerID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	c.revokeTokenLocked(rec.Credential)
	tok, err := c.signer.Mint(workerID, PersistentCredentialTTL)
	if err != nil {
		return "", err
	}
	if err := c.store.SetCredential(workerID, tok); err != nil {
		return "", err
	}
	rec.Credential = tok
	if err := c.projectLocked(rec.Identity, tok); err != nil {
		_ = c.store.SetCredential(workerID, "")
		return "", err
	}
	return tok, nil
}

// RevokeCredential invalidates the current credential and clears the stored
// secret, keeping the identity record and grants intact.
func (c *Controller) RevokeCredential(workerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok, err := c.store.LoadRecord(workerID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	c.revokeTokenLocked(rec.Credential)
	return c.store.SetCredential(workerID, "")
}

// Lookup returns the public identity view (no credentials).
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

// ── standalone-only helpers (not part of IdentityController) ──

// Credential returns the current private credential for UI/provisioning use on
// this single-host deployment. It is deliberately absent from the shared
// IdentityController contract.
func (c *Controller) Credential(workerID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tok, ok := c.ephemeral[workerID]; ok {
		return tok, tok != ""
	}
	return c.store.Credential(workerID)
}

// RememberEphemeral keeps a connection-scoped credential in memory only. It is
// never persisted and disappears when the worker's connection ends.
func (c *Controller) RememberEphemeral(workerID, credential string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if workerID == "" {
		return fmt.Errorf("busidentity: ephemeral credential has no worker id")
	}
	if old, ok := c.ephemeral[workerID]; ok {
		c.revokeTokenLocked(old)
	}
	c.ephemeral[workerID] = credential
	return nil
}

// ForgetEphemeral revokes and drops a connection-scoped credential. Unknown ids
// are a no-op.
func (c *Controller) ForgetEphemeral(workerID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgetEphemeralLocked(workerID)
}

func (c *Controller) forgetEphemeralLocked(workerID string) {
	if tok, ok := c.ephemeral[workerID]; ok {
		c.revokeTokenLocked(tok)
		delete(c.ephemeral, workerID)
	}
}

// Seed projects every durable identity onto the runtime table at startup,
// skipping archived workers and remote identities waiting for a launch
// credential. It is the standalone startup step that replaces busctl.Seed.
func (c *Controller) Seed(exclude []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	skip := make(map[string]bool, len(exclude))
	for _, id := range exclude {
		skip[id] = true
	}
	recs, err := c.store.AllRecords()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if skip[rec.WorkerID] {
			continue
		}
		if err := c.projectLocked(rec.Identity, rec.Credential); err != nil {
			return fmt.Errorf("busidentity: seed %s: %w", rec.WorkerID, err)
		}
	}
	return nil
}

// Project re-applies one durable identity to the runtime table (for restore
// paths after a projection was deliberately dropped).
func (c *Controller) Project(workerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok, err := c.store.LoadRecord(workerID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("busidentity: identity %s not found", workerID)
	}
	return c.projectLocked(rec.Identity, rec.Credential)
}

// projectLocked makes the runtime table match id, skipping identities whose
// live projection is deferred to temporary process provisioning. Caller holds c.mu.
func (c *Controller) projectLocked(id corebus.Identity, credential string) error {
	if c.runtime == nil {
		return nil
	}
	if id.Remote && credential == "" {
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

// revokeTokenLocked records the token's jti as revoked when it can still be
// parsed/verified. Expired or malformed tokens need no revocation record.
func (c *Controller) revokeTokenLocked(token string) {
	if token == "" || c.signer == nil {
		return
	}
	if claims, err := c.signer.Verify(token); err == nil {
		c.signer.Revoke(claims.JTI)
	}
}
