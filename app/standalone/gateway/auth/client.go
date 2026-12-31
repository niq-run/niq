package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is the loopback HTTP client a local project process uses to ask the
// gateway credential module to issue or revoke worker credentials. The
// gateway trusts loopback callers as the local operator, so no project service
// credential is needed.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *Client) endpoint(projectID, suffix string) string {
	return strings.TrimRight(c.BaseURL, "/") + "/internal/projects/" + url.PathEscape(projectID) + "/worker-credentials" + suffix
}

// IssueWorker asks the gateway to mint a credential for projectID+workerID.
// ttl <= 0 means no expiry; ephemeral credentials stay in gateway memory.
func (c *Client) IssueWorker(ctx context.Context, projectID, workerID string, ttl time.Duration, ephemeral bool, issuedBy string) (IssuedWorkerCredential, error) {
	body, _ := json.Marshal(map[string]any{
		"worker_id":   workerID,
		"ttl_seconds": int64(ttl / time.Second),
		"ephemeral":   ephemeral,
		"issued_by":   issuedBy,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(projectID, ""), bytes.NewReader(body))
	if err != nil {
		return IssuedWorkerCredential{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return IssuedWorkerCredential{}, fmt.Errorf("gateway credential issue: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return IssuedWorkerCredential{}, fmt.Errorf("gateway credential issue (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out IssuedWorkerCredential
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return IssuedWorkerCredential{}, fmt.Errorf("gateway credential issue: decode: %w", err)
	}
	if out.Secret == "" {
		return IssuedWorkerCredential{}, fmt.Errorf("gateway credential issue: empty credential")
	}
	return out, nil
}

// RevokeWorker revokes every active credential for projectID+workerID.
func (c *Client) RevokeWorker(ctx context.Context, projectID, workerID string) error {
	body, _ := json.Marshal(map[string]any{"worker_id": workerID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(projectID, "/revoke"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("gateway credential revoke: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("gateway credential revoke (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
