package provider

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

func staticLoader(cfg **Config) Loader {
	return func() (*Config, error) { return *cfg, nil }
}

// TestManagerRefreshSwapsAndKeepsLastGood pins the watcher contract: a good
// reload is picked up, a bad one leaves the previous snapshot in place.
func TestManagerRefreshSwapsAndKeepsLastGood(t *testing.T) {
	cfg := &Config{Providers: []Entry{{Name: "a", Type: "deepseek", APIKey: "k", Model: "m1"}}}
	m := NewManager(staticLoader(&cfg), nil)

	if got := m.List(); len(got) != 1 || got[0].Name != "a" {
		t.Fatalf("List = %+v", got)
	}

	next := &Config{Providers: []Entry{
		{Name: "a", Type: "deepseek", APIKey: "k", Model: "m2"},
		{Name: "b", Type: "openai-compatible", BaseURL: "https://b", Model: "m3"},
	}}
	cfg = next
	if err := m.Refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := m.List(); len(got) != 2 {
		t.Fatalf("List after refresh = %+v", got)
	}

	// A duplicate name is structurally unusable: the old snapshot stays.
	cfg = &Config{Providers: []Entry{{Name: "a"}, {Name: "a"}}}
	if err := m.Refresh(); err == nil {
		t.Fatal("expected a duplicate-name error")
	}
	if got := m.List(); len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Fatalf("List after a bad refresh = %+v, want the last good snapshot", got)
	}
}

// TestManagerLookupResolvesDefaults: an empty name selects the config default,
// an empty model the provider's default; an unknown name is an error.
func TestManagerLookupResolvesDefaults(t *testing.T) {
	cfg := &Config{Active: "b", Providers: []Entry{
		{Name: "a", Type: "deepseek", Model: "m1"},
		{Name: "b", Type: "deepseek", Model: "m2"},
	}}
	m := NewManager(staticLoader(&cfg), nil)

	entry, model, err := m.Lookup("", "")
	if err != nil || entry.Name != "b" || model != "m2" {
		t.Fatalf("Lookup('','') = %q/%q, %v", entry.Name, model, err)
	}
	entry, model, err = m.Lookup("a", "")
	if err != nil || entry.Name != "a" || model != "m1" {
		t.Fatalf("Lookup(a,'') = %q/%q, %v", entry.Name, model, err)
	}
	if _, _, err := m.Lookup("gone", "m1"); err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("Lookup(gone) = %v, want an unknown-provider error", err)
	}
}

// TestBindingTracksSelectionAndBuilds: Use changes Current (normalising the
// model), and NewClient builds from the current entry.
func TestBindingTracksSelectionAndBuilds(t *testing.T) {
	cfg := &Config{Providers: []Entry{
		{Name: "a", Type: "deepseek", BaseURL: "https://a.example", APIKey: "k", Model: "m1"},
		{Name: "b", Type: "openai-compatible", BaseURL: "https://b.example", APIKey: "k", Model: "m2"},
	}}
	m := NewManager(staticLoader(&cfg), nil)
	b, err := m.NewBinding("a", "")
	if err != nil {
		t.Fatalf("NewBinding: %v", err)
	}
	if name, model := b.Current(); name != "a" || model != "m1" {
		t.Fatalf("Current = %s/%s, want a/m1", name, model)
	}
	if _, err := b.NewClient(); err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if err := b.Use("b", ""); err != nil {
		t.Fatalf("Use: %v", err)
	}
	if name, model := b.Current(); name != "b" || model != "m2" {
		t.Fatalf("Current after Use = %s/%s, want b/m2", name, model)
	}
	if err := b.Use("gone", "m9"); err == nil {
		t.Fatal("expected an unknown-provider error")
	}
	if name, _ := b.Current(); name != "b" {
		t.Fatalf("selection changed after a failed Use: %s", name)
	}
}

// TestManagerRunRefreshes: the poll loop picks up a file change without anyone
// calling Refresh by hand.
func TestManagerRunRefreshes(t *testing.T) {
	// The poll loop reads the config from another goroutine, so the swap below
	// has to be synchronized: a plain pointer write would be a data race.
	var mu sync.Mutex
	cfg := &Config{Providers: []Entry{{Name: "a", Type: "deepseek", Model: "m1"}}}
	loader := func() (*Config, error) {
		mu.Lock()
		defer mu.Unlock()
		return cfg, nil
	}
	m := NewManager(loader, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx, 10*time.Millisecond)

	mu.Lock()
	cfg = &Config{Providers: []Entry{
		{Name: "a", Type: "deepseek", Model: "m1"},
		{Name: "b", Type: "deepseek", Model: "m2"},
	}}
	mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for len(m.List()) != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := m.List(); len(got) != 2 {
		t.Fatalf("Run did not pick up the change: %+v", got)
	}
}

var _ llm.Binding = (*Binding)(nil)

// TestBindingResolvesCredentialsPerCall: NewClient is called before every LLM
// request, so a rotated vault entry is read again on the next call instead of
// being cached for the worker's lifetime.
func TestBindingResolvesCredentialsPerCall(t *testing.T) {
	cfg := &Config{Providers: []Entry{{
		Name: "a", Type: "openai-compatible", BaseURL: "https://a.example",
		APIKey: "vault://provider/a", Model: "m1",
	}}}
	calls := 0
	resolve := func(ref string) string {
		if ref == "vault://provider/a" {
			calls++
			return "key"
		}
		return ref
	}
	m := NewManager(staticLoader(&cfg), resolve)
	b, err := m.NewBinding("a", "")
	if err != nil {
		t.Fatalf("NewBinding: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := b.NewClient(); err != nil {
			t.Fatalf("NewClient %d: %v", i, err)
		}
	}
	if calls != 2 {
		t.Fatalf("resolver calls = %d, want one per NewClient", calls)
	}
}
