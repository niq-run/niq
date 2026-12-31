package project

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/standalone/store"
	projworker "github.com/niq-run/niq/app/standalone/worker"
)

func TestGatewayBaseURLPrefersEnvThenRuntime(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_GATEWAY_URL", "http://127.0.0.1:7777/")
	if got := gatewayBaseURL(); got != "http://127.0.0.1:7777" {
		t.Fatalf("gatewayBaseURL with env = %q", got)
	}

	t.Setenv("NIQ_GATEWAY_URL", "")
	if got := gatewayBaseURL(); got != "http://127.0.0.1:9527" {
		t.Fatalf("gatewayBaseURL default = %q", got)
	}

	if err := os.MkdirAll(filepathDir(store.GatewayRuntimePath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.GatewayRuntimePath(), []byte(`{"bound":"127.0.0.1:8686"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := gatewayBaseURL(), store.LocalhostURL("127.0.0.1:8686"); got != want {
		t.Fatalf("gatewayBaseURL runtime = %q, want %q", got, want)
	}
}

func TestGatewayCredentialManagerCallsGatewayLoopbackAPI(t *testing.T) {
	var issueBody, revokeBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasSuffix(r.URL.Path, "/revoke") {
			revokeBody = body
			w.WriteHeader(http.StatusOK)
			return
		}
		issueBody = body
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cred-1", "project_id": "alpha", "worker_id": "w1",
			"credential": "niqw_secret", "created_at": time.Now().UTC(),
		})
	}))
	defer srv.Close()
	t.Setenv("NIQ_GATEWAY_URL", srv.URL)
	m := newGatewayCredentialManager()
	issued, err := m.IssueWorkerCredential(context.Background(), "alpha", "w1", projworker.WorkerCredentialOptions{
		TTL: 30 * time.Second, Ephemeral: true, IssuedBy: "project:alpha",
	})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if issued.ID != "cred-1" || issued.Secret != "niqw_secret" {
		t.Fatalf("issued = %+v", issued)
	}
	if issueBody["worker_id"] != "w1" || issueBody["ttl_seconds"] != float64(30) || issueBody["ephemeral"] != true {
		t.Fatalf("issue body = %+v", issueBody)
	}
	if err := m.RevokeWorkerCredential(context.Background(), "alpha", "w1"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if revokeBody["worker_id"] != "w1" {
		t.Fatalf("revoke body = %+v", revokeBody)
	}
}

func filepathDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return "."
}
