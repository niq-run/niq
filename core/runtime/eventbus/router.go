package eventbus

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/helper"
)

// Router is the EventBus routing core — the "ball".
//
// It holds the channels of all online workers and the identity registry.
// When a Request arrives (via HandleRequest), it routes the event to the
// appropriate target channels:
//
//   - Send: looks up the target worker's channel and delivers directly
//   - Broadcast: looks up all online workers whose SubscribeAllow matches
//     the event type, and delivers to each
//
// Router has no goroutines. It is a data structure with methods, called
// by the Attach/watch goroutines or by control-plane code.
type Router struct {
	mu       sync.RWMutex
	channels map[string]corebus.BusSideChannel // legacy direct/external transport only
	sinks    []corebus.EventSink               // routed events handed to downstream consumers
	registry IdentityTable
	store    event.AppendStore   // optional, nil to disable persistence
	onEvent  []func(event.Event) // optional hooks, called for every routed event

	// persistStats tracks persistence outcomes for live observability.
	// persistTotal counts every non-transient event handed to the store;
	// persistDropped counts those the store rejected (e.g. SQLITE_BUSY),
	// which are still delivered live to SSE subscribers but never recorded
	// in the event store — the exact gap behind "no reply in event query".
	persistTotal   atomic.Uint64
	persistDropped atomic.Uint64

	// transientReqs maps a request_id → expiry for requests that were marked
	// Transient (e.g. read-only queries the human UI initiates). A reply that
	// echoes such a request_id is also treated as non-durable, propagating the
	// request's transient nature to its response without touching workers.
	trMu          sync.Mutex
	transientReqs map[string]time.Time
	// delegations maps a request_id → the attribution of a request issued on
	// another worker's behalf, so the reply echoing it can inherit the same
	// DelegatorID/ParentRequestID/OriginWorkerID (see noteDelegation /
	// delegationFor). Replies stay ACL-exempt from that attribution.
	dlMu        sync.Mutex
	delegations map[string]delegationRecord
}

// delegationRecord is one remembered attributed request: who it was issued for,
// its parent edge, and its flat origin worker, plus an expiry so the map
// cannot grow without bound.
type delegationRecord struct {
	delegator string
	parent    string
	origin    string
	exp       time.Time
}

// PersistStats returns cumulative persistence counters for observation.
func (e *Router) PersistStats() (total, dropped uint64) {
	return e.persistTotal.Load(), e.persistDropped.Load()
}

// NewRouter creates a new Router.
// store may be nil; if nil, events are not persisted.
func NewRouter(registry IdentityTable, store event.AppendStore) *Router {
	return &Router{
		channels: make(map[string]corebus.BusSideChannel),
		registry: registry,
		store:    store,
		// transientReqs and delegations are small id maps; allocate eagerly so the
		// note helpers need no lazy-init under their locks.
		transientReqs: make(map[string]time.Time),
		delegations:   make(map[string]delegationRecord),
	}
}

var _ corebus.Router = (*Router)(nil)

// AddSink attaches a downstream event sink. Sinks are tried in order; a sink
// returning bus.ErrNotDeliverable lets the router try the next one.
func (e *Router) AddSink(sink corebus.EventSink) {
	if sink == nil {
		return
	}
	e.mu.Lock()
	e.sinks = append(e.sinks, sink)
	e.mu.Unlock()
}

// Send implements corebus.Router for an authenticated sender identity.
func (e *Router) Send(ctx context.Context, from string, evt event.Event, targets ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(targets) == 0 {
		return fmt.Errorf("eventbus: send needs at least one target")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.HandleRequest(ctx, corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{evt},
		Targets: append([]string(nil), targets...),
	}, from)
	return nil
}

// Broadcast implements corebus.Router for an authenticated sender identity.
func (e *Router) Broadcast(ctx context.Context, from string, evt event.Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.HandleRequest(ctx, corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{evt},
	}, from)
	return nil
}

// BroadcastGone publishes the bus-authored presence event for a worker whose
// activation has ended. The activation owner calls this, not channel teardown.
func (e *Router) BroadcastGone(workerID string) {
	e.broadcastGone(context.Background(), workerID)
}

