package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/directory"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type fakeRuntimes struct {
	activated   []string
	deactivated []string
	lastSpec    coreworker.WorkerSpec
	lastEpoch   uint64
	err         error
}

func (f *fakeRuntimes) Activate(_ context.Context, endpoint, workerID string, spec coreworker.WorkerSpec, epoch uint64) (coreworker.Activation, error) {
	f.activated = append(f.activated, endpoint+"/"+workerID)
	f.lastSpec = spec
	f.lastEpoch = epoch
	if f.err != nil {
		return coreworker.Activation{}, f.err
	}
	return coreworker.Activation{WorkerID: workerID, Endpoint: endpoint, Epoch: epoch}, nil
}

func (f *fakeRuntimes) Deactivate(_ context.Context, endpoint, workerID string) error {
	f.deactivated = append(f.deactivated, endpoint+"/"+workerID)
	return f.err
}

func TestEnsureActiveAndDeactivateComposeDirectoryAndRuntime(t *testing.T) {
	ctx := context.Background()
	dir := directory.NewMemory()
	if err := dir.RegisterRuntime(ctx, coreworker.RuntimeInfo{RuntimeID: "rt-1", Endpoint: "rt-1:9000"}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntimes{}
	c := New(Config{
		Directory: dir,
		Runtimes:  rt,
		TTL:       time.Second,
		Spec: func(_ context.Context, id string) (coreworker.WorkerSpec, bool, error) {
			if id != "w1" {
				return coreworker.WorkerSpec{}, false, nil
			}
			return coreworker.WorkerSpec{WorkerConfig: coreworker.WorkerConfig{ID: id, Type: "reason"}}, true, nil
		},
	})
	act, err := c.EnsureActive(ctx, "w1", coreworker.WakeReason{Kind: coreworker.WakeControl})
	if err != nil {
		t.Fatal(err)
	}
	if act.RuntimeID != "rt-1" || act.Endpoint != "rt-1:9000" || act.Epoch != 1 {
		t.Fatalf("activation = %+v", act)
	}
	if len(rt.activated) != 1 || rt.activated[0] != "rt-1:9000/w1" || rt.lastEpoch != 1 || rt.lastSpec.Type != "reason" {
		t.Fatalf("runtime calls = %+v spec=%+v epoch=%d", rt.activated, rt.lastSpec, rt.lastEpoch)
	}
	if err := c.Deactivate(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	if len(rt.deactivated) != 1 || rt.deactivated[0] != "rt-1:9000/w1" {
		t.Fatalf("deactivated = %+v", rt.deactivated)
	}
	if _, ok, _ := dir.Lookup(ctx, "w1"); ok {
		t.Fatal("owner lease survived deactivate")
	}
	if err := c.Deactivate(ctx, "w1"); err != nil {
		t.Fatalf("second deactivate: %v", err)
	}
	if _, err := c.EnsureActive(ctx, "missing", coreworker.WakeReason{}); err == nil {
		t.Fatal("EnsureActive accepted an undeclared worker")
	}
	if err := c.Suspend(ctx, "w1"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("Suspend = %v, want ErrNotSupported", err)
	}
}
