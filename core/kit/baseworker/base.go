// Package baseworker provides the shared base implementation every built-in
// Go worker embeds: identity, subscriptions, the worker-side bus channel,
// tool-request reply plumbing, the extension registry — the uniform way for a
// worker to declare what it responds to and how — the bus loop with outbound
// requests and inbound subscriptions (a worker is a service AND a
// participant), and durable-change
// signalling, the way a worker tells its owner to persist it.
//
// It is deliberately an implementation package. The contracts it partially
// implements (Worker / ManagedWorker) stay in core/worker, as do the shared
// data vocabulary types (Tool, ToolFunc).
package baseworker

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"

	"github.com/niq-run/niq/core/itfs/event"
)

// Presence is a worker's self-description on the bus: the type label it
// announces, a short description for the directory roster, and the events it
// declares it publishes. It is presence, not capability — the capability
// contract is rendered from the extension registry on demand (see Contract).
type Presence struct {
	Type        string
	Description string
	Publishes   []map[string]any
}

// presenceState holds the current Presence behind a pointer so BaseWorker
// remains copyable by value and copies share one announcement.
type presenceState struct {
	mu          sync.RWMutex
	typ         string
	description string
	publishes   []map[string]any
}

func (p *presenceState) snapshot() Presence {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return Presence{
		Type:        p.typ,
		Description: p.description,
		Publishes:   p.publishes,
	}
}

// BaseWorker provides a partial implementation of the worker contract
// (core/worker.Worker) that other workers embed. It stores an id and the
// extension registry; Start is an intentional no-op that callers are expected
// to override.
//
// Note on subscriptions: what a worker receives over broadcast is the
// identity's SubscribeAllow — a control-plane attribute declared in the
// worker's spec (and manageable via the control plane), registered before the
// worker process exists. It is deliberately NOT declared on the worker object:
// a worker able to grant itself subscriptions could bypass bus-level
// distribution authorization.
type BaseWorker struct {
	id     string
	Events corebus.EventSender

	// presence is the announcement config (type / description / publishes).
	// Behind a pointer for the same reason as extensions: copies share one
	// state, and BaseWorker stays copyable by value.
	presence *presenceState

	// extensions is the registry filled by Register. Held behind a pointer
	// (see extensionRegistry): the lock lives in the registry, not here, so
	// BaseWorker stays copyable by value. Registration is safe at any time,
	// including at runtime from within a handler.
	extensions *extensionRegistry

	// notes is the optional per-capability prose table (see catalog.go). It is
	// documentation attached to an existing capability, not an event, so it is
	// separate from the registry. Behind a pointer for the same reason as
	// extensions: copies share one table and BaseWorker stays copyable.
	notes *capabilityNotes

	// durability is the durable-change signal (see durable.go). Behind a
	// pointer for the same reason as extensions: copies share one channel.
	durability *durability

	// activity is the last-use stamp (see activity.go): the worker list's
	// ordering key, written by any worker that considers an event "use". Behind
	// a pointer for the same reason as extensions: copies share one stamp.
	activity *activityState

	// mailboxOpener builds this activation's Mailbox. Injected by the assembly
	// runtime layer (so the kit layer never imports core/runtime). It is
	// required before Start / OpenInbox; there is no fallback mailbox.
	mailboxOpener MailboxOpener

	// patchConfig applies a partial edit to this worker's own DECLARATION
	// (construction params and/or display metadata). Injected by the assembly
	// at construction, which is what
	// keeps the write with its owner: the worker asks, the assembly's control
	// plane validates and persists. Nil means this host has no declaration
	// store (embedded use, tests); PatchConfig then reports
	// ErrConfigUnavailable and the worker decides whether that is fatal.
	patchConfig func(patch map[string]any) error

	// credentials is the worker's scoped credential handle (see credentials.go).
	// Injected by the assembly at construction; immutable afterwards, so copies
	// made after injection share the same handle.
	credentials Credentials

	// restore is the lazy-restore gate (see serve.go). Behind a pointer for
	// the same reason as the other shared runtime state: BaseWorker stays
	// copyable by value and copies share one gate.
	restore *restoreState

	// busRuntime is this worker's participation in the bus: the pending-request
	// table and inbound subscriptions behind the loop (see serve.go). Behind a
	// pointer for the same reason as extensions: copies share one loop.
	busRuntime *busState
}

