package httptrans

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

func newTrustedServerHarness(t *testing.T) *Server {
	t.Helper()
	reg, err := eventbus.NewFileIdentityRegistry(filepath.Join(t.TempDir(), "id.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []corebus.Identity{
		{WorkerID: "remote-w", Type: "mcp", Remote: true, PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}},
		{WorkerID: "reason", Type: "reason", PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}},
	} {
		if err := reg.Register(id); err != nil {
			t.Fatal(err)
		}
	}
	return NewTrustedServer(eventbus.NewRouter(reg, nil), reg, ":0")
}

func TestTrustedServerRequiresLoopbackAndWorkerID(t *testing.T) {
	srv := newTrustedServerHarness(t)

	// Non-loopback peers are rejected even when they present a valid-looking
	// gateway header or claimed worker_id: the gateway/OS boundary is the trust.
	r := httptest.NewRequest("GET", "/events?worker_id=remote-w", nil)
	r.RemoteAddr = "203.0.113.9:9999"
	r.Header.Set("X-Niq-Worker-ID", "remote-w")
	if _, err := srv.authenticateRequest(r, "ignored", "remote-w"); err == nil {
		t.Fatal("non-loopback peer must be rejected")
	}

	// Loopback without either the gateway-injected header or a claimed id is rejected.
	r = httptest.NewRequest("GET", "/events", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	if _, err := srv.authenticateRequest(r, "ignored", ""); err == nil {
		t.Fatal("loopback request without worker id must be rejected")
	}

	// A non-remote (managed in-process) identity cannot be claimed over the bus.
	r = httptest.NewRequest("GET", "/events?worker_id=reason", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	if _, err := srv.authenticateRequest(r, "", "reason"); err == nil {
		t.Fatal("non-remote identity must be rejected")
	}
}

func TestTrustedServerGatewayHeaderOverridesClaimedID(t *testing.T) {
	srv := newTrustedServerHarness(t)

	// The gateway-injected header wins over a conflicting body/query worker_id.
	r := httptest.NewRequest("GET", "/events?worker_id=reason", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set("X-Niq-Worker-ID", "remote-w")
	id, err := srv.authenticateRequest(r, "ignored", "reason")
	if err != nil {
		t.Fatalf("authenticateRequest: %v", err)
	}
	if id.WorkerID != "remote-w" {
		t.Fatalf("worker id = %q, want remote-w from gateway header", id.WorkerID)
	}

	// Local managed workers may declare worker_id directly on loopback.
	r = httptest.NewRequest("GET", "/events?worker_id=remote-w", nil)
	r.RemoteAddr = "[::1]:5555"
	id, err = srv.authenticateRequest(r, "", "remote-w")
	if err != nil {
		t.Fatalf("authenticateRequest claimed id: %v", err)
	}
	if id.WorkerID != "remote-w" {
		t.Fatalf("worker id = %q, want remote-w", id.WorkerID)
	}
}
