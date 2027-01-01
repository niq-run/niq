// Capability: what this worker responds to and how it becomes the LLM tool
// surface. Capabilities are projected from the local extension registry; there
// is no discovered peer universe. HandleWorkerReady / handleWorkerGone maintain
// only a peer presence table (id -> type) for collaboration scope.
//
// OUTBOUND: AnnounceReady broadcasts presence (type + description). A peer that
// wants the contract asks with worker.discover; baseworker answers it. INBOUND:
// ready/gone maintain the presence table; Capabilities() projects the registry;
// the tool-list builder and the invocation primitive apply it.
package reason

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// Capability is one event this worker responds to, as projected for the LLM
// tool list. It is built from the local extension registry — not from a peer
// discovery — so every Capability belongs to this worker.
type Capability struct {
	Event       event.EventType
	Description string
	Parameters  map[string]any
	// Response is the declared shape of the reply (JSON Schema), when the
	// worker published one. Carried so the model can plan how to parse a
	// result before calling.
	Response map[string]any
}

// Capabilities projects this worker's extension registry into tool-list
// capabilities. It includes Internal extensions (message/request/run are
// Internal but are model tools) and meta events (readme/help); the tool-list
// policy decides which of them become tools.
func (w *BaseReasonWorker) Capabilities() []Capability {
	exts := w.Extensions()
	out := make([]Capability, 0, len(exts))
	for _, e := range exts {
		out = append(out, Capability{
			Event:       e.Event,
			Description: e.Description,
			Parameters:  e.Parameters,
			Response:    e.Response,
		})
	}
	return out
}

// HandleWorkerReady records a peer's announced type for collaboration scope.
// worker.ready is presence only now; capabilities are no longer parsed from it.
// Called from process() with w.mu held.
func (w *BaseReasonWorker) HandleWorkerReady(evt event.Event) {
	workerID := evt.WorkerId
	if workerID == "" || workerID == w.ID() {
		return
	}
	sourceType, _ := evt.Payload["type"].(string)
	if isReasonFamilyWorkerType(sourceType) && w.reasonPeerOutOfScope(workerID) {
		// A reason peer outside the collaboration scope is kept out of this
		// worker's world entirely: no peer entry, and a later directed send is
		// refused by MayAddress.
		w.markOutOfScope(workerID)
		w.forgetPeer(workerID)
		return
	}
	if w.peers == nil {
		w.peers = make(map[string]string)
	}
	w.peers[workerID] = sourceType
}

// reasonPeerOutOfScope reports whether a reason-family peer is outside this
// worker's collaboration scope. A nil scope means every peer is inside it.
func (w *BaseReasonWorker) reasonPeerOutOfScope(peerID string) bool {
	w.scopeMu.RLock()
	defer w.scopeMu.RUnlock()
	if w.collaborators == nil {
		return false
	}
	return !w.collaborators[peerID]
}

// markOutOfScope remembers a reason peer that announced outside the scope, so a
// directed send to it can be refused even though it is not in any local table.
func (w *BaseReasonWorker) markOutOfScope(peerID string) {
	w.scopeMu.Lock()
	w.excludedPeers[peerID] = true
	w.scopeMu.Unlock()
}

// MayAddress reports whether this worker may send a directed event to target.
// The only restriction is the collaboration scope: a reason-family peer that
// announced outside the whitelist is refused. Capability workers, unknown ids
// and this worker itself are always allowed — the scope governs who thinks with
// you, not which capabilities you may call.
func (w *BaseReasonWorker) MayAddress(target string) bool {
	if target == "" || target == w.ID() {
		return true
	}
	w.scopeMu.RLock()
	defer w.scopeMu.RUnlock()
	return !w.excludedPeers[target]
}

// forgetPeer removes a peer from the local presence table. Called from
// process() with w.mu held.
func (w *BaseReasonWorker) forgetPeer(workerID string) {
	delete(w.peers, workerID)
}