// NewBaseWorker creates a BaseWorker with the given id and worker-side
// channel to the event bus.
func NewBaseWorker(id string, port corebus.EventSender) BaseWorker {
	return BaseWorker{
		id:         id,
		Events:     port,
		presence:   &presenceState{},
		extensions: &extensionRegistry{regs: make(map[string]registeredExtension)},
		notes:      &capabilityNotes{notes: make(map[event.EventType]CapabilityNoteFunc)},
		durability: &durability{ch: make(chan struct{}, 1)},
		activity:   &activityState{},
		restore:    func() *restoreState { r := &restoreState{}; r.restored.Store(true); return r }(),
		busRuntime: &busState{
			pending: make(map[string]chan event.Event),
			subs:    make(map[*subscription]struct{}),
			timeout: DefaultRequestTimeout,
			closed:  false,
			stopCh:  make(chan struct{}),
		},
	}
}

func (w *BaseWorker) ID() string { return w.id }

// LegacyChannel returns the concrete direct-connection channel when the
// injected EventSender also implements WorkerSideChannel. It is a temporary
// compatibility bridge used by the existing standalone/direct transport and
// its tests until the standalone adapter switches to ExternalSource.
//
// Deprecated: new worker code must use Bus (EventSender).
func (w *BaseWorker) LegacyChannel() corebus.WorkerSideChannel {
	ch, _ := w.Events.(corebus.WorkerSideChannel)
	return ch
}

// SetPresence installs this worker's announcement config. Called once at
// construction (and again only when the type/publishes actually change).
func (w *BaseWorker) SetPresence(p Presence) {
	if w.presence == nil {
		w.presence = &presenceState{}
	}
	w.presence.mu.Lock()
	w.presence.typ = p.Type
	w.presence.description = p.Description
	w.presence.publishes = p.Publishes
	w.presence.mu.Unlock()
}

// SetDescription updates the description snapshot without touching the type or
// publishes. It is safe to call from any goroutine and never touches w.mu —
// reason calls it from worker.readme.update, whose handler already holds w.mu.
func (w *BaseWorker) SetDescription(text string) {
	if w.presence == nil {
		w.presence = &presenceState{}
	}
	w.presence.mu.Lock()
	w.presence.description = text
	w.presence.mu.Unlock()
}

func (w *BaseWorker) presenceSnapshot() Presence {
	if w.presence == nil {
		return Presence{}
	}
	return w.presence.snapshot()
}

// PresenceInfo returns the current announcement config. It is a snapshot: a
// later SetDescription/SetPresence does not mutate it.
func (w *BaseWorker) PresenceInfo() Presence { return w.presenceSnapshot() }

// ErrConfigUnavailable reports that the host did not wire a declaration writer,
// so PatchConfig cannot persist anything. Callers that can degrade (keep the
// change in memory for this process) test for it with errors.Is.
var ErrConfigUnavailable = coreworker.ErrConfigUnavailable

// SetConfigPatcher injects the operation that writes this worker's declaration.
// Called by the assembly at construction; a worker never invents its own.
func (w *BaseWorker) SetConfigPatcher(patch func(patch map[string]any) error) {
	w.patchConfig = patch
}

// PatchConfig applies a partial edit to this worker's own declaration.
//
// This is an internal capability, not a tool on the bus: a worker that needs to
// change its own declaration (a niq worker repointing its link, a reason worker
// renaming its label) calls it directly. The composing layer decides which keys
// it supports and how they map onto the declaration. The value is a MERGE patch
// — only the given keys change, and a nil value removes that key — because a
// worker editing one field must not have to restate (and risk clobbering) the
// rest.
//
// The write is the assembly's: this method only forwards to the injected
// provider, which owns validation, locking, persistence and the "applies on the
// next start" contract. It returns ErrConfigUnavailable when no provider was
// injected and whatever the provider returns otherwise.
func (w *BaseWorker) PatchConfig(patch map[string]any) error {
	if w.patchConfig == nil {
		return fmt.Errorf("%w: %s", ErrConfigUnavailable, w.id)
	}
	return w.patchConfig(patch)
}

