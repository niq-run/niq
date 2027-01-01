package reason

import (
	"encoding/json"
	"fmt"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// handleInput processes an input event (worker.input — from a human UI, a peer
// reason worker, or a reminder timer). The input_mode field picks one of the
// three levels (see package comment):
//
//	"schedule"  — level 1: append the message and schedule a round, but only
//	             when the system is idle (no in-flight reasoning, no pending
//	             tool calls). Does not interrupt or park anything.
//	"append"   — level 2 (the DEFAULT stance, also used when input_mode is
//	             absent or unknown): append the message as a supplement to the
//	             ongoing thought and schedule a fresh round, parking pending
//	             tools when it starts, without interrupting an in-flight call
//	             (a gentle wake-up, like a reminder).
//	"interrupt" — level 3: cancel the in-flight reasoning call and schedule a
//	             fresh round; pending tools are parked when reason() starts
//	             (using the stored cause). Interrupting a mid-thought worker is
//	             opt-in — a machine message should carry this explicitly.
func (w *BaseReasonWorker) handleInput(evt event.Event) {
	w.captureTraceID(evt)
	// New input ends an abort's quiet period: a compaction that completes from
	// now on may wake the worker again.
	w.suppressWake = false

	msgs := w.convertEvent(evt)

	mode, _ := evt.Payload["input_mode"].(string)
	switch mode {
	case "schedule":
		w.scheduleInput(msgs)
	case "interrupt":
		w.interruptInput(msgs, requesttracker.PreemptCauseInput)
	default:
		// append is the default: absent or unrecognized input_mode — including
		// hiw's legacy "default" — is a gentle append, not an interrupt.
		w.appendInput(msgs, requesttracker.PreemptCauseInput)
	}
}

// scheduleInput appends messages and queues them as unhandled work, but does
// not mark them urgent: the gate waits until the system is idle (no in-flight
// reasoning, no pending tool calls). Does not interrupt or park anything.
// This is the least intrusive input mode (level 1).
func (w *BaseReasonWorker) scheduleInput(msgs []llm.Message) {
	w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	w.enqueue()
}

// appendInput appends messages, records the cause, and marks the round urgent.
// The message supplements the ongoing thought: an in-flight reasoning call is
// not interrupted, but pending tools are parked when the next round starts so
// it responds promptly. This is the moderate input mode (level 2).
func (w *BaseReasonWorker) appendInput(msgs []llm.Message, cause requesttracker.PreemptCause) {
	w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	w.enqueueUrgent()
	w.immediateReasoningCause = cause
}

// interruptInput cancels the in-flight reasoning call, records the cause, and
// marks the round urgent. The pending tools are parked when reason() starts.
// This is the strongest input mode (level 3) — it interrupts the current LLM
// call so the new input is handled immediately.
func (w *BaseReasonWorker) interruptInput(msgs []llm.Message, cause requesttracker.PreemptCause) {
	w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	w.enqueueUrgent()
	w.interruptReason = cause
	if w.cancelReason != nil {
		w.cancelReason()
		w.cancelReason = nil
	}
	w.immediateReasoningCause = cause
}

// captureTraceID propagates the trace_id from an incoming event into the
// worker's current trace, so all events published during the reasoning round
// it triggers share the same trace. Events without a trace_id leave it unchanged.
func (w *BaseReasonWorker) captureTraceID(evt event.Event) {
	if evt.TraceID != "" {
		w.currentTraceID = evt.TraceID
	}
}

// convertEvent routes an event through the registered EventConverters.
// Matching uses the subscription's full semantics (type + optional source).
func (w *BaseReasonWorker) convertEvent(evt event.Event) []llm.Message {
	for _, h := range w.eventConverters {
		if helper.EventPatternMatches(h.Pattern, evt) {
			return h.Converter(evt)
		}
	}
	// worker.input understands the structured content payload (image base64 /
	// uploaded file paths) before falling back to the plain-text default.
	if evt.Type == event.TypeWorkerInput {
		return ConvertInputEvent(evt)
	}
	return DefaultConverter(evt)
}

// DefaultConverter formats an event as a plain-text user message.
// Convention: if the payload contains a "text" field, it is used as the
// primary content (first line), followed by the event metadata and full
// payload JSON. This lets event producers provide a human-readable summary
// while preserving the full structured data for the LLM.
func DefaultConverter(evt event.Event) []llm.Message {
	payloadStr := "{}"
	if evt.Payload != nil {
		if b, err := json.Marshal(evt.Payload); err == nil {
			payloadStr = string(b)
		}
	}

	text, _ := evt.Payload["text"].(string)
	if text != "" {
		return []llm.Message{{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{{
				Type: llm.ContentText,
				Text: fmt.Sprintf("%s\n\n[Event: %s from %s]", text, evt.Type, evt.WorkerId),
			}},
		}}
	}

	return []llm.Message{{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{
			Type: llm.ContentText,
			Text: fmt.Sprintf("[Event: %s from %s]\n%s", evt.Type, evt.WorkerId, payloadStr),
		}},
	}}
}

// ConvertInputEvent turns a worker.input event into user messages. A payload
// payload carrying a structured "content" array is decoded into content blocks via the
// shared transcript.PayloadToLlmContent decoder; otherwise the event falls back
// to the plain-text DefaultConverter shape.
func ConvertInputEvent(evt event.Event) []llm.Message {
	if blocks, ok := transcript.PayloadToLlmContent(evt.Payload); ok {
		blocks = append(blocks, eventFooter(evt))
		return []llm.Message{{Role: llm.RoleUser, Content: blocks}}
	}
	return DefaultConverter(evt)
}

// eventFooter is the metadata footer appended to a converted input message.
func eventFooter(evt event.Event) llm.ContentBlock {
	return llm.ContentBlock{Type: llm.ContentText,
		Text: fmt.Sprintf("[Event: %s from %s]", evt.Type, evt.WorkerId)}
}