// Connect registers a worker as online by associating its channel.
// The worker must have a registered identity.
//
// A reconnect for the same worker id replaces any existing (now stale)
// connection: a network worker process (e.g. a supervisor-restarted one)
// reconnects before the bus finishes tearing down the old channel, and
// rejecting that would leave the fresh worker dead on the bus. The old
// channel is closed so its watch goroutine exits; DisconnectChannel is
// what actually removes it, and only if it is still the live connection.
func (e *Router) Connect(workerID string, ch corebus.BusSideChannel) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.registry.Lookup(workerID); !ok {
		return fmt.Errorf("eventbus: cannot connect %s: identity not registered", workerID)
	}
	if old, ok := e.channels[workerID]; ok {
		if old == ch {
			return fmt.Errorf("eventbus: worker %s already connected", workerID)
		}
		e.channels[workerID] = ch
		if closer, _ := old.(interface{ Close() error }); closer != nil {
			_ = closer.Close()
		}
		log.Printf("[eventbus] worker %s reconnected (replaced stale connection)", workerID)
		return nil
	}
	e.channels[workerID] = ch
	log.Printf("[eventbus] worker %s connected", workerID)
	return nil
}

// Disconnect marks a worker as offline, removes its channel, and broadcasts a
// worker.gone presence event so peers (e.g. reason's discovery) drop its
// tools/events. Called on delete, suspend, crash and shutdown.
func (e *Router) Disconnect(workerID string) {
	e.mu.Lock()
	if _, ok := e.channels[workerID]; !ok {
		e.mu.Unlock()
		return
	}
	delete(e.channels, workerID)
	e.mu.Unlock()
	log.Printf("[eventbus] worker %s disconnected", workerID)

	e.broadcastGone(context.Background(), workerID)
}

// DisconnectChannel removes a worker's connection only if it is the given
// channel instance. A watch goroutine (or SSE teardown) owns one connection;
// when that connection has already been replaced by a reconnect, removing its
// own stale handle must not knock out the newer live connection.
func (e *Router) DisconnectChannel(workerID string, ch corebus.BusSideChannel) {
	e.mu.Lock()
	if cur, ok := e.channels[workerID]; !ok || cur != ch {
		e.mu.Unlock()
		return
	}
	delete(e.channels, workerID)
	e.mu.Unlock()
	log.Printf("[eventbus] worker %s channel closed, disconnected", workerID)

	e.broadcastGone(context.Background(), workerID)
}

// broadcastGone advertises a worker's departure as a worker.gone broadcast.
// from is the departed worker; the payload names it so reason's discovery can
// age it out. Best-effort. It bypasses the publisher ACL because it is a
// bus-authored presence event, not a publish by the worker (see below).
func (e *Router) broadcastGone(ctx context.Context, workerID string) {
	evt := event.New(event.TypeWorkerGone, workerID, map[string]any{
		"worker_id": workerID,
	})
	evt.Transient = true // presence: delivered live, not durable history
	// The departed worker is excluded from its own broadcast (it cannot
	// receive anyway — it is offline), but set it so a straggler reconnecting
	// under the same id does not observe its own gone event.
	evt.ExcludeWorkerID = workerID

	// This is a bus-authored presence event on the departing worker's behalf,
	// not a publish by the worker — the bus must be able to announce departure
	// even when the worker's PublishAllow would not grant worker.gone.
	e.mu.RLock()
	e.broadcastLocked(ctx, evt, workerID)
	e.mu.RUnlock()
}

// HandleRequest processes a delivery request from a worker.
// from is the worker ID that sent the request.
func (e *Router) HandleRequest(ctx context.Context, req corebus.Request, from string) {
	switch req.Type {
	case corebus.RequestSend:
		e.handleSend(ctx, req, from)
	case corebus.RequestBroadcast:
		e.handleBroadcast(ctx, req, from)
	default:
		log.Printf("[eventbus] unknown request type: %s (from %s)", req.Type, from)
	}
}

