package process

import (
	"path/filepath"
	"testing"

	"github.com/niq-run/niq/app/standalone/busidentity"
	"github.com/niq-run/niq/app/standalone/store/identity"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// TestBuildRemoteIdentityDefaults verifies the default ACLs: a dialect-in
// worker gets the broad wildcard, while a niq link's far-side identity gets only what the
// bridge needs on the far side.
func TestBuildRemoteIdentityDefaults(t *testing.T) {
	normal := BuildRemoteIdentity(&IdentitySpec{ID: "w", Type: "mcp"})
	if len(normal.SubscribeAllow) != 1 || string(normal.SubscribeAllow[0].Type) != "*" {
		t.Fatalf("normal subscribe = %+v, want [*]", normal.SubscribeAllow)
	}
	if len(normal.PublishAllow) != 1 || string(normal.PublishAllow[0].Type) != "*" {
		t.Fatalf("normal publish = %+v, want [*]", normal.PublishAllow)
	}
	if !normal.Remote {
		t.Fatal("a third-party identity must be marked Remote")
	}

	peer := BuildRemoteIdentity(&IdentitySpec{ID: "far", Type: "niq"})
	if len(peer.SubscribeAllow) != 3 {
		t.Fatalf("niq subscribe = %+v, want worker.input + worker.health + worker.discover", peer.SubscribeAllow)
	}
	if len(peer.PublishAllow) != 3 {
		t.Fatalf("niq publish = %+v, want worker.input + request.* + worker.ready", peer.PublishAllow)
	}
}

func testRig(t *testing.T) (*busidentity.Controller, *eventbus.LayeredRegistry) {
	t.Helper()
	registry := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	st, err := identity.New(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	return busidentity.New(st, registry), registry
}

// TestProvisionManagedProcessSeedsIdentity verifies a launched child gets a
// projected remote identity and its ACL; no credential is minted or stored.
func TestProvisionManagedProcessSeedsIdentity(t *testing.T) {
	control, registry := testRig(t)
	if err := ProvisionManagedProcess(control, IdentitySpec{ID: "child", Type: "mcp"}); err != nil {
		t.Fatalf("ProvisionManagedProcess: %v", err)
	}
	id, ok := registry.Lookup("child")
	if !ok || !id.Remote {
		t.Fatalf("runtime identity = %+v (ok=%v)", id, ok)
	}
	durable, ok := control.Lookup("child")
	if !ok || !durable.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", durable, ok)
	}
	if len(durable.PublishAllow) == 0 || len(durable.SubscribeAllow) == 0 {
		t.Fatalf("durable grants = %+v, want the type defaults", durable)
	}
}

// TestProvisionUnmanagedProcessReprojects verifies a dial-in worker gets a
// durable identity through the controller and can be re-projected after its
// runtime projection was dropped (archive/restore).
func TestProvisionUnmanagedProcessReprojects(t *testing.T) {
	control, registry := testRig(t)
	if err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"}); err != nil {
		t.Fatalf("ProvisionUnmanagedProcess: %v", err)
	}
	id, ok := control.Lookup("remote")
	if !ok || !id.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", id, ok)
	}
	if err := registry.Revoke("remote"); err != nil {
		t.Fatal(err)
	}
	if err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"}); err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	live, ok := registry.Lookup("remote")
	if !ok || !live.Remote {
		t.Fatalf("runtime identity = %+v (ok=%v)", live, ok)
	}
}

// TestManagedProcessReusesDurableGrants verifies an explicit grant (here: deny
// all) survives a relaunch instead of being re-seeded with the default.
func TestManagedProcessReusesDurableGrants(t *testing.T) {
	control, _ := testRig(t)
	if err := ProvisionManagedProcess(control, IdentitySpec{ID: "child", Type: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if err := control.UpdateACL("child", []event.PublishPattern{}, []event.EventPattern{}); err != nil {
		t.Fatal(err)
	}
	if err := ProvisionManagedProcess(control, IdentitySpec{ID: "child", Type: "mcp"}); err != nil {
		t.Fatal(err)
	}
	id, _ := control.Lookup("child")
	if len(id.PublishAllow) != 0 || len(id.SubscribeAllow) != 0 {
		t.Fatalf("grants were re-seeded: %+v", id)
	}
}
