// Package api provides the bus event query and streaming API.
//
// It is the external interface for observing the event bus — both
// real-time events and historical data. The API is consumed by the
// WebUI, CLI tools, or any other observer that needs visibility into
// the system's event flow.
package api

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// Filter controls which events a subscriber receives.
type Filter struct {
	WorkerIDs []string // filter by source, target, recipient, delegator, or origin worker
	// WorkerRoles narrows which side of the worker's traffic WorkerIDs
	// matches: event.RoleSent (source) / event.RoleReceived (target or
	// recipient) / event.RoleOrigin (origin). Empty means all.
	WorkerRoles []string
	TraceID     string          // filter by trace ID
	RequestID   string          // filter by request ID (request → response pairing)
	Type        event.EventType // filter by event type (exact match)
	// Types is a whitelist of exact event types to include. Empty means any
	// type. It is the include-only spelling (used by the talk view's
	// response-only mode to keep just the terminal/visible events) — unlike a
	// blacklist it enumerates what SHOULD show, so it never has to know the
	// full set of (dynamically named) tool types.
	Types []string

	// ExcludeTypes / ExcludeTypePrefixes are the blacklist half of Types —
	// exact event types and type prefixes to NEVER include. Where Types
	// whitelists a small closed set, the blacklist can hide a broad* dynamic
	// family (e.g. every worker.* lifecycle event) without enumerating it. An
	// event whose type is in KeepTypes survives a matching prefix, so the talk
	// view can hide worker.* yet still show worker.input / worker.abort.
	ExcludeTypes        []string
	ExcludeTypePrefixes []string
	KeepTypes           []string
}

// matchesFilter checks whether an event satisfies the filter.
// An empty filter field matches everything.
func matchesFilter(evt event.Event, f Filter) bool {
	if len(f.WorkerIDs) > 0 && !workerMatchesAny(evt, f.WorkerIDs, f.WorkerRoles) {
		return false
	}
	if f.TraceID != "" && evt.TraceID != f.TraceID {
		return false
	}
	if f.RequestID != "" && evt.RequestId != f.RequestID {
		return false
	}
	if f.Type != "" && evt.Type != f.Type {
		return false
	}
	if len(f.Types) > 0 && !slices.Contains(f.Types, string(evt.Type)) {
		return false
	}
	if hiddenType(string(evt.Type), f.ExcludeTypes, f.ExcludeTypePrefixes, f.KeepTypes) {
		return false
	}
	return true
}

