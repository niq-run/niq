// Package registry implements a worker factory table with stub instances.
package registry

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/worker"
)

// Registry routes a manifest type to a Factory.
type Registry struct {
	mu        sync.Mutex
	factories map[string]worker.Factory
}

// New creates a registry with stub factories for the built-in type names.
func New() *Registry {
	r := &Registry{factories: make(map[string]worker.Factory)}
	for _, typ := range []string{
		"reason", "workspace", "host", "timer",
		"directory", "program", "mcp", "niq", "history", "agent",
	} {
		r.Register(typ, StubFactory{})
	}
	return r
}

// Register adds a factory for a worker type.
func (r *Registry) Register(typ string, f worker.Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[typ] = f
}

// Build constructs an instance for m.
func (r *Registry) Build(m contract.Manifest) (worker.Instance, error) {
	r.mu.Lock()
	f, ok := r.factories[m.Type]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("registry: unknown worker type %q", m.Type)
	}
	return f.Build(m)
}

// StubFactory produces instances that only log; replace with the real adapter.
type StubFactory struct{}

// Build creates a stub instance.
func (StubFactory) Build(m contract.Manifest) (worker.Instance, error) {
	return &stub{id: m.ID, typ: m.Type}, nil
}

type stub struct {
	id  string
	typ string
}

func (s *stub) Start(context.Context) error {
	log.Printf("[worker] stub %s (%s) started", s.id, s.typ)
	return nil
}

func (*stub) Stop() error                    { return nil }
func (*stub) Shutdown(context.Context) error { return nil }

var _ worker.Factory = StubFactory{}
