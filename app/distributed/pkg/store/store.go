// Package store declares the persistence boundaries used by distributed services.
// Implementations are injected; the skeleton ships in-memory ones.
package store

import "github.com/niq-run/niq/app/distributed/pkg/contract"

// ManifestStore holds desired worker declarations.
type ManifestStore interface {
	Save(m contract.Manifest) error
	GetManifest(id string) (contract.Manifest, bool)
	ListManifests() []contract.Manifest
}

// EventStore appends events and answers simple queries.
type EventStore interface {
	Append(e contract.EventView) error
	Query(workerID string, limit int) []contract.EventView
}

// AssignmentStore records worker-to-runtime placement.
type AssignmentStore interface {
	Set(a contract.Assignment) error
	GetAssignment(workerID string) (contract.Assignment, bool)
	ListAssignments() []contract.Assignment
}

// RuntimeStore holds workers hosted by one worker-runtime.
type RuntimeStore interface {
	Start(w contract.WorkerView) bool // false when generation is not newer
	ListWorkers() []contract.WorkerView
}
