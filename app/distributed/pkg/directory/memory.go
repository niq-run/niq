// Package directory provides the distributed worker-directory contract types
// and an in-memory implementation used by the skeleton and tests.
package directory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

var (
	// ErrNoRuntime reports that no live runtime is registered for placement.
	ErrNoRuntime = errors.New("directory: no runtime available")
	// ErrNoOwner reports that the worker has no active owner lease.
	ErrNoOwner = errors.New("directory: worker has no owner")
	// ErrEpochMismatch reports that an owner mutation named a stale epoch.
	ErrEpochMismatch = errors.New("directory: owner epoch mismatch")
)

// Memory is an in-memory coreworker.Directory implementation. It is the
// reference behavior for the worker-directory service and is safe for
// concurrent use.
type Memory struct {
	mu       sync.Mutex
	now      func() time.Time
	owners   map[string]coreworker.Owner
	epochs   map[string]uint64
	runtimes map[string]coreworker.RuntimeInfo
}

// NewMemory creates an empty in-memory directory.
func NewMemory() *Memory {
	return &Memory{
		now:      time.Now,
		owners:   map[string]coreworker.Owner{},
		epochs:   map[string]uint64{},
		runtimes: map[string]coreworker.RuntimeInfo{},
	}
}

// SetNow injects a clock for tests.
func (d *Memory) SetNow(now func() time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	d.now = now
}

func (d *Memory) Lookup(_ context.Context, workerID string) (coreworker.Owner, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.owners[workerID]
	if !ok {
		return coreworker.Owner{}, false, nil
	}
	if !o.ExpiresAt.After(d.now()) {
		delete(d.owners, workerID)
		return coreworker.Owner{}, false, nil
	}
	return o, true, nil
}

func (d *Memory) Runtime(_ context.Context, runtimeID string) (coreworker.RuntimeInfo, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rt, ok := d.runtimes[runtimeID]
	if !ok {
		return coreworker.RuntimeInfo{}, false, nil
	}
	return cloneRuntime(rt), true, nil
}

func (d *Memory) EnsureOwner(_ context.Context, workerID string, ttl time.Duration) (coreworker.Owner, error) {
	if workerID == "" {
		return coreworker.Owner{}, fmt.Errorf("directory: worker id is required")
	}
	if ttl <= 0 {
		return coreworker.Owner{}, fmt.Errorf("directory: ttl must be positive")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if o, ok := d.owners[workerID]; ok && o.ExpiresAt.After(now) {
		return o, nil
	}
	if len(d.runtimes) == 0 {
		return coreworker.Owner{}, ErrNoRuntime
	}
	ids := make([]string, 0, len(d.runtimes))
	for id := range d.runtimes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	d.epochs[workerID]++
	o := coreworker.Owner{
		WorkerID:  workerID,
		RuntimeID: ids[0],
		Epoch:     d.epochs[workerID],
		ExpiresAt: now.Add(ttl),
	}
	d.owners[workerID] = o
	return o, nil
}

func (d *Memory) RenewOwner(_ context.Context, workerID string, epoch uint64, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("directory: ttl must be positive")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	o, ok := d.owners[workerID]
	if !ok || !o.ExpiresAt.After(now) {
		delete(d.owners, workerID)
		return ErrNoOwner
	}
	if o.Epoch != epoch {
		return ErrEpochMismatch
	}
	o.ExpiresAt = now.Add(ttl)
	d.owners[workerID] = o
	return nil
}

func (d *Memory) ReleaseOwner(_ context.Context, workerID string, epoch uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.owners[workerID]
	if !ok {
		return nil
	}
	if o.Epoch != epoch {
		return ErrEpochMismatch
	}
	delete(d.owners, workerID)
	return nil
}

func (d *Memory) RegisterRuntime(_ context.Context, info coreworker.RuntimeInfo) error {
	if info.RuntimeID == "" {
		return fmt.Errorf("directory: runtime id is required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if info.LastSeen.IsZero() {
		info.LastSeen = d.now()
	}
	d.runtimes[info.RuntimeID] = cloneRuntime(info)
	return nil
}

func (d *Memory) HeartbeatRuntime(_ context.Context, runtimeID string, capacity int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	rt, ok := d.runtimes[runtimeID]
	if !ok {
		return ErrNoRuntime
	}
	rt.LastSeen = d.now()
	if capacity > 0 {
		rt.Capacity = capacity
	}
	d.runtimes[runtimeID] = rt
	return nil
}

func (d *Memory) Runtimes(_ context.Context) ([]coreworker.RuntimeInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := make([]string, 0, len(d.runtimes))
	for id := range d.runtimes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]coreworker.RuntimeInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneRuntime(d.runtimes[id]))
	}
	return out, nil
}

func cloneRuntime(rt coreworker.RuntimeInfo) coreworker.RuntimeInfo {
	if rt.Labels != nil {
		labels := make(map[string]string, len(rt.Labels))
		for k, v := range rt.Labels {
			labels[k] = v
		}
		rt.Labels = labels
	}
	return rt
}

var _ coreworker.Directory = (*Memory)(nil)