// handleWorkerGone forgets a departed worker's presence entry.
func (w *BaseReasonWorker) handleWorkerGone(evt event.Event) {
	workerID, _ := evt.Payload["worker_id"].(string)
	if workerID == "" {
		return
	}
	w.forgetPeer(workerID)
	log.Printf("[reason %s] forgot %s", w.ID(), workerID)
}

// --- capability resolution --------------------------------------------------
//
// Map an own capability to its LLM-facing name, and resolve a tool name back to
// the capability so routing agrees with the list.

// toolNameOfCapability is the LLM-facing name of an own capability: its event
// type with dots replaced by underscores (e.g. context.compress ->
// context_compress). There is no provider prefix: peer capabilities are not in
// the local tool universe.
func toolNameOfCapability(cap Capability) string {
	return strings.ReplaceAll(string(cap.Event), ".", "_")
}

// capabilityByToolName finds an own capability by its LLM-facing tool name.
func (w *BaseReasonWorker) capabilityByToolName(name string) (Capability, bool) {
	for _, cap := range w.Capabilities() {
		if toolNameOfCapability(cap) == name {
			return cap, true
		}
	}
	return Capability{}, false
}

// isRequestCap reports whether a capability is this worker's "request" tool
// (the directed-call escape hatch).
func isRequestCap(cap Capability) bool { return cap.Event == TypeRequest }

// isRunProgramCap reports whether a capability is this worker's built-in run
// tool — the script counterpart of request.
func isRunProgramCap(cap Capability) bool { return cap.Event == TypeRunProgram }

// --- convention capabilities -------------------------------------------------
//
// The small, fixed set of capabilities the mechanism itself depends on. Unlike
// the discovered universe (what the LLM may call), these names are conventions,
// not discoveries — but their target is decided per capability:
//
//	context.compress  self  — shrink THIS worker's own context (invokeContextCompress)
//	elapse            peer  — a reminder service, also used to deliver the
//	                         429 retry wakeup as worker.retry
//	timeout           peer  — armed by the LLM's own call, only recognized here
//
// (A model may also invoke a peer's context.compress as an ordinary discovered
// capability — that goes through the tool/request path, not this section.)
const (
	TypeContextCompress event.EventType = "context.compress"

	// The timer's fire event and the payload field naming its timer — the
	// timeout/reminder contract with the timer worker.
	TypeTimerTimeout event.EventType = "timer.timeout"
)

// Bare names recognized by convention, not event types — elapse resolves to a
// peer for reminders, timeout arms the round's tool-call timeout, and
// timerIDField names the timer in the fire payload. Deliberately untyped: they
// are used both as plain strings and (elapse) as an event type.
const (
	elapseTool   = "elapse"
	timeoutTool  = "timeout"
	timerIDField = "timer_id"
)

// watchdogTimeout is how long a round may wait for its dispatched requests
// before the mechanism gives up on them on the model's behalf. It is not a
// per-tool policy: it only bounds the case where no reply of any kind arrives
// (see armRoundWatchdog), so it is deliberately generous — longer than any
// tool's own default (a script program run, for instance, is capped at 120s).
const watchdogTimeout = 10 * time.Minute

// watchdogCallIDPrefix names the synthesized ids of mechanism-armed round
// timers (both the no-reply watchdog and an explicit request timeout timer).
// It is a stable marker: the arm request, its reply and its cancellation all
// carry it, so observers can recognise mechanism bookkeeping instead of
// mistaking it for conversation. The WebUI filters live events by this prefix
// (WATCHDOG_REQUEST_PREFIX in webui/assets/src/App.tsx) — keep the two in sync.
const watchdogCallIDPrefix = "niq_wd_"

