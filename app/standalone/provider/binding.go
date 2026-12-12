package provider

import (
	"fmt"
	"sync"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

// Binding is one reason worker's view of the catalog: its own selection plus
// the global metadata the Manager keeps current. It holds no client: NewClient
// is called before every LLM request, so endpoint and credential edits (and a
// rotated vault entry) apply to the next request without a restart.
type Binding struct {
	m *Manager

	mu    sync.Mutex
	name  string
	model string
}

var _ llm.Binding = (*Binding)(nil)

// NewBinding resolves name/model against the current catalog and pins the
// effective selection (an empty name means the config default, an empty model
// the provider's default). An unknown provider is an error at construction.
func (m *Manager) NewBinding(name, model string) (llm.Binding, error) {
	entry, effModel, err := m.Lookup(name, model)
	if err != nil {
		return nil, err
	}
	return &Binding{m: m, name: entry.Name, model: effModel}, nil
}

// List implements llm.Binding.
func (b *Binding) List() []llm.ProviderInfo { return b.m.List() }

// Current implements llm.Binding.
func (b *Binding) Current() (name, model string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.name, b.model
}

// Use implements llm.Binding: the selection is validated against the catalog
// and pinned with its effective model.
func (b *Binding) Use(name, model string) error {
	entry, effModel, err := b.m.Lookup(name, model)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.name, b.model = entry.Name, effModel
	b.mu.Unlock()
	return nil
}

// NewClient implements llm.Binding: it reads the current metadata for this
// selection and builds a fresh client from it. Credential references are
// resolved here, per request.
func (b *Binding) NewClient() (llm.LLMProvider, error) {
	name, model := b.Current()
	entry, effModel, err := b.m.Lookup(name, model)
	if err != nil {
		return nil, err
	}
	if entry.Name == "" {
		return nil, fmt.Errorf("provider: no provider selected")
	}
	entry.Model = effModel
	return BuildWithRefs(entry, b.m.resolve), nil
}
