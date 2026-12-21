// Package credentials is the standalone form's credential management: one
// shared, user-level place that worker params and the model-provider config
// reference by name. It unifies the three reference kinds a value may carry —
// the vault itself (`vault://NAME`), an environment variable (`env://NAME`) and
// a file (`file://///path`) — behind one Resolve/Check pair, so callers never
// branch on the scheme.
//
// The vault backend lives at <root>/common/vault, next to providers/. It is a
// user resource, not a project one: a project only names an entry, and the value
// is shared by every project on the machine. One file per entry, mode 0600 —
// a storage detail, not part of the abstraction; a keychain or database backend
// can replace it without touching a caller.
//
// Entries are versioned structured secrets (`niq.secret.v1`): kind=token for a
// fixed token/API key, kind=oauth for an OAuth token bundle. Legacy raw-string
// files remain readable until the one-time migrate.EnsureSecrets rewrite.
//
// Plaintext at rest, deliberately for now: the file is 0600 under the user's own
// root, the same trust level as provider.json.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/core/kit/secret"
)

// Reference schemes. A credential-bearing value either IS one of these
// (`vault://NAME`) or contains one inline (`Bearer ${env://TOKEN}`).
const (
	SchemeVault = "vault"
	SchemeEnv   = "env"
	SchemeFile  = "file"
)

var schemes = []string{SchemeVault, SchemeEnv, SchemeFile}

// Resolver is the unified credential capability the assembly hands to the code
// that builds workers, the control plane that validates params, and the model
// provider layer.
type Resolver interface {
	// Resolve expands a whole-string reference or an inline `${scheme://...}`
	// placeholder. A literal, or a placeholder that is not a reference, is
	// returned unchanged.
	Resolve(value string) string
	// Check reports whether every reference in value is usable: a vault entry
	// exists, a file is readable. `env://` is not checked — the environment a
	// worker launches with is not knowable at declaration time. A literal or a
	// non-reference placeholder passes.
	Check(value string) error
}

// Entry is one credential's metadata. It deliberately carries no value: a list
// is for management UIs, and a UI must never receive the secret itself.
type Entry struct {
	Name      string      `json:"name"`
	Kind      secret.Kind `json:"kind,omitempty"`
	Schema    string      `json:"schema,omitempty"`
	Size      int64       `json:"size"`
	UpdatedAt time.Time   `json:"updated_at"`
}

var (
	// ErrNotFound reports a name that is not in the vault.
	ErrNotFound = errors.New("credentials: no such credential")
	// ErrBadName reports a name that cannot be a file under the vault root.
	ErrBadName = errors.New("credentials: invalid credential name")
)

// Store is the file-backed credential store implementing Resolver and
// secret.Store. Its entries are what a `vault://NAME` reference names; the env
// and file schemes are resolved without it.
type Store struct {
	dir      string
	fallback Fallback
}

var (
	_ Resolver     = (*Store)(nil)
	_ secret.Store = (*Store)(nil)
)

// New opens the vault rooted at dir. The directory is created on first write.
func New(dir string) *Store {
	return &Store{dir: dir}
}

// Dir is the root this vault stores entries under.
func (v *Store) Dir() string { return v.dir }

// ParseRef splits a whole-string reference. The remainder is opaque: it is a
// name or a path, never URL-parsed (a name may contain `:` or `.`).
func ParseRef(value string) (scheme, name string, ok bool) {
	for _, s := range schemes {
		if rest, ok := strings.CutPrefix(value, s+"://"); ok && rest != "" {
			return s, rest, true
		}
	}
	return "", "", false
}

// IsRef reports whether value is a whole-string reference.
func IsRef(value string) bool {
	_, _, ok := ParseRef(value)
	return ok
}

// Refs returns every reference in value, whole-string or inline, in order of
// appearance. It is what Check iterates.
func Refs(value string) []string {
	if IsRef(value) {
		return []string{value}
	}
	var out []string
	for _, inner := range placeholders(value) {
		if IsRef(inner) {
			out = append(out, inner)
		}
	}
	return out
}

