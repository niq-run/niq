package provider

import (
	"testing"

	"github.com/niq-run/niq/app/distributed/pkg/config"
)

func TestMemoryProviderSuppliesAllDependencies(t *testing.T) {
	p, err := New("memory", config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Manifests() == nil || p.Events() == nil || p.Assignments() == nil ||
		p.Hosted() == nil || p.Bus() == nil || p.Workers() == nil {
		t.Fatal("memory provider returned a nil dependency")
	}
}

func TestUnknownProvider(t *testing.T) {
	if _, err := New("postgres", config.Config{}); err == nil {
		t.Fatal("expected an error for an unregistered provider")
	}
}