// handleSend routes events to specific target workers.
func (e *Router) handleSend(ctx context.Context, req corebus.Request, from string) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	for _, evt := range req.Events {
		// Canonicalize at ingress (a JSON round-trip): the bus-wide shape for
		// Payload becomes uniform JSON-generic (map[string]any / []any / float64) no
		// matter the source — an in-process event's concrete nested types (e.g.
		// []map[string]any) are normalized to the same shape an HTTP-crossing event
		// decodes to, so consumers handle one form. The round-trip is also a deep
		// copy, so the delivered/persisted payload is a stable snapshot owned by
		// the engine, never aliasing the sender's live map (the json.Marshal race
		// that panicked the process).
		evt, ok := ingressEvent(evt)
		if !ok {
			continue
		}
		// A reply inherits the delegation of the request it answers. Stamp it BEFORE
		// the audit snapshot and the ACL so the answer is attributed to the delegator
		// (filter/audit) even though its sender is the responder. Replies are exempt
		// from the delegator's ACL (see publishSendAllowedDelegated): their grant is
		// the responder's own, never tightened by the delegator — otherwise a
		// narrowed delegator could block the very answer it awaits.
		if isReplyType(evt.Type) && evt.RequestId != "" {
			if delegator, parent, origin, ok := e.delegationFor(evt.RequestId); ok {
				if evt.DelegatorID == "" {
					evt.DelegatorID = delegator
				}
				if evt.ParentRequestID == "" {
					evt.ParentRequestID = parent
				}
				if evt.OriginWorkerID == "" {
					evt.OriginWorkerID = origin
				}
			} else if delegator, parent, origin, ok := e.delegationForPersisted(ctx, evt.RequestId); ok {
				// Cache miss (a restart, or a cluster node other than the one that
				// routed the request): read the request back from the store, stamp the
				// reply, and backfill the cache so later replies for this id are cheap.
				if evt.DelegatorID == "" {
					evt.DelegatorID = delegator
				}
				if evt.ParentRequestID == "" {
					evt.ParentRequestID = parent
				}
				if evt.OriginWorkerID == "" {
					evt.OriginWorkerID = origin
				}
				e.noteDelegation(evt.RequestId, delegator, parent, origin)
			}
		}
		// Keep the audit snapshot before delivery: see auditCopy.
		audit := auditCopy(evt)
		evt.WorkerId = from // ensure identity is set by bus, not by sender
		// Only override the trace when the request actually carries one; the
		// in-process transport leaves req.TraceID empty, so dropping it would
		// clobber the trace_id the sender already stamped on the event.
		if req.TraceID != "" {
			evt.TraceID = req.TraceID
		}
		// For a single-target send, record the target so consumers (WebUI,
		// event filters) can see where the event was addressed. Multi-target
		// sends are ambiguous, so TargetWorkerID is left empty.
		if len(req.Targets) == 1 {
			evt.TargetWorkerID = req.Targets[0]
		}

		delivered := 0
		for _, target := range req.Targets {
			if !e.publishSendAllowedDelegated(from, evt, target) {
				log.Printf("[eventbus] send: %s denied publish %s to %s (delegator %q)", from, evt.Type, target, evt.DelegatorID)
				e.replyUndelivered(ctx, from, target, evt, event.TypeRequestRejected,
					fmt.Sprintf("publish denied: %s may not send %s to %s", from, evt.Type, target))
				continue
			}
			if !e.acceptsFrom(target, from) {
				log.Printf("[eventbus] send: %s rejected by %s (accept_from)", from, target)
				e.replyUndelivered(ctx, from, target, evt, event.TypeRequestRejected,
					fmt.Sprintf("worker %s does not accept calls from %s", target, from))
				continue
			}
			ok, err := e.deliverLocked(ctx, target, evt)
			if !ok {
				log.Printf("[eventbus] send: target %s not online (from %s)", target, from)
				e.replyUndelivered(ctx, from, target, evt, event.TypeRequestFailed,
					fmt.Sprintf("target is not online: %s", target))
				continue
			}
			if err != nil {
				log.Printf("[eventbus] send: deliver to %s failed: %v", target, err)
				e.replyUndelivered(ctx, from, target, evt, event.TypeRequestFailed,
					fmt.Sprintf("delivery to %s failed: %v", target, err))
				continue
			}
			delivered++
		}

		// Persist only events that were actually delivered; a fully denied
		// publish is not a real bus event and does not reach the audit log.
		if delivered > 0 {
			audit.Recipients = req.Targets
			e.persistEvent(ctx, audit)
		}
		// Remember the delegation of a delivered delegated REQUEST so its later
		// reply can inherit the same attribution (see the stamp at the top of this
		// loop). Only actual requests, only when they were delivered (a denied one
		// gets no reply).
		if delivered > 0 && evt.RequestId != "" && (evt.DelegatorID != "" || evt.OriginWorkerID != "") && !isReplyType(evt.Type) {
			e.noteDelegation(evt.RequestId, evt.DelegatorID, evt.ParentRequestID, evt.OriginWorkerID)
		}
	}
}

