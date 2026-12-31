// Package gateways is the shared, user-level list of niq gateways. Clients
// (ACP, TUI, desktop) reference an entry by id instead of each carrying their
// own URL and credentials. It is deliberately stdlib-only and resolves the niq
// root itself, so a client package does not have to import app/standalone.
package gateways

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/standalone/helper"
)

// Auth is one entry's credentials. Token wins over the basic-auth pair when
// the client builds a contract.Client (see contract.Client.authorize).
type Auth struct {
	User  string `json:"user,omitempty"`
	Pass  string `json:"pass,omitempty"`
	Token string `json:"token,omitempty"`
}

// Method is the non-secret description of the credentials, for list output.
func (a Auth) Method() string {
	if a.Token != "" {
		return "token"
	}
	if a.User != "" || a.Pass != "" {
		return "basic"
	}
	return "none"
}

// Entry is one named gateway. An empty URL is the built-in loopback gateway.
type Entry struct {
	ID   string `json:"id"`
	URL  string `json:"url,omitempty"`
	Auth Auth   `json:"auth"`
}

// Local reports whether the entry reaches a gateway on this machine. Such a
// gateway auto-starts and needs no credentials; a remote one does.
func (e Entry) Local() bool {
	if strings.TrimSpace(e.URL) == "" {
		return true
	}
	u, err := url.Parse(e.URL)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// File is the on-disk shape of gateways.json. Entries are ordered — the list
// and the picker show them in this order.
type File struct {
	Active  string  `json:"active,omitempty"`
	Entries []Entry `json:"entries"`
}

// Path returns <root>/gateway/outbound/gateways.json or the NIQ_GATEWAYS_CONFIG
// override.
func Path() string {
	if p := strings.TrimSpace(os.Getenv("NIQ_GATEWAYS_CONFIG")); p != "" {
		return p
	}
	return filepath.Join(root(), "gateway", "outbound", "gateways.json")
}

// Load reads the file. A missing file is an empty list — clients fall back to
// the built-in local gateway.
func Load() (*File, error) {
	f := &File{}
	b, err := os.ReadFile(Path())
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", Path(), err)
	}
	if err := f.validate(); err != nil {
		return nil, fmt.Errorf("validate %s: %w", Path(), err)
	}
	return f, nil
}

// Save writes the file with owner-only permissions: it holds live tokens and
// basic-auth passwords. It writes a sibling temporary file and renames it into
// place so a concurrent reader never sees a half-written file (the desktop's
// menu watches this file; truncating in place made `active` blink to empty).
func (f *File) Save() error {
	if err := f.validate(); err != nil {
		return err
	}
	p := Path()
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')

	tmp, err := os.CreateTemp(dir, ".gateways-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	// CreateTemp already asks for 0600; Chmod makes it independent of the umask.
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, p); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// Find looks up an entry by id.
func (f *File) Find(id string) (Entry, bool) {
	for _, e := range f.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

// Resolve returns a named entry, or a clear error listing the available ids.
func (f *File) Resolve(id string) (Entry, error) {
	if e, ok := f.Find(id); ok {
		return e, nil
	}
	ids := make([]string, 0, len(f.Entries))
	for _, e := range f.Entries {
		ids = append(ids, e.ID)
	}
	if len(ids) == 0 {
		return Entry{}, fmt.Errorf("unknown gateway %q (no gateways configured — run `niq gateway add`)", id)
	}
	return Entry{}, fmt.Errorf("unknown gateway %q (configured: %s)", id, strings.Join(ids, ", "))
}

// Add validates and appends an entry, replacing an existing id (the edit path).
func (f *File) Add(e Entry) error {
	if err := validateEntry(e); err != nil {
		return err
	}
	for i := range f.Entries {
		if f.Entries[i].ID == e.ID {
			f.Entries[i] = e
			return f.Save()
		}
	}
	f.Entries = append(f.Entries, e)
	return f.Save()
}

// Use marks an entry as the default choice.
func (f *File) Use(id string) error {
	if _, err := f.Resolve(id); err != nil {
		return err
	}
	f.Active = id
	return f.Save()
}

// ActiveEntry returns the default entry, if one is set.
func (f *File) ActiveEntry() (Entry, bool) {
	if f.Active == "" {
		return Entry{}, false
	}
	return f.Find(f.Active)
}

// Export produces a portable file holding just one entry (credentials and
// all) for import on another machine.
func (f *File) Export(id string) (*File, error) {
	e, err := f.Resolve(id)
	if err != nil {
		return nil, err
	}
	return &File{Active: e.ID, Entries: []Entry{e}}, nil
}

// Import merges entries from another file, refusing to overwrite silently.
func (f *File) Import(other *File) error {
	if err := other.validate(); err != nil {
		return err
	}
	for _, e := range other.Entries {
		if _, ok := f.Find(e.ID); ok {
			return fmt.Errorf("gateway %q already exists — remove it first or choose another id", e.ID)
		}
		f.Entries = append(f.Entries, e)
	}
	if _, ok := f.Find(other.Active); ok {
		f.Active = other.Active
	}
	return f.Save()
}

func (f *File) validate() error {
	seen := map[string]bool{}
	for _, e := range f.Entries {
		if err := validateEntry(e); err != nil {
			return err
		}
		if seen[e.ID] {
			return fmt.Errorf("duplicate gateway id %q", e.ID)
		}
		seen[e.ID] = true
	}
	if f.Active != "" && !seen[f.Active] {
		return fmt.Errorf("active gateway %q is not in the list", f.Active)
	}
	return nil
}

func validateEntry(e Entry) error {
	if e.ID == "" || helper.SafeName(e.ID) != e.ID {
		return fmt.Errorf("gateway id %q must use only letters, digits, '-', '_' or '.'", e.ID)
	}
	if strings.TrimSpace(e.URL) != "" {
		u, err := url.Parse(e.URL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("gateway %q has an invalid url %q", e.ID, e.URL)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("gateway %q url must be http(s)", e.ID)
		}
	}
	return nil
}

// root mirrors store.Root() without importing the standalone layer.
func root() string {
	if v := strings.TrimSpace(os.Getenv("NIQ_HOME")); v != "" {
		if v == "~" || strings.HasPrefix(v, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				return filepath.Join(home, strings.TrimPrefix(v, "~"))
			}
		}
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".niq"
	}
	return filepath.Join(home, ".niq")
}
