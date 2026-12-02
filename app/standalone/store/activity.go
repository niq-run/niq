package store

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sync"
	"time"

	projworker "github.com/niq-run/niq/app/standalone/worker"
)

// Activity records when each worker last received an event, so the worker list
// can order by "most recently used".
//
// It is deliberately NOT part of State. Runtime state is what a worker needs to
// resume (transcript, pending calls); activity is a derived index about the
// worker's recent use — the list's ordering key, not something any worker reads
// back. Keeping the two apart is also why this is not in workers.json: that file
// is the declarative configuration, rewritten whole on every change, while a
// stamp is written on every event.
//
// One small file per worker:
//
//	<root>/<workerID>/activity.json   — {"last_active_at": "…"}
//
// There is no in-memory cache: a poll reads one small file per worker, which is
// cheap next to the roster walk it already does, and it keeps "a worker created
// a moment ago" visible with no invalidation to get wrong. The file is also the
// crash-recovery copy; a stamp lost to a crash only costs ordering, and the
// worker's next event rewrites it.
//
// TODO(sqlite): workers.json is due to become a SQLite table, one row per
// worker, with `active_at` as a column on that row. This type then disappears:
// Save becomes an UPDATE, LastActive a single-column SELECT, and the "is this
// state?" question is settled by the schema instead of by a sidecar file.
type Activity struct {
	root string

	// locks stripes the read-modify-write of one worker's stamp. Two writers (a
	// live event with a newer time, one replaying an older one) must not invert
	// order, but they must not serialize every worker against every other
	// either — hence stripes, not one mutex.
	locks [64]sync.Mutex
}

// NewActivity creates the activity index rooted at root (the project's workers/
// dir), creating it if missing.
func NewActivity(root string) (*Activity, error) {
	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, fmt.Errorf("store: create activity root: %w", err)
	}
	return &Activity{root: root}, nil
}

func (a *Activity) dir(id string) string {
	return filepath.Join(a.root, projworker.SanitizeID(id))
}

// lockFor returns the stripe guarding id.
func (a *Activity) lockFor(id string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return &a.locks[h.Sum32()%uint32(len(a.locks))]
}

// Save records that id last received an event at at.
//
// Concurrent and out-of-order writers are harmless: a stamp never moves
// backwards, so a checkpoint replaying an older time cannot rewind the list.
func (a *Activity) Save(id string, at time.Time) error {
	if at.IsZero() {
		return nil
	}
	at = at.UTC()
	dir := a.dir(id)

	l := a.lockFor(id)
	l.Lock()
	defer l.Unlock()

	// Compare against the file: it may hold a newer stamp from a previous run.
	// A read failure is not fatal — the write below overwrites a corrupt stamp
	// anyway.
	if onDisk, had, err := readActivity(dir); err == nil && had && !at.After(onDisk) {
		return nil
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", dir, err)
	}
	data, err := json.Marshal(activityFile{LastActiveAt: at})
	if err != nil {
		return fmt.Errorf("store: marshal activity %s: %w", id, err)
	}
	if err := os.WriteFile(filepath.Join(dir, activityFileName), data, 0644); err != nil {
		return fmt.Errorf("store: write activity %s: %w", id, err)
	}
	return nil
}

// LastActive returns the stamp for id. ok is false when the worker has never
// recorded one (never addressed, or its state was removed).
func (a *Activity) LastActive(id string) (time.Time, bool, error) {
	return readActivity(a.dir(id))
}

// activityFile is the on-disk shape of one worker's stamp:
//
//	<root>/<workerID>/activity.json   — {"last_active_at": "…"}
//
// It is split from state.json because that file carries the transcript and can
// be large, while the worker list — polled every few seconds — needs only this
// one timestamp. A worker with no stamp simply has no file.
const activityFileName = "activity.json"

type activityFile struct {
	LastActiveAt time.Time `json:"last_active_at"`
}

// readActivity reads one stamp. A missing file is a legitimate "never active".
func readActivity(dir string) (time.Time, bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, activityFileName))
	if os.IsNotExist(err) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	var rec activityFile
	if err := json.Unmarshal(data, &rec); err != nil {
		return time.Time{}, false, err
	}
	if rec.LastActiveAt.IsZero() {
		return time.Time{}, false, nil
	}
	return rec.LastActiveAt, true, nil
}