// Start is a no-op stub. Embedding workers should override.
func (w *BaseWorker) Start(ctx context.Context) error {
	return nil
}

// ── Tool-serving helpers ──
//
// These cover the repetitive parts every worker that exposes tools over the
// bus repeats: parsing a tool-invocation event and replying with a
// request.completed / request.failed / request.rejected result. Workers embed
// BaseWorker and call these directly. The replies carry no tool name: the
// caller identifies the tool by correlating the echoed request_id with the
// invocation (whose event type IS the tool).

// ToolCall holds the parsed, common fields of a tool-invocation event.
type ToolCall struct {
	CallID   string
	Name     string
	CallerID string
	Args     map[string]any
	TraceID  string
}

// ParseToolCall extracts the common fields from a tool-invocation event. The
// event type IS the tool, so Name comes from evt.Type; Args is the event's
// top-level payload (there is no wrapper — payload is the argument object).
// Args is always a non-nil map so handlers can write into it safely.
func ParseToolCall(evt event.Event) ToolCall {
	args := evt.Payload
	if args == nil {
		args = map[string]any{}
	}
	return ToolCall{
		CallID:   evt.RequestId,
		Name:     string(evt.Type),
		CallerID: evt.WorkerId,
		Args:     args,
		TraceID:  evt.TraceID,
	}
}

// ReplyCompleted answers a request caller with a request.completed result,
// echoing the request's id and propagating the trace ID.
//
// It is a CONVENIENCE, not the protocol: the bus only requires that a
// request.completed payload be a JSON object, and a worker is free to build one
// by hand when its reply does not fit this helper's two shapes. What the helper
// does:
//
//   - an object reply (map[string]any) IS the payload — no wrapper, so the
//     event log shows the reply itself;
//   - anything else (a string, a number, a bool, an array) cannot be a payload
//     on its own, so it is wrapped as {"result": value}.
//
// Two keys are therefore reserved at the top level of a reply payload: "result"
// (a non-object reply) and "content" (multi-modal blocks, which the reason
// worker decodes into llm content blocks). A structured reply must not use them.
//
// ReplyString / ReplyObject are the same call with the shape made explicit.
func (w *BaseWorker) ReplyCompleted(callerID, callID string, result any, traceID string) {
	if payload, ok := result.(map[string]any); ok {
		w.writeCompleted(callerID, callID, payload, traceID, false)
		return
	}
	w.writeCompleted(callerID, callID, map[string]any{"result": jsonValue(result)}, traceID, false)
}

// ReplyString answers with text: the payload is {"result": text}.
func (w *BaseWorker) ReplyString(callerID, callID, text, traceID string) {
	w.ReplyCompleted(callerID, callID, text, traceID)
}

// ReplyObject answers with a structured payload: the map IS the payload. Use it
// for a reply that is already an object (including the {"content":[…]}
// multi-modal shape) and for a worker that builds its payload by hand.
func (w *BaseWorker) ReplyObject(callerID, callID string, payload map[string]any, traceID string) {
	w.writeCompleted(callerID, callID, payload, traceID, false)
}

// ReplyObjectTransient is ReplyObject for a reply that must stay out of durable
// history. Presence probes (worker.health) use it: the answer is live-only, like
// the ready announcement it mirrors.
func (w *BaseWorker) ReplyObjectTransient(callerID, callID string, payload map[string]any, traceID string) {
	w.writeCompleted(callerID, callID, payload, traceID, true)
}

// writeCompleted emits the request.completed event and logs the reply.
func (w *BaseWorker) writeCompleted(callerID, callID string, payload map[string]any, traceID string, transient bool) {
	ev := event.New(event.TypeRequestCompleted, w.ID(), payload)
	ev.RequestId = callID
	ev.TraceID = traceID
	ev.Transient = transient
	if s, ok := payload["result"].(string); ok {
		log.Printf("[baseworker] reply EMIT type=request.completed worker=%s caller=%s request_id=%s result_len=%d",
			w.ID(), callerID, callID, len(s))
	} else {
		log.Printf("[baseworker] reply EMIT type=request.completed worker=%s caller=%s request_id=%s payload_keys=%d",
			w.ID(), callerID, callID, len(payload))
	}
	_ = w.Events.Send(context.Background(), ev, callerID)
}

