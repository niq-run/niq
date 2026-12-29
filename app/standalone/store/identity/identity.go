// Package identity is the standalone form's durable bus identity file:
// identities.json, one per project. It owns the file format and keeps each
// identity's public view and its private credential together in one durable
// record; the local IdentityController uses it as its durable side.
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

// Record is one durable identity: the public identity view plus the
// controller-private credential. Credentials are never returned as part of the
// public Identity view; they live here only so the local controller can persist
// and revoke them.
type Record struct {
	corebus.Identity
	Credential string `json:"credential,omitempty"`
}

// Store is a JSON-file durable identity store: read once on construction,
// rewritten atomically on every mutation, reads served from memory. The file is
// the durable source; there is no second copy.
type Store struct {
	mu    sync.RWMutex
	path  string
	ids   map[string]corebus.Identity
	creds map[string]string
}

// New opens (or creates) the identity file at path.
func New(path string) (*Store, error) {
	s := &Store{
		path:  path,
		ids:   map[string]corebus.Identity{},
		creds: map[string]string{},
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
		if rec.Credential != "" {
			s.creds[rec.WorkerID] = rec.Credential
		}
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

// LoadRecord returns the identity and its private credential.
func (s *Store) LoadRecord(id string) (Record, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idt, ok := s.ids[id]
	if !ok {
		return Record{}, false, nil
	}
	return Record{Identity: idt, Credential: s.creds[id]}, true, nil
}

// Save records the public identity view, preserving any existing credential.
func (s *Store) Save(id string, idt corebus.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids[id] = idt
	return s.persistLocked()
}

// SaveRecord records both the public identity and its private credential.
// An empty Credential clears any stored credential.
func (s *Store) SaveRecord(rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids[rec.WorkerID] = rec.Identity
	if rec.Credential == "" {
		delete(s.creds, rec.WorkerID)
	} else {
		s.creds[rec.WorkerID] = rec.Credential
	}
	return s.persistLocked()
}

// SetCredential stores the controller-private credential for an existing
// identity.
func (s *Store) SetCredential(id, credential string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ids[id]; !ok {
		return fmt.Errorf("identity store: identity %s not found", id)
	}
	if credential == "" {
		delete(s.creds, id)
	} else {
		s.creds[id] = credential
	}
	return s.persistLocked()
}

// Credential returns the controller-private credential for id.
func (s *Store) Credential(id string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cred, ok := s.creds[id]
	return cred, ok && cred != ""
}

// Delete removes an identity and its credential.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
	delete(s.creds, id)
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

// AllRecords returns every identity with its private credential, sorted by
// worker id.
func (s *Store) AllRecords() ([]Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Record, 0, len(s.ids))
	for key, id := range s.ids {
		out = append(out, Record{Identity: id, Credential: s.creds[key]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerID < out[j].WorkerID })
	return out, nil
}

// Merge merges public identities into the identity file at path, preserving
// existing credentials for those ids where present. It writes the file even
// when the merge is empty (its presence marks the migration done).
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

// MergeRecords merges records (identity + explicit credential) into the file at
// path. Used by migrations that carry a legacy credential.
func MergeRecords(path string, recs []Record) error {
	store, err := New(path)
	if err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, rec := range recs {
		store.ids[rec.WorkerID] = rec.Identity
		if rec.Credential == "" {
			delete(store.creds, rec.WorkerID)
		} else {
			store.creds[rec.WorkerID] = rec.Credential
		}
	}
	return store.persistLocked()
}

type identityFile struct {
	SchemaVersion int      `json:"schema_version"`
	Identities    []Record `json:"identities"`
}

// persistLocked writes the file through a temp file + rename, so a crash never
// leaves half an identity file. The caller holds s.mu.
func (s *Store) persistLocked() error {
	recs := make([]Record, 0, len(s.ids))
	for key, id := range s.ids {
		recs = append(recs, Record{Identity: id, Credential: s.creds[key]})
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].WorkerID < recs[j].WorkerID })
	raw, err := json.MarshalIndent(identityFile{SchemaVersion: 1, Identities: recs}, "", "  ")
	if err != nil {
		return fmt.Errorf("identity store: marshal: %w", err)
	}
	// A unique temp name, not path+".tmp": the gateway and the project process
	// both merge identities during startup, and a shared temp file lets one
	// rename pull the file out from under the other.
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
