// Outgoing request lifecycle tracking.
//
// A tool call is two things under two names: the LLM sees a tool call in the
// transcript, while this worker invokes the capability on the bus under the
// extension's own event type and waits for the request.completed / request.failed /
// request.rejected result that echoes the call's RequestId. This package owns
// the bus-side half — RequestTracker follows the requests this worker has
// issued until their results come back. It manages its own pending map only;
// the caller is responsible for publishing the invocation / request.cancel
// events to the bus and for building outcome messages.
//
// Status only tracks the state of calls still present in the map:
//
// Add          → Pending (reasoner is waiting)
// parkAll      → Parked  (stopped waiting, kept for late results)
// result       → removed (outcome handled by the caller from the event)
// late result  → matched via ResolveLate, removed, contextualized
//
// Terminal outcomes (completed / failed / rejected) are not tracked here —
// they are message-level concepts built by the caller from the event.
//
// State/Restore carry the whole map across a worker restart. Restore is
// faithful (a Pending call comes back Pending); deciding what a restored wait
// still means is the caller's policy, not this package's.
package requesttracker

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// PreemptCause records why a wait was preempted. It has two consumers:
//
//   - why an issued request was parked (so a late result can be framed
//     with the correct context), and
//   - why a reasoning round was interrupted (abort / input preemption) or a
//     new one triggered (reminder / timeout).
//
// Handlers in core/workers/reason produce them, and the tracker carries them on parked
// requests so late results can be framed.
type PreemptCause string

const (
	PreemptCauseInput      PreemptCause = "input"      // a new user input preempted the wait
	PreemptCauseTimeout    PreemptCause = "timeout"    // the batch timeout fired
	PreemptCauseAbort      PreemptCause = "abort"      // an abort signal ended the call
	PreemptCauseRestart    PreemptCause = "restart"    // the worker restarted; the wait did not survive it
	PreemptCauseReminder   PreemptCause = "reminder"   // a reminder preempted the wait
	PreemptCauseNoDispatch PreemptCause = "nodispatch" // legacy: an all-unavailable round used to force a follow-up; kept so old snapshots still render
	// PreemptCauseSuperseded is the neutral fallback: a new reasoning round
	// started for a reason other than a user input (a scheduled follow-up, a
	// concurrent wake, ...) and parked a leftover wait. It must NOT be confused
	// with PreemptCauseInput — the model would wrongly think the user typed.
	PreemptCauseSuperseded PreemptCause = "superseded"
	// PreemptCauseAsync is not a preemption: the model dispatched this request in
	// async (fire-and-forget) mode, so it was parked at dispatch time rather than
	// awaited. A late result is still matched and framed as the async result the
	// model chose not to wait for.
	PreemptCauseAsync PreemptCause = "async"
)

// RequestStatus tracks the lifecycle stage of an issued request while it is
// tracked.
type RequestStatus string

const (
	RequestPending RequestStatus = "pending" // active: reasoner is waiting on this request
	RequestParked  RequestStatus = "parked"  // no longer awaited; may still return late
)

// TrackedRequest is one issued request, from dispatch until its result
// arrives (or it is parked and later matched as a late result).
type TrackedRequest struct {
	CallID    string
	Name      string // model-facing tool name (e.g. request, run, bash)
	Event     string // capability event the call was dispatched as (e.g. worker.retry)
	TargetID  string // worker the invocation was sent to (used for recall)
	Status    RequestStatus
	ParkCause PreemptCause // meaningful when Status == RequestParked

	// IssuedAt is when the invocation was sent. It survives State/Restore, so
	// a call resolved after a restart still reports its full span: a fast tool
	// answered before the restart is unrecoverable anyway (its reply cannot be
	// matched), while a slow one's late result is exactly the case worth
	// timing. Zero means unknown (restored from a snapshot written before the
	// field existed) and yields no duration.
	IssuedAt time.Time
}

// Elapsed is the call's span from dispatch to now (or to its resolution, if
// the caller reads it right after matching). Zero when IssuedAt is unknown.
func (r *TrackedRequest) Elapsed() time.Duration {
	if r == nil || r.IssuedAt.IsZero() {
		return 0
	}
	return time.Since(r.IssuedAt)
}

// RequestTracker manages the lifecycle of the requests this worker has
// issued, in the pending map. It tracks Pending/Parked requests; the caller
// publishes the invocation / request.cancel events to the bus and resolves
// result events via HandleResponse / ResolveLate.
type RequestTracker struct {
	mu      sync.Mutex
	pending map[string]*TrackedRequest // keyed by callID
}

