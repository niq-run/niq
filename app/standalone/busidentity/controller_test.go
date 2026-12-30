package busidentity

import (
	"path/filepath"
	"testing"

	"github.com/niq-run/niq/app/standalone/store/identity"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

func testControl(t *testing.T) (*Controller, *eventbus.LayeredRegistry) {
	t.Helper()
	runtime := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	st, err := identity.New(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	return New(st, runtime, eventbus.NewTokenSigner([]byte("test-secret"))), runtime
}

func TestSeedIdentityResolvesDefaultsAndOverrides(t *testing.T) {
	control, runtime := testControl(t)
	defaults := corebus.IdentitySeed{
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("request.*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("worker.health")},
	}
	seed := corebus.IdentitySeed{
		PublishAllow: []event.PublishPattern{event.NewPublishPattern("custom.*")},
		AcceptFrom:   []string{"host"},
	}
	created, err := control.SeedIdentity(corebus.Identity{WorkerID: "w1", Type: "reason"}, defaults, seed)
	if err != nil {
		t.Fatalf("SeedIdentity: %v", err)
	}
	if !created {
		t.Fatal("created = false, want true for a new identity")
	}
	id, ok := control.Lookup("w1")
	if !ok {
		t.Fatal("identity missing")
	}
	if len(id.PublishAllow) != 1 || id.PublishAllow[0].Type != "custom.*" {
		t.Fatalf("publish = %+v, want explicit override", id.PublishAllow)
	}
	if len(id.SubscribeAllow) != 1 || id.SubscribeAllow[0].Type != "worker.health" {
		t.Fatalf("subscribe = %+v, want type default", id.SubscribeAllow)
	}
	if len(id.AcceptFrom) != 1 || id.AcceptFrom[0] != "host" {
		t.Fatalf("accept_from = %+v, want [host]", id.AcceptFrom)
	}
	if live, ok := runtime.Lookup("w1"); !ok || len(live.PublishAllow) != 1 {
		t.Fatalf("runtime projection = %+v (ok=%v)", live, ok)
	}
}

func TestSeedIdentityKeepsDurableACL(t *testing.T) {
	control, runtime := testControl(t)
	defaults := corebus.IdentitySeed{
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("request.*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("worker.health")},
	}
	if _, err := control.SeedIdentity(corebus.Identity{WorkerID: "w1", Type: "reason"}, defaults, corebus.IdentitySeed{}); err != nil {
		t.Fatal(err)
	}
	// Operator edits the grant to deny-all.
	if err := control.UpdateACL("w1", []event.PublishPattern{}, []event.EventPattern{}); err != nil {
		t.Fatal(err)
	}
	created, err := control.SeedIdentity(corebus.Identity{WorkerID: "w1", Type: "reason"}, defaults, defaults)
	if err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	if created {
		t.Fatal("created = true for an existing identity")
	}
	id, _ := control.Lookup("w1")
	if len(id.PublishAllow) != 0 || len(id.SubscribeAllow) != 0 {
		t.Fatalf("durable grants overwritten: %+v", id)
	}
	if _, ok := runtime.Lookup("w1"); !ok {
		t.Fatal("re-seed did not re-project the identity")
	}
}

func TestSeedIdentityFillsOnlyNilGrantFields(t *testing.T) {
	control, _ := testControl(t)
	if err := control.Register(corebus.Identity{
		WorkerID:     "w1",
		Type:         "reason",
		PublishAllow: []event.PublishPattern{event.NewPublishPattern("custom.*")},
	}); err != nil {
		t.Fatal(err)
	}
	defaults := corebus.IdentitySeed{
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("request.*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("worker.discover")},
	}
	if _, err := control.SeedIdentity(corebus.Identity{WorkerID: "w1", Type: "reason"}, defaults, corebus.IdentitySeed{}); err != nil {
		t.Fatalf("SeedIdentity: %v", err)
	}
	id, _ := control.Lookup("w1")
	if len(id.PublishAllow) != 1 || id.PublishAllow[0].Type != "custom.*" {
		t.Fatalf("explicit publish overwritten: %+v", id.PublishAllow)
	}
	if len(id.SubscribeAllow) != 1 || id.SubscribeAllow[0].Type != "worker.discover" {
		t.Fatalf("nil subscribe not seeded: %+v", id.SubscribeAllow)
	}
}
