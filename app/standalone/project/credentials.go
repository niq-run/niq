package project

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
	"github.com/niq-run/niq/app/standalone/store"
	projworker "github.com/niq-run/niq/app/standalone/worker"
)

// gatewayCredentialManager adapts the gateway auth HTTP client to the worker
// package interface. The project process never stores or verifies credentials:
// it only asks the local gateway to issue/revoke them over loopback.
type gatewayCredentialManager struct {
	client *auth.Client
}

func newGatewayCredentialManager() projworker.WorkerCredentialManager {
	base := gatewayBaseURL()
	if base == "" {
		return nil
	}
	return &gatewayCredentialManager{client: &auth.Client{BaseURL: base, HTTP: &http.Client{Timeout: 10 * time.Second}}}
}

func (m *gatewayCredentialManager) IssueWorkerCredential(ctx context.Context, projectID, workerID string, opts projworker.WorkerCredentialOptions) (projworker.IssuedWorkerCredential, error) {
	issued, err := m.client.IssueWorker(ctx, projectID, workerID, opts.TTL, opts.Ephemeral, opts.IssuedBy)
	if err != nil {
		return projworker.IssuedWorkerCredential{}, err
	}
	return projworker.IssuedWorkerCredential{ID: issued.ID, Secret: issued.Secret, ExpiresAt: issued.ExpiresAt}, nil
}

func (m *gatewayCredentialManager) RevokeWorkerCredential(ctx context.Context, projectID, workerID string) error {
	return m.client.RevokeWorker(ctx, projectID, workerID)
}

// gatewayBaseURL discovers the local gateway's loopback URL. NIQ_GATEWAY_URL
// wins; otherwise the gateway daemon's runtime record supplies the bound
// address, with the conventional default as the last fallback.
func gatewayBaseURL() string {
	if u := strings.TrimSpace(os.Getenv("NIQ_GATEWAY_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	if b, err := os.ReadFile(store.GatewayRuntimePath()); err == nil {
		var st struct {
			Bound string `json:"bound"`
		}
		if json.Unmarshal(b, &st) == nil && st.Bound != "" {
			return store.LocalhostURL(st.Bound)
		}
	}
	return "http://127.0.0.1:9527"
}
