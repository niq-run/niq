package event

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// EventType identifies an event's type on the bus.
type EventType string

// Universal bus protocol event types. Every worker must use these exact
// names to interoperate — a worker implementing a capability must publish/
// subscribe with the matching event type. Worker-specific domain events
// (e.g. reason.*, timer.*) are not listed here; they are defined by their
// owning worker.
const (
	// Worker presence and lifecycle.
	// TypeWorkerReady is presence: type + description, broadcast on start and
	// on description changes. It is an announcement, not a reply; health is the
	// request/response presence query.
	TypeWorkerReady EventType = "worker.ready"
	TypeWorkerGone  EventType = "worker.gone"
	// TypeWorkerDiscover is a directed capability request. It must carry a
	// request id; the answer is request.completed with the contract
	// {worker_id, type, responds_to, publishes}. Presence is worker.health.
	TypeWorkerDiscover EventType = "worker.discover"
	// TypeWorkerHealth is a presence REQUEST: "are you there?". It must carry a
	// request id; the answer is request.completed with {type, description}.
	// ready / gone stay unsolicited announcements. The directory broadcasts a
	// health request on start to catch up workers that announced before it
	// subscribed; a model can send a directed one like any other capability.
	// There is no separate unhealthy reply: a worker that is not ready does not
	// answer, and worker.gone covers departure.
	TypeWorkerHealth EventType = "worker.health"
	TypeWorkerInput  EventType = "worker.input"
	TypeWorkerAbort  EventType = "worker.abort"
	// TypeWorkerRetry is a control event: run the current transcript again
	// without writing anything to it (the model re-attempts the last request).
	// It never carries conversational content; the retry_source payload field
	// names who asked (absent/"user" = a human/UI, "rate_limit_timer" = the
	// timer that was armed by the 429 backoff, carrying timer_id).
	TypeWorkerRetry EventType = "worker.retry"
	// TypeWorkerReadme asks a worker to describe itself — an agent-facing usage
	// guide (what it does, its events, how to call them). Directed to the
	// worker; the reply is the usual request.completed. It is the generic
	// "skill card" every worker may serve.
	TypeWorkerReadme EventType = "worker.readme"

	// The request-response pairing convention: any invocation of a capability
	// is answered with one of these, echoing the Event.RequestId of the
	// request. request.completed carries the result; request.failed /
	// request.rejected carry the error; request.progressed streams partial
	// results; request.cancel is sent by the caller to cancel a pending one.
	TypeRequestCompleted  EventType = "request.completed"
	TypeRequestFailed     EventType = "request.failed"
	TypeRequestRejected   EventType = "request.rejected"
	TypeRequestProgressed EventType = "request.progressed"
	TypeRequestCancel     EventType = "request.cancel"

	// Unified human elicitation protocol (see core/itfs/elicitation): a worker
	// requests a decision, form input or external/URL action. elicitation.request
	// is directed to the responder (user worker or an automated approver), which
	// immediately acknowledges receipt; the answer later arrives as
	// elicitation.response with action accept|decline|cancel. Requester workers
	// retract pending requests with elicitation.dismiss.
	TypeElicitationRequest  EventType = "elicitation.request"
	TypeElicitationResponse EventType = "elicitation.response"
	TypeElicitationDismiss  EventType = "elicitation.dismiss"

	// Legacy approval event names kept for reading old event logs / tests.
	// New code emits and handles elicitation.* only.
	TypeApprovalRequest  EventType = "approval.request"
	TypeApprovalDecision EventType = "approval.decision"

	// Legacy credential-prompt event names retained for compatibility with old
	// event logs. New code uses elicitation.request/response/dismiss.
	TypeCredentialPromptRequest  EventType = "credential.prompt.request"
	TypeCredentialPromptComplete EventType = "credential.prompt.complete"
	TypeCredentialPromptDismiss  EventType = "credential.prompt.dismiss"
)

// EventStatus represents an event's lifecycle stage.
type EventStatus string

const (
	StatusCreated   EventStatus = "created"
	StatusRouted    EventStatus = "routed"
	StatusDelivered EventStatus = "delivered"
)

