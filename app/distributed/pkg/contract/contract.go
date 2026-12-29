// Package contract defines the wire shapes exchanged between distributed services.
package contract

// Manifest is a distributed-local desired worker declaration. Scope is not part of
// this skeleton; IDs are plain strings.
type Manifest struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Generation int64          `json:"generation"`
	Params     map[string]any `json:"params,omitempty"`
}

// DeployRequest is sent by console to worker-control when a manifest changes.
type DeployRequest struct {
	WorkerID string   `json:"worker_id"`
	Manifest Manifest `json:"manifest"`
}

// DeployResponse reports where a worker was placed.
type DeployResponse struct {
	Accepted bool   `json:"accepted"`
	Runtime  string `json:"runtime,omitempty"`
	Error    string `json:"error,omitempty"`
}

// StartRequest is sent by worker-control to a chosen worker-runtime.
type StartRequest struct {
	WorkerID string   `json:"worker_id"`
	Manifest Manifest `json:"manifest"`
}

// StartResponse acknowledges a start request.
type StartResponse struct {
	Accepted bool   `json:"accepted"`
	Error    string `json:"error,omitempty"`
}

// PublishRequest is the event-router Publish API body.
type PublishRequest struct {
	WorkerID string         `json:"worker_id"`
	Type     string         `json:"type"`
	Payload  map[string]any `json:"payload,omitempty"`
	Targets  []string       `json:"targets,omitempty"`
}

// PublishResponse acknowledges a publish.
type PublishResponse struct {
	Accepted bool   `json:"accepted"`
	ID       string `json:"id,omitempty"`
	Error    string `json:"error,omitempty"`
}

// EventView is the read model served by events-api.
type EventView struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	WorkerID string         `json:"worker_id"`
	Payload  map[string]any `json:"payload,omitempty"`
	Targets  []string       `json:"targets,omitempty"`
}

// EventsResponse is the events query result.
type EventsResponse struct {
	Events []EventView `json:"events"`
}

// Assignment records which runtime hosts a worker.
type Assignment struct {
	WorkerID   string `json:"worker_id"`
	Runtime    string `json:"runtime"`
	Generation int64  `json:"generation"`
}

// AssignmentsResponse is the assignment list.
type AssignmentsResponse struct {
	Assignments []Assignment `json:"assignments"`
}

// WorkerView is a running worker on a runtime.
type WorkerView struct {
	WorkerID   string `json:"worker_id"`
	Type       string `json:"type"`
	Generation int64  `json:"generation"`
	StartedAt  int64  `json:"started_at"`
}

// WorkersResponse is the running-worker list of a runtime.
type WorkersResponse struct {
	Workers []WorkerView `json:"workers"`
}
