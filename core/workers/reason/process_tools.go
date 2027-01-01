package reason

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// handleToolProgress converts a request.progressed event into a user-visible
// stage update only when it belongs to an async (fire-and-forget) tracked call.
// Progress is non-terminal: the call stays parked and its final result still
// arrives through request.completed / ResolveLate. Sync pending calls and
// non-async parked calls ignore progress here (their display streaming is a
// separate concern). The progress payload is free-form text/message; no
// structured progress counters are required.
func (w *BaseReasonWorker) handleToolProgress(evt event.Event) {
	tr := w.requestTracker.LookupParkedAsync(evt.RequestId)
	if tr == nil {
		return
	}
	content := progressText(evt.Payload)
	if content == "" {
		return
	}
	detail := tr.Name
	if detail == "" {
		detail = "request"
	}
	if tr.Event != "" && tr.Event != detail {
		detail += " (" + tr.Event + ")"
	}
	if tr.TargetID != "" {
		detail += " on " + tr.TargetID
	}
	log.Printf("[reason %s] async progress %s from %s", w.ID(), tr.CallID, evt.WorkerId)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: fmt.Sprintf("[async task progress] %s, call %s is still running:\n%s", detail, tr.CallID, content)}},
	}}})
	w.enqueue()
}

// progressText extracts the free-form progress update from a progressed event:
// prefer text, then message, and fall back to the JSON payload so custom
// producers are not silently dropped.
func progressText(payload map[string]any) string {
	for _, key := range []string{"text", "message"} {
		if s, ok := payload[key].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	if len(payload) == 0 {
		return ""
	}
	b, err := json.Marshal(payload)
	if err != nil || string(b) == "{}" || string(b) == "null" {
		return ""
	}
	return string(b)
}

// handleToolResult processes a request.completed/failed/rejected event.
// Normal path: a Pending call resolves — replace its [pending] placeholder
// with the outcome. Late path: a Parked call matched — append a contextualized
// user message (a second tool_result for the same call_id would violate the
// pairing invariant). Untracked call_ids (e.g. synthetic cancel responses) are
// ignored.
func (w *BaseReasonWorker) handleToolResult(evt event.Event) {
	// Normal resolution of a Pending call. The result event no longer carries
	// the tool name (it is paired by request_id), so the name comes from the
	// matched tracked request.
	if tr := w.requestTracker.HandleResponse(evt); tr != nil {
		callID := evt.RequestId
		if callID != "" {
			content, isErr := resultOutcome(evt)
			w.transcript.Apply(transcript.ToolResultPatch{CallID: callID, Name: tr.Name, Content: content, IsErr: isErr, Duration: tr.Elapsed()})
		}
		// The result is model-unseen content: queue it. The gate opens once the
		// last Pending call settles (Resolved), so no explicit wake is needed.
		w.enqueue()
		if w.requestTracker.Resolved() {
			w.cancelTimeout()
		}
		return
	}

	// Late result for a Parked call.
	if parked := w.requestTracker.ResolveLate(evt); parked != nil {
		callID := evt.RequestId
		if callID != "" && parked.Name != "" {
			if content, _ := resultOutcome(evt); len(content) > 0 {
				w.transcript.Apply(transcript.LateResultPatch{
					CallID: callID, Name: parked.Name, Content: content, Cause: string(parked.ParkCause),
					Duration: parked.Elapsed(),
				})
			}
		}
		// A parked call resolved late — new information the model should
		// incorporate, so queue it. The case that surfaces this: an
		// append/interrupt session parked a tool, the prompt round answered
		// *without* its result (told the call was interrupted), and then the real
		// result landed; without a follow-up that stale "interrupted" answer is
		// never corrected.
		//
		// The queue only schedules; the gate decides when a round can start. That
		// matters because acting immediately while another tool is still awaited
		// would park it (prepareReasoning parks all Pending tools), and that
		// parked tool's own late result would queue again — a cascade.
		//
		// The original park cause is authoritative: an abort-parked call stays
		// quiet (the user asked to stop), while every other cause — including
		// restart — is handled. Content is still appended for the quiet case; it
		// is simply not what wakes the worker.
		if parked.ParkCause != requesttracker.PreemptCauseAbort {
			w.enqueue()
		}
	}
}

// recallToolCalls best-effort cancels in-flight tool calls by sending a
// request.cancel event to each call's target worker.
func (w *BaseReasonWorker) recallToolCalls(tcs []*requesttracker.TrackedRequest) {
	byTarget := make(map[string][]string)
	for _, rc := range tcs {
		if rc.TargetID != "" {
			byTarget[rc.TargetID] = append(byTarget[rc.TargetID], rc.CallID)
		}
	}

	for target, callIDs := range byTarget {
		for _, callID := range callIDs {
			evt := event.New(event.TypeRequestCancel, w.ID(), nil)
			evt.RequestId = callID
			evt.TraceID = w.currentTraceID
			_ = w.Channel.Send(context.Background(), evt, target)
		}
	}
}

// parkRequests parks all pending tool calls with the given cause and rewrites
// each one's transcript placeholder with the explanation. Returns the parked
// calls for callers that need to recall them (e.g., handleAbort).
func (w *BaseReasonWorker) parkRequests(cause requesttracker.PreemptCause) []*requesttracker.TrackedRequest {
	tcs := w.requestTracker.ParkAll(cause)
	for _, rc := range tcs {
		w.transcript.Apply(transcript.ToolParkedPatch{
			CallID: rc.CallID,
			Name:   rc.Name,
			Cause:  string(cause),
		})
	}
	return tcs
}

// parkPending is parkRequests plus the current round's timeout: once nothing is
// awaited, the round's timer is no longer needed. Restore does not use it —
// there is no round (and no timer) to cancel on a worker that has not started.
func (w *BaseReasonWorker) parkPending(cause requesttracker.PreemptCause) []*requesttracker.TrackedRequest {
	tcs := w.parkRequests(cause)
	w.cancelTimeout()
	return tcs
}

// isToolResultEvent reports whether the given event type is a tool
// lifecycle event consumed by the LLM worker.
func isToolResultEvent(typ event.EventType) bool {
	return typ == event.TypeRequestCompleted || typ == event.TypeRequestFailed ||
		typ == event.TypeRequestRejected || typ == event.TypeRequestCanceled
}

// resultOutcome extracts the outcome content blocks and error flag from a
// tool result event. Used by both the normal-resolution and late-result paths.
//
// A payload carrying a structured "content" array is decoded into content
// blocks via the shared transcript.PayloadToLlmContent decoder, so tools can
// return multi-modal results (e.g. an image as a ContentImage block), not just
// text.
//
// When the payload has no content array, the bus does not constrain a reply's
// payload shape — external workers answer in their own vocabulary — so the
// recognized summary fields ("result" / "error" / "reason") are a preference,
// not a requirement: when none is present, the FULL payload is serialized as
// the tool's result text instead of being dropped. This mirrors
// DefaultConverter's philosophy for input events: a recognized field reads
// cleanly, and anything else still reaches the LLM losslessly.
func resultOutcome(evt event.Event) ([]llm.ContentBlock, bool) {
	isErr := false
	switch evt.Type {
	case event.TypeRequestFailed, event.TypeRequestRejected, event.TypeRequestCanceled:
		isErr = true
	}

	// Structured multi-modal result takes precedence.
	if blocks, ok := transcript.PayloadToLlmContent(evt.Payload); ok {
		return blocks, isErr
	}

	var text string
	switch evt.Type {
	case event.TypeRequestCompleted:
		// A structured result (an object, an array, a number) is JSON text to the
		// model — the same thing a JSON-string reply used to carry, minus the
		// double encoding.
		text = event.ReplyText(evt.Payload)
	case event.TypeRequestFailed:
		if e, ok := evt.Payload["error"]; ok {
			text = "Tool call failed: " + fmt.Sprintf("%v", e)
		}
	case event.TypeRequestRejected:
		if r, ok := evt.Payload["reason"]; ok {
			text = "Tool call rejected: " + fmt.Sprintf("%v", r)
		}
	case event.TypeRequestCanceled:
		if _, ok := evt.Payload["result"]; ok {
			text = "Tool call canceled: " + event.ReplyText(evt.Payload)
		} else if e, ok := evt.Payload["error"]; ok {
			text = "Tool call canceled: " + fmt.Sprintf("%v", e)
		} else if st, ok := evt.Payload["status"].(string); ok && st != "" {
			text = "Tool call canceled: " + st
		} else {
			text = "Tool call canceled"
		}
	default:
		return nil, false
	}
	if text == "" && len(evt.Payload) > 0 {
		if b, err := json.Marshal(evt.Payload); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		return nil, isErr
	}
	return []llm.ContentBlock{{Type: llm.ContentText, Text: text}}, isErr
}
