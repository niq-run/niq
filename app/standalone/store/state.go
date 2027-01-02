package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/niq-run/niq/app/standalone/helper"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/lifecycle"
)

// State persists in-process workers' runtime state under a root directory, one
// subdirectory per worker:
//
//	<root>/<workerID>/state.json      — {"state": "...", "snapshot": {…}}
//
// The worker's definition (id/type/params) is not stored here: it lives in the
// manifest store, which hands it back on recovery. The root is the project's
// workers/ dir.
//
// The "last active" stamp a worker writes on every event shares that directory
// but is not part of this type: see Activity (activity.go). State is what a
// worker needs to resume; activity is a derived ordering key.
type State struct {
	root string
	// activity is the sidecar index, rooted beside the state files so a worker's
	// directory stays self-contained (deleting the state deletes its stamp too).
	activity *Activity
}

var _ lifecycle.WorkerStore = (*State)(nil)

// NewState creates a state store rooted at root (created if missing).
func NewState(root string) (*State, error) {
	activity, err := NewActivity(root)
	if err != nil {
		return nil, err
	}
	return &State{root: root, activity: activity}, nil
}

// Activity returns the activity index that shares this store's root.
func (s *State) Activity() *Activity { return s.activity }

func (s *State) dir(id string) string {
	return filepath.Join(s.root, helper.DirName(id))
}

// SaveState implements lifecycle.WorkerStore.
func (s *State) SaveState(id string, state coreworker.WorkerState, snapshot []byte) error {
	dir := s.dir(id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", dir, err)
	}
	// Snapshots are stored as raw JSON: a string field would re-escape every
	// quote of the inner JSON (~25% overhead on transcript-heavy snapshots) and
	// make state.json unreadable. Nil/empty is legitimate ("no state").
	if len(snapshot) > 0 && !json.Valid(snapshot) {
		return fmt.Errorf("store: snapshot %s is not valid JSON", id)
	}
	rec := stateFile{State: state, Snapshot: json.RawMessage(snapshot)}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("store: marshal state %s: %w", id, err)
	}
	// Atomic: the project reads its own state files (and migrations read them
	// from a second process), so a reader must never see a half-written snapshot.
	if err := writeRawAtomic(filepath.Join(dir, "state.json"), data); err != nil {
		return fmt.Errorf("store: write state %s: %w", id, err)
	}
	return nil
}

// SaveStateOnly updates the lifecycle state while preserving the existing
// persisted snapshot verbatim. It is used when suspending an untouched lazy
// worker: the snapshot must not be loaded or overwritten just to flip state.
func (s *State) SaveStateOnly(id string, state coreworker.WorkerState) error {
	dir := s.dir(id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", dir, err)
	}
	path := filepath.Join(dir, "state.json")
	rec := stateFile{State: state}
	if data, err := os.ReadFile(path); err == nil {
		var existing stateFile
		if json.Unmarshal(data, &existing) == nil {
			rec.Snapshot = existing.Snapshot
		}
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("store: marshal state %s: %w", id, err)
	}
	if err := writeRawAtomic(path, data); err != nil {
		return fmt.Errorf("store: write state %s: %w", id, err)
	}
	return nil
}

// LoadState reads one worker's persisted record by id without scanning the
// other worker directories. It has the same tolerance as LoadAll: a missing or
// unreadable state file is "no state", not an error, because state is
// derivative and a broken file must not fail startup.
func (s *State) LoadState(id string) (lifecycle.StateRecord, bool, error) {
	state, snapshot, err := readStateFile(filepath.Join(s.dir(id), "state.json"))
	if err != nil {
		return lifecycle.StateRecord{}, false, nil
	}
	return lifecycle.StateRecord{
		ID:       id,
		State:    state,
		Snapshot: snapshot,
	}, true, nil
}

// LoadStateStatus reads only the lifecycle state from one worker's state.json
// without decoding its snapshot. Recovery uses it to decide whether a
// lazy-restore worker is running or suspended without reading a large snapshot.
func (s *State) LoadStateStatus(id string) (coreworker.WorkerState, bool, error) {
	path := filepath.Join(s.dir(id), "state.json")
	f, err := os.Open(path)
	if err != nil {
		return "", false, nil
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return "", false, nil
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", false, nil
		}
		key, _ := keyTok.(string)
		if key == "state" {
			var st coreworker.WorkerState
			if err := dec.Decode(&st); err != nil {
				return "", false, nil
			}
			return st, true, nil
		}
		// SaveState always writes state first; an older/unexpected field order
		// falls back to the full parse so the answer stays correct.
		st, _, err := readStateFile(path)
		if err != nil {
			return "", false, nil
		}
		return st, true, nil
	}
	return "", false, nil
}

// LoadAll implements lifecycle.WorkerStore.
func (s *State) LoadAll() ([]lifecycle.StateRecord, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("store: read state root: %w", err)
	}
	var recs []lifecycle.StateRecord
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		// The directory name is helper.DirName(id): plain for path-safe ids,
		// hex-encoded otherwise, so an id with non-ASCII text still round-trips.
		id := helper.DirID(de.Name())
		state, snapshot, err := readStateFile(filepath.Join(s.root, de.Name(), "state.json"))
		if err != nil {
			continue
		}
		recs = append(recs, lifecycle.StateRecord{
			ID:       id,
			State:    state,
			Snapshot: snapshot,
		})
	}
	return recs, nil
}

// Delete implements lifecycle.WorkerStore. The worker's activity sidecar lives
// in the same directory, so it goes too: a re-created worker under the same id
// starts clean.
func (s *State) Delete(id string) error {
	return os.RemoveAll(s.dir(id))
}

type stateFile struct {
	State    coreworker.WorkerState `json:"state"`
	Snapshot json.RawMessage        `json:"snapshot,omitempty"`
}

func readStateFile(path string) (coreworker.WorkerState, []byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return coreworker.StateRunning, nil, err
	}
	var rec stateFile
	if err := json.Unmarshal(data, &rec); err != nil {
		return coreworker.StateRunning, nil, err
	}
	return rec.State, []byte(rec.Snapshot), nil
}