// IsWatchdogCallID reports whether id carries the mechanism-armed timer
// marker (the no-reply round watchdog and mechanism request.timeout share the
// same synthesized prefix). Observers use it to ignore watchdog bookkeeping.
func IsWatchdogCallID(id string) bool {
	return strings.HasPrefix(id, watchdogCallIDPrefix)
}

// invokeCapability puts one capability invocation on the bus: the capability's
// own event type, caller = this worker, directed to target, echoing requestID
// (empty = notification) and traceID. The single place a capability invocation
// is sent — the LLM's dispatched tool calls (handleToolCalls), invokeContextCompress
// and invokeRateLimitRetryTimer all funnel through it.
func (w *BaseReasonWorker) invokeCapability(ctx context.Context, eventType event.EventType, target string, args map[string]any, requestID, traceID string) {
	w.invokeCapabilityWithAsync(ctx, eventType, target, args, requestID, traceID, false)
}

// invokeCapabilityWithAsync is invokeCapability with the caller's dispatch
// contract: async=true marks the invocation event so observers (WebUI/history)
// know the caller will not await its reply. The reply itself never echoes it.
func (w *BaseReasonWorker) invokeCapabilityWithAsync(ctx context.Context, eventType event.EventType, target string, args map[string]any, requestID, traceID string, async bool) {
	_ = w.sendCapability(ctx, eventType, target, args, requestID, traceID, false, async)
}

// sendCapability is invokeCapability with control over the transient and async
// flags. A transient invocation is delivered live but never persisted; the
// engine also treats a reply echoing its request_id as transient, so a
// bookkeeping round-trip (request + reply) leaves no durable trace. Used for
// mechanism noise a human never needs in the audit log — see armRoundWatchdog.
func (w *BaseReasonWorker) sendCapability(ctx context.Context, eventType event.EventType, target string, args map[string]any, requestID, traceID string, transient, async bool) error {
	evt := event.New(eventType, w.ID(), args)
	evt.RequestId = requestID
	evt.TraceID = traceID
	evt.Transient = transient
	evt.Async = async
	if w.Channel == nil {
		return fmt.Errorf("no bus channel")
	}
	return w.Channel.Send(ctx, evt, target)
}

// invokeContextCompress is the self convention: ask THIS worker (through the bus,
// for audit) to shrink its own context. It is the single path every compress
// trigger (hard budget, pre-flight estimate, ErrorContextLength) converges on;
// the worker's own handler implements the shrink and does its own bookkeeping.
//
// reason names why the trigger fired. It rides in the payload so the compaction
// can word its outcome and decide whether a no-op/failure needs a terminal
// error — the worker itself never remembers the reason.
func (w *BaseReasonWorker) invokeContextCompress(ctx context.Context, reason compactionReason) {
	w.invokeCapability(ctx, TypeContextCompress, w.ID(),
		map[string]any{"reason": string(reason)}, "", w.currentTraceID)
}

// invokeRateLimitRetryTimer is the service convention: ask whichever peer
// offers the "elapse" capability to fire a timer after durationMS that
// delivers worker.retry with retry_source=rate_limit_timer (and timer_id =
// requestID), instead of a reminder worker.input. The retry is a scheduling
// signal, not conversational content, so it must never enter the transcript.
// Fire-and-forget (nothing is tracked); absent a provider, nothing is
// scheduled — logged, not fatal. The caller passes the provider captured at
// arm time so the stored ticket's owner matches the peer that was asked.
func (w *BaseReasonWorker) invokeRateLimitRetryTimer(provider string, durationMS int64, purpose, requestID, traceID string) bool {
	if provider == "" {
		log.Printf("[reason %s] no timer worker configured for %q; retry timer not scheduled", w.ID(), elapseTool)
		return false
	}
	if err := w.sendCapability(context.Background(), elapseTool, provider, map[string]any{
		"duration_ms":   durationMS,
		"purpose":       purpose,
		"deliver_event": string(event.TypeWorkerRetry),
		"payload":       map[string]any{"retry_source": "rate_limit_timer"},
	}, requestID, traceID, false, false); err != nil {
		log.Printf("[reason %s] retry timer %q could not be sent: %v", w.ID(), elapseTool, err)
		return false
	}
	return true
}

