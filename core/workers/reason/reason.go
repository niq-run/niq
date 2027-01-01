// Reasoning event protocol helpers.
//
// Broadcasts, response payload shaping, and stop-reason vocabulary shared by
// the process branches and executors.
package reason

import (
	"context"
	"fmt"
	"log"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
)

func (w *BaseReasonWorker) broadcastResponse(msg llm.Message, traceID string, toolCalls int, timing roundTiming) {
	var texts []any
	for _, block := range msg.Content {
		if block.Type == llm.ContentText {
			texts = append(texts, block.Text)
		}
	}
	payload := map[string]any{
		"content":     texts,
		"stop_reason": msg.StopReason,
	}
	// meta is always present on a response so consumers can rely on its keys: it
	// carries this round's observability numbers. niq attaches no turn semantics
	// here — tool_calls == 0 is literally "this round dispatched no tool calls",
	// which the app layer may read as a terminal round if it wants to.
	//
	// duration_ms is the request's wall clock (issue → final message) and
	// ttft_ms its time-to-first-token; usage rides along when the provider
	// reported token accounting.
	meta := map[string]any{
		"duration_ms": timing.Duration.Milliseconds(),
		"tool_calls":  toolCalls,
	}
	if timing.TTFT > 0 {
		meta["ttft_ms"] = timing.TTFT.Milliseconds()
	}
	if u := usageMeta(msg, w.contextWindow, w.roundBreakdown); u != nil {
		meta["usage"] = u
	}
	payload["meta"] = meta
	evt := event.New(TypeReasonResponse, w.ID(), payload)
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
	log.Printf("[reason %s] published reason.response, text_count=%d", w.ID(), len(texts))
}

// usageMeta renders a completed message's context usage into the reason.response
// event payload meta shape. contextWindow is the resolved model context window
// (0 = unknown/disabled) and is carried so the UI can compute an occupancy
// percentage. breakdown is the round's estimated prompt composition, rescaled
// to the reported token counts so the UI's parts add up to the headline.
// Returns nil when the message carries no usage (so the meta field is omitted
// rather than emitted empty).
func usageMeta(msg llm.Message, contextWindow int, breakdown []contextSection) map[string]any {
	if msg.Usage == nil {
		return nil
	}
	u := msg.Usage
	meta := map[string]any{
		"input_tokens":  u.InputTokens,
		"output_tokens": u.OutputTokens,
		"total_tokens":  u.TotalTokens,
	}
	// The model that produced the round. It rides with the rest of the round's
	// accounting, so a reason.response is self-describing about which model it
	// came from (and survives a later provider switch).
	if msg.Model != "" {
		meta["model"] = msg.Model
	}
	if contextWindow > 0 {
		meta["context_window"] = contextWindow
	}
	if u.CacheReadTokens != nil {
		meta["cache_read_tokens"] = *u.CacheReadTokens
		// Hit rate: how much of the prompt was served from the prefix cache.
		// Adapters normalize InputTokens to the total prompt (cache read +
		// cache write + uncached), so this ratio is comparable across providers.
		if pct, ok := cacheHitPercent(u.CacheReadTokens, u.InputTokens); ok {
			meta["cache_hit_percent"] = pct
		}
	}
	if u.CacheCreationTokens != nil {
		meta["cache_creation_tokens"] = *u.CacheCreationTokens
	}
	// The round's prompt and generated halves: the parts are rescaled to them so
	// they add up to the headline. Shared with context.status, so the event and
	// the response never disagree.
	prompt, completion := promptAndCompletion(u)
	if b := scaleBreakdown(breakdown, prompt, completion); len(b) > 0 {
		meta["breakdown"] = b
	}
	return meta
}

// This worker's own event types — its lifecycle and streaming broadcasts, plus
// the "generated" self tools it answers to:
//
//	message — fire-and-forget worker.input to a peer (no result, no tracker);
//	request — forward a peer capability call and await its request.completed
//	          via the normal tracker (the peer's reply resolves this call's id).
//
// (The timer/convention contract lives in capability.go.)
const (
	TypeReasonStart           event.EventType = "reason.start"
	TypeReasonEnd             event.EventType = "reason.end"
	TypeReasonResponse        event.EventType = "reason.response"
	TypeReasonThinking        event.EventType = "reason.thinking"
	TypeReasonThinkingDelta   event.EventType = "reason.thinking_delta"
	TypeReasonTextDelta       event.EventType = "reason.text_delta"
	TypeReasonInterrupted     event.EventType = "reason.interrupted"
	TypeReasonInvalidToolCall event.EventType = "reason.invalid_tool_call"

	TypeMessage event.EventType = "message"
	TypeRequest event.EventType = "request"
	// TypeRunProgram is the program worker's own run event, seen from the caller's
	// side. The default reason composition does NOT register it as a tool — the
	// model reaches it through request (target = the program worker, event = run).
	// handleToolCalls still supports it as an opt-in convenience (isRunProgramCap):
	// a composition that registers it fills in the target and event, so the model
	// passes the script's own arguments and nothing else.
	//
	// Its wire name is deliberately the program worker's own "run": the opt-in
	// tool IS that event, pre-addressed. The two are told apart by the owner — a
	// caller-side capability named run is the tool, program's run is a peer tool
	// (program__run) — never by the name.
	TypeRunProgram event.EventType = "run"
)

