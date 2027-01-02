// Package directoryregistry implements standalone's local activation directory:
// owner leases, per-worker epoch fencing, runtime endpoints and the worker
// roster metadata that discovery/read-model layers can query. It is the local
// counterpart of the distributed worker-directory service.
package directoryregistry

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Config configures a local Registry.
//
// RuntimeID/Endpoint describe the single in-process runtime that owns workers in
// this standalone process. When RuntimeID is empty the default
// "standalone-local" runtime is registered with Endpoint "in-process".
//
// A zero TTL on EnsureOwner/RenewOwner means the local owner does not expire; a
// positive TTL is honored (useful for tests and for future idle/lease policies).
type Config struct {
	RuntimeID string
	Endpoint  string
	Labels    map[string]string
	Capacity  int
	Now       func() time.Time
}

// Profile is the read-only roster metadata for one worker. It is deliberately
// separate from ownership: activation lease/epoch is the authority for "is this
// worker active", while Profile carries the discoverable description.
type Profile struct {
	WorkerID    string `json:"worker_id"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	State       string `json:"state,omitempty"`
}

// Registry is a thread-safe in-memory coreworker.Directory implementation used
// by the standalone deployment. It also stores roster profiles so the
// DirectoryWorker can read a single local authority instead of maintaining a
// parallel map learned from broadcasts.
type Registry struct {
	mu       sync.Mutex
	now      func() time.Time
	owners   map[string]coreworker.Owner
	epochs   map[string]uint64
	runtimes map[string]coreworker.RuntimeInfo
	profiles map[string]Profile
}

var _ coreworker.Directory = (*Registry)(nil)

// New creates a local directory and registers its single standalone runtime.
func New(cfg Config) *Registry {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	r := &Registry{
		now:      now,
		owners:   map[string]coreworker.Owner{},
		epochs:   map[string]uint64{},
		runtimes: map[string]coreworker.RuntimeInfo{},
		profiles: map[string]Profile{},
	}
	runtimeID := cfg.RuntimeID
	if runtimeID == "" {
		runtimeID = "standalone-local"
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = "in-process"
	}
	r.runtimes[runtimeID] = coreworker.RuntimeInfo{
		RuntimeID: runtimeID,
		Endpoint:  endpoint,
		Labels:    cloneLabels(cfg.Labels),
		Capacity:  cfg.Capacity,
		LastSeen:  now(),
	}
	return r
}

// SetNow replaces the clock (tests).
func (r *Registry) SetNow(now func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	r.now = now
}

func (r *Registry) expired(o coreworker.Owner, now time.Time) bool {
	return !o.ExpiresAt.IsZero() && !o.ExpiresAt.After(now)
}

func (r *Registry) Lookup(_ context.Context, workerID string) (coreworker.Owner, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.owners[workerID]
	if !ok {
		return coreworker.Owner{}, false, nil
	}
	if r.expired(o, r.now()) {
		delete(r.owners, workerID)
		return coreworker.Owner{}, false, nil
	}
	return o, true, nil
}

// Active reports whether workerID currently has a live owner lease.
func (r *Registry) Active(workerID string) bool {
	_, ok, _ := r.Lookup(context.Background(), workerID)
	return ok
}

func (r *Registry) Runtime(_ context.Context, runtimeID string) (coreworker.RuntimeInfo, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.runtimes[runtimeID]
	if !ok {
		return coreworker.RuntimeInfo{}, false, nil
	}
	return cloneRuntime(rt), true, nil
}

func (r *Registry) EnsureOwner(_ context.Context, workerID string, ttl time.Duration) (coreworker.Owner, error) {
	if workerID == "" {
		return coreworker.Owner{}, fmt.Errorf("directory: worker id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if o, ok := r.owners[workerID]; ok && !r.expired(o, now) {
		return o, nil
	}
	if len(r.runtimes) == 0 {
		return coreworker.Owner{}, coreworker.ErrNoRuntime
	}
	ids := make([]string, 0, len(r.runtimes))
	for id := range r.runtimes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	r.epochs[workerID]++
	o := coreworker.Owner{
		WorkerID:  workerID,
		RuntimeID: ids[0],
		Epoch:     r.epochs[workerID],
	}
	if ttl > 0 {
		o.ExpiresAt = now.Add(ttl)
	}
	r.owners[workerID] = o
	if p, ok := r.profiles[workerID]; ok {
		p.State = "active"
		r.profiles[workerID] = p
	}
	return o, nil
}

func (r *Registry) RenewOwner(_ context.Context, workerID string, epoch uint64, ttl time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	o, ok := r.owners[workerID]
	if !ok || r.expired(o, now) {
		delete(r.owners, workerID)
		return coreworker.ErrNoOwner
	}
	if o.Epoch != epoch {
		return coreworker.ErrEpochMismatch
	}
	if ttl > 0 {
		o.ExpiresAt = now.Add(ttl)
	} else {
		o.ExpiresAt = time.Time{}
	}
	r.owners[workerID] = o
	return nil
}

func (r *Registry) ReleaseOwner(_ context.Context, workerID string, epoch uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.owners[workerID]
	if !ok {
		return nil
	}
	if o.Epoch != epoch {
		return coreworker.ErrEpochMismatch
	}
	delete(r.owners, workerID)
	if p, ok := r.profiles[workerID]; ok {
		p.State = "inactive"
		r.profiles[workerID] = p
	}
	return nil
}

func (r *Registry) RegisterRuntime(_ context.Context, info coreworker.RuntimeInfo) error {
	if info.RuntimeID == "" {
		return fmt.Errorf("directory: runtime id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if info.LastSeen.IsZero() {
		info.LastSeen = r.now()
	}
	r.runtimes[info.RuntimeID] = cloneRuntime(info)
	return nil
}

func (r *Registry) HeartbeatRuntime(_ context.Context, runtimeID string, capacity int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.runtimes[runtimeID]
	if !ok {
		return coreworker.ErrNoRuntime
	}
	rt.LastSeen = r.now()
	if capacity > 0 {
		rt.Capacity = capacity
	}
	r.runtimes[runtimeID] = rt
	return nil
}

func (r *Registry) Runtimes(_ context.Context) ([]coreworker.RuntimeInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.runtimes))
	for id := range r.runtimes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]coreworker.RuntimeInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneRuntime(r.runtimes[id]))
	}
	return out, nil
}

// SetProfile records or replaces discoverable roster metadata for workerID.
func (r *Registry) SetProfile(p Profile) {
	if p.WorkerID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.profiles[p.WorkerID]; ok {
		if p.Type == "" {
			p.Type = old.Type
		}
		if p.Description == "" {
			p.Description = old.Description
		}
		if p.State == "" {
			p.State = old.State
		}
	}
	r.profiles[p.WorkerID] = p
}

// DeleteProfile removes roster metadata for workerID.
func (r *Registry) DeleteProfile(workerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.profiles, workerID)
}

// Profiles returns the current roster metadata sorted by worker id. Active
// state is reconciled from the owner table so callers do not have to consult
// two sources.
func (r *Registry) Profiles() []Profile {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	ids := make([]string, 0, len(r.profiles))
	for id := range r.profiles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Profile, 0, len(ids))
	for _, id := range ids {
		p := r.profiles[id]
		if o, ok := r.owners[id]; ok && !r.expired(o, now) {
			p.State = "active"
		} else if p.State == "active" {
			p.State = "inactive"
		}
		out = append(out, p)
	}
	return out
}

func cloneLabels(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneRuntime(rt coreworker.RuntimeInfo) coreworker.RuntimeInfo {
	rt.Labels = cloneLabels(rt.Labels)
	return rt
}
