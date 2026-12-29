package directory

import (
	"context"
	"errors"
	"testing"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestOwnerLeaseTTLAndEpoch(t *testing.T) {
	now := time.Unix(1000, 0)
	d := NewMemory()
	d.SetNow(func() time.Time { return now })
	ctx := context.Background()
	if _, err := d.EnsureOwner(ctx, "w1", time.Second); !errors.Is(err, ErrNoRuntime) {
		t.Fatalf("ensure without runtime = %v, want ErrNoRuntime", err)
	}
	if err := d.RegisterRuntime(ctx, coreworker.RuntimeInfo{RuntimeID: "rt-b", Endpoint: "b:1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.RegisterRuntime(ctx, coreworker.RuntimeInfo{RuntimeID: "rt-a", Endpoint: "a:1"}); err != nil {
		t.Fatal(err)
	}
	o, err := d.EnsureOwner(ctx, "w1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if o.RuntimeID != "rt-a" || o.Epoch != 1 || !o.ExpiresAt.Equal(now.Add(time.Second)) {
		t.Fatalf("owner = %+v", o)
	}
	// A second EnsureOwner while valid returns the same owner.
	if again, _ := d.EnsureOwner(ctx, "w1", time.Second); again != o {
		t.Fatalf("ensure not idempotent: %+v vs %+v", again, o)
	}
	if err := d.RenewOwner(ctx, "w1", o.Epoch+1, time.Second); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("renew wrong epoch = %v", err)
	}
	if err := d.RenewOwner(ctx, "w1", o.Epoch, time.Second); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second) // lease expires
	if _, ok, _ := d.Lookup(ctx, "w1"); ok {
		t.Fatal("expired owner still present")
	}
	o2, err := d.EnsureOwner(ctx, "w1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if o2.Epoch != 2 {
		t.Fatalf("new epoch = %d, want 2", o2.Epoch)
	}
	if err := d.ReleaseOwner(ctx, "w1", o.Epoch); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("release stale epoch = %v", err)
	}
	if err := d.ReleaseOwner(ctx, "w1", o2.Epoch); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := d.Lookup(ctx, "w1"); ok {
		t.Fatal("released owner still present")
	}
}

func TestRuntimeHeartbeatAndList(t *testing.T) {
	now := time.Unix(2000, 0)
	d := NewMemory()
	d.SetNow(func() time.Time { return now })
	ctx := context.Background()
	if err := d.RegisterRuntime(ctx, coreworker.RuntimeInfo{RuntimeID: "rt-2", Endpoint: "2:1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.RegisterRuntime(ctx, coreworker.RuntimeInfo{RuntimeID: "rt-1", Endpoint: "1:1", Labels: map[string]string{"zone": "a"}}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if err := d.HeartbeatRuntime(ctx, "rt-1", 12); err != nil {
		t.Fatal(err)
	}
	if err := d.HeartbeatRuntime(ctx, "missing", 0); !errors.Is(err, ErrNoRuntime) {
		t.Fatalf("heartbeat missing = %v", err)
	}
	rts, err := d.Runtimes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rts) != 2 || rts[0].RuntimeID != "rt-1" || rts[0].Capacity != 12 || !rts[0].LastSeen.Equal(now) {
		t.Fatalf("runtimes = %+v", rts)
	}
	rt, ok, err := d.Runtime(ctx, "rt-1")
	if err != nil || !ok || rt.Endpoint != "1:1" || rt.Labels["zone"] != "a" {
		t.Fatalf("runtime = %+v ok=%v err=%v", rt, ok, err)
	}
}
