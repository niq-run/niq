package worker

import (
	"context"
	"encoding/json"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// WorkerRosterQuery selects one slice of the management-plane worker roster.
type WorkerRosterQuery struct {
	// Archived asks for the archived declarations instead of the active set.
	Archived bool `json:"archived,omitempty"`
}

// WorkerRosterEntry is one row of the management-plane worker roster: the
// cross-facet read model joining bus identity, declaration/display metadata,
// lifecycle-reported state, live bus presence and optional activity facts.
//
// It is a read-only projection: writes belong to the focused control planes
// (ManifestController, LifecycleController, IdentityController). Activity is
// generic JSON (whatever the worker family reports) so this core contract does
// not depend on a concrete worker implementation; presentation layers may
// decode it into a family-specific shape.
type WorkerRosterEntry struct {
	ID             string                 `json:"id"`
	Type           string                 `json:"type"`
	Label          string                 `json:"label,omitempty"`
	Tags           []string               `json:"tags,omitempty"`
	Description    string                 `json:"description,omitempty"`
	Params         map[string]any         `json:"params,omitempty"`
	PublishAllow   []event.PublishPattern `json:"publish_allow,omitempty"`
	SubscribeAllow []event.EventPattern   `json:"subscribe_allow,omitempty"`
	Online         bool                   `json:"online"`
	Builtin        bool                   `json:"builtin,omitempty"`
	Protected      bool                   `json:"protected,omitempty"`
	Placement      Placement              `json:"placement,omitempty"`
	State          string                 `json:"state,omitempty"`
	Archived       bool                   `json:"archived,omitempty"`
	LastActiveAt   *time.Time             `json:"last_active_at,omitempty"`
	Activity       json.RawMessage        `json:"activity,omitempty"`
	// Timers are the pending future timer tasks this worker scheduled on the
	// timer worker, mapped by the timer's caller id. Absent when none are due
	// in the future.
	Timers []ScheduledTimer `json:"timers,omitempty"`
}

// ScheduledTimer is one pending future timer task belonging to a worker. The
// roster maps timer-worker list entries onto the calling worker so a UI can
// mark workers that have work scheduled to wake them later.
type ScheduledTimer struct {
	TimerID    string    `json:"timer_id"`
	TickType   string    `json:"tick_type"`
	Purpose    string    `json:"purpose,omitempty"`
	FireAt     time.Time `json:"fire_at"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	IntervalMs int64     `json:"interval_ms,omitempty"`
}

// WorkerRosterController is the read-only management-plane roster view. It
// aggregates the per-facet authorities; it never starts, stops, edits or
// registers a worker.
type WorkerRosterController interface {
	List(ctx context.Context, query WorkerRosterQuery) ([]WorkerRosterEntry, error)
}
