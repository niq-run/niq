package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/directory"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Directory talks to worker-directory over HTTP and implements the shared
// coreworker.Directory contract.
type Directory struct{ Base }

// NewDirectory creates a directory client for addr.
func NewDirectory(addr string) *Directory {
	return &Directory{newBase(addr)}
}

func (c *Directory) postDo(ctx context.Context, path string, in any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.Addr+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}

func (c *Directory) Lookup(ctx context.Context, workerID string) (coreworker.Owner, bool, error) {
	var out coreworker.Owner
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.Addr+"/owners/"+workerID, nil)
	if err != nil {
		return out, false, err
	}
	err = c.do(req, &out)
	if err != nil {
		if err == errNotFound {
			return coreworker.Owner{}, false, nil
		}
		return out, false, err
	}
	return out, true, nil
}

func (c *Directory) Runtime(ctx context.Context, runtimeID string) (coreworker.RuntimeInfo, bool, error) {
	var out coreworker.RuntimeInfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.Addr+"/runtimes/"+runtimeID, nil)
	if err != nil {
		return out, false, err
	}
	err = c.do(req, &out)
	if err != nil {
		if err == errNotFound {
			return coreworker.RuntimeInfo{}, false, nil
		}
		return out, false, err
	}
	return out, true, nil
}

func (c *Directory) EnsureOwner(ctx context.Context, workerID string, ttl time.Duration) (coreworker.Owner, error) {
	var out coreworker.Owner
	err := c.postDo(ctx, "/owners/ensure", directory.EnsureOwnerRequest{WorkerID: workerID, TTLMillis: ttl.Milliseconds()}, &out)
	return out, err
}

func (c *Directory) RenewOwner(ctx context.Context, workerID string, epoch uint64, ttl time.Duration) error {
	return c.postDo(ctx, "/owners/renew", directory.RenewOwnerRequest{WorkerID: workerID, Epoch: epoch, TTLMillis: ttl.Milliseconds()}, nil)
}

func (c *Directory) ReleaseOwner(ctx context.Context, workerID string, epoch uint64) error {
	return c.postDo(ctx, "/owners/release", directory.ReleaseOwnerRequest{WorkerID: workerID, Epoch: epoch}, nil)
}

func (c *Directory) RegisterRuntime(ctx context.Context, info coreworker.RuntimeInfo) error {
	return c.postDo(ctx, "/runtimes", info, nil)
}

func (c *Directory) HeartbeatRuntime(ctx context.Context, runtimeID string, capacity int) error {
	return c.postDo(ctx, "/runtimes/heartbeat", directory.HeartbeatRequest{RuntimeID: runtimeID, Capacity: capacity}, nil)
}

func (c *Directory) Runtimes(ctx context.Context) ([]coreworker.RuntimeInfo, error) {
	var out directory.RuntimesResponse
	err := c.get(ctx, "/runtimes", nil, &out)
	return out.Runtimes, err
}

var _ coreworker.Directory = (*Directory)(nil)

// errNotFound distinguishes a 404 from transport errors so contract lookups
// can return (zero, false, nil).
var errNotFound = fmt.Errorf("client: not found")

// do performs req; the shared Base.do collapses status codes, so Directory
// keeps its own tiny do to preserve 404 semantics.
func (c *Directory) do(req *http.Request, out any) error {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return errNotFound
	}
	if resp.StatusCode >= http.StatusBadRequest {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("client: %s: status %d: %s", req.URL.Path, resp.StatusCode, bytes.TrimSpace(b))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
