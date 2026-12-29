package directory

import coreworker "github.com/niq-run/niq/core/itfs/worker"

// EnsureOwnerRequest is the worker-directory ensure API body.
type EnsureOwnerRequest struct {
	WorkerID  string `json:"worker_id"`
	TTLMillis int64  `json:"ttl_ms"`
}

// RenewOwnerRequest renews an owner lease only when epoch still matches.
type RenewOwnerRequest struct {
	WorkerID  string `json:"worker_id"`
	Epoch     uint64 `json:"epoch"`
	TTLMillis int64  `json:"ttl_ms"`
}

// ReleaseOwnerRequest releases an owner lease only when epoch still matches.
type ReleaseOwnerRequest struct {
	WorkerID string `json:"worker_id"`
	Epoch    uint64 `json:"epoch"`
}

// HeartbeatRequest refreshes a runtime's liveness and optional capacity.
type HeartbeatRequest struct {
	RuntimeID string `json:"runtime_id"`
	Capacity  int    `json:"capacity,omitempty"`
}

// OwnersResponse is used for simple listings in diagnostics.
type RuntimesResponse struct {
	Runtimes []coreworker.RuntimeInfo `json:"runtimes"`
}
