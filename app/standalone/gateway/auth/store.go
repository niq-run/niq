// Package auth is the standalone gateway's single credential module.
//
// It owns two durable files under gateway/inbound/auth:
//
//   - client.json: gateway caller credentials, discriminated by kind
//     ("basic" and "token").
//   - worker.json: credentials external workers present to connect to a
//     project's bus through the gateway. Every record is project-scoped.
//
// The module authenticates both realms; the identity/bus packages never store
// or verify credentials. Plaintext secrets are returned once at issue time
// and only their SHA-256 digests are persisted.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ClientKindBasic = "basic"
	ClientKindToken = "token"

	WorkerStatusActive  = "active"
	WorkerStatusRevoked = "revoked"
)

// ClientCredential is one gateway caller credential. Basic records hold the
// operator's user/password pair; token records hold the token digest.
type ClientCredential struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Subject   string     `json:"subject,omitempty"`
	User      string     `json:"user,omitempty"`
	Pass      string     `json:"pass,omitempty"`
	Hash      string     `json:"hash,omitempty"`
	CreatedAt time.Time  `json:"created_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// TokenEntry is the public metadata of a client token.
type TokenEntry struct {
	Name      string    `json:"name"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
}

// WorkerCredential is one project-scoped worker credential. Hash is the
// SHA-256 digest of the plaintext secret; the secret itself is never stored.
type WorkerCredential struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"project_id"`
	WorkerID  string     `json:"worker_id"`
	Hash      string     `json:"hash"`
	Status    string     `json:"status"`
	IssuedBy  string     `json:"issued_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
}

// IssuedWorkerCredential is the one-time result of issuing a worker credential.
type IssuedWorkerCredential struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"project_id"`
	WorkerID  string     `json:"worker_id"`
	Secret    string     `json:"credential"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Store owns both credential files. Every operation reads the current files
// (so out-of-band edits by the CLI are noticed immediately) and writes them
// atomically.
type Store struct {
	clientPath string
	workerPath string
	mu         sync.Mutex

	// Ephemeral credentials never belong in worker.json: they live only as
	// long as this gateway process.
	ephemeral map[string]WorkerCredential
}

// Open returns a store over the two files. Missing files are valid empty
// stores; other read errors are returned so a corrupt credential file is not
// silently replaced.
func Open(clientPath, workerPath string) (*Store, error) {
	s := &Store{
		clientPath: clientPath,
		workerPath: workerPath,
		ephemeral:  map[string]WorkerCredential{},
	}
	if err := s.validate(clientPath, "client"); err != nil {
		return nil, err
	}
	if err := s.validate(workerPath, "worker"); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) validate(path, kind string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("auth: read %s store %s: %w", kind, path, err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	if kind == "client" {
		var f clientFile
		if err := json.Unmarshal(b, &f); err != nil {
			return fmt.Errorf("auth: parse client store %s: %w", path, err)
		}
		return nil
	}
	var f workerFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("auth: parse worker store %s: %w", path, err)
	}
	return nil
}

type clientFile struct {
	SchemaVersion int                `json:"schema_version"`
	Credentials   []ClientCredential `json:"credentials"`
}

type workerFile struct {
	SchemaVersion int                `json:"schema_version"`
	Credentials   []WorkerCredential `json:"credentials"`
}

