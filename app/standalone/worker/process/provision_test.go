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

func testRig(t *testing.T) (*busidentity.Controller, *eventbus.LayeredRegistry, *eventbus.TokenSigner) {
	t.Helper()
	registry := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	st, err := identity.New(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	signer := eventbus.NewTokenSigner([]byte("test-secret"))
	return busidentity.New(st, registry, signer), registry, signer
}

// TestProvisionManagedProcessIsTemp verifies a launched child gets a temporary
// identity and token; its durable identity has no persisted credential, while
// its grants survive.
func TestProvisionManagedProcessIsTemp(t *testing.T) {
	control, registry, signer := testRig(t)

	cred, err := ProvisionManagedProcess(registry, signer, control, IdentitySpec{ID: "child", Type: "mcp"})
	if err != nil {
		t.Fatalf("ProvisionManagedProcess: %v", err)
	}
	if cred == "" {
		t.Fatal("no credential minted")
	}
	if claims, err := signer.Verify(cred); err != nil || claims.WorkerID != "child" {
		t.Fatalf("credential verify = %+v, %v", claims, err)
	}
	id, ok := registry.Lookup("child")
	if !ok || !id.Remote {
		t.Fatalf("runtime identity = %+v (ok=%v)", id, ok)
	}
	durable, ok := control.Lookup("child")
	if !ok || !durable.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", durable, ok)
	}
	if cred, _ := control.Credential("child"); cred != "" {
		t.Fatalf("managed process persisted a credential: %q", cred)
	}
	if len(durable.PublishAllow) == 0 || len(durable.SubscribeAllow) == 0 {
		t.Fatalf("durable grants = %+v, want the type defaults", durable)
	}
}

// TestProvisionUnmanagedProcessPersists verifies a dial-in worker gets a
// durable credential through the controller on first provision and reuses it.
func TestProvisionUnmanagedProcessPersists(t *testing.T) {
	control, _, _ := testRig(t)

	cred, err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"})
	if err != nil {
		t.Fatalf("ProvisionUnmanagedProcess: %v", err)
	}
	if cred == "" {
		t.Fatal("no credential minted")
	}
	id, ok := control.Lookup("remote")
	if !ok || !id.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", id, ok)
	}
	if stored, ok := control.Credential("remote"); !ok || stored != cred {
		t.Fatalf("stored credential = %q (ok=%v), want %q", stored, ok, cred)
	}

	again, err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"})
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if again != cred {
		t.Fatalf("credential regenerated: %q -> %q", cred, again)
	}
}

// TestUnmanagedReprojectAfterArchive verifies restoring an archived dial-in
// worker makes its identity routable again without re-minting anything.
func TestUnmanagedReprojectAfterArchive(t *testing.T) {
	control, registry, _ := testRig(t)
	cred, err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Revoke("remote"); err != nil {
		t.Fatal(err)
	}
	again, err := ProvisionUnmanagedProcess(control, IdentitySpec{ID: "remote", Type: "mcp"})
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if again != cred {
		t.Fatalf("credential changed: %q -> %q", cred, again)
	}
	id, ok := registry.Lookup("remote")
	if !ok || !id.Remote {
		t.Fatalf("runtime identity = %+v (ok=%v)", id, ok)
	}
}

// TestManagedProcessReusesDurableGrants verifies an explicit grant (here: deny
// all) survives a relaunch instead of being re-seeded with the default.
func TestManagedProcessReusesDurableGrants(t *testing.T) {
	control, registry, signer := testRig(t)
	if _, err := ProvisionManagedProcess(registry, signer, control, IdentitySpec{ID: "child", Type: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if err := control.UpdateACL("child", []event.PublishPattern{}, []event.EventPattern{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ProvisionManagedProcess(registry, signer, control, IdentitySpec{ID: "child", Type: "mcp"}); err != nil {
		t.Fatal(err)
	}
	id, _ := control.Lookup("child")
	if len(id.PublishAllow) != 0 || len(id.SubscribeAllow) != 0 {
		t.Fatalf("grants were re-seeded: %+v", id)
	}
}