// armRoundWatchdog arms the round's tool-call timeout from the mechanism side.
// The model is expected to arm it itself (a `provider__timeout` tool call, or a
// request routed to event `timeout`), but it may not — it can simply forget, or
// a narrowed tool list can hide the tool. A peer that never answers would then
// leave this worker waiting forever: nothing is pending in its own state, so it
// has no event coming that would wake it (Resolved gates both the next round and
// schedule-mode input). Whenever a round dispatched work without a timeout
// already set, arm one here so an unanswered request always resolves as a
// timeout instead of a silent stall. The synthesized call id becomes the timer
// id, exactly as a model-armed call's own id would.
//
// Requires w.mu held. Absent a peer offering the timeout capability there is
// nothing to arm — that absence is logged, and the round waits for its replies.
func (w *BaseReasonWorker) armRoundWatchdog(traceID string) {
	w.armRoundTimer(traceID, watchdogTimeout.Milliseconds(), "round watchdog: no reply from the dispatched request(s)")
}

// armRequestTimeout arms the round timer from an explicit request.timeout
// (seconds). Like the watchdog it is mechanism bookkeeping (transient), and uses
// the same synthesized-id lifecycle so cancellation and stale-fire filtering
// are shared.
func (w *BaseReasonWorker) armRequestTimeout(traceID string, timeoutSeconds int) {
	w.armRoundTimer(traceID, int64(timeoutSeconds)*1000, "request timeout")
}

// armRoundTimer sends one timeout capability invocation to the configured timer
// worker and records the resulting ticket in activeTimeout. Requires w.mu held.
func (w *BaseReasonWorker) armRoundTimer(traceID string, durationMS int64, purpose string) bool {
	provider := w.timerWorkerID
	if provider == "" {
		log.Printf("[reason %s] no timer worker configured for %q; %s not armed", w.ID(), timeoutTool, purpose)
		return false
	}
	callID := fmt.Sprintf(watchdogCallIDPrefix+"%d", time.Now().UnixNano())
	w.activeTimeout = timerTicket{id: callID, provider: provider}
	// Transient: mechanism bookkeeping is delivered live (the timer still arms
	// it) but kept out of durable history.
	w.sendCapability(context.Background(), timeoutTool, provider, map[string]any{
		"duration_ms": durationMS,
		"purpose":     purpose,
	}, callID, traceID, true, false)
	return true
}

// --- applying capabilities: the LLM tool surface ----------------------------
//
// The discovered universe is *applied* two ways. First, as the LLM's tool list:
// ToolListBuilder is the policy turning capabilities into the tools the model is
// offered, and each chosen call routes back to its capability through the
// resolution helpers above. (The second — putting a resolved call on the bus as
// an invocation — is invokeCapability, in the convention section; the worker's
// own generated self tools, `message` / `request`, live with the other own event
// types in reason.go.)

// ToolListBuilder produces the LLM tool list from this worker's own registry.
// Extensions carry no exposure marks — the builder decides, by its policy,
// which capabilities the model sees and under what names. A reason-family
// worker replaces it to change the surface (e.g. PTC's message + run).
type ToolListBuilder func(w *BaseReasonWorker) []llm.ToolDef

// buildToolDefs renders a capability set into tool definitions: own event names
// (dots -> underscores), response hints, sorted by name for a cache-stable list.
func buildToolDefs(caps []Capability) []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(caps))
	for _, cap := range caps {
		defs = append(defs, llm.ToolDef{
			Name:        toolNameOfCapability(cap),
			Description: withResponseHint(cap.Description, cap.Response),
			Parameters:  cap.Parameters,
		})
	}
	// Sort by name so the tool list is byte-identical across rounds: the tools
	// sit at the front of every request, and a reordered list busts the
	// provider's prefix cache on the first round.
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs
}