// replyUndelivered answers the sender when a directed request could not be
// delivered (publish denied, target offline, delivery error). Without it the
// caller's pending request would hang on a silent drop: the bus logged the
// failure and nobody was told. Only requests get a reply — a notification (no
// request id) has nothing waiting on it.
//
// The reply is attributed to the intended target (that is the capability the
// caller asked for) and delivered straight to the sender's channel: it is the
// bus's own diagnostic, not a new publish, so it neither re-enters the ACL nor
// loops back into routing.
func (e *Router) replyUndelivered(ctx context.Context, from, target string, evt event.Event, typ event.EventType, msg string) {
	if evt.RequestId == "" {
		return
	}
	payload := map[string]any{"error": msg}
	if typ == event.TypeRequestRejected {
		payload = map[string]any{"reason": msg}
	}
	reply := event.New(typ, target, payload)
	reply.RequestId = evt.RequestId
	reply.TraceID = evt.TraceID
	reply.TargetWorkerID = from

	ok, err := e.deliverLocked(ctx, from, reply)
	if !ok {
		log.Printf("[eventbus] cannot report %s for %s: sender %s is offline", typ, evt.RequestId, from)
		return
	}
	if err != nil {
		log.Printf("[eventbus] report %s for %s to %s failed: %v", typ, evt.RequestId, from, err)
		return
	}
	reply.Recipients = []string{from}
	e.persistEvent(ctx, reply)
}

// handleBroadcast routes events to all online workers whose SubscribeAllow
// matches the event type. The sender also receives the broadcast if its
// subscription matches.
func (e *Router) handleBroadcast(ctx context.Context, req corebus.Request, from string) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	for _, evt := range req.Events {
		// Canonicalize at ingress (see handleSend): uniform JSON-generic payload
		// shape + owned deep copy, before delivery, the onEvent hook and
		// persistence.
		evt, ok := ingressEvent(evt)
		if !ok {
			continue
		}
		evt.WorkerId = from
		if !e.publishBroadcastAllowedDelegated(from, evt) {
			log.Printf("[eventbus] broadcast: %s denied publish %s (delegator %q)", from, evt.Type, evt.DelegatorID)
			continue
		}
		// Preserve the trace_id the sender stamped on the event when the request
		// carries none (the in-process transport never sets req.TraceID).
		if req.TraceID != "" {
			evt.TraceID = req.TraceID
		}

		e.broadcastLocked(ctx, evt, from)
	}
}

// broadcastLocked delivers a broadcast to every matching online subscriber. It
// must be called with e.mu held (RLock). The publisher ACL has already been
// checked by the caller.
func (e *Router) broadcastLocked(ctx context.Context, evt event.Event, from string) {
	// Snapshot for the log before any recipient can touch the payload: see
	// auditCopy.
	audit := auditCopy(evt)
	// Find all targets: legacy channels plus workers reported online by an
	// attached sink (WorkerRuntimeGateway).
	var candidates []string
	seen := make(map[string]struct{}, len(e.channels))
	for workerID := range e.channels {
		seen[workerID] = struct{}{}
		candidates = append(candidates, workerID)
	}
	for _, sink := range e.sinks {
		if lister, ok := sink.(interface{ OnlineWorkers() []string }); ok {
			for _, workerID := range lister.OnlineWorkers() {
				if _, ok := seen[workerID]; ok {
					continue
				}
				seen[workerID] = struct{}{}
				candidates = append(candidates, workerID)
			}
		}
	}
	var targets []string
	for _, workerID := range candidates {
		if evt.ExcludeWorkerID == workerID {
			continue
		}
		identity, ok := e.registry.Lookup(workerID)
		if !ok {
			continue
		}
		if !patternMatchesAny(evt, identity.SubscribeAllow) {
			continue
		}
		targets = append(targets, workerID)
		if _, err := e.deliverLocked(ctx, workerID, evt); err != nil {
			log.Printf("[eventbus] broadcast: deliver to %s failed: %v", workerID, err)
		}
	}

	evt.Recipients = targets
	log.Printf("[eventbus] broadcast: %s from %s to %d worker(s)", evt.Type, from, len(targets))
	audit.Recipients = targets
	e.persistEvent(ctx, audit)
}

