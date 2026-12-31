package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/runtimehost"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Runtime calls a worker-runtime pod's activation API. The endpoint is passed
// per call because the directory owns the authoritative RuntimeInfo.Endpoint.
type Runtime struct {
	HTTP *http.Client
}

// NewRuntime creates a runtime activation client.
func NewRuntime() *Runtime {
	return &Runtime{HTTP: &http.Client{Timeout: 10 * time.Second}}
}

func endpointURL(endpoint, path string) string {
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "http://" + endpoint
	}
	return strings.TrimRight(endpoint, "/") + path
}

func (c *Runtime) post(ctx context.Context, endpoint, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL(endpoint, path), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("client: runtime %s: status %d", path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Activate asks the runtime at endpoint to host workerID.
func (c *Runtime) Activate(ctx context.Context, endpoint, workerID string, spec coreworker.WorkerManifest, epoch uint64) (coreworker.Activation, error) {
	var out coreworker.Activation
	err := c.post(ctx, endpoint, "/activate", runtimehost.ActivateRequest{WorkerID: workerID, Epoch: epoch, Spec: spec}, &out)
	return out, err
}

// Deactivate asks the runtime at endpoint to stop workerID.
func (c *Runtime) Deactivate(ctx context.Context, endpoint, workerID string) error {
	return c.post(ctx, endpoint, "/deactivate", runtimehost.DeactivateRequest{WorkerID: workerID}, nil)
}
