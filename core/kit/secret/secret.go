// Package secret defines the versioned structured secret model shared by the
// credential store, the credential worker and consumers such as the mcp
// worker. It is a pure data contract (no IO) so both app and core packages can
// depend on it without an import cycle.
//
// Secrets have two kinds:
//
//   - token: a fixed token / API key / static secret supplied manually or
//     through the WebUI prompt. data["value"] is the string.
//   - oauth: an OAuth credential bundle (issuer/resource/client/tokens/...)
//     produced by the credential worker and refreshed in place.
package secret

import (
	"errors"
	"strings"
	"time"
)

const SchemaV1 = "niq.secret.v1"

type Kind string

const (
	KindToken Kind = "token"
	KindOAuth Kind = "oauth"
)

var (
	// ErrNotFound reports a missing secret entry.
	ErrNotFound = errors.New("secret: not found")
	// ErrBadKind reports an unknown secret kind.
	ErrBadKind = errors.New("secret: bad kind")
)

// Secret is one structured credential entry.
type Secret struct {
	Schema    string         `json:"schema"`
	Kind      Kind           `json:"kind"`
	Data      map[string]any `json:"data"`
	UpdatedAt time.Time      `json:"updated_at,omitempty"`
}

// ValidSchema reports whether s carries the current schema and a known kind.
func (s *Secret) Valid() bool {
	if s == nil || s.Schema != SchemaV1 {
		return false
	}
	return s.Kind == KindToken || s.Kind == KindOAuth
}

// Meta is safe entry metadata: it never carries secret values.
type Meta struct {
	Name      string    `json:"name"`
	Kind      Kind      `json:"kind,omitempty"`
	Schema    string    `json:"schema,omitempty"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Store is the read/write credential store capability.
type Store interface {
	GetEntry(name string) (*Secret, error)
	PutEntry(name string, s *Secret) error
	Delete(name string) error
	Has(name string) bool
	ListEntries() ([]Meta, error)
}

// Reader is the read-only view handed to consumers (for example the mcp
// worker). Writers (the credential worker, the credential management API) use
// Store.
type Reader interface {
	GetEntry(name string) (*Secret, error)
	Has(name string) bool
}

// Ref returns the vault-style index/reference for a secret name.
func Ref(name string) string { return "vault://" + name }

// NameFromRef strips the vault:// prefix when present (a bare name is
// accepted too).
func NameFromRef(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "vault://")
}

// TokenValue extracts a fixed token value from a kind=token secret.
func TokenValue(s *Secret) (string, bool) {
	if s == nil || s.Kind != KindToken {
		return "", false
	}
	v, ok := s.Data["value"].(string)
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

// OAuthTokens returns the mutable tokens map of a kind=oauth secret.
func OAuthTokens(s *Secret) (map[string]any, bool) {
	if s == nil || s.Kind != KindOAuth || s.Data == nil {
		return nil, false
	}
	m, ok := s.Data["tokens"].(map[string]any)
	return m, ok && m != nil
}

// OAuthAccessToken extracts the current access token (and token type, when
// set) from a kind=oauth secret.
func OAuthAccessToken(s *Secret) (token, tokenType string, ok bool) {
	tokens, ok := OAuthTokens(s)
	if !ok {
		return "", "", false
	}
	token, _ = tokens["access_token"].(string)
	if token == "" {
		return "", "", false
	}
	tokenType, _ = tokens["token_type"].(string)
	return token, tokenType, true
}

// ExpiresAt parses an RFC3339 expiry timestamp stored under key (tokens map or
// top-level data). A missing or malformed value reports zero time, false.
func ExpiresAt(m map[string]any, keys ...string) (time.Time, bool) {
	if m == nil {
		return time.Time{}, false
	}
	raw, _ := m["expires_at"].(string)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// ParseTimeField parses string or time.Time values (used by tests/adapters).
func ParseTimeField(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, !x.IsZero()
	case string:
		t, err := time.Parse(time.RFC3339, x)
		return t, err == nil
	default:
		return time.Time{}, false
	}
}