// placeholders returns the text inside each `${...}` in value.
func placeholders(value string) []string {
	if !strings.Contains(value, "${") {
		return nil
	}
	var out []string
	for i := 0; i < len(value); {
		j := strings.Index(value[i:], "${")
		if j < 0 {
			break
		}
		start := i + j + 2
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			break
		}
		out = append(out, value[start:start+end])
		i = start + end + 1
	}
	return out
}

// Resolve implements Resolver.
func (v *Store) Resolve(value string) string {
	if scheme, name, ok := ParseRef(value); ok {
		return v.resolveRef(scheme, name, value)
	}
	return expandInline(value, v.resolveRef)
}

// Check implements Resolver.
func (v *Store) Check(value string) error {
	var errs []error
	for _, ref := range Refs(value) {
		scheme, name, _ := ParseRef(ref)
		switch scheme {
		case SchemeVault:
			if !v.Has(name) {
				errs = append(errs, fmt.Errorf("%s: no such credential", ref))
			}
		case SchemeFile:
			if _, err := os.Stat(name); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", ref, err))
			}
		case SchemeEnv:
			// Not checkable here: the worker's launch environment is the authority.
		}
	}
	return errors.Join(errs...)
}

// resolveRef expands one reference. A missing vault entry or file resolves to
// the reference itself, so the caller's request fails loudly on auth instead of
// silently presenting a name as a token.
func (v *Store) resolveRef(scheme, name, original string) string {
	switch scheme {
	case SchemeVault:
		entry, err := v.GetEntry(name)
		if err != nil {
			return original
		}
		if value, ok := secretValue(entry); ok {
			return value
		}
		return original
	case SchemeEnv:
		return os.Getenv(name)
	case SchemeFile:
		b, err := os.ReadFile(name)
		if err != nil {
			return original
		}
		return strings.TrimSpace(string(b))
	}
	return original
}

// secretValue is the string a legacy vault:// reference resolves to: the token
// value for kind=token, or the current access token for kind=oauth.
func secretValue(s *secret.Secret) (string, bool) {
	if s == nil {
		return "", false
	}
	if v, ok := secret.TokenValue(s); ok {
		return v, true
	}
	if tok, _, ok := secret.OAuthAccessToken(s); ok {
		return tok, true
	}
	return "", false
}

// Put writes (or overwrites) one fixed token entry through the structured
// schema. It is the management surface (UI/API).
func (v *Store) Put(name, value string) error {
	return v.PutEntry(name, &secret.Secret{
		Schema: secret.SchemaV1,
		Kind:   secret.KindToken,
		Data:   map[string]any{"value": strings.TrimSpace(value)},
	})
}