// ingressEvent prepares an event for routing: it canonicalizes the payload to
// the bus-wide JSON-generic shape (which is also a deep copy) and copies the
// Recipients slice so the engine owns a stable snapshot. ok=false when the
// payload is not JSON-serializable — a sender bug, dropped with a log.
func ingressEvent(evt event.Event) (event.Event, bool) {
	if err := event.CanonicalizePayload(&evt); err != nil {
		log.Printf("[eventbus] drop event %s: %v", evt.Type, err)
		return event.Event{}, false
	}
	if evt.Recipients != nil {
		evt.Recipients = append([]string(nil), evt.Recipients...)
	}
	return evt, true
}

// auditCopy is the event the log keeps: a snapshot taken before delivery, so a
// handler that decorates the payload it received cannot rewrite history — and,
// more importantly, cannot race the log's encoder. Handlers are allowed to
// write into the payload they are handed (baseworker exposes it as the tool
// arguments), and mutating a map while json.Marshal walks it is a runtime
// fatal — "concurrent map iteration and map write" — which a recover cannot
// catch, so the process dies.
func auditCopy(evt event.Event) event.Event {
	cp, ok := ingressEvent(evt)
	if !ok {
		// Canonicalization failed and was logged; the event is still routed, but
		// there is no safe snapshot to keep.
		return evt
	}
	return cp
}

// OnEvent registers a callback invoked for every event routed via
// HandleRequest. Used by Stream to push events to observers.
// Multiple callbacks can be registered; they are called in order.
func (e *Router) OnEvent(fn func(event.Event)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onEvent = append(e.onEvent, fn)
}

// persistEvent writes the event to the store if configured, and
// calls the onEvent hook for streaming. Events marked Transient by their source
// (streaming deltas, partial tool output) are delivered live to observers but
// not persisted, so they don't crowd real messages out of the replay window.
func (e *Router) persistEvent(ctx context.Context, evt event.Event) {
	durable := shouldPersist(evt)
	if evt.RequestId != "" {
		if evt.Transient {
			// A transient (read-only, human-UI) request: record it so its
			// request_id-correlated reply is non-durable too. request.progressed is
			// durable stage progress by default; guard against legacy producers that
			// still mark it Transient, so they cannot taint the request id and hide
			// its final request.completed from history/UI replay.
			if evt.Type != event.TypeRequestProgressed {
				e.noteTransientReq(evt.RequestId)
			}
		} else if durable && isReplyType(evt.Type) && e.isTransientReq(evt.RequestId) {
			// Reply echoes a transient request's id: keep it live, out of history.
			durable = false
		}
	}
	if e.store != nil && durable {
		e.persistTotal.Add(1)
		if err := e.store.Append(ctx, evt); err != nil {
			dropped := e.persistDropped.Add(1)
			// Tag reply events explicitly: a dropped request.* reply is the
			// symptom the operator is hunting ("tool ran, but no reply in
			// event query"). It still reached SSE consumers (reason worker,
			// TalkView) below, so the conversation looks fine while the
			// persisted history silently misses it.
			tag := ""
			if isReplyType(evt.Type) {
				tag = " [REPLY DROPPED — conversation advanced but store missed it]"
			}
			log.Printf("[eventbus] persist DROPPED type=%s id=%s worker=%s target=%s request_id=%s err=%v%s (persisted=%d dropped=%d)",
				evt.Type, evt.ID, evt.WorkerId, evt.TargetWorkerID, evt.RequestId, err, tag,
				e.persistTotal.Load()-dropped, dropped)
		}
	}
	for _, fn := range e.onEvent {
		fn(evt)
	}
}

// shouldPersist reports whether an event should be written to the durable
// store. Only events not marked Transient are persisted; presence/discovery
// chatter (worker.ready / discover / gone) and streaming deltas set Transient
// at the source, so they stream live over SSE but never crowd durable history
// (which is what pushed real conversations far back and broke pagination).
func shouldPersist(evt event.Event) bool {
	return !evt.Transient
}

// transientReqTTL bounds how long a transient request's id is remembered so its
// reply stays non-durable. A reply arrives within seconds of its request, so
// a short window is enough.
const transientReqTTL = 30 * time.Second

// noteTransientReq records a transient request's id (with an expiry) so a
// later reply echoing it can be treated as non-durable.
func (e *Router) noteTransientReq(id string) {
	e.trMu.Lock()
	defer e.trMu.Unlock()
	e.transientReqs[id] = time.Now().Add(transientReqTTL)
}