// NewRequestTracker creates an empty RequestTracker.
func NewRequestTracker() *RequestTracker {
	return &RequestTracker{
		pending: make(map[string]*TrackedRequest),
	}
}

// Add begins tracking tool calls as Pending requests.
// targetID is the worker the calls were/will be addressed to (recorded for
// recall). The caller is responsible for publishing the corresponding
// invocation events to each target. It records no dispatched event type;
// use AddEvent when the capability event is known (production dispatch does).
func (m *RequestTracker) Add(targetID string, toolCalls []llm.ContentBlock) {
	m.AddEvent(targetID, "", toolCalls)
}

// AddEvent is Add plus the capability event type the calls were dispatched as
// (Event). Name is the model-facing tool name and may differ from Event (the
// generic request tool dispatches arbitrary events; run dispatches run).
func (m *RequestTracker) AddEvent(targetID, eventType string, toolCalls []llm.ContentBlock) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, tc := range toolCalls {
		if tc.Type != llm.ContentToolCall {
			continue
		}
		m.pending[tc.ToolCallID] = &TrackedRequest{
			CallID:   tc.ToolCallID,
			Name:     tc.ToolName,
			Event:    eventType,
			TargetID: targetID,
			Status:   RequestPending,
			IssuedAt: time.Now(),
		}
	}
}

// HandleResponse matches a tool result event against a Pending request and
// removes it from the tracker. It returns the matched request (carrying the
// tool name, which the result event no longer self-describes) or nil when the
// event does not resolve a pending call. It does not interpret the event —
// the outcome (result / fail / reject reason) is read by the caller when
// building the message.
func (m *RequestTracker) HandleResponse(evt event.Event) *TrackedRequest {
	callID := evt.RequestId
	if callID == "" {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	run, ok := m.pending[callID]
	if !ok || run.Status != RequestPending {
		return nil
	}
	delete(m.pending, callID)
	return run
}

// Settle removes a Pending request by call id without requiring an event,
// returning it so the caller can fill the transcript placeholder itself. It is
// how a synchronous acknowledgement resolves a call in place ("compaction
// started") without going through the normal tool-result path — that path would
// queue the result as new work and schedule a round the ack does not deserve.
// Returns nil when the call is unknown or already parked/resolved.
func (m *RequestTracker) Settle(callID string) *TrackedRequest {
	if callID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.pending[callID]
	if !ok || run.Status != RequestPending {
		return nil
	}
	delete(m.pending, callID)
	return run
}

// ParkAll marks every still-Pending request as Parked with the given cause and
// returns them. Parked requests are kept in the tracker so late results can be
// matched and given context. Already-parked or resolved requests are untouched.
func (m *RequestTracker) ParkAll(cause PreemptCause) []*TrackedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	var tcs []*TrackedRequest
	for _, call := range m.pending {
		if call.Status != RequestPending {
			continue
		}
		call.Status = RequestParked
		call.ParkCause = cause
		tcs = append(tcs, call)
	}
	return tcs
}

// Park marks a single still-Pending request as Parked with the given cause and
// returns it, or nil when the call is unknown or already parked/resolved. The
// caller keeps the entry in the map so a late result can still be matched. This
// is the fire-and-forget (async) path: park the call at dispatch time instead of
// awaiting it.
func (m *RequestTracker) Park(callID string, cause PreemptCause) *TrackedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	call, ok := m.pending[callID]
	if !ok || call.Status != RequestPending {
		return nil
	}
	call.Status = RequestParked
	call.ParkCause = cause
	return call
}

// LookupParkedAsync returns a copy of the Parked request for callID only when
// it was parked by async (fire-and-forget) dispatch. It does not remove or
// mutate the tracked call: progress events are non-terminal and the final late
// result still resolves it later. Returns nil for pending, non-async parked or
// unknown calls.
func (m *RequestTracker) LookupParkedAsync(callID string) *TrackedRequest {
	if callID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.pending[callID]
	if !ok || run.Status != RequestParked || run.ParkCause != PreemptCauseAsync {
		return nil
	}
	cp := *run
	return &cp
}