// hiddenType reports whether an event type is hidden by the blacklist:
// excluded by exact match or prefix match, unless it is explicitly kept. The
// KeepTypes override lets a prefix cover a whole family while a few exact
// members stay visible (worker.* minus worker.input/worker.abort).
func hiddenType(t string, exclude, prefixes, keep []string) bool {
	if slices.Contains(keep, t) {
		return false
	}
	if slices.Contains(exclude, t) {
		return true
	}
	for _, p := range prefixes {
		if len(p) > 0 && strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// workerMatchesAny reports whether the event involves any of the given worker
// IDs on at least one of the requested roles (sent = source/delegator,
// received = target/recipient, origin = indirect producer; empty roles means
// all).
func workerMatchesAny(evt event.Event, ids, roles []string) bool {
	sent := len(roles) == 0 || slices.Contains(roles, event.RoleSent)
	received := len(roles) == 0 || slices.Contains(roles, event.RoleReceived)
	origin := len(roles) == 0 || slices.Contains(roles, event.RoleOrigin)
	for _, id := range ids {
		if sent && (evt.WorkerId == id || evt.DelegatorID == id) {
			return true
		}
		if received && (evt.TargetWorkerID == id || slices.Contains(evt.Recipients, id)) {
			return true
		}
		if origin && evt.OriginWorkerID == id {
			return true
		}
	}
	return false
}

// subscriber represents a single SSE subscriber watching the event stream.
type subscriber struct {
	filter Filter
	ch     chan event.Event
}

// EventLog provides real-time event streaming and historical query.
// It attaches to an Engine via Hook and provides the data source for the API server.
type EventLog struct {
	engine      *eventbus.Engine
	store       event.EventStore
	mu          sync.Mutex
	subscribers []*subscriber
}

// NewEventLog creates an EventLog attached to the given Engine and store.
// The store is used for historical queries; the engine provides real-time events.
func NewEventLog(engine *eventbus.Engine, store event.EventStore) *EventLog {
	return &EventLog{
		engine: engine,
		store:  store,
	}
}

// Subscribe registers a new subscriber for real-time events.
// Returns a channel that receives events matching the filter, and a cancel function.
// The caller must call cancel when done to clean up resources.
func (l *EventLog) Subscribe(ctx context.Context, filter Filter) (<-chan event.Event, error) {
	ch := make(chan event.Event, 256)

	l.mu.Lock()
	sub := &subscriber{filter: filter, ch: ch}
	l.subscribers = append(l.subscribers, sub)
	l.mu.Unlock()

	// Auto-remove on context cancellation.
	go func() {
		<-ctx.Done()
		l.mu.Lock()
		for i, s := range l.subscribers {
			if s == sub {
				l.subscribers = append(l.subscribers[:i], l.subscribers[i+1:]...)
				break
			}
		}
		l.mu.Unlock()
		close(ch)
	}()

	return ch, nil
}

// pushEvent pushes an event to all matching subscribers.
// Called by the Engine after routing each event.
func (l *EventLog) pushEvent(evt event.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, sub := range l.subscribers {
		if !matchesFilter(evt, sub.filter) {
			continue
		}
		select {
		case sub.ch <- evt:
		default:
			log.Printf("[eventbus] api: dropping event for slow subscriber")
		}
	}
}

// Hook returns an event callback that pushes events to the EventLog.
// Attach to the Engine's routing path so every routed event is also logged.
func (l *EventLog) Hook() func(event.Event) {
	return func(evt event.Event) {
		l.pushEvent(evt)
	}
}

// Follow returns a channel of events matching the filter.
// It first replays history from the store, then seamlessly switches to
// real-time delivery via the subscriber mechanism.
// FollowLive returns a channel of real-time events only — no history replay.
// It also returns the watermark ID (the newest event persisted in the store at
// the moment of subscription) and, when that newest event matches the filter,
// the event itself (gapEvt). The watermark ID is filter-agnostic: the caller
// advertises it to the client as the pagination anchor, and the client pages
// backward from it via LoadBefore (which filters on its own). This keeps
// history reachable even when the filter matches no recent event (an old
// trace, or a completed request_id pair). gapEvt is only non-zero when the
// newest event belongs to the filtered view: LoadBefore is strictly-before,
// so without separate delivery this event would fall through the crack — in
// no history page and, being routed before the subscription, on no live path
// either.
func (l *EventLog) FollowLive(ctx context.Context, filter Filter) (<-chan event.Event, string, event.Event, error) {
	// Subscription boundary: the newest event ID currently in the store.
	// Event IDs are time-ordered UUIDv7, so this is a safe monotonic watermark
	// even across filter boundaries. The ID is filter-agnostic (history paging
	// filters on its own); the event itself is only handed over when it
	// matches this subscription's filter.
	watermark := ""
	var gapEvt event.Event
	if latest, err := l.store.List(ctx, "*", event.QueryOpts{Limit: 1, Desc: true}); err == nil && len(latest) > 0 {
		watermark = latest[0].ID
		if matchesFilter(latest[0], filter) {
			gapEvt = latest[0]
		}
	}

	liveCh, err := l.Subscribe(ctx, filter)
	if err != nil {
		return nil, "", event.Event{}, err
	}

	out := make(chan event.Event, 256)
	go func() {
		defer close(out)
		for evt := range liveCh {
			if !matchesFilter(evt, filter) {
				continue
			}
			// Skip events already covered by history paging (LoadBefore is
			// strictly-before the watermark, so everything older than it is
			// (or will be) paged in by the client. The watermark event itself
			// is NOT in any history page — forward it, this is its only
			// delivery path (in the gap case it duplicates the caller's
			// explicit watermark delivery; dedup is the client's concern).
			if watermark != "" && evt.ID < watermark {
				continue
			}
			select {
			case out <- evt:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, watermark, gapEvt, nil
}

// LoadBefore returns events older than the given anchor event ID.
func (l *EventLog) LoadBefore(ctx context.Context, filter Filter, anchor string, limit int) ([]event.Event, error) {
	if limit <= 0 {
		limit = 50
	}
	return l.store.List(ctx, "*", event.QueryOpts{
		BeforeID:            anchor,
		Limit:               limit,
		Desc:                true,
		WorkerIDs:           filter.WorkerIDs,
		WorkerRoles:         filter.WorkerRoles,
		TraceID:             filter.TraceID,
		RequestID:           filter.RequestID,
		Types:               filter.Types,
		ExcludeTypes:        filter.ExcludeTypes,
		ExcludeTypePrefixes: filter.ExcludeTypePrefixes,
		KeepTypes:           filter.KeepTypes,
	})
}

// ListByRequest returns every persisted event that carries the given request_id
// — the invocation (e.g. a "bash" event) and whichever request.* reply echoed it
// (request.completed / failed / rejected). It is a one-shot historical query,
// independent of any live stream or pagination anchor.
func (l *EventLog) ListByRequest(ctx context.Context, requestID string) ([]event.Event, error) {
	if requestID == "" {
		return nil, nil
	}
	return l.store.List(ctx, "*", event.QueryOpts{RequestID: requestID})
}
