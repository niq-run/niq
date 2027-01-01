package reason

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// finishInterruptedLocked closes a round that was canceled (abort or interrupt
// input) and publishes the interrupted lifecycle (reason.interrupted +
// reason.end). Expects w.mu to be held; endRoundLocked unlocks and evaluates
// the gate.
func (w *BaseReasonWorker) finishInterruptedLocked(ctx context.Context, traceID, cause, preserved string) {
	if cause == "" {
		cause = "unknown"
	}
	w.interruptReason = "" // consumed; don't let it leak into a later round
	log.Printf("[reason %s] reasoning interrupted (cause=%s, preserved=%d chars)", w.ID(), cause, len(preserved))
	evt := event.New(TypeReasonInterrupted, w.ID(), map[string]any{
		"reason":          cause,
		"preserved_chars": len(preserved),
		"preserved_text":  preserved,
	})
	evt.TraceID = traceID
	_ = w.Channel.Broadcast(context.Background(), evt)
	w.broadcastReasonEnd(traceID, StopReasonInterrupted, nil)
	w.endRoundLocked(ctx, true, attemptInterrupted, false)
}

// finishCanceledBeforeStart closes a round whose context was canceled before
// the request went out (abort/interrupt landed in the open window or while
// prepareReasoning held the lock): never send the request, and pair
// reason.start with the interrupted end so the lifecycle stays balanced.
func (w *BaseReasonWorker) finishCanceledBeforeStart(ctx context.Context, traceID string) {
	w.mu.Lock()
	w.cancelReason = nil
	w.broadcastReasonStart(traceID)
	w.finishInterruptedLocked(ctx, traceID, string(w.interruptReason), "")
}

