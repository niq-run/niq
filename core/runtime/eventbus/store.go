package eventbus

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
)

// MemoryStore implements both event.AppendStore and event.Store
// using an in-memory slice. It is the simplest possible event store,
// suitable for development and single-process deployments.
type MemoryStore struct {
	mu     sync.RWMutex
	events []event.Event
}

// NewMemoryStore creates an empty in-memory event store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		events: make([]event.Event, 0, 256),
	}
}

// Append implements event.AppendStore.
func (s *MemoryStore) Append(ctx context.Context, events ...event.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, events...)
	return nil
}

// List implements event.Store.
func (s *MemoryStore) List(ctx context.Context, workerID string, opts event.QueryOpts) ([]event.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Pagination by insertion order (index into s.events): events are appended as
	// they occur, so this is the deterministic chronological order — same rationale
	// as the SQLite store's rowid ordering.
	afterIdx, beforeIdx := -1, -1
	if opts.AfterID != "" {
		for i, e := range s.events {
			if e.ID == opts.AfterID {
				afterIdx = i
				break
			}
		}
	}
	if opts.BeforeID != "" {
		for i, e := range s.events {
			if e.ID == opts.BeforeID {
				beforeIdx = i
				break
			}
		}
	}

	var result []event.Event
	allWorkers := workerID == "*"
	for idx, e := range s.events {
		idOK := allWorkers || e.WorkerId == workerID || e.TargetWorkerID == workerID || workerInRecipients(e, workerID)
		if len(opts.WorkerIDs) > 0 {
			idOK = workerMatchesAny(e, opts.WorkerIDs, opts.WorkerRoles)
		}
		if !idOK {
			continue
		}
		if opts.TraceID != "" && e.TraceID != opts.TraceID {
			continue
		}
		if opts.RequestID != "" && e.RequestId != opts.RequestID {
			continue
		}
		if opts.Since > 0 && e.Timestamp < opts.Since {
			continue
		}
		if len(opts.Types) > 0 && !slices.Contains(opts.Types, string(e.Type)) {
			continue
		}
		if hiddenType(string(e.Type), opts.ExcludeTypes, opts.ExcludeTypePrefixes, opts.KeepTypes) {
			continue
		}
		// Insertion-order pagination: strictly after/before the anchor index.
		if afterIdx >= 0 && idx <= afterIdx {
			continue
		}
		if beforeIdx >= 0 && idx >= beforeIdx {
			continue
		}
		result = append(result, e)
	}

	if opts.Desc {
		for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
			result[i], result[j] = result[j], result[i]
		}
	}

	if opts.Limit > 0 && len(result) > opts.Limit {
		result = result[:opts.Limit]
	}
	return result, nil
}

// Get implements event.Store: a linear scan by event ID over the
// in-memory list (the slice is insertion-ordered and append-mostly; a point
// lookup is rare compared to List). Returns (event, false) when absent.
func (s *MemoryStore) Get(ctx context.Context, id string) (event.Event, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.events {
		if e.ID == id {
			return e, true, nil
		}
	}
	return event.Event{}, false, nil
}

// workerInRecipients reports whether the given worker ID appears in the
// event's Recipients list. Recipients is populated by the Router during
// routing to indicate which workers received the event.
func workerInRecipients(e event.Event, id string) bool {
	for _, r := range e.Recipients {
		if r == id {
			return true
		}
	}
	return false
}

// workerMatchesAny reports whether the event involves any of the given worker
// IDs on at least one of the requested roles (sent = source/delegator,
// received = target/recipient, origin = indirect producer; empty roles means
// all).
// hiddenType reports whether an event type is hidden by the blacklist:
// excluded by exact or prefix match, unless explicitly kept. Kept mirrors the
// eventbus api package's rule so memory and SQLite stores filter identically.
func hiddenType(t string, exclude, prefixes, keep []string) bool {
	if slices.Contains(keep, t) {
		return false
	}
	if slices.Contains(exclude, t) {
		return true
	}
	for _, p := range prefixes {
		if len(p) > 0 && strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func workerMatchesAny(e event.Event, ids, roles []string) bool {
	sent := len(roles) == 0 || slices.Contains(roles, event.RoleSent)
	received := len(roles) == 0 || slices.Contains(roles, event.RoleReceived)
	origin := len(roles) == 0 || slices.Contains(roles, event.RoleOrigin)
	for _, id := range ids {
		if sent && (e.WorkerId == id || e.DelegatorID == id) {
			return true
		}
		if received && (e.TargetWorkerID == id || workerInRecipients(e, id)) {
			return true
		}
		if origin && e.OriginWorkerID == id {
			return true
		}
	}
	return false
}

// Compile-time checks.
var _ event.AppendStore = (*MemoryStore)(nil)
var _ event.Store = (*MemoryStore)(nil)
