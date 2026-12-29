package registry

import (
	"testing"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

func TestBuildBuiltinStub(t *testing.T) {
	r := New()
	inst, err := r.Build(contract.Manifest{ID: "niq", Type: "reason"})
	if err != nil {
		t.Fatal(err)
	}
	if inst == nil {
		t.Fatal("expected an instance")
	}
}

func TestBuildUnknownType(t *testing.T) {
	r := New()
	if _, err := r.Build(contract.Manifest{ID: "x", Type: "unknown"}); err == nil {
		t.Fatal("expected an error for an unknown type")
	}
}