// jsonValue keeps a reply value as-is when it is JSON-encodable, and otherwise
// falls back to its textual form (so an arbitrary struct or error still reaches
// the caller instead of failing the reply).
func jsonValue(v any) any {
	if _, ok := v.(string); ok {
		return v
	}
	if v == nil {
		return ""
	}
	if _, err := json.Marshal(v); err != nil {
		return fmt.Sprintf("%v", v)
	}
	return v
}

// ReplyCanceled answers a request caller with the terminal request.canceled
// reply: the target accepted request.cancel for this call and stopped it. The
// payload describes the terminal state (for example status/result/error) and
// echoes the request id and trace id. The reply goes to the ORIGINAL caller;
// the sender of request.cancel is not necessarily that caller (the WebUI may
// issue the cancel on the caller's behalf).
func (w *BaseWorker) ReplyCanceled(callerID, callID string, payload map[string]any, traceID string) {
	if payload == nil {
		payload = map[string]any{"status": "canceled"}
	}
	evt := event.New(event.TypeRequestCanceled, w.ID(), payload)
	evt.RequestId = callID
	evt.TraceID = traceID
	log.Printf("[baseworker] reply EMIT type=request.canceled worker=%s caller=%s request_id=%s payload_keys=%d",
		w.ID(), callerID, callID, len(payload))
	_ = w.Events.Send(context.Background(), evt, callerID)
}

// ReplyFailed answers a request caller with a request.failed error message,
// echoing the request's id and propagating the trace ID.
func (w *BaseWorker) ReplyFailed(callerID, callID, errMsg, traceID string) {
	evt := event.New(event.TypeRequestFailed, w.ID(), map[string]any{
		"error": errMsg,
	})
	evt.RequestId = callID
	evt.TraceID = traceID
	log.Printf("[baseworker] reply EMIT type=request.failed worker=%s caller=%s request_id=%s err_len=%d",
		w.ID(), callerID, callID, len(errMsg))
	_ = w.Events.Send(context.Background(), evt, callerID)
}

// ReplyRejected answers a request caller with a request.rejected event,
// carrying the reason. It is used when a worker declines a call based on its
// own rules (e.g. a safety guard) or after a human-in-the-loop approval is
// denied. Echoes the request's id and propagates the trace ID.
func (w *BaseWorker) ReplyRejected(callerID, callID, reason, traceID string) {
	evt := event.New(event.TypeRequestRejected, w.ID(), map[string]any{
		"reason": reason,
	})
	evt.RequestId = callID
	evt.TraceID = traceID
	log.Printf("[baseworker] reply EMIT type=request.rejected worker=%s caller=%s request_id=%s reason_len=%d",
		w.ID(), callerID, callID, len(reason))
	_ = w.Events.Send(context.Background(), evt, callerID)
}

// ReplyUnknownTool replies to a tool-invocation whose name no handler matched.
func (w *BaseWorker) ReplyUnknownTool(tc ToolCall) {
	w.ReplyFailed(tc.CallerID, tc.CallID, "unknown tool: "+tc.Name, tc.TraceID)
}

// ArgString returns the string value of a tool argument, or "" if absent.
func ArgString(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

// ArgInt returns the int value of a tool argument, or def if absent.
// JSON numbers decode as float64, so all numeric forms are accepted.
func ArgInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return def
}

// ArgStrings returns the string values of a tool argument as a slice, or nil
// when absent. Accepts a JSON array of strings, an array of any, or a single
// comma-separated string (e.g. tags from the spawn tool).
func ArgStrings(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	switch items := v.(type) {
	case string:
		if strings.TrimSpace(items) == "" {
			return nil
		}
		var out []string
		for _, s := range strings.Split(items, ",") {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []string:
		return items
	case []any:
		var out []string
		for _, it := range items {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}
