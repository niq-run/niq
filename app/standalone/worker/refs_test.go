package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/credentials"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// TestCreateRejectsMissingVaultReference: a declaration may carry a reference,
// never a dangling one. The value is stored as given; only its usability is
// checked.
func TestCreateRejectsMissingVaultReference(t *testing.T) {
	rig := newTestRig(t)
	rig.backend.secrets = credentials.New(t.TempDir())

	_, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{
			ID:   "w1",
			Type: "fake",
			Params: map[string]any{
				"name": "alpha",
				"note": "vault://missing",
			},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "no such credential") {
		t.Fatalf("err = %v, want a missing-credential error", err)
	}
}

// TestCreatePersistsReferencesAndLiteralsAsGiven: no sealing, no rewriting.
func TestCreatePersistsReferencesAndLiteralsAsGiven(t *testing.T) {
	rig := newTestRig(t)
	v := credentials.New(t.TempDir())
	if err := v.Put("present", "real-value"); err != nil {
		t.Fatal(err)
	}
	rig.backend.secrets = v

	if _, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{
			ID:   "w2",
			Type: "fake",
			Params: map[string]any{
				"name": "beta",
				"note": "vault://present",
			},
		},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	m, _, _ := rig.manifests.Get("w2")
	if m.Params["note"] != "vault://present" {
		t.Fatalf("params[note] = %v, want the reference unchanged", m.Params["note"])
	}

	// A literal is accepted and left alone (conversion to a reference is a UI
	// action, not a write-path side effect).
	if _, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{
			ID:     "w3",
			Type:   "fake",
			Params: map[string]any{"name": "gamma", "note": "sk-literal"},
		},
	}); err != nil {
		t.Fatalf("Create with literal: %v", err)
	}
	m, _, _ = rig.manifests.Get("w3")
	if m.Params["note"] != "sk-literal" {
		t.Fatalf("params[note] = %v, want the literal preserved", m.Params["note"])
	}
}

// TestUpdateRejectsMissingFileReference: file references are checked too, since
// they are one kind of secret reference.
func TestUpdateRejectsMissingFileReference(t *testing.T) {
	rig := newTestRig(t)
	dir := t.TempDir()
	ok := filepath.Join(dir, "token")
	if err := os.WriteFile(ok, []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.backend.secrets = credentials.New(filepath.Join(dir, "store"))

	if _, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{ID: "w4", Type: "fake", Params: map[string]any{"name": "delta"}},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := rig.backend.Update(context.Background(), "w4", coreworker.WorkerPatch{
		Params: map[string]any{"note": "file:////" + ok},
	}); err != nil {
		t.Fatalf("Update with a readable file: %v", err)
	}
	_, err := rig.backend.Update(context.Background(), "w4", coreworker.WorkerPatch{
		Params: map[string]any{"note": "file:////" + filepath.Join(dir, "nope")},
	})
	if err == nil {
		t.Fatal("expected a missing-file error")
	}
}

// TestCreateValidatesNestedReferences: the walk is recursive, because a
// credential can sit inside an array of objects (mcp's servers[].headers).
func TestCreateValidatesNestedReferences(t *testing.T) {
	rig := newTestRig(t)
	v := credentials.New(t.TempDir())
	if err := v.Put("present", "real"); err != nil {
		t.Fatal(err)
	}
	rig.backend.secrets = v

	nested := func(ref string) map[string]any {
		return map[string]any{"servers": []any{
			map[string]any{"name": "gh", "headers": map[string]any{"Authorization": ref}},
		}}
	}
	if _, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{
			ID: "w5", Type: "fake",
			Params: map[string]any{"name": "eps", "note": nested("vault://missing")},
		},
	}); err == nil || !strings.Contains(err.Error(), "note.servers[0].headers.Authorization") {
		t.Fatalf("err = %v, want a path-specific missing-credential error", err)
	}

	if _, err := rig.backend.Create(context.Background(), coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{
			ID: "w6", Type: "fake",
			Params: map[string]any{"name": "eps", "note": nested("vault://present")},
		},
	}); err != nil {
		t.Fatalf("Create with a present nested ref: %v", err)
	}
}
