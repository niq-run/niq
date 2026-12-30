package builtin

import (
	"path/filepath"
	"testing"

	"github.com/niq-run/niq/app/standalone/busidentity"
	"github.com/niq-run/niq/app/standalone/store/identity"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

func testIdentityControl(t *testing.T) (*busidentity.Controller, *eventbus.LayeredRegistry) {
	t.Helper()
	runtime := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	st, err := identity.New(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	return busidentity.New(st, runtime, eventbus.NewTokenSigner([]byte("test-secret"))), runtime
}

func TestProjectIdentityReappliesDurableGrants(t *testing.T) {
	control, runtime := testIdentityControl(t)
	if err := control.Register(corebus.Identity{
		WorkerID:       "w1",
		Type:           "reason",
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("request.*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("worker.discover")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Revoke("w1"); err != nil {
		t.Fatal(err)
	}
	if err := ProjectIdentity(control, corebus.Identity{WorkerID: "w1", Type: "reason"}); err != nil {
		t.Fatalf("ProjectIdentity: %v", err)
	}
	id, ok := runtime.Lookup("w1")
	if !ok || len(id.PublishAllow) != 1 || id.PublishAllow[0].Type != "request.*" {
		t.Fatalf("runtime identity = %+v (ok=%v)", id, ok)
	}
}

func TestProjectIdentityRequiresSeededIdentity(t *testing.T) {
	control, _ := testIdentityControl(t)
	if err := ProjectIdentity(control, corebus.Identity{WorkerID: "missing", Type: "reason"}); err == nil {
		t.Fatal("projection succeeded without a durable identity")
	}
}