// EventPattern is a subscription declaration: events of a type, optionally
// from a specific source worker. It is the single shape used both for the
// bus's SubscribeAllow routing and for a Worker's declared subscriptions.
type EventPattern struct {
	// Type is the event type to match.
	// Supports exact match, "*" (any), and "Prefix.*" (prefix) wildcards.
	Type EventType `json:"type"`
	// SourceID optionally restricts the subscription to events published by
	// this source worker. An absent source ("") and the canonical wildcard
	// ("*") both mean "any source"; "" stays accepted so older configs and
	// registry entries that simply omit the field keep working.
	SourceID string `json:"source,omitempty"`
}

// UnmarshalJSON accepts the canonical "source" spelling and the legacy
// "source_id" (the pre-unification tag, still present in persisted registry
// files). Without this, an old source restriction would silently drop — a
// silent WIDENING of what the worker receives.
func (p *EventPattern) UnmarshalJSON(b []byte) error {
	// A bare string is the config-level spelling of "this type, any source".
	// It is kept for legacy project files, whose subscriptions were written that
	// way (and for symmetry with PublishPattern).
	var typeOnly string
	if err := json.Unmarshal(b, &typeOnly); err == nil {
		p.Type = EventType(typeOnly)
		p.SourceID = ""
		return nil
	}
	type alias EventPattern
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*p = EventPattern(a)
	var legacy struct {
		SourceID *string `json:"source_id"`
	}
	if err := json.Unmarshal(b, &legacy); err != nil {
		return err
	}
	if legacy.SourceID != nil {
		p.SourceID = *legacy.SourceID
	}
	return nil
}

// UnrestrictedSource reports whether this subscription accepts events from any
// source: an omitted source ("") and the canonical wildcard ("*") both do.
func (p EventPattern) UnrestrictedSource() bool {
	return p.SourceID == "" || p.SourceID == "*"
}

// Matches reports whether a fully-routed event satisfies this subscription.
// Event.WorkerId is set by the bus to the sender, so source matching is
// authoritative regardless of who forwarded the event.
func (p EventPattern) Matches(evt Event) bool {
	if !PatternMatches(string(p.Type), evt.Type) {
		return false
	}
	if !p.UnrestrictedSource() && evt.WorkerId != p.SourceID {
		return false
	}
	return true
}

// NewPattern is a convenience constructor for an any-source subscription (the
// canonical spelling of "no source restriction" is SourceID "*").
func NewPattern(typ EventType) EventPattern {
	return EventPattern{Type: typ, SourceID: "*"}
}

// PublishPattern is a publish grant: an event type a worker may publish,
// optionally restricted to directed targets it may send to. It is the shape of
// every PublishAllow entry.
//
// A bare event-type string is accepted (via UnmarshalJSON) and is equivalent to
// a pattern with no target restriction (Target "*").
type PublishPattern struct {
	// Type matches the event type this worker may publish.
	// Supports "*" (any), "Prefix.*" (prefix), and exact match.
	Type EventType `json:"type"`
	// Target restricts directed (Send) delivery to a worker. Use "*" for any
	// target (the default, also permitting a broadcast of the type). A specific
	// target grants directed sends to that worker only — it does NOT permit
	// broadcasting the type.
	Target string `json:"target,omitempty"`
}

// UnrestrictedTarget reports whether this grant's target rule is "any target";
// only the canonical "*" value is unrestricted.
func (p PublishPattern) UnrestrictedTarget() bool {
	return p.Target == "*"
}

// MatchesType reports whether a published event type satisfies this grant's
// type rule (target-agnostic).
func (p PublishPattern) MatchesType(typ EventType) bool {
	return PatternMatches(string(p.Type), typ)
}

// BroadcastAllowed reports whether this grant permits broadcasting typ. Only an
// unrestricted grant authorizes a broadcast, since a broadcast addresses every
// matching subscriber, not one target.
func (p PublishPattern) BroadcastAllowed(typ EventType) bool {
	return p.UnrestrictedTarget() && p.MatchesType(typ)
}

