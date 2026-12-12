package provider

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

// Manager owns the global provider catalog: one parsed provider.json snapshot,
// kept current by a watcher. It holds no client and no per-worker selection —
// those live with the worker's Binding — so a model call never has to reason
// about configuration state.
//
// "Global" is scope, not a process singleton: every project process builds its
// own Manager over the same user-level file, and each one keeps itself current.
type Manager struct {
	load    Loader
	resolve func(string) string

	mu   sync.RWMutex
	cfg  *Config
	rev  uint64
	last string // last load error, to avoid repeating it on every poll
}

// NewManager builds a manager over loader. resolve expands credential
// references (the global secret provider); nil means the env/file fallback.
// The first load is attempted immediately; a failure leaves the catalog empty
// and is retried by Run.
func NewManager(load Loader, resolve func(string) string) *Manager {
	m := &Manager{load: load, resolve: resolve}
	_ = m.Refresh()
	return m
}

// Refresh re-reads the config and swaps the snapshot atomically. A load or
// validation failure keeps the previous snapshot: a transiently unreadable file
// must not break running workers.
func (m *Manager) Refresh() error {
	cfg, err := m.load()
	if err != nil {
		m.noteError(err)
		return err
	}
	if err := validateConfig(cfg); err != nil {
		m.noteError(err)
		return err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.rev++
	m.last = ""
	m.mu.Unlock()
	return nil
}

// Run polls the loader and refreshes on change. Polling (rather than an fs
// watcher) keeps the package dependency-free and works for any Loader; the
// interval is a freshness bound, not a correctness requirement, because every
// client is built per request.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = m.Refresh()
		}
	}
}

// noteError logs a configuration failure once, not on every poll.
func (m *Manager) noteError(err error) {
	m.mu.Lock()
	repeat := m.last == err.Error()
	m.last = err.Error()
	m.mu.Unlock()
	if !repeat {
		log.Printf("[project] provider config: %v", err)
	}
}

// snapshot returns the current config and revision.
func (m *Manager) snapshot() (*Config, uint64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg, m.rev
}

// List enumerates every configured provider and its models. A provider with a
// non-empty configured model list reports exactly that list; otherwise the
// list comes (best-effort) from the provider's API.
func (m *Manager) List() []llm.ProviderInfo {
	cfg, _ := m.snapshot()
	if cfg == nil {
		return nil
	}
	out := make([]llm.ProviderInfo, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		details := modelsFor(p, m.resolve)
		ids := make([]string, 0, len(details))
		for _, d := range details {
			ids = append(ids, d.ID)
		}
		out = append(out, llm.ProviderInfo{
			Name:         p.Name,
			Default:      p.ResolveDefaultModel(),
			Models:       ids,
			ModelDetails: details,
		})
	}
	return out
}

// Default reports the config-level default: the active entry, else the first.
func (m *Manager) Default() (name, model string) {
	cfg, _ := m.snapshot()
	if cfg == nil {
		return "", ""
	}
	p, ok := Default(cfg)
	if !ok {
		return "", ""
	}
	return p.Name, p.ResolveDefaultModel()
}

// Lookup resolves a selection to a provider entry and the effective model.
// An empty name means the config default; an empty model means the provider's
// default model.
func (m *Manager) Lookup(name, model string) (Entry, string, error) {
	cfg, _ := m.snapshot()
	if cfg == nil {
		return Entry{}, "", fmt.Errorf("provider: no provider configuration loaded")
	}
	var p Entry
	var ok bool
	if name == "" {
		p, ok = Default(cfg)
	} else {
		p, ok = Find(cfg, name)
	}
	if !ok {
		return Entry{}, "", fmt.Errorf("provider: unknown provider %q", name)
	}
	if model == "" {
		// An entry with no default model is legal: the adapter applies its own
		// default when the client is built.
		model = p.ResolveDefaultModel()
	}
	return p, model, nil
}

// validateConfig rejects a structurally unusable file (no name, duplicate
// names) so a bad edit cannot silently shadow a working entry.
func validateConfig(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("provider: empty configuration")
	}
	seen := make(map[string]bool, len(cfg.Providers))
	for _, p := range cfg.Providers {
		if p.Name == "" {
			return fmt.Errorf("provider: an entry is missing its name")
		}
		if seen[p.Name] {
			return fmt.Errorf("provider: duplicate name %q", p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}
