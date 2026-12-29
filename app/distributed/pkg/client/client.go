// Package client provides service-to-service HTTP clients for the skeleton.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

// Base is the shared HTTP plumbing.
type Base struct {
	Addr string
	HTTP *http.Client
}

func newBase(addr string) Base {
	return Base{Addr: addr, HTTP: &http.Client{Timeout: 5 * time.Second}}
}

func (b Base) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+b.Addr+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.do(req, out)
}

func (b Base) get(ctx context.Context, path string, query url.Values, out any) error {
	target := "http://" + b.Addr + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	return b.do(req, out)
}

func (b Base) do(req *http.Request, out any) error {
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("client: %s: status %d", req.URL.Path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// WorkerControl talks to worker-control.
type WorkerControl struct{ Base }

// NewWorkerControl creates a client for worker-control at addr.
func NewWorkerControl(addr string) *WorkerControl {
	return &WorkerControl{newBase(addr)}
}

// Deploy sends a deploy request.
func (c *WorkerControl) Deploy(ctx context.Context, req contract.DeployRequest) (contract.DeployResponse, error) {
	var out contract.DeployResponse
	err := c.post(ctx, "/deploy", req, &out)
	return out, err
}

// Assignments reads the current placement table.
func (c *WorkerControl) Assignments(ctx context.Context) (contract.AssignmentsResponse, error) {
	var out contract.AssignmentsResponse
	err := c.get(ctx, "/assignments", nil, &out)
	return out, err
}

// WorkerRuntime talks to one worker-runtime.
type WorkerRuntime struct{ Base }

// NewWorkerRuntime creates a client for a worker-runtime at addr.
func NewWorkerRuntime(addr string) *WorkerRuntime {
	return &WorkerRuntime{newBase(addr)}
}

// Start requests that the runtime host a worker.
func (c *WorkerRuntime) Start(ctx context.Context, req contract.StartRequest) (contract.StartResponse, error) {
	var out contract.StartResponse
	err := c.post(ctx, "/start", req, &out)
	return out, err
}

// EventRouter talks to event-router.
type EventRouter struct{ Base }

// NewEventRouter creates a client for event-router at addr.
func NewEventRouter(addr string) *EventRouter {
	return &EventRouter{newBase(addr)}
}

// Publish sends an event through event-router.
func (c *EventRouter) Publish(ctx context.Context, req contract.PublishRequest) (contract.PublishResponse, error) {
	var out contract.PublishResponse
	err := c.post(ctx, "/publish", req, &out)
	return out, err
}

// Events queries events through event-router.
func (c *EventRouter) Events(ctx context.Context, workerID string, limit int) (contract.EventsResponse, error) {
	q := url.Values{}
	q.Set("worker_id", workerID)
	q.Set("limit", strconv.Itoa(limit))
	var out contract.EventsResponse
	err := c.get(ctx, "/events", q, &out)
	return out, err
}