// isTransientReq reports whether the given request_id belonged to a transient
// (non-durable) request. Prunes expired entries on each call.
func (e *Router) isTransientReq(id string) bool {
	e.trMu.Lock()
	defer e.trMu.Unlock()
	now := time.Now()
	for rid, exp := range e.transientReqs {
		if now.After(exp) {
			delete(e.transientReqs, rid)
		}
	}
	_, ok := e.transientReqs[id]
	return ok
}

// delegatedReqTTL bounds how long a delegated request's id is remembered so its
// reply can inherit the delegation. A reply arrives within the run timeout
// (program.run's default is 120s), so a generous window is safe and cheap.
const delegatedReqTTL = 15 * time.Minute

// noteDelegation records a delivered attributed request so its reply can
// inherit the same DelegatorID/ParentRequestID/OriginWorkerID. Prunes expired
// entries on each call so the map stays bounded without a background sweeper.
func (e *Router) noteDelegation(reqID, delegator, parent, origin string) {
	e.dlMu.Lock()
	defer e.dlMu.Unlock()
	now := time.Now()
	for rid, rec := range e.delegations {
		if now.After(rec.exp) {
			delete(e.delegations, rid)
		}
	}
	e.delegations[reqID] = delegationRecord{delegator: delegator, parent: parent, origin: origin, exp: now.Add(delegatedReqTTL)}
}

// delegationFor returns the attribution recorded for a request id, if still live.
func (e *Router) delegationFor(reqID string) (delegator, parent, origin string, ok bool) {
	e.dlMu.Lock()
	defer e.dlMu.Unlock()
	rec, ok := e.delegations[reqID]
	if !ok {
		return "", "", "", false
	}
	if time.Now().After(rec.exp) {
		delete(e.delegations, reqID)
		return "", "", "", false
	}
	return rec.delegator, rec.parent, rec.origin, true
}

// delegatedLookupTimeout bounds the read-through fallback's store query so a
// slow or contended store cannot stall reply routing.
const delegatedLookupTimeout = 2 * time.Second

// delegationForPersisted is delegationFor's cache-miss fallback: it reads the
// attributed request back from the event store by request_id (the request and
// its reply share that id; the request row carries DelegatorID/OriginWorkerID).
// It covers the gap the in-memory cache cannot — a process restart, or a
// cluster node other than the one that routed the request. ok=false when the
// store is not configured, the row is absent, or the lookup errors; the reply
// then simply lacks the attribution (no ACL impact — replies are exempt from
// the delegator ACL).
func (e *Router) delegationForPersisted(ctx context.Context, reqID string) (delegator, parent, origin string, ok bool) {
	if e.store == nil || reqID == "" {
		return "", "", "", false
	}
	ctx, cancel := context.WithTimeout(ctx, delegatedLookupTimeout)
	defer cancel()
	evs, err := e.store.List(ctx, "*", event.QueryOpts{RequestID: reqID, Limit: 10})
	if err != nil {
		log.Printf("[eventbus] delegation lookup for %s failed: %v", reqID, err)
		return "", "", "", false
	}
	for _, ev := range evs {
		if (ev.DelegatorID != "" || ev.OriginWorkerID != "") && !isReplyType(ev.Type) {
			return ev.DelegatorID, ev.ParentRequestID, ev.OriginWorkerID, true
		}
	}
	return "", "", "", false
}

// isReplyType reports whether an event is a request.* reply (completed/failed/
// rejected). These are the events whose loss is most visible: a tool runs, the
// caller sees the result, but the event query/reply pairing shows nothing.
func isReplyType(t event.EventType) bool {
	return t == event.TypeRequestCompleted ||
		t == event.TypeRequestFailed ||
		t == event.TypeRequestRejected ||
		t == event.TypeRequestCanceled
}

// deliverLocked sends evt to one target. Caller holds e.mu.RLock.
func (e *Router) deliverLocked(ctx context.Context, target string, evt event.Event) (bool, error) {
	if ch, ok := e.channels[target]; ok {
		return true, ch.Send(ctx, evt)
	}
	for _, sink := range e.sinks {
		err := sink.Deliver(ctx, target, evt)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, corebus.ErrNotDeliverable) {
			continue
		}
		return true, err
	}
	return false, nil
}

// Online reports whether workerID currently has a legacy transport channel or
// is reported online by an attached sink. Primary callers should not rely on
// bus online state; this is kept for transitional API/lifecycle diagnostics.
func (e *Router) Online(workerID string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if _, ok := e.channels[workerID]; ok {
		return true
	}
	for _, sink := range e.sinks {
		if o, ok := sink.(interface{ Online(string) bool }); ok && o.Online(workerID) {
			return true
		}
	}
	return false
}

