// Package identity is the standalone form's durable bus identity file:
// identities.json, one per project. It owns the public identity/ACL format;
// credentials belong to gateway/auth and are never stored here.
package identity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
)

// Record is one durable identity. The type is kept for migration callers; it
// contains only the public identity and ACL, no private credential.
type Record struct {
	corebus.Identity
}

// Store is a JSON-file durable identity store: read once on construction,
// rewritten atomically on every mutation, reads served from memory.
type Store struct {
	mu   sync.RWMutex
	path string
	ids  map[string]corebus.Identity
}

// New opens (or creates) the identity file at path.
func New(path string) (*Store, error) {
	s := &Store{
		path: path,
		ids:  map[string]corebus.Identity{},
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("identity store: create dir: %w", err)
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("identity store: read %s: %w", path, err)
	}
	var file identityFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("identity store: parse %s: %w", path, err)
	}
	for _, rec := range file.Identities {
		s.ids[rec.WorkerID] = rec.Identity
	}
	return s, nil
}

// Load returns the public identity view.
func (s *Store) Load(id string) (corebus.Identity, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idt, ok := s.ids[id]
	return idt, ok, nil
}

// Save records the public identity view.
func (s *Store) Save(id string, idt corebus.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids[id] = idt
	return s.persistLocked()
}

// Delete removes an identity.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
	return s.persistLocked()
}

// All returns the public identity views, sorted by worker id.
func (s *Store) All() ([]corebus.Identity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]corebus.Identity, 0, len(s.ids))
	for _, id := range s.ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerID < out[j].WorkerID })
	return out, nil
}

// Merge merges identities into the identity file at path. It writes the file
// even when the merge is empty (its presence marks the migration done).
func Merge(path string, ids []corebus.Identity) error {
	store, err := New(path)
	if err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, id := range ids {
		store.ids[id.WorkerID] = id
	}
	return store.persistLocked()
}

// MergeRecords merges identity records into the file at path.
func MergeRecords(path string, recs []Record) error {
	store, err := New(path)
	if err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, rec := range recs {
		store.ids[rec.WorkerID] = rec.Identity
	}
	return store.persistLocked()
}

type identityFile struct {
	SchemaVersion int      `json:"schema_version"`
	Identities    []Record `json:"identities"`
}

// persistLocked writes the file through a unique temp + rename, so a crash
// never leaves half an identity file. The caller holds s.mu.
func (s *Store) persistLocked() error {
	recs := make([]Record, 0, len(s.ids))
	for _, id := range s.ids {
		recs = append(recs, Record{Identity: id})
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].WorkerID < recs[j].WorkerID })
	raw, err := json.MarshalIndent(identityFile{SchemaVersion: 1, Identities: recs}, "", "  ")
	if err != nil {
		return fmt.Errorf("identity store: marshal: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("identity store: temp for %s: %w", s.path, err)
	}
	tmp := f.Name()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("identity store: write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("identity store: write %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("identity store: chmod %s: %w", s.path, err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("identity store: rename %s: %w", s.path, err)
	}
	return nil
}