// SendAllowed reports whether this grant permits a directed send of typ to the
// given target. An unrestricted grant allows any target; a targeted grant only
// that worker.
func (p PublishPattern) SendAllowed(typ EventType, target string) bool {
	if !p.MatchesType(typ) {
		return false
	}
	return p.UnrestrictedTarget() || p.Target == target
}

// NewPublishPattern builds an unrestricted publish grant (Target "*") for an
// event type.
func NewPublishPattern(typ EventType) PublishPattern {
	return PublishPattern{Type: typ, Target: "*"}
}

// UnmarshalJSON accepts a bare event-type string or a {"type","target"} object,
// so existing string-only configs and registry entries keep loading. A bare
// string grants the type with no target restriction (Target "*").
//
// The object form accepts BOTH spellings of the target field: the canonical
// "target_worker_id" (the struct tag, used by registry/config persistence) and
// the natural shorthand "target". Only the canonical tag would leave the
// shorthand silently ignored — and an empty target denies everything, so the
// mistake must not pass unnoticed.
func (p *PublishPattern) UnmarshalJSON(b []byte) error {
	var typeOnly string
	if err := json.Unmarshal(b, &typeOnly); err == nil {
		p.Type = EventType(typeOnly)
		p.Target = "*"
		return nil
	}
	type alias PublishPattern
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*p = PublishPattern(a)
	var spellings struct {
		Target         *string `json:"target"`
		TargetWorkerID *string `json:"target_worker_id"`
	}
	if err := json.Unmarshal(b, &spellings); err != nil {
		return err
	}
	switch {
	case spellings.Target != nil:
		p.Target = *spellings.Target
	case spellings.TargetWorkerID != nil:
		p.Target = *spellings.TargetWorkerID
	}
	return nil
}

// PatternMatches reports whether an event type matches a subscription pattern.
// Supports:
//   - "*"            — matches any event type
//   - exact match     — e.g. "request.completed"
//   - "Prefix.*"      — prefix wildcard, also matches the bare prefix
//     (e.g. "github.*" matches "github" and "github.issue.new")
//
// An empty pattern matches nothing, so an accidental empty subscription fails
// closed instead of silently matching everything. Use "*" for match-all.
//
// This is the single source of truth for subscription matching; both the bus
// (broadcast routing) and workers (event converter dispatch) use it.
func PatternMatches(pattern string, eventType EventType) bool {
	if pattern == "*" {
		return true
	}
	et := string(eventType)
	if pattern == et {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ".*"); ok {
		return et == prefix || strings.HasPrefix(et, prefix+".")
	}
	return false
}