// Channel returns the BusSideChannel for a connected worker, or nil.
// Used by control-plane code for direct access (e.g., health checks).
func (e *Router) Channel(workerID string) corebus.BusSideChannel {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.channels[workerID]
}

// OnlineWorkers returns the IDs of all currently connected workers.
func (e *Router) OnlineWorkers() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	ids := make([]string, 0, len(e.channels))
	seen := make(map[string]struct{}, len(e.channels))
	for id := range e.channels {
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, sink := range e.sinks {
		if lister, ok := sink.(interface{ OnlineWorkers() []string }); ok {
			for _, id := range lister.OnlineWorkers() {
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// Lookup returns the identity for a worker ID, or false if not found.
func (e *Router) Lookup(workerID string) (corebus.Identity, bool) {
	return e.registry.Lookup(workerID)
}

// acceptsFrom enforces a target's inbound allowlist. An identity with no
// AcceptFrom accepts anyone the sender-side publish ACL already admits.
func (e *Router) acceptsFrom(target, from string) bool {
	id, ok := e.registry.Lookup(target)
	if !ok || len(id.AcceptFrom) == 0 {
		return true
	}
	for _, allowed := range id.AcceptFrom {
		if allowed == from {
			return true
		}
	}
	return false
}

// publishSendAllowed reports whether from may directed-send an event of typ to
// the given target worker, per its PublishAllow grants.
func (e *Router) publishSendAllowed(from string, typ event.EventType, target string) bool {
	id, ok := e.registry.Lookup(from)
	if !ok {
		return false
	}
	for _, p := range id.PublishAllow {
		if helper.PublishPatternSendAllowed(p, typ, target) {
			return true
		}
	}
	return false
}

// publishBroadcastAllowed reports whether from may broadcast an event of typ,
// per its PublishAllow grants.
func (e *Router) publishBroadcastAllowed(from string, typ event.EventType) bool {
	id, ok := e.registry.Lookup(from)
	if !ok {
		return false
	}
	for _, p := range id.PublishAllow {
		if helper.PublishPatternBroadcastAllowed(p, typ) {
			return true
		}
	}
	return false
}

// publishSendAllowedDelegated applies the delegation rule to a directed send.
// The sender must be allowed to send the event on its own; when the event names
// a delegator (DelegatorID) other than the sender, the delegator must be allowed
// to send it too. Because a send passes only when BOTH grants allow it, a
// delegation is the INTERSECTION of the two — it can only shrink a worker's
// reach, never widen it. An empty / self delegator is today's behavior and is
// exempt (a worker acts for itself with its own grant).
func (e *Router) publishSendAllowedDelegated(from string, evt event.Event, target string) bool {
	if !e.publishSendAllowed(from, evt.Type, target) {
		return false
	}
	// A reply is the responder's own action: its ACL is the responder's grant
	// (checked above), never the delegator's intersection. Imposing the
	// delegator's grant on an answer could deny the very result the delegator
	// awaits; the inherited DelegatorID on a reply is attribution only.
	if isReplyType(evt.Type) {
		return true
	}
	if evt.DelegatorID == "" || evt.DelegatorID == from {
		return true
	}
	return e.publishSendAllowed(evt.DelegatorID, evt.Type, target)
}

// publishBroadcastAllowedDelegated is the delegation rule for a broadcast: the
// sender and (when present) the delegator must both be allowed to broadcast the
// type — again an intersection, never a widening.
func (e *Router) publishBroadcastAllowedDelegated(from string, evt event.Event) bool {
	if !e.publishBroadcastAllowed(from, evt.Type) {
		return false
	}
	if evt.DelegatorID == "" || evt.DelegatorID == from {
		return true
	}
	return e.publishBroadcastAllowed(evt.DelegatorID, evt.Type)
}

// patternMatchesAny reports whether a routed event matches any of a worker's
// subscription patterns. Matching delegates to event.EventPattern.Matches — the
// single source of truth for subscription matching — so the bus and workers
// agree on both type and source matching.
func patternMatchesAny(evt event.Event, patterns []event.EventPattern) bool {
	for _, p := range patterns {
		if helper.EventPatternMatches(p, evt) {
			return true
		}
	}
	return false
}