// ResolveLate matches a tool result event against a Parked request — a late
// result. The request is removed from the tracker and returned so the caller
// can build a contextualized late-result message. Returns nil if no Parked
// request matches.
func (m *RequestTracker) ResolveLate(evt event.Event) *TrackedRequest {
	callID := evt.RequestId
	if callID == "" {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	run, ok := m.pending[callID]
	if !ok || run.Status != RequestParked {
		return nil
	}
	delete(m.pending, callID)
	return run
}

// trackedRequestState is the persisted form of one tracked request. The field
// set may only grow: older blobs stay readable.
type trackedRequestState struct {
	CallID    string        `json:"call_id"`
	Name      string        `json:"name"`
	Event     string        `json:"event,omitempty"`
	TargetID  string        `json:"target_id"`
	Status    RequestStatus `json:"status"`
	ParkCause PreemptCause  `json:"park_cause,omitempty"`
	// IssuedAt is Unix milliseconds; 0 (absent in older blobs) means unknown.
	IssuedAt int64 `json:"issued_at,omitempty"`
}

// State serializes every request still in the map. An empty tracker yields a
// nil blob (nothing worth persisting), so a snapshot taken between calls does
// not grow.
func (m *RequestTracker) State() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.pending) == 0 {
		return nil, nil
	}
	reqs := make([]trackedRequestState, 0, len(m.pending))
	for _, call := range m.pending {
		var issuedAt int64
		if !call.IssuedAt.IsZero() {
			issuedAt = call.IssuedAt.UnixMilli()
		}
		reqs = append(reqs, trackedRequestState{
			CallID:    call.CallID,
			Name:      call.Name,
			Event:     call.Event,
			TargetID:  call.TargetID,
			Status:    call.Status,
			ParkCause: call.ParkCause,
			IssuedAt:  issuedAt,
		})
	}
	return json.Marshal(reqs)
}

// Restore rehydrates the map from a State blob, replacing whatever it held. An
// empty blob is a no-op (it is what a tracker with nothing to persist writes).
// Entries that could never be matched are dropped: no call id, or a status
// that is neither Pending nor Parked (HandleResponse and ResolveLate would both
// skip it, leaving it in the map unresolved forever).
func (m *RequestTracker) Restore(state []byte) error {
	if len(state) == 0 {
		return nil
	}
	var reqs []trackedRequestState
	if err := json.Unmarshal(state, &reqs); err != nil {
		return fmt.Errorf("requesttracker restore: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.pending = make(map[string]*TrackedRequest, len(reqs))
	for _, r := range reqs {
		if r.CallID == "" || (r.Status != RequestPending && r.Status != RequestParked) {
			continue
		}
		var issuedAt time.Time
		if r.IssuedAt > 0 {
			issuedAt = time.UnixMilli(r.IssuedAt)
		}
		m.pending[r.CallID] = &TrackedRequest{
			CallID:    r.CallID,
			Name:      r.Name,
			Event:     r.Event,
			TargetID:  r.TargetID,
			Status:    r.Status,
			ParkCause: r.ParkCause,
			IssuedAt:  issuedAt,
		}
	}
	return nil
}

// TrackedRequests returns a snapshot of every request still tracked (Pending
// and Parked), ordered by IssuedAt then CallID for stable observer output.
// Returned values are copies; callers may read or modify them freely.
func (m *RequestTracker) TrackedRequests() []TrackedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) == 0 {
		return nil
	}
	out := make([]TrackedRequest, 0, len(m.pending))
	for _, call := range m.pending {
		out = append(out, *call)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].IssuedAt.Equal(out[j].IssuedAt) {
			return out[i].IssuedAt.Before(out[j].IssuedAt)
		}
		return out[i].CallID < out[j].CallID
	})
	return out
}

// ReclassifyParked changes the ParkCause of every Parked request currently
// using fromCause to toCause and returns copies of the changed entries (sorted
// by CallID). Pending requests and other parked causes are untouched. It is
// used on restore to retire background tasks whose launch cannot be assumed to
// survive a worker/process restart, while keeping their ids matchable for a
// late result. Caller holds no tracker lock.
func (m *RequestTracker) ReclassifyParked(fromCause, toCause PreemptCause) []*TrackedRequest {
	if fromCause == "" || fromCause == toCause {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var changed []*TrackedRequest
	for _, call := range m.pending {
		if call.Status != RequestParked || call.ParkCause != fromCause {
			continue
		}
		call.ParkCause = toCause
		cp := *call
		changed = append(changed, &cp)
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].CallID < changed[j].CallID })
	return changed
}

// PendingCount returns how many tracked requests are still being awaited
// (Pending; Parked requests are no longer awaited). It is the count behind
// Resolved.
func (m *RequestTracker) PendingCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, call := range m.pending {
		if call.Status == RequestPending {
			n++
		}
	}
	return n
}

// Resolved reports whether every tracked request has reached a terminal or
// parked state (i.e. no request is still being awaited).
func (m *RequestTracker) Resolved() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, call := range m.pending {
		if call.Status == RequestPending {
			return false
		}
	}
	return true
}
