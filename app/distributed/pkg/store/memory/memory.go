// Package memory provides in-memory store implementations for the skeleton.
package memory

import (
	"sync"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

// Store implements all four store interfaces. Replace with real adapters when
// Postgres / Redis are wired in.
type Store struct {
	mu          sync.Mutex
	manifests   map[string]contract.Manifest
	events      []contract.EventView
	assignments map[string]contract.Assignment
	hosted      map[string]contract.WorkerView
}

// New creates an empty Store.
func New() *Store {
	return &Store{
		manifests:   make(map[string]contract.Manifest),
		assignments: make(map[string]contract.Assignment),
		hosted:      make(map[string]contract.WorkerView),
	}
}

// Save stores a manifest.
func (s *Store) Save(m contract.Manifest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifests[m.ID] = m
	return nil
}

// GetManifest returns a manifest by id.
func (s *Store) GetManifest(id string) (contract.Manifest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.manifests[id]
	return m, ok
}

// List returns all manifests.
func (s *Store) ListManifests() []contract.Manifest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contract.Manifest, 0, len(s.manifests))
	for _, m := range s.manifests {
		out = append(out, m)
	}
	return out
}

// Append records an event.
func (s *Store) Append(e contract.EventView) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	return nil
}

// Query returns the latest events, optionally filtered by worker id.
func (s *Store) Query(workerID string, limit int) []contract.EventView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contract.EventView, 0, limit)
	for i := len(s.events) - 1; i >= 0 && len(out) < limit; i-- {
		if workerID == "" || s.events[i].WorkerID == workerID {
			out = append(out, s.events[i])
		}
	}
	return out
}

// Set records a placement.
func (s *Store) Set(a contract.Assignment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assignments[a.WorkerID] = a
	return nil
}

// GetAssignment returns a placement by worker id.
func (s *Store) GetAssignment(id string) (contract.Assignment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.assignments[id]
	return a, ok
}

// List returns all placements.
func (s *Store) ListAssignments() []contract.Assignment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contract.Assignment, 0, len(s.assignments))
	for _, a := range s.assignments {
		out = append(out, a)
	}
	return out
}

// Start records a hosted worker. It returns false for an older generation.
func (s *Store) Start(w contract.WorkerView) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.hosted[w.WorkerID]; ok && cur.Generation >= w.Generation {
		return false
	}
	s.hosted[w.WorkerID] = w
	return true
}

// List returns all hosted workers.
func (s *Store) ListWorkers() []contract.WorkerView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contract.WorkerView, 0, len(s.hosted))
	for _, w := range s.hosted {
		out = append(out, w)
	}
	return out
}
