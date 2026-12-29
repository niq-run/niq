package lifecycle

import (
	"github.com/niq-run/niq/core/itfs/worker"
)

// StateRecord is the persisted runtime half of a worker: its lifecycle state
// and latest snapshot. The definition half (id/type/params) is not stored
// here — it belongs to whatever layer declares the worker (a project's
// project.json), which hands the config back on recovery.
type StateRecord struct {
	ID       string
	State    worker.WorkerState
	Snapshot []byte
}

// WorkerStore is the persistence backend for managed workers' runtime state.
// Controller calls SaveState on every lifecycle transition and LoadAll (or the
// point-read extensions below) on recovery. The concrete implementation lives
// in the assembly layer (project), which owns the storage layout — lifecycle
// only depends on this contract.
type WorkerStore interface {
	// SaveState writes the worker's lifecycle state and latest snapshot.
	SaveState(id string, state worker.WorkerState, snapshot []byte) error
	// LoadAll returns every persisted state record.
	LoadAll() ([]StateRecord, error)
	// Delete removes a worker's persisted directory.
	Delete(id string) error
}

// stateByIDLoader is the optional point-read extension: recovery reads one
// worker's full record without scanning every other worker's state file.
type stateByIDLoader interface {
	LoadState(id string) (StateRecord, bool, error)
}

// stateStatusLoader is the optional lightweight-read extension: recovery learns
// a lazy worker's lifecycle state without loading its snapshot.
type stateStatusLoader interface {
	LoadStateStatus(id string) (worker.WorkerState, bool, error)
}