// finishReasoning completes a successful reasoning: records the final
// message, publishes thinking blocks, and either dispatches tool calls or
// broadcasts the text response. Expects w.mu to be held; unlocks it and calls
// tryReason before returning.
func (w *BaseReasonWorker) finishReasoning(ctx context.Context, traceID string, finalMsg llm.Message, timing roundTiming) {
	log.Printf("[reason %s] LLM response: stop_reason=%s, content_blocks=%d",
		w.ID(), finalMsg.StopReason, len(finalMsg.Content))

	// The applied assistant message is the model's response verbatim (tool calls
	// included); handleToolCalls dispatches those calls as ordinary tools. There
	// is no "meta" variant anymore: every tool call, including self-editing
	// context ops, flows through the same placeholder + dispatch lifecycle.
	//
	// Stamp the producing model before the message enters the transcript, so the
	// stored history (and the event's meta) keep their provenance after a
	// provider switch. It is the CONFIGURED selection, not whatever model name
	// the provider echoes back.
	finalMsg.Model = w.activeModel()
	// Guarantee every tool call carries a stable id before it enters the
	// transcript. Some models omit the tool_call id; an empty id makes the
	// OpenAI-format pair (assistant tool_call + its tool_result) invalid, and
	// because the transcript is persisted such a message is unrecoverable —
	// every later LLM call 400s. Synthesizing here (not in the provider) keeps
	// the guarantee provider-agnostic and ensures the matching tool_result
	// reuses the same id via the tracker.
	w.ensureToolCallIDs(finalMsg)

	// Collect tool calls and thinking blocks from the response before repairing
	// the assistant message, so dispatch still sees exactly what the model
	// emitted. A malformed call must fail and explain itself in its tool_result,
	// not be executed with silently empty arguments. Collecting here (rather
	// than after the transcript write) also lets the tool placeholders be
	// inserted BEFORE the budget check below: this keeps the inline soft-budget
	// reminder (handleContextBudget's last transcript write of the round) from
	// ever landing between an assistant tool_call and its tool_result.
	var toolCalls []llm.ContentBlock
	var thinkingBlocks []llm.ContentBlock
	for _, block := range finalMsg.Content {
		switch block.Type {
		case llm.ContentToolCall:
			toolCalls = append(toolCalls, block)
		case llm.ContentThinking:
			thinkingBlocks = append(thinkingBlocks, block)
		}
	}

	// The assistant entry stores only a name and argument JSON that are safe to
	// replay. A missing name or malformed/non-object arguments would otherwise
	// make the persisted transcript unsendable: strict providers reject the
	// assistant tool_call with a 400, and every later round built from that
	// state 400s too.
	helper.NormalizeToolCalls(finalMsg)

	appliedMsg := finalMsg
	// Anchor the output to the request's snapshot: events that arrived while
	// the round was in flight were appended after that cursor, and the output
	// must come before them. nil means append (no anchor, or the transcript was
	// rewritten by a compaction since).
	insertAt := w.roundInsertAt()
	// Persist the round when it carries any content. An empty message is worse
	// than skipping it: json:"content,omitempty" drops the empty slice, it
	// restores as nil, and every later request built from this snapshot is
	// rejected upstream with a 400 (the worker is wedged until state is wiped).
	if len(appliedMsg.Content) > 0 {
		w.transcript.Apply(transcript.AssistantOutputPatch{Message: appliedMsg, Before: insertAt})
	}

	if len(toolCalls) > 0 {
		// The placeholders pair with the assistant message: insert them right
		// after it, still before anything that arrived mid-round.
		phAt := insertAt
		if phAt != nil && len(appliedMsg.Content) > 0 {
			n := *phAt + 1
			phAt = &n
		}
		w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: toolCalls, Before: phAt})
	}

	// Budget check: record the round's usage and act on thresholds
	// (soft: remind, hard: emit the context.compress convention event).
	// Expects w.mu held. Runs after the placeholders above, so its inline
	// soft reminder is always the round's final transcript write.
	//
	// The accounting is recorded first and unconditionally (even with no window
	// configured): it is what context.status reports, and it must count
	// tool-call rounds too, which never publish a reason.response.
	w.recordContextUsage(finalMsg)
	w.handleContextBudget(ctx, finalMsg)
	// Only visible thinking is published. A provider can return a thinking block
	// that carries only replay metadata (Responses ReasoningID/encrypted content,
	// Anthropic signature) with no readable text; the block must stay in the
	// transcript for the next request, but broadcasting it would render an empty
	// thinking card in the UI.
	visibleThinking := make([]llm.ContentBlock, 0, len(thinkingBlocks))
	for _, b := range thinkingBlocks {
		if strings.TrimSpace(b.Text) != "" {
			visibleThinking = append(visibleThinking, b)
		}
	}
	if len(visibleThinking) > 0 {
		log.Printf("[reason %s] publishing %d thinking block(s)", w.ID(), len(visibleThinking))
		w.broadcastThinking(visibleThinking, traceID, timing)
	} else if len(thinkingBlocks) > 0 {
		log.Printf("[reason %s] %d thinking block(s) carry only metadata (no visible text) - not published", w.ID(), len(thinkingBlocks))
	} else {
		log.Printf("[reason %s] no thinking blocks in response (content_blocks=%d)", w.ID(), len(finalMsg.Content))
	}

	// Publish the round's text (if any) as a durable reason.response before
	// dispatching tool calls in a MIXED round (text + tool call). The streamed
	// text_delta events are transient and never persisted, so such a round
	// would otherwise lose its leading text on replay. Every completed LLM call
	// is one reasoning round, so reason.end fires here too (the tool calls that
	// follow belong to later rounds, each of which starts its own reason.start).
	if len(toolCalls) > 0 {
		if hasTextBlock(finalMsg) {
			w.broadcastResponse(finalMsg, traceID, len(toolCalls), timing)
		}
		w.broadcastReasonEnd(traceID, StopReason(finalMsg.StopReason), &finalMsg)
		// A round cut off by the output-token limit has no trustworthy view of
		// the calls it meant to make: the arguments were streamed until the
		// budget ran out. Fail the ones that cannot be replayed with the real
		// cause — "invalid JSON" would send the model back with the same
		// oversized payload — and dispatch the calls that did finish.
		if isTruncatedStopReason(finalMsg.StopReason) {
			toolCalls = w.failTruncatedCalls(toolCalls, finalMsg.StopReason)
		}
		w.handleToolCalls(ctx, toolCalls, traceID)
		return
	}

	// Text-only response: publish content, then signal reasoning end.
	w.broadcastResponse(finalMsg, traceID, 0, timing)                         // reason.response — text content
	w.broadcastReasonEnd(traceID, StopReason(finalMsg.StopReason), &finalMsg) // reason.end — lifecycle signal + the round's usage

	// The gate is re-evaluated to catch overlapping events.
	w.endRoundLocked(ctx, true, attemptSucceeded, false)
}

// hasTextBlock reports whether a message carries any text content block.
// Mirrors broadcastResponse's content selection so the condition gates exactly
// what broadcastResponse would emit.
func hasTextBlock(msg llm.Message) bool {
	for _, b := range msg.Content {
		if b.Type == llm.ContentText && b.Text != "" {
			return true
		}
	}
	return false
}