func (s *Store) loadClientsLocked() ([]ClientCredential, error) {
	b, err := os.ReadFile(s.clientPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("auth: read client store: %w", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	var f clientFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("auth: parse client store %s: %w", s.clientPath, err)
	}
	return f.Credentials, nil
}

func (s *Store) loadWorkersLocked() ([]WorkerCredential, error) {
	b, err := os.ReadFile(s.workerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("auth: read worker store: %w", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	var f workerFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("auth: parse worker store %s: %w", s.workerPath, err)
	}
	return f.Credentials, nil
}

func (s *Store) saveClientsLocked(creds []ClientCredential) error {
	sort.Slice(creds, func(i, j int) bool { return creds[i].ID < creds[j].ID })
	return writeJSONAtomic(s.clientPath, clientFile{SchemaVersion: 1, Credentials: creds})
}

func (s *Store) saveWorkersLocked(creds []WorkerCredential) error {
	sort.Slice(creds, func(i, j int) bool {
		if creds[i].ProjectID != creds[j].ProjectID {
			return creds[i].ProjectID < creds[j].ProjectID
		}
		return creds[i].ID < creds[j].ID
	})
	return writeJSONAtomic(s.workerPath, workerFile{SchemaVersion: 1, Credentials: creds})
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SetBasic replaces the operator's basic-auth credential.
func (s *Store) SetBasic(user, pass string) error {
	if user == "" || pass == "" {
		return fmt.Errorf("auth: basic credential requires user and pass")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return err
	}
	next := ClientCredential{
		ID:        "basic:operator",
		Kind:      ClientKindBasic,
		Subject:   user,
		User:      user,
		Pass:      pass,
		CreatedAt: time.Now().UTC(),
	}
	out := creds[:0]
	for _, c := range creds {
		if c.Kind != ClientKindBasic {
			out = append(out, c)
		}
	}
	out = append(out, next)
	return s.saveClientsLocked(out)
}

// Basic returns the configured operator basic-auth pair.
func (s *Store) Basic() (user, pass string, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return "", "", false, err
	}
	for _, c := range creds {
		if c.Kind == ClientKindBasic && c.User != "" && c.Pass != "" {
			return c.User, c.Pass, true, nil
		}
	}
	return "", "", false, nil
}

func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomSecret(prefix string, n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ClientCredentialInfo is the public, secret-free metadata of one gateway
// caller credential (basic or token).
type ClientCredentialInfo struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Subject   string     `json:"subject,omitempty"`
	User      string     `json:"user,omitempty"`
	CreatedAt time.Time  `json:"created_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// ListClientCredentials returns the metadata of every gateway caller credential
// (basic and token) without passwords, hashes, or other secrets.
func (s *Store) ListClientCredentials() ([]ClientCredentialInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return nil, err
	}
	out := make([]ClientCredentialInfo, 0, len(creds))
	for _, c := range creds {
		out = append(out, ClientCredentialInfo{
			ID:        c.ID,
			Kind:      c.Kind,
			Subject:   c.Subject,
			User:      c.User,
			CreatedAt: c.CreatedAt,
			ExpiresAt: c.ExpiresAt,
		})
	}
	return out, nil
}

// ClearBasic removes the operator basic-auth record. It reports whether a
// record was present.
func (s *Store) ClearBasic() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return false, err
	}
	out := make([]ClientCredential, 0, len(creds))
	found := false
	for _, c := range creds {
		if c.Kind == ClientKindBasic {
			found = true
			continue
		}
		out = append(out, c)
	}
	if !found {
		return false, nil
	}
	if err := s.saveClientsLocked(out); err != nil {
		return false, err
	}
	return true, nil
}

// IssueToken mints or rotates a named token. The plaintext is returned once.
func (s *Store) IssueToken(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("auth: token name is required")
	}
	plain, err := randomSecret("niq_", 32)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return "", err
	}
	entry := ClientCredential{
		ID:        "token:" + name,
		Kind:      ClientKindToken,
		Subject:   name,
		Hash:      digest(plain),
		CreatedAt: time.Now().UTC(),
	}
	out := make([]ClientCredential, 0, len(creds)+1)
	for _, c := range creds {
		if c.Kind == ClientKindToken && c.Subject == name {
			continue
		}
		out = append(out, c)
	}
	out = append(out, entry)
	if err := s.saveClientsLocked(out); err != nil {
		return "", err
	}
	return plain, nil
}

// VerifyToken reports which named token the plaintext matches.
func (s *Store) VerifyToken(plain string) (name string, ok bool) {
	if plain == "" {
		return "", false
	}
	want := digest(plain)
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return "", false
	}
	now := time.Now()
	for _, c := range creds {
		if c.Kind != ClientKindToken || c.StatusExpired(now) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(c.Hash), []byte(want)) == 1 {
			return c.Subject, true
		}
	}
	return "", false
}

func (c ClientCredential) StatusExpired(now time.Time) bool {
	return c.ExpiresAt != nil && !now.Before(*c.ExpiresAt)
}

// TokenLen reports how many token records exist.
func (s *Store) TokenLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return 0
	}
	n := 0
	for _, c := range creds {
		if c.Kind == ClientKindToken {
			n++
		}
	}
	return n
}

// ListTokens returns token metadata (no secrets).
func (s *Store) ListTokens() []TokenEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return nil
	}
	out := make([]TokenEntry, 0)
	for _, c := range creds {
		if c.Kind == ClientKindToken {
			out = append(out, TokenEntry{Name: c.Subject, Hash: c.Hash, CreatedAt: c.CreatedAt})
		}
	}
	return out
}

// RevokeToken removes the named token.
func (s *Store) RevokeToken(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadClientsLocked()
	if err != nil {
		return false, err
	}
	out := make([]ClientCredential, 0, len(creds))
	found := false
	for _, c := range creds {
		if c.Kind == ClientKindToken && c.Subject == name {
			found = true
			continue
		}
		out = append(out, c)
	}
	if !found {
		return false, nil
	}
	if err := s.saveClientsLocked(out); err != nil {
		return false, err
	}
	return true, nil
}

// IssueWorker creates a worker credential bound to projectID+workerID.
func (s *Store) IssueWorker(projectID, workerID string, ttl time.Duration, issuedBy string, ephemeral bool) (IssuedWorkerCredential, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(workerID) == "" {
		return IssuedWorkerCredential{}, fmt.Errorf("auth: worker credential requires project and worker id")
	}
	secret, err := randomSecret("niqw_", 32)
	if err != nil {
		return IssuedWorkerCredential{}, err
	}
	now := time.Now().UTC()
	var exp *time.Time
	if ttl > 0 {
		t := now.Add(ttl)
		exp = &t
	}
	rec := WorkerCredential{
		ID:        fmt.Sprintf("wc_%d", now.UnixNano()),
		ProjectID: projectID,
		WorkerID:  workerID,
		Hash:      digest(secret),
		Status:    WorkerStatusActive,
		IssuedBy:  issuedBy,
		CreatedAt: now,
		ExpiresAt: exp,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ephemeral {
		s.ephemeral[rec.ID] = rec
	} else {
		creds, err := s.loadWorkersLocked()
		if err != nil {
			return IssuedWorkerCredential{}, err
		}
		creds = append(creds, rec)
		if err := s.saveWorkersLocked(creds); err != nil {
			return IssuedWorkerCredential{}, err
		}
	}
	return IssuedWorkerCredential{
		ID: rec.ID, ProjectID: projectID, WorkerID: workerID,
		Secret: secret, CreatedAt: rec.CreatedAt, ExpiresAt: rec.ExpiresAt,
	}, nil
}

// VerifyWorker checks a plaintext worker credential against the project binding.
func (s *Store) VerifyWorker(projectID, secret string) (WorkerCredential, bool) {
	if secret == "" || projectID == "" {
		return WorkerCredential{}, false
	}
	want := digest(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, err := s.loadWorkersLocked()
	if err != nil {
		return WorkerCredential{}, false
	}
	now := time.Now()
	match := func(c WorkerCredential) (WorkerCredential, bool) {
		if c.ProjectID != projectID {
			return WorkerCredential{}, false
		}
		if subtle.ConstantTimeCompare([]byte(c.Hash), []byte(want)) != 1 {
			return WorkerCredential{}, false
		}
		if c.Status != WorkerStatusActive {
			return WorkerCredential{}, false
		}
		if c.ExpiresAt != nil && !now.Before(*c.ExpiresAt) {
			return WorkerCredential{}, false
		}
		return c, true
	}
	for _, c := range creds {
		if out, ok := match(c); ok {
			return out, true
		}
	}
	for _, c := range s.ephemeral {
		if out, ok := match(c); ok {
			return out, true
		}
	}
	return WorkerCredential{}, false
}

// ListWorkers returns worker credential metadata for one project.
func (s *Store) ListWorkers(projectID string) []WorkerCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]WorkerCredential, 0)
	if creds, err := s.loadWorkersLocked(); err == nil {
		for _, c := range creds {
			if c.ProjectID == projectID {
				out = append(out, c)
			}
		}
	}
	for _, c := range s.ephemeral {
		if c.ProjectID == projectID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// RevokeWorkerCredential marks one credential revoked (or removes an ephemeral one).
func (s *Store) RevokeWorkerCredential(projectID, credentialID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.ephemeral[credentialID]; ok && c.ProjectID == projectID {
		delete(s.ephemeral, credentialID)
		return true, nil
	}
	creds, err := s.loadWorkersLocked()
	if err != nil {
		return false, err
	}
	found := false
	now := time.Now().UTC()
	for i := range creds {
		if creds[i].ProjectID == projectID && creds[i].ID == credentialID && creds[i].Status == WorkerStatusActive {
			creds[i].Status = WorkerStatusRevoked
			creds[i].RevokedAt = &now
			found = true
		}
	}
	if !found {
		return false, nil
	}
	return true, s.saveWorkersLocked(creds)
}

// RevokeWorker revokes every active credential for a worker in one project.
func (s *Store) RevokeWorker(projectID, workerID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var revoked []string
	for id, c := range s.ephemeral {
		if c.ProjectID == projectID && c.WorkerID == workerID {
			delete(s.ephemeral, id)
			revoked = append(revoked, id)
		}
	}
	creds, err := s.loadWorkersLocked()
	if err != nil {
		return revoked, err
	}
	now := time.Now().UTC()
	changed := false
	for i := range creds {
		if creds[i].ProjectID == projectID && creds[i].WorkerID == workerID && creds[i].Status == WorkerStatusActive {
			creds[i].Status = WorkerStatusRevoked
			creds[i].RevokedAt = &now
			revoked = append(revoked, creds[i].ID)
			changed = true
		}
	}
	if changed {
		if err := s.saveWorkersLocked(creds); err != nil {
			return revoked, err
		}
	}
	return revoked, nil
}
