package baseworker

import (
	"sync"
	"time"
)

// Activity: the moment a worker last did something its owner may want to
// surface — the "most recently used" ordering a worker list shows.
//
// It lives here, not in a specific worker, because it is not about what a worker
// does with an event; it is about the fact that the event reached it. Any worker
// can call TouchActive from its own loop; whether an event counts as use is the
// worker's policy (reason, for instance, ignores presence broadcasts).
//
// The stamp is in-memory here; persistence is the owner's business, through
// SetOnActive. A worker with no sink still answers LastActive for its lifetime.
//
// Like the extension registry and the durable-change channel, the state lives
// behind a pointer so BaseWorker stays copyable by value and copies share one
// stamp.
//
// TODO(activity): reason is the only caller today (coding inherits it). The
// remaining built-ins — timer, program, directory, host, mcp, history — can call
// TouchActive from their event loops with no further machinery; each still
// decides which events count as use.
//
// TODO(sqlite): workers.json is due to become a SQLite table with one row per
// worker, and this stamp an `active_at` column on that row. When that lands, the
// JSON sidecar behind SetOnActive (store.Activity) collapses into the column;
// this type and the TouchActive/LastActive API stay as they are.
type activityState struct {
	mu   sync.RWMutex
	at   time.Time
	hook func(time.Time)
}

// SetOnActive installs the sink that persists this worker's activity stamp.
// The assembly wires it at construction; nil (or never calling this) leaves the
// stamp in memory only. The hook runs on the caller of TouchActive — i.e. on the
// worker's event loop — so it must be a short write, never a snapshot.
func (w *BaseWorker) SetOnActive(fn func(time.Time)) {
	a := w.ensureActivity()
	a.mu.Lock()
	a.hook = fn
	a.mu.Unlock()
}

// TouchActive records that the worker was just used.
func (w *BaseWorker) TouchActive() { w.TouchActiveAt(time.Now().UTC()) }

// TouchActiveAt records a specific moment as the worker's last activity, and
// passes it to the installed sink. The stamp only moves forward, so a replayed
// or out-of-order call cannot push a worker back down the list.
func (w *BaseWorker) TouchActiveAt(at time.Time) {
	if at.IsZero() {
		return
	}
	at = at.UTC()

	a := w.ensureActivity()
	a.mu.Lock()
	if !at.After(a.at) {
		a.mu.Unlock()
		return
	}
	a.at = at
	hook := a.hook
	a.mu.Unlock()

	// Outside the lock: the sink writes to a store, and must never be able to
	// deadlock a concurrent LastActive.
	if hook != nil {
		hook(at)
	}
}

// LastActive returns the last activity stamp, or the zero time when the worker
// has not been used since it started. A restarted worker starts at zero: the
// durable record belongs to the owner, not to the worker instance.
func (w *BaseWorker) LastActive() time.Time {
	if w.activity == nil {
		return time.Time{}
	}
	a := w.activity
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.at
}

// ensureActivity supplies the pointer NewBaseWorker would have installed. It
// exists for BaseWorker values built as struct literals (tests, embedding); the
// normal path is initialized at construction.
func (w *BaseWorker) ensureActivity() *activityState {
	if w.activity == nil {
		w.activity = &activityState{}
	}
	return w.activity
}
