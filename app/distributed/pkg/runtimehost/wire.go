package runtimehost

import (
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// ActivateRequest asks a worker-runtime pod to host one worker activation.
type ActivateRequest struct {
	WorkerID string                    `json:"worker_id"`
	Epoch    uint64                    `json:"epoch,omitempty"`
	Spec     coreworker.WorkerManifest `json:"spec"`
}

// DeactivateRequest asks a worker-runtime pod to stop a hosted activation.
type DeactivateRequest struct {
	WorkerID string `json:"worker_id"`
}

// DeliverRequest hands an already-routed event to one activation's mailbox.
type DeliverRequest struct {
	WorkerID string      `json:"worker_id"`
	Event    event.Event `json:"event"`
}

// DeliverResponse is intentionally empty; accepted activations return 204.
