package directoryregistry

import (
	"context"
	"errors"
	"testing"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestRegistryOwnerLeaseEpochAndExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	r := New(Config{Now: func() time.Time { return now }})
	ctx := context.Background()
	o, err := r.EnsureOwner(ctx, "w1", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if o.Epoch != 1 || o.RuntimeID != "standalone-local" || !r.Active("w1") {
		t.Fatalf("owner = %+v active=%v", o, r.Active("w1"))
	}
	again, err := r.EnsureOwner(ctx, "w1", 10*time.Second)
	if err != nil || again.Epoch != 1 {
		t.Fatalf("EnsureOwner existing = %+v err=%v", again, err)
	}
	if err := r.RenewOwner(ctx, "w1", 1, 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := r.RenewOwner(ctx, "w1", 99, 20*time.Second); !errors.Is(err, coreworker.ErrEpochMismatch) {
		t.Fatalf("renew stale = %v", err)
	}
	now = now.Add(21 * time.Second)
	if r.Active("w1") {
		t.Fatal("owner should have expired")
	}
	o2, err := r.EnsureOwner(ctx, "w1", 0)
	if err != nil || o2.Epoch != 2 {
		t.Fatalf("new owner = %+v err=%v", o2, err)
	}
	if err := r.ReleaseOwner(ctx, "w1", 1); !errors.Is(err, coreworker.ErrEpochMismatch) {
		t.Fatalf("release stale = %v", err)
	}
	if err := r.ReleaseOwner(ctx, "w1", 2); err != nil {
		t.Fatal(err)
	}
	if r.Active("w1") {
		t.Fatal("released owner still active")
	}
}

func TestRegistryProfilesTrackActivation(t *testing.T) {
	r := New(Config{})
	r.SetProfile(Profile{WorkerID: "b", Type: "reason", Description: "thinker"})
	r.SetProfile(Profile{WorkerID: "a", Type: "workspace", Description: "files"})
	if _, err := r.EnsureOwner(context.Background(), "a", 0); err != nil {
		t.Fatal(err)
	}
	ps := r.Profiles()
	if len(ps) != 2 || ps[0].WorkerID != "a" || ps[0].State != "active" || ps[1].WorkerID != "b" || ps[1].State != "" {
		t.Fatalf("profiles = %+v", ps)
	}
}