// Get returns the string value for a legacy caller: token value for kind=token,
// current access token for kind=oauth (prefer GetEntry for structured reads).
func (v *Store) Get(name string) (string, error) {
	entry, err := v.GetEntry(name)
	if err != nil {
		if errors.Is(err, secret.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	if val, ok := secretValue(entry); ok {
		return val, nil
	}
	return "", fmt.Errorf("credentials: %s carries no usable token value", name)
}

// Has reports whether an entry exists.
func (v *Store) Has(name string) bool {
	_, err := os.Stat(v.path(name))
	return err == nil
}

// HasEntry implements secret.Reader.
func (v *Store) HasEntry(name string) bool { return v.Has(name) }

// GetEntry reads and parses one structured secret. Raw legacy files are
// returned as kind=token with data.value set to their trimmed contents, so the
// store keeps working before and during the one-time migration.
func (v *Store) GetEntry(name string) (*secret.Secret, error) {
	path := v.path(name)
	if path == "" {
		return nil, secret.ErrNotFound
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, secret.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("credentials: read %s: %w", name, err)
	}
	if entry, ok, perr := decodeSecret(raw); ok {
		if perr != nil {
			return nil, fmt.Errorf("credentials: %s: %w", name, perr)
		}
		return entry, nil
	}
	// Legacy raw string: every pre-schema entry is a fixed token.
	return &secret.Secret{
		Schema: secret.SchemaV1,
		Kind:   secret.KindToken,
		Data:   map[string]any{"value": strings.TrimSpace(string(raw))},
	}, nil
}

// decodeSecret reports (entry, recognized, err). An unrecognized payload is a
// legacy raw string, never an error: a user's secret may itself be JSON, so
// only an explicit niq.secret.v1 envelope is treated as structured.
func decodeSecret(raw []byte) (*secret.Secret, bool, error) {
	var probe struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Schema != secret.SchemaV1 {
		return nil, false, nil
	}
	var entry secret.Secret
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, true, err
	}
	if !entry.Valid() {
		return nil, true, secret.ErrBadKind
	}
	if entry.Data == nil {
		entry.Data = map[string]any{}
	}
	return &entry, true, nil
}

// PutEntry writes one structured secret atomically (mode 0600). updated_at is
// filled when absent; data is stored verbatim.
func (v *Store) PutEntry(name string, s *secret.Secret) error {
	if s == nil {
		return fmt.Errorf("credentials: %s: nil secret", name)
	}
	if s.Schema == "" {
		s.Schema = secret.SchemaV1
	}
	if s.Schema != secret.SchemaV1 {
		return fmt.Errorf("credentials: %s: unsupported schema %q", name, s.Schema)
	}
	if s.Kind != secret.KindToken && s.Kind != secret.KindOAuth {
		return fmt.Errorf("credentials: %s: %w %q", name, secret.ErrBadKind, s.Kind)
	}
	if s.Data == nil {
		s.Data = map[string]any{}
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now().UTC()
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("credentials: encode %s: %w", name, err)
	}
	raw = append(raw, '\n')
	path, err := v.pathE(name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("credentials: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".niq-secret-*")
	if err != nil {
		return fmt.Errorf("credentials: temp %s: %w", name, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("credentials: chmod %s: %w", name, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return fmt.Errorf("credentials: write %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("credentials: close %s: %w", name, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("credentials: rename %s: %w", name, err)
	}
	return nil
}

// List returns every entry's metadata (never its value), sorted by name.
func (v *Store) List() ([]Entry, error) {
	metas, err := v.ListEntries()
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(metas))
	for _, m := range metas {
		out = append(out, Entry{
			Name: m.Name, Kind: m.Kind, Schema: m.Schema, Size: m.Size, UpdatedAt: m.UpdatedAt,
		})
	}
	return out, nil
}

// ListEntries implements secret.Store: metadata only, including kind/schema.
func (v *Store) ListEntries() ([]secret.Meta, error) {
	var out []secret.Meta
	err := filepath.WalkDir(v.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // nothing stored yet
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		// Temp files from in-flight writes are not entries.
		if strings.HasPrefix(d.Name(), ".niq-secret-") {
			return nil
		}
		rel, relErr := filepath.Rel(v.dir, path)
		if relErr != nil {
			return relErr
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil // raced with a delete; skip
		}
		meta := secret.Meta{
			Name:      filepath.ToSlash(rel),
			Size:      info.Size(),
			UpdatedAt: info.ModTime().UTC(),
		}
		if raw, rerr := os.ReadFile(path); rerr == nil {
			if entry, ok, perr := decodeSecret(raw); ok && perr == nil && entry != nil {
				meta.Kind = entry.Kind
				meta.Schema = entry.Schema
			} else if !ok {
				// Legacy raw entry: all pre-schema values are fixed tokens.
				meta.Kind = secret.KindToken
			}
		}
		out = append(out, meta)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("credentials: list: %w", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Delete removes one entry. Deletion is an explicit management action: a value
// may be shared, and the worker that references it does not own it.
func (v *Store) Delete(name string) error {
	path, err := v.pathE(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("credentials: delete %s: %w", name, err)
	}
	return nil
}

// path is the storage path for name, for reads: an invalid name can only fail to
// exist.
func (v *Store) path(name string) string {
	path, err := v.pathE(name)
	if err != nil {
		return ""
	}
	return path
}

// pathE validates the name and resolves it under the root.
func (v *Store) pathE(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	path := filepath.Join(v.dir, filepath.FromSlash(name))
	// Defence in depth: validation already rejects "..", but the joined path must
	// still be under the root, not merely look like it.
	if !strings.HasPrefix(path, filepath.Clean(v.dir)+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w: %q escapes the vault root", ErrBadName, name)
	}
	return path, nil
}

var segmentRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ValidateName accepts slash-separated segments of letters, digits and `._-`.
// Rejecting `.`/`..` (and empty segments) is what keeps a name from being a path
// traversal. Slashes remain allowed so pre-existing grouped names keep working;
// they are a naming convenience of this file backend, not a hierarchy.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty", ErrBadName)
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return fmt.Errorf("%w: %q must not start or end with a slash", ErrBadName, name)
	}
	if len(name) > 256 {
		return fmt.Errorf("%w: %q is too long", ErrBadName, name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "." || seg == ".." || !segmentRE.MatchString(seg) {
			return fmt.Errorf("%w: %q has an invalid segment %q", ErrBadName, name, seg)
		}
	}
	return nil
}

// Fallback is a Resolver with no vault: `env://` and `file:////` work, and a
// `vault://` reference is reported as unavailable rather than silently used.
type Fallback struct{}

var _ Resolver = Fallback{}

// Resolve implements Resolver over env/file only.
func (Fallback) Resolve(value string) string {
	if scheme, name, ok := ParseRef(value); ok {
		switch scheme {
		case SchemeEnv:
			return os.Getenv(name)
		case SchemeFile:
			if b, err := os.ReadFile(name); err == nil {
				return strings.TrimSpace(string(b))
			}
		}
		return value
	}
	return expandInline(value, func(scheme, name, original string) string {
		switch scheme {
		case SchemeEnv:
			return os.Getenv(name)
		case SchemeFile:
			if b, err := os.ReadFile(name); err == nil {
				return strings.TrimSpace(string(b))
			}
		}
		return original
	})
}

// Check implements Resolver over env/file only; a vault reference is an error
// because this host has no credential store.
func (Fallback) Check(value string) error {
	var errs []error
	for _, ref := range Refs(value) {
		scheme, name, _ := ParseRef(ref)
		switch scheme {
		case SchemeVault:
			errs = append(errs, fmt.Errorf("%s: no credential store", ref))
		case SchemeFile:
			if _, err := os.Stat(name); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", ref, err))
			}
		}
	}
	return errors.Join(errs...)
}

// Expand is the expansion rule for callers that hold a bare resolver function
// (the provider layer) instead of a Provider. `resolve` nil means Fallback.
func Expand(resolve func(string) string, value string) string {
	if resolve == nil {
		resolve = Fallback{}.Resolve
	}
	if _, _, ok := ParseRef(value); ok {
		return resolve(value)
	}
	return expandInline(value, func(scheme, name, original string) string {
		return resolve(original)
	})
}

// expandInline substitutes `${scheme://...}` placeholders in one pass. A
// placeholder whose content is not a reference, and a `$` that does not start
// one, are left exactly as written: a credential may be a literal, and a
// password containing `$` must survive.
func expandInline(value string, resolve func(scheme, name, original string) string) string {
	if !strings.Contains(value, "${") {
		return value
	}
	var b strings.Builder
	for i := 0; i < len(value); {
		if !strings.HasPrefix(value[i:], "${") {
			b.WriteByte(value[i])
			i++
			continue
		}
		end := strings.IndexByte(value[i+2:], '}')
		if end < 0 {
			b.WriteByte(value[i])
			i++
			continue
		}
		inner := value[i+2 : i+2+end]
		if scheme, name, ok := ParseRef(inner); ok {
			b.WriteString(resolve(scheme, name, inner))
		} else {
			b.WriteString(value[i : i+2+end+1])
		}
		i += 2 + end + 1
	}
	return b.String()
}
