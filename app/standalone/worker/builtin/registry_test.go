package builtin

import (
	"context"
	"sync"
	"testing"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// stubCredentials is a fixed resolver, so the test sees the injected handle.
type stubCredentials struct{ value string }

func (s stubCredentials) Resolve(string) string { return s.value }

// stubChannel is a no-op worker-side channel: the test builds a worker but
// never starts it.
type stubChannel struct{}

func (stubChannel) ID() string                                          { return "none" }
func (stubChannel) Send(context.Context, event.Event, ...string) error  { return nil }
func (stubChannel) Broadcast(context.Context, event.Event) error        { return nil }
func (stubChannel) Receive(context.Context) (<-chan event.Event, error) { return nil, nil }
func (stubChannel) Close() error                                        { return nil }

// probeWorker embeds baseworker.BaseWorker, which is all a built-in worker has
// to do to receive the shared injections.
type probeWorker struct{ baseworker.BaseWorker }

func (p *probeWorker) Stop() error                    { return nil }
func (p *probeWorker) Shutdown(context.Context) error { return nil }
func (p *probeWorker) Snapshot() ([]byte, error)      { return nil, nil }
func (p *probeWorker) Restore([]byte) error           { return nil }

// TestRegisterTypeInjectsSharedCapabilities pins the one application point:
// a builder constructs its worker, and RegisterType hands it the credential
// handle and the activity sink afterwards. A builder that forgets neither
// loses them nor has to repeat the closure.
func TestRegisterTypeInjectsSharedCapabilities(t *testing.T) {
	creds := stubCredentials{value: "resolved-token"}
	var mu sync.Mutex
	var seenID string
	var seenAt time.Time
	ctx := BuildContext{
		Credentials: creds,
		RecordActivity: func(id string, at time.Time) {
			mu.Lock()
			defer mu.Unlock()
			seenID, seenAt = id, at
		},
	}

	reg := NewRegistry()
	reg.RegisterType("probe", nil, ctx, corebus.IdentitySeed{}, func(_ BuildContext, cfg coreworker.WorkerManifest) (coreworker.SpawnSpec, error) {
		id := cfg.ID
		return coreworker.SpawnSpec{
			Manifest: cfg,
			Build: func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
				return &probeWorker{BaseWorker: baseworker.NewBaseWorker(id, ch)}
			},
		}, nil
	})

	spec, err := reg.Build(coreworker.WorkerManifest{ID: "p1", Type: "probe"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	w, ok := spec.Build(stubChannel{}).(*probeWorker)
	if !ok {
		t.Fatal("builder did not return the probe worker")
	}

	if got := w.Credentials(); got == nil || got.Resolve("x") != "resolved-token" {
		t.Fatalf("credentials = %v, want the injected resolver", got)
	}

	at := time.Now().UTC().Truncate(time.Second)
	w.TouchActiveAt(at)
	mu.Lock()
	gotID, gotAt := seenID, seenAt
	mu.Unlock()
	if gotID != "p1" || !gotAt.Equal(at) {
		t.Fatalf("activity sink saw %q at %v, want p1 at %v", gotID, gotAt, at)
	}
}
