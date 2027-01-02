package reason

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync/atomic"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// ensureToolCallIDs assigns a globally-unique id to every tool call in msg
// that lacks one. It mutates the message in place: the same blocks are later
// read by the transcript, the tracker and the tool-result patch, so a
// synthesized id propagates to both the assistant entry and its tool_result.
// Ids are monotonic across rounds because the tracker keeps pending calls
// between rounds — a per-turn "call_0" would collide with a still-pending one
// from an earlier round and mispair a result against the wrong call.
// ensureToolCallIDs makes every tool call in a model response carry a
// non-empty, globally unique call id. The worker is the single owner of call
// ids: an id the model supplied is kept only when no earlier transcript
// message (assistant call or tool_result) already uses it; a missing or
// duplicate id gets a fresh `call_<seq>` from the persisted monotonic counter,
// skipping any id the transcript already holds so the spaces cannot collide.
// Mutates msg in place (it is the discarded response being prepared for the
// transcript).
func (w *BaseReasonWorker) ensureToolCallIDs(msg llm.Message) {
	hasCall := false
	for i := range msg.Content {
		if msg.Content[i].Type == llm.ContentToolCall {
			hasCall = true
			break
		}
	}
	if !hasCall {
		return
	}
	taken := w.transcriptCallIDs()
	for i := range msg.Content {
		b := &msg.Content[i]
		if b.Type != llm.ContentToolCall {
			continue
		}
		id := b.ToolCallID
		if id == "" || taken[id] {
			if id != "" {
				log.Printf("[reason %s] duplicate tool-call id %q in model output - assigning a fresh id", w.ID(), id)
			}
			for {
				id = fmt.Sprintf("call_%d", atomic.AddUint64(&w.toolCallSeq, 1))
				if !taken[id] {
					break
				}
			}
			b.ToolCallID = id
		}
		taken[id] = true
	}
}

// transcriptCallIDs collects every tool-call id already present in the
// transcript (assistant call blocks and tool_result messages). Lazy: only
// called when a model response actually contains tool calls.
func (w *BaseReasonWorker) transcriptCallIDs() map[string]bool {
	taken := map[string]bool{}
	for _, m := range w.transcript.Render() {
		if m.ToolCallID != "" {
			taken[m.ToolCallID] = true
		}
		for _, b := range m.Content {
			if b.Type == llm.ContentToolCall && b.ToolCallID != "" {
				taken[b.ToolCallID] = true
			}
		}
	}
	return taken
}

// failToolCall records an error tool_result for a call that could not be
// dispatched and queues it as unhandled work, so the model gets a chance to
// correct or report the failure. It replaces the call's placeholder in place,
// exactly like a real tool failure — no separate assistant-visible notice.
// Caller holds w.mu.
func (w *BaseReasonWorker) failToolCall(tc llm.ContentBlock, text string) {
	w.transcript.Apply(transcript.ToolResultPatch{
		CallID:  tc.ToolCallID,
		Name:    tc.ToolName,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}},
		IsErr:   true,
	})
	// Local validation failures never reach a capability, so no target event or
	// request.failed reply exists for observers. Emit a dedicated transient-free
	// observation event so the event stream/frontend can still show that an
	// invalid tool call was attempted here.
	if w.Events != nil {
		evt := event.New(TypeReasonInvalidToolCall, w.ID(), map[string]any{
			"call_id":       tc.ToolCallID,
			"name":          tc.ToolName,
			"status":        "invalid",
			"error":         text,
			"raw_arguments": rawToolArgsForEvent(tc.ToolArguments),
		})
		evt.RequestId = tc.ToolCallID
		evt.TraceID = w.currentTraceID
		_ = w.Events.Broadcast(context.Background(), evt)
	}
	w.enqueue()
}

// isTruncatedStopReason reports whether the provider cut the round short
// because the output-token budget ran out. The two spellings are OpenAI's
// finish_reason ("length") and Anthropic's stop_reason ("max_tokens").
func isTruncatedStopReason(reason string) bool {
	return reason == "length" || reason == "max_tokens"
}