// programRunTool is the event the program worker serves for script execution;
// TypeRunProgram forwards to it. Same name as the tool because it is the same
// event, seen from the caller's side.
const programRunTool event.EventType = "run"

func (w *BaseReasonWorker) broadcastReasonStart(traceID string) {
	evt := event.New(TypeReasonStart, w.ID(), map[string]any{
		"worker_id": w.ID(),
	})
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
}

// StopReason values for broadcastReasonEnd.
// LLM provider stop reasons ("stop", "length", "tool_calls", etc.) are passed through as-is.
type StopReason string

const (
	StopReasonInterrupted StopReason = "interrupted"  // reasoning interrupted mid-stream
	StopReasonError       StopReason = "error"        // LLM call failed
	StopReasonAborted     StopReason = "aborted"      // abort received, no reasoning was in flight
	StopReasonRateLimited StopReason = "rate_limited" // 429: round paused for reminder-based backoff
	// StopReasonCompacting: the round was attempted but yielded to a running
	// context compaction (pre-flight refusal, or a provider context overflow).
	// The compaction's completion schedules the retry, so this is a pause, not
	// a failure.
	StopReasonCompacting StopReason = "compacting"
)

// broadcastReasonEnd closes a round. msg is the completed round when there was
// one: its usage rides along so a consumer can attribute the round's cost — the
// tool calls it dispatched come right after this event on the same trace, which
// is how the UI hangs the accounting on those tool cards without putting a
// "meta" key into the tool arguments themselves.
func (w *BaseReasonWorker) broadcastReasonEnd(traceID string, stopReason StopReason, msg *llm.Message) {
	w.broadcastReasonEndMeta(traceID, stopReason, msg, nil)
}

// broadcastReasonEndMeta is broadcastReasonEnd with extra meta keys merged in
// (used by the failure path to carry retryable so a lifecycle-only consumer
// knows whether the round can be retried).
func (w *BaseReasonWorker) broadcastReasonEndMeta(traceID string, stopReason StopReason, msg *llm.Message, extra map[string]any) {
	payload := map[string]any{
		"worker_id":   w.ID(),
		"stop_reason": string(stopReason),
	}
	meta := map[string]any{}
	if msg != nil {
		// Same shape as reason.response's meta, so consumers share one parser.
		if u := usageMeta(*msg, w.contextWindow, w.roundBreakdown); u != nil {
			meta["usage"] = u
		}
	}
	for k, v := range extra {
		meta[k] = v
	}
	if len(meta) > 0 {
		payload["meta"] = meta
	}
	evt := event.New(TypeReasonEnd, w.ID(), payload)
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
}

func (w *BaseReasonWorker) broadcastThinking(blocks []llm.ContentBlock, traceID string, timing roundTiming) {
	log.Printf("[reason %s] publishing thinking: %d blocks, total %d chars", w.ID(), len(blocks), len(blocks[0].Text))
	var texts []any
	for _, b := range blocks {
		texts = append(texts, b.Text)
	}
	payload := map[string]any{
		"content": texts,
	}
	// The thinking block's own wall clock: the span to the last thinking delta.
	// A provider that delivered thinking only in the final message (not streamed)
	// leaves it at 0; fall back to the whole round so the UI still shows a time.
	d := timing.Thinking
	if d <= 0 {
		d = timing.Duration
	}
	if d > 0 {
		payload["meta"] = map[string]any{"duration_ms": d.Milliseconds()}
	}
	evt := event.New(TypeReasonThinking, w.ID(), payload)
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
}

func (w *BaseReasonWorker) broadcastThinkingDelta(text, traceID string) {
	evt := event.New(TypeReasonThinkingDelta, w.ID(), map[string]any{
		"delta": text,
	})
	evt.TraceID = traceID
	evt.Transient = true // live-streaming only, not durable history
	_ = w.Channel.Broadcast(context.Background(), evt)
}

func (w *BaseReasonWorker) broadcastTextDelta(text, traceID string) {
	evt := event.New(TypeReasonTextDelta, w.ID(), map[string]any{
		"delta": text,
	})
	evt.TraceID = traceID
	evt.Transient = true // live-streaming only, not durable history
	_ = w.Channel.Broadcast(context.Background(), evt)
}

// broadcastErrorAndEnd is the single terminal-failure exit: it records the
// lastAttempt fact (with the error's retryable classification), broadcasts the
// error response (carrying meta.retryable for clients) and ends the round
// without writing the transcript. Expects w.mu to be held; unlocks it and
// calls tryReason before returning.
func (w *BaseReasonWorker) broadcastErrorAndEnd(ctx context.Context, traceID string, err error, retryable bool) {
	log.Printf("[reason %s] LLM error (retryable=%v): %v", w.ID(), retryable, err)
	errEvt := event.New(TypeReasonResponse, w.ID(), map[string]any{
		"content":     []any{fmt.Sprintf("Error: %v", err)},
		"stop_reason": "error",
		"meta":        map[string]any{"retryable": retryable},
	})
	errEvt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), errEvt)
	w.broadcastReasonEndMeta(traceID, StopReasonError, nil, map[string]any{"retryable": retryable})
	w.endRoundLocked(ctx, true, attemptFailed, retryable)
}
