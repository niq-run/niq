package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// tokenCookieName is how a browser or webview carries a token after signing in
// through the login page. A webview cannot attach `Authorization: Bearer` to a
// page navigation or an EventSource, so the token travels as an HttpOnly cookie
// for those callers; programmatic clients keep using the header.
const tokenCookieName = "niq_token"

// TokenStore is the gateway's credential file for programmatic callers. It is
// the API-token counterpart of the worker bus tokens: a named secret a client
// (CI job, TUI on another machine, niq-acp) presents as a Bearer credential so
// it does not have to hold the operator's basic-auth password. Entries store
// only the SHA-256 digest, so a leaked tokens.json cannot be replayed; the
// plaintext is shown once at creation.
//
// Tokens gate the same surface basic auth does (control plane + project
// APIs). They do not touch the bus proxy: a bus request authenticates with the
// project's own signed worker token, and one caller holding both would be two
// unrelated secrets for one purpose.
type TokenStore struct {
	mu      sync.Mutex
	path    string
	entries []TokenEntry

	// lastMod tracks the file as last read. The gateway keeps its store in
	// memory from startup, but the CLI edits the file out-of-band (`niq token
	// new/revoke`), so Verify re-reads when the file changed. Without this, a
	// token minted after the gateway started would be rejected until restart.
	lastMod  time.Time
	lastSize int64
}

// TokenEntry is one named credential. Hash is the hex SHA-256 of the plaintext
// token; the plaintext itself is never persisted.
type TokenEntry struct {
	Name      string    `json:"name"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
}

type tokenFile struct {
	Tokens []TokenEntry `json:"tokens"`
}

// LoadTokenStore reads the persisted token file. A missing file yields an
// empty store (token auth is then simply unconfigured); other errors surface.
func LoadTokenStore(path string) (*TokenStore, error) {
	s := &TokenStore{path: path}
	if err := s.read(); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return s, nil
}

// read loads the file into s.entries, recording the file identity so reloads
// only happen when it actually changed. Callers hold the mutex.
func (s *TokenStore) read() error {
	info, err := os.Stat(s.path)
	if err == nil {
		s.lastMod, s.lastSize = info.ModTime(), info.Size()
	} else {
		s.lastMod, s.lastSize = time.Time{}, -1
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.entries = nil
			return nil
		}
		return err
	}
	var f tokenFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("parse %s: %w", s.path, err)
	}
	s.entries = f.Tokens
	return nil
}

// refresh reloads the file when it changed since the last read (the CLI
// edits it out-of-band). Callers hold the mutex. A reload failure keeps the
// previous entries rather than locking everyone out on a bad write.
func (s *TokenStore) refresh() {
	info, err := os.Stat(s.path)
	if err != nil {
		return
	}
	if info.ModTime().Equal(s.lastMod) && info.Size() == s.lastSize {
		return
	}
	_ = s.read()
}

// New mints a token for name: a 256-bit secret, niq_-prefixed so a stray
// token in a log or env dump is recognizable. The plaintext is returned once
// and only its digest is kept. An existing entry with the same name is
// replaced, which is the rotation path.
func (s *TokenStore) New(name string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	plain := "niq_" + base64.RawURLEncoding.EncodeToString(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256([]byte(plain))
	entry := TokenEntry{Name: name, Hash: fmt.Sprintf("%x", sum), CreatedAt: time.Now().UTC()}
	replaced := false
	for i := range s.entries {
		if s.entries[i].Name == name {
			s.entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		s.entries = append(s.entries, entry)
	}
	return plain, s.save()
}

// Verify reports which named token the plaintext matches, if any.
func (s *TokenStore) Verify(plain string) (string, bool) {
	if plain == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(plain))
	want := fmt.Sprintf("%x", sum)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	for _, e := range s.entries {
		if subtle.ConstantTimeCompare([]byte(e.Hash), []byte(want)) == 1 {
			return e.Name, true
		}
	}
	return "", false
}

// Len says whether any token is configured; the auth gate uses it to decide
// whether Bearer credentials are worth checking. It reflects out-of-band file
// edits like Verify does.
func (s *TokenStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	return len(s.entries)
}

// List returns the entries without their secrets (they hold none).
func (s *TokenStore) List() []TokenEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]TokenEntry(nil), s.entries...)
}

// Revoke drops the named token; ok reports whether it existed.
func (s *TokenStore) Revoke(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.entries[:0]
	found := false
	for _, e := range s.entries {
		if e.Name == name {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	s.entries = kept
	return found, s.save()
}

// save persists the store. Callers hold the mutex.
func (s *TokenStore) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(tokenFile{Tokens: s.entries}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, append(b, '\n'), 0o600)
}