// failTruncatedCalls fails the calls whose arguments a truncated round cannot
// vouch for, and returns the rest so they are dispatched normally. It runs
// before handleToolCalls so the failure text names the real cause: the model
// hit its output limit mid-call, not "invalid JSON" in isolation.
func (w *BaseReasonWorker) failTruncatedCalls(calls []llm.ContentBlock, stopReason string) []llm.ContentBlock {
	intact := make([]llm.ContentBlock, 0, len(calls))
	for _, tc := range calls {
		if _, err := helper.ParseToolArguments(tc.ToolArguments); err == nil {
			intact = append(intact, tc)
			continue
		}
		log.Printf("[reason %s] tool call %s truncated (stop_reason=%s) - not dispatched", w.ID(), tc.ToolCallID, stopReason)
		w.failToolCall(tc, "Output was truncated by the model's token limit (stop_reason="+stopReason+
			") before this call's arguments were complete. The call was not executed; retry with a smaller payload.")
	}
	return intact
}

func (w *BaseReasonWorker) handleToolCalls(ctx context.Context, toolCalls []llm.ContentBlock, traceID string) {
	busCalls := toolCalls

	// Every tool call — including the worker's own self-editing context ops —
	// is an ordinary tool: finishReasoning already inserted the matching
	// placeholder, and these calls are dispatched to their owning worker (this
	// worker for own capabilities) like any other. The tool-call id rides along
	// as RequestId so the handler's request.* echo pairs with it.

	// NOTE: tool placeholders are inserted in finishReasoning BEFORE the budget
	// check (so the inline soft-budget reminder never interleaves the assistant
	// tool_call with its result). handleToolCalls only dispatches; it does not
	// (re)apply placeholders here.

	// Resolve each call to its owning capability and dispatch it under that
	// capability's own event type to its owner — the cap's Source (this worker
	// for own tools, so they loop back to self; the declaring peer otherwise).
	// Each call is registered with the tracker before it is sent, so its result
	// always pairs back. Unknown tools (not discovered, e.g. hallucinated by the
	// LLM) are failed immediately instead of broadcast — broadcasting confuses
	// other workers that subscribe to those events.
	dispatched := 0
	maxRequestTimeoutSec := 0
	for _, tc := range busCalls {
		// A missing name is not a capability miss: there is nothing to resolve.
		// Fail it explicitly so the tool_result explains the actual problem
		// (and so the name used for that result is the same placeholder the
		// transcript stores).
		if strings.TrimSpace(tc.ToolName) == "" {
			log.Printf("[reason %s] tool call %s has no name - not dispatched", w.ID(), tc.ToolCallID)
			bad := tc
			bad.ToolName = helper.InvalidToolName
			w.failToolCall(bad, "Tool call has no name: tool not available - not dispatched.")
			continue
		}
		cap, ok := w.capabilityByToolName(tc.ToolName)
		if !ok {
			log.Printf("[reason %s] unavailable tool %s - not dispatched", w.ID(), tc.ToolName)
			w.failToolCall(tc, "Unknown tool '"+tc.ToolName+"': tool not available - not dispatched.")
			continue
		}
		// The worker's own "request" escape hatch: the model named a peer
		// capability (target + event + arguments) instead of the tool being in
		// the API list. Reuse the request call's own id as the forwarded
		// invocation's RequestId, so the peer's request.completed resolves the
		// model's request placeholder through the normal tracker — no extra tool
		// is ever added to the list (stable LLMToolDefs → cache-friendly).
		if isRequestCap(cap) {
			reqArgs, err := helper.ParseToolArguments(tc.ToolArguments)
			if err != nil {
				log.Printf("[reason %s] request call %s has invalid arguments - not dispatched: %v (raw=%s)",
					w.ID(), tc.ToolCallID, err, previewToolArgs(tc.ToolArguments))
				w.failToolCall(tc, "request: bad arguments: "+err.Error()+"\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments)+"\n"+requestToolShapeHint)
				continue
			}
			reqArgs, repairs := normalizeRequestArgs(reqArgs)
			if len(repairs) > 0 {
				log.Printf("[reason %s] request call %s normalized args: %s (raw=%s)",
					w.ID(), tc.ToolCallID, strings.Join(repairs, "; "), previewToolArgs(tc.ToolArguments))
			}
			target, _ := reqArgs["target"].(string)
			eventType, _ := reqArgs["event"].(string)
			// A generalized call is NOT gated on a local capability table: the
			// model learns (target, event, arguments) from the target's
			// worker.discover and sends the event straight out.
			// The one gate is the collaboration scope: a reason peer outside the
			// whitelist is not a valid target, however its id was learned.
			if target == "" || eventType == "" {
				log.Printf("[reason %s] request: missing target or event (call=%s raw=%s)",
					w.ID(), tc.ToolCallID, previewToolArgs(tc.ToolArguments))
				w.failToolCall(tc, "request needs a non-empty target and event.\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments)+"\n"+requestToolShapeHint)
				continue
			}
			if !w.MayAddress(target) {
				log.Printf("[reason %s] request to %s refused: outside collaboration scope", w.ID(), target)
				w.failToolCall(tc, "request: "+target+" is outside this worker's collaboration scope.")
				continue
			}
			args, payloadIssue, ok := requestPayload(reqArgs)
			if !ok {
				log.Printf("[reason %s] request call %s has invalid payload structure: %s (raw=%s)",
					w.ID(), tc.ToolCallID, payloadIssue, previewToolArgs(tc.ToolArguments))
				w.failToolCall(tc, "request: "+payloadIssue+".\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments)+"\n"+requestToolShapeHint)
				continue
			}
			timeoutSec, timeoutIssue, timeoutOK := requestTimeoutSeconds(reqArgs)
			if !timeoutOK {
				log.Printf("[reason %s] request call %s has invalid timeout: %s (raw=%s)",
					w.ID(), tc.ToolCallID, timeoutIssue, previewToolArgs(tc.ToolArguments))
				w.failToolCall(tc, "request: "+timeoutIssue+".\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments)+"\n"+requestToolShapeHint)
				continue
			}
			// Async (fire-and-forget): the model chose not to wait for this call.
			// Dispatch the invocation, but park it at once instead of tracking it
			// as Pending — so a late result is still matched and framed, and the
			// call pairs in the transcript immediately with a parked tool_result
			// whose reason is "async". It is deliberately NOT counted in
			// dispatched: with nothing to wait on, an async-only round schedules a
			// follow-up round and the model proceeds with other work.
			if async, _ := reqArgs["async"].(bool); async {
				w.requestTracker.AddEvent(target, eventType, []llm.ContentBlock{{
					Type: llm.ContentToolCall, ToolCallID: tc.ToolCallID, ToolName: tc.ToolName,
				}})
				w.requestTracker.Park(tc.ToolCallID, requesttracker.PreemptCauseAsync)
				w.transcript.Apply(transcript.ToolParkedPatch{
					CallID: tc.ToolCallID, Name: tc.ToolName, Cause: string(requesttracker.PreemptCauseAsync),
				})
				// The model chose not to wait, so this call contributes no Pending
				// work. Queue it as unhandled so an async-only round still gets a
				// follow-up (otherwise there would be nothing left to wake it).
				w.enqueue()
				// An async timeout must not arm the round timer: we are not waiting.
				w.invokeCapabilityWithAsync(context.Background(), event.EventType(eventType), target, args, tc.ToolCallID, traceID, true)
				continue
			}
			// Track the request call under its own id so the target's reply pairs
			// with the model's request placeholder; the id is ALSO the RequestId
			// we send, so no second placeholder is needed.
			w.requestTracker.AddEvent(target, eventType, []llm.ContentBlock{{
				Type: llm.ContentToolCall, ToolCallID: tc.ToolCallID, ToolName: tc.ToolName,
			}})
			// The timeout convention must not depend on whether the timer worker's
			// tools happen to be in the model's tool list: a request-routed
			// timeout arms the same round timer as a direct timeout tool call, so
			// a minimal tool surface does not silently lose per-round timeouts.
			if event.EventType(eventType) == timeoutTool {
				w.activeTimeout = timerTicket{id: tc.ToolCallID, provider: target}
			}
			if timeoutSec > maxRequestTimeoutSec {
				maxRequestTimeoutSec = timeoutSec
			}
			w.invokeCapability(context.Background(), event.EventType(eventType), target, args, tc.ToolCallID, traceID)
			dispatched++ // a request-routed call is dispatched too (never enters callsByTarget)
			continue
		}
		// The built-in run tool is request with target and event fixed:
		// the model passes the program worker's own run arguments and the reply
		// resolves this call through the normal tracker. The target is injected
		// by the assembly, so a program worker with a non-default id works.
		if isRunProgramCap(cap) {
			provider := w.programWorkerID
			if provider == "" {
				log.Printf("[reason %s] run: no program worker configured", w.ID())
				w.failToolCall(tc, "run: no program worker is configured.")
				continue
			}
			args, err := helper.ParseToolArguments(tc.ToolArguments)
			if err != nil {
				log.Printf("[reason %s] run call %s has invalid arguments - not dispatched: %v (raw=%s)",
					w.ID(), tc.ToolCallID, err, previewToolArgs(tc.ToolArguments))
				w.failToolCall(tc, "run: bad arguments: "+err.Error()+"\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments))
				continue
			}
			w.requestTracker.AddEvent(provider, string(programRunTool), []llm.ContentBlock{{
				Type: llm.ContentToolCall, ToolCallID: tc.ToolCallID, ToolName: tc.ToolName,
			}})
			w.invokeCapability(context.Background(), programRunTool, provider, args, tc.ToolCallID, traceID)
			dispatched++
			continue
		}
		argsMap, err := helper.ParseToolArguments(tc.ToolArguments)
		if err != nil {
			log.Printf("[reason %s] tool %s call %s has invalid arguments - not dispatched: %v (raw=%s)",
				w.ID(), tc.ToolName, tc.ToolCallID, err, previewToolArgs(tc.ToolArguments))
			w.failToolCall(tc, "Invalid arguments for tool '"+tc.ToolName+"': "+err.Error()+"\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments))
			continue
		}
		if missing := missingRequiredKeys(cap.Parameters, argsMap); len(missing) > 0 {
			w.failToolCall(tc, "Invalid arguments for tool '"+tc.ToolName+"': missing required argument(s) "+strings.Join(missing, ", ")+".\nRaw arguments: "+rawToolArgsForResult(tc.ToolArguments))
			continue
		}
		w.requestTracker.AddEvent(w.ID(), string(cap.Event), []llm.ContentBlock{tc})
		w.invokeCapability(context.Background(), cap.Event, w.ID(), argsMap, tc.ToolCallID, traceID)
		dispatched++
	}

	// The round is now waiting on at least one reply. Explicit request.timeout
	// values (seconds) are folded into one round timer using the longest duration;
	// otherwise keep the defensive watchdog when no timeout was armed by the model.
	if dispatched > 0 && maxRequestTimeoutSec > 0 {
		w.armRequestTimeout(traceID, maxRequestTimeoutSec)
	} else if dispatched > 0 && !w.activeTimeout.armed() {
		w.armRoundWatchdog(traceID)
	}

	// No explicit follow-up is scheduled here. A call that could not be routed
	// already wrote an error tool_result and queued it (failToolCall), and an
	// async call queued itself; so if nothing was dispatched the queue is
	// non-empty with Resolved() true and the gate opens. When something WAS
	// dispatched, Resolved() is false and the peer's result queues itself and
	// opens the next round — no in-flight call is parked.
	w.endRoundLocked(ctx, true, attemptSucceeded, false)
}
