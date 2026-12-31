// Package provider is the seam for deployment middleware. Services depend on
// this interface, not on a concrete database or broker. The skeleton ships a
// memory provider; Postgres/Redis/RocketMQ providers can be registered later.
package provider

import (
	"fmt"
	"sync"

	"github.com/niq-run/niq/app/distributed/pkg/bus"
	busmem "github.com/niq-run/niq/app/distributed/pkg/bus/memory"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/store"
	storemem "github.com/niq-run/niq/app/distributed/pkg/store/memory"
	"github.com/niq-run/niq/app/distributed/pkg/worker"
	"github.com/niq-run/niq/app/distributed/pkg/worker/registry"
)

// Provider supplies the runtime dependencies of a distributed service.
type Provider interface {
	Manifests() store.ManifestStore
	Events() store.EventStore
	Assignments() store.AssignmentStore
	Hosted() store.RuntimeStore
	Bus() bus.Transport
	Workers() worker.Factory
	Close() error
}

// Factory builds a Provider from deployment config.
type Factory func(config.Config) (Provider, error)

var (
	mu        sync.Mutex
	factories = map[string]Factory{}
)

// Register adds a named provider factory.
func Register(kind string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	factories[kind] = f
}

// New builds the configured provider.
func New(kind string, cfg config.Config) (Provider, error) {
	mu.Lock()
	f, ok := factories[kind]
	mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("provider: unknown kind %q", kind)
	}
	return f(cfg)
}

type memoryProvider struct {
	stores *storemem.Store
	bus    *busmem.Transport
	work   worker.Factory
}

func newMemory(config.Config) (Provider, error) {
	return &memoryProvider{
		stores: storemem.New(),
		bus:    busmem.New(),
		work:   registry.New(),
	}, nil
}

func (p *memoryProvider) Manifests() store.ManifestStore     { return p.stores }
func (p *memoryProvider) Events() store.EventStore           { return p.stores }
func (p *memoryProvider) Assignments() store.AssignmentStore { return p.stores }
func (p *memoryProvider) Hosted() store.RuntimeStore         { return p.stores }
func (p *memoryProvider) Bus() bus.Transport                 { return p.bus }
func (p *memoryProvider) Workers() worker.Factory            { return p.work }

func (p *memoryProvider) Close() error { return p.bus.Close() }

func init() {
	Register("memory", newMemory)
}