// handleContextBudget updates the token ledger from a completed round's final
// message and acts on the context-window budget thresholds: reminder (soft) or
// the context.compress convention event (hard). It runs at the end of every
// reasoning round, so it lives next to its only caller, finishReasoning.
// Expects w.mu held.
//
// The mechanism only FIRES the convention event under hard pressure — it never
// edits the transcript and does no bookkeeping (it cannot observe the async
// handler); shrinking is the worker's own strategy. A token ledger records the
// latest round-trip usage (InputTokens + OutputTokens snapshot, never
// accumulated) from the response's Usage; against the model's ContextWindow it
// yields an occupancy ratio with two exits:
//
//	>= budget_soft -> guided: inject a reminder, the LLM decides to call
//	   the context_compress tool
//	>= budget_hard -> direct: emit the context.compress event and return;
//	   the worker shrinks the transcript asynchronously.
func (w *BaseReasonWorker) handleContextBudget(ctx context.Context, msg llm.Message) {
	if msg.Usage == nil || w.contextWindow <= 0 {
		return
	}
	usageTokens := msg.Usage.InputTokens + msg.Usage.OutputTokens

	// Record every produced usage together with the compaction generation of
	// the request that produced it. If a compaction was applied while this
	// request was in flight, this usage describes the pre-compaction prompt;
	// it is kept as a fact but must not drive soft/hard budget actions.
	w.lastUsageTokens = usageTokens
	w.lastUsageCompactionGen = w.roundCompactionGen
	_, gen := w.transcript.Mark()
	if w.roundCompactionGen != w.compactionGen || gen != w.roundGen {
		log.Printf("[reason %s] ignoring stale context usage %.0f%% (%d/%d tokens, compaction gen %d != %d) - transcript was rewritten during the round",
			w.ID(), float64(usageTokens)/float64(w.contextWindow)*100, usageTokens, w.contextWindow,
			w.roundCompactionGen, w.compactionGen)
		return
	}

	ratio := float64(w.lastUsageTokens) / float64(w.contextWindow)
	switch {
	case ratio >= w.budgetHard:
		// Direct exit: the mechanism emits the context.compress convention
		// event and returns. The worker responds by shrinking its transcript;
		// the mechanism performs no edit and does no bookkeeping here (it
		// cannot observe the async handler). Single audit path via the bus.
		if w.compaction != nil {
			// A flight is already summarizing older history; extra hard-budget
			// rounds must not queue duplicate context.compress events (which would
			// only append repeated "already running" notes). The completion note
			// wakes the worker to reassess the new transcript.
			log.Printf("[reason %s] context hard budget %.0f%% (%d/%d tokens) - compaction already running",
				w.ID(), ratio*100, w.lastUsageTokens, w.contextWindow)
			return
		}
		log.Printf("[reason %s] context hard budget %.0f%% (%d/%d tokens) - requesting compress",
			w.ID(), ratio*100, w.lastUsageTokens, w.contextWindow)
		w.budgetReminded = false
		w.invokeContextCompress(ctx, ReasonBudget)
	case ratio >= w.budgetSoft && !w.budgetReminded:
		// Guided exit: one reminder per crossing; the LLM decides. It is applied
		// as the LAST transcript write of the round: finishReasoning inserts the
		// tool placeholders BEFORE calling this, so for a tool-call round the
		// reminder lands after the assistant tool_call + its placeholder — never
		// between them — keeping the assistant↔tool pairing intact.
		w.budgetReminded = true
		log.Printf("[reason %s] context soft budget %.0f%% (%d/%d tokens) - reminding",
			w.ID(), ratio*100, w.lastUsageTokens, w.contextWindow)
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText,
				Text: fmt.Sprintf("[system] Context usage is at %d%% of the model window (%d/%d tokens), at or above the soft compaction threshold. "+
					"Recommended: compact older history before continuing by calling the context_compress tool. "+
					"To perform compression, call context_compress with {} (or {\"directive\":\"...\"} to specify what the summary must preserve). "+
					"A plain-text acknowledgement does not reduce context and will end the turn without compressing.",
					int(ratio*100), w.lastUsageTokens, w.contextWindow)}},
		}}})
		// Queue a round so the model has a chance to act on the reminder (a
		// text-only round would otherwise end right here with the reminder unseen).
		w.enqueue()
	case ratio < w.budgetSoft:
		w.budgetReminded = false
	}
}
