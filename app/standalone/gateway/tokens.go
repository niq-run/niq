package gateway

import (
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
)

// tokenCookieName is how a browser or webview carries a token after signing in
// through the login page.
const tokenCookieName = "niq_token"

// TokenEntry is the metadata of one named client token.
type TokenEntry = auth.TokenEntry

// TokenStore is a compatibility view over the token records in client.json.
// The durable format (including basic-auth records under the same file) is
// owned by gateway/auth; this wrapper keeps the gateway tests and CLI callers
// on the same small API.
type TokenStore struct {
	st   *auth.Store
	path string
}

// LoadTokenStore opens the client credential file at path. The path is the
// client.json file; worker credentials live beside it (this wrapper never uses
// them).
func LoadTokenStore(path string) (*TokenStore, error) {
	workerPath := path + ".worker"
	if filepath.Base(path) == "client.json" {
		workerPath = filepath.Join(filepath.Dir(path), "worker.json")
	} else if strings.HasSuffix(path, ".json") {
		workerPath = strings.TrimSuffix(path, ".json") + "-worker.json"
	}
	st, err := auth.Open(path, workerPath)
	if err != nil {
		return nil, err
	}
	return &TokenStore{st: st, path: path}, nil
}

// NewTokenStore wraps an already-open credential module (the gateway opens
// one shared store for both client.json and worker.json).
func NewTokenStore(st *auth.Store) *TokenStore { return &TokenStore{st: st} }

// Store returns the underlying credential module.
func (s *TokenStore) Store() *auth.Store { return s.st }

// New mints or rotates the named token.
func (s *TokenStore) New(name string) (string, error) { return s.st.IssueToken(name) }

// Verify reports which named token the plaintext matches.
func (s *TokenStore) Verify(plain string) (string, bool) { return s.st.VerifyToken(plain) }

// Len reports how many token records exist.
func (s *TokenStore) Len() int { return s.st.TokenLen() }

// List returns token metadata without secrets.
func (s *TokenStore) List() []TokenEntry { return s.st.ListTokens() }

// Revoke removes the named token.
func (s *TokenStore) Revoke(name string) (bool, error) { return s.st.RevokeToken(name) }