// responseHintMaxBytes caps the schema text appended to a tool description. The
// hint is there to tell the model what shape to expect, not to be a full
// reference: an enormous schema would bloat every request's tool list, and the
// authoritative copy is the target's worker.discover contract.
const responseHintMaxBytes = 600

// withResponseHint appends the declared reply shape to a tool description, so the
// model knows what it will get back. Tool definitions have no response-schema
// field in the function-calling APIs, so the description is where it goes;
// capabilities that declare nothing keep their description untouched.
func withResponseHint(desc string, response map[string]any) string {
	if len(response) == 0 {
		return desc
	}
	// A bare {"type":"string"} says nothing a caller could not assume, and the
	// hint is paid for in every request's tool list: skip it. A string WITH a
	// description (an output convention) is worth carrying.
	if len(response) == 1 && response["type"] == "string" {
		return desc
	}
	b, err := json.Marshal(response)
	if err != nil {
		return desc
	}
	hint := string(b)
	if len(hint) > responseHintMaxBytes {
		hint = hint[:responseHintMaxBytes] + "…"
	}
	if desc == "" {
		return "Response (JSON Schema): " + hint
	}
	return desc + "\n\nResponse (JSON Schema): " + hint
}

// ToolScope declares which of this worker's own events become LLM tools. It is
// an explicit whitelist: anything not listed stays reachable by request, not as
// a listed tool. Peer capabilities are not part of the tool surface.
type ToolScope struct {
	Own []event.EventType
}

// DefaultToolScope is the reason family's default whitelist: the built-in
// sends and nothing else.
//
//   - message — leave a note (no reply awaited)
//   - request — send any event and await its reply
//   - run     — send events from inside a script (the program worker's run);
//     the default composition does not register it, so it stays reachable only
//     through request unless a composition opts in by registering it
var DefaultToolScope = ToolScope{
	Own: []event.EventType{TypeMessage, TypeRequest, TypeRunProgram},
}

// ScopedToolListBuilder turns a ToolScope into a ToolListBuilder. Only events in
// scope.Own are listed; readme/help and other own extensions are not tools.
func ScopedToolListBuilder(scope ToolScope) ToolListBuilder {
	own := make(map[event.EventType]bool, len(scope.Own))
	for _, t := range scope.Own {
		own[t] = true
	}
	return func(w *BaseReasonWorker) []llm.ToolDef {
		caps := w.Capabilities()
		keep := make([]Capability, 0, len(caps))
		for _, c := range caps {
			if own[c.Event] {
				keep = append(keep, c)
			}
		}
		return buildToolDefs(keep)
	}
}

// DefaultToolListBuilder is the default whitelist policy: DefaultToolScope
// applied to this worker's own registry. It is not "all own capabilities"; use
// ScopedToolListBuilder with a custom scope to widen or narrow it.
var DefaultToolListBuilder ToolListBuilder = ScopedToolListBuilder(DefaultToolScope)

// ToolNameOfCapability is the LLM-facing name of an own capability (event type
// with dots -> underscores). Exported so a custom ToolListBuilder can name the
// defs it emits.
func ToolNameOfCapability(cap Capability) string {
	return toolNameOfCapability(cap)
}

// LLMToolDefs builds the LLM tool list via the worker's tool-list builder over
// its own registry. Called at the start of every reasoning round.
func (w *BaseReasonWorker) LLMToolDefs() []llm.ToolDef {
	return w.toolListBuilder(w)
}

// isReasonFamilyWorkerType reports whether an announced worker type is the
// reason-family worker. A reason-family worker's ready lists the events IT
// responds to, not callable capabilities for peers, so the discovery path
// ignores it as a tool source.
func isReasonFamilyWorkerType(v any) bool {
	return v == "reason"
}