// Event is the core data unit of the niq event bus.
type Event struct {
	ID             string         `json:"id"`
	Type           EventType      `json:"type"`
	Status         EventStatus    `json:"status"`
	Payload        map[string]any `json:"payload"`
	WorkerId       string         `json:"worker_id"`
	TargetWorkerID string         `json:"target_worker_id,omitempty"`
	// RequestId pairs a request with its response: a request carries it, and
	// the response echoes it back (JSON-RPC id semantics). Empty means the
	// event is a notification — no response is expected. Distinct from ID
	// (this event's own identity) and TraceID (the reasoning trace).
	RequestId string `json:"request_id,omitempty"`
	TraceID   string `json:"trace_id,omitempty"`
	// DelegatorID names the worker that delegated this event when the sender is
	// acting for another — e.g. the program worker relaying a script's tool call
	// for the reason worker that called program.run. Empty (the default) means
	// the sender acts for itself. The bus evaluates such an event's effective
	// publish rights as the INTERSECTION of the sender's and the delegator's
	// grants — a delegation can only shrink, never widen. The value must be
	// derived from the bus-authenticated caller, never from untrusted input; a
	// sender naming a broader delegator gains nothing, an intersection can never
	// exceed its own grant.
	DelegatorID string `json:"delegator_id,omitempty"`
	// ParentRequestID is the request id of the call that spawned this delegated
	// event (the program.run request id). It is the parent edge of an invocation
	// tree, so consumers (audit, the WebUI) can collect a run's sub-calls under
	// the run itself. Empty means a top-level event.
	ParentRequestID string `json:"parent_request_id,omitempty"`
	// OriginWorkerID names the worker whose conversation/work indirectly
	// produced this event even though another worker is the envelope sender —
	// e.g. a workspace approval requested for a reason worker, or a delegated
	// program.run sub-call. It is a flat, single-value attribution for scoping
	// and display; it is not a delegation ACL and is not recursively expanded.
	// Empty means the event belongs to its sender/receiver directly.
	OriginWorkerID string `json:"origin_worker_id,omitempty"`
	SpecVersion    string `json:"specversion,omitempty"`
	DataSchema     string `json:"dataschema,omitempty"`
	// Timestamp is when the event was created, in Unix milliseconds. It used to
	// be whole seconds, which is why [NormalizeTimestamp] exists: rows written
	// before the switch still hold seconds, and a consumer that needs a duration
	// (a tool call's span) cannot tell 90ms from 900ms out of one second.
	Timestamp  int64    `json:"timestamp"`
	Recipients []string `json:"recipients,omitempty"` // populated by engine during routing

	// ExcludeWorkerID names a worker the sender does not want to receive this
	// event even if it matches the broadcast subscription. The engine skips it
	// when routing a broadcast; ignored for directed sends. Set by the source,
	// e.g. a worker excluding itself from its own presence announcement.
	ExcludeWorkerID string `json:"exclude_worker_id,omitempty"`

	// Transient marks events that are live-streaming UI transients (streaming
	// deltas, partial tool output) rather than durable history. The source sets
	// it; the bus delivers them live to observers but skips them on persistence.
	Transient bool `json:"transient,omitempty"`
}

// New creates a new Event with defaults.
func New(typ EventType, workerId string, payload map[string]any) Event {
	return Event{
		ID:          newID(),
		Type:        typ,
		WorkerId:    workerId,
		Timestamp:   time.Now().UnixMilli(),
		Payload:     payload,
		SpecVersion: "niq/1.0",
		Status:      StatusCreated,
	}
}

// secondsCutoff separates the two timestamp eras: a value below it is Unix
// seconds, at or above it Unix milliseconds. The two never collide, because the
// switch happened in 2026 — seconds only pass 1e11 in the year 5138, and
// milliseconds passed 1e11 in 1973. So magnitude alone dates a value, which is
// what lets old rows and old callers keep working without a schema version.
const secondsCutoff = 100_000_000_000

// NormalizeTimestamp lifts a legacy Unix-seconds stamp to Unix milliseconds;
// milliseconds pass through untouched. Call it wherever an old value enters —
// a row read back from the store, a tool argument a model may have computed
// with `date +%s` — and the rest of the code only ever handles milliseconds.
func NormalizeTimestamp(ts int64) int64 {
	if ts > 0 && ts < secondsCutoff {
		return ts * 1000
	}
	return ts
}

// CanonicalizePayload rewrites an event's Payload to a uniform JSON-generic
// tree (map[string]any, []any, float64, string, bool). It is the bus-wide
// contract that makes every event look the same at the consumer regardless of
// where it originated: in-process events keep concrete Go types (e.g.
// []map[string]any), while events that crossed a transport decode to generic
// values ([]any). Canonicalizing at bus ingress removes that in-process vs
// remote divergence, so consumers only ever handle one decoded shape.
//
// It also acts as a deep copy, so the payload no longer aliases the sender's
// map. Payloads must be JSON-serializable; non-serializable values surface as
// an error.
func CanonicalizePayload(evt *Event) error {
	if evt.Payload == nil {
		return nil
	}
	b, err := json.Marshal(evt.Payload)
	if err != nil {
		return fmt.Errorf("event: canonicalize payload: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("event: decode payload: %w", err)
	}
	evt.Payload = m
	return nil
}

// newID returns a time-ordered UUIDv7 string. It is globally unique and
// sortable by generation time, making event IDs suitable as durable keys and
// for chronological audit/replay.
func newID() string {
	id, _ := uuid.NewV7() // never fails in practice; uses crypto/rand
	return id.String()
}
