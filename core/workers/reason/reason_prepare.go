package reason

import (
	"context"
	"fmt"
	"log"

	llm "github.com/niq-run/niq/core/itfs/llm"
	reasonctx "github.com/niq-run/niq/core/workers/reason/context"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

const (
	preflightOutputReserve = reasonctx.PreflightOutputReserve
	preflightMinOutput     = reasonctx.PreflightMinOutput
)

// prepareReasoning snapshots the reasoning state under lock and builds the
// completion request: parks leftover tools, captures the trace and current
// messages, and assembles the request with the current tool set. Returns
// after releasing the lock.
func (w *BaseReasonWorker) prepareReasoning() (traceID string, req *llm.CompletionRequest) {
	w.mu.Lock()

	// Park any pending tools from the previous reasoning before taking the
	// snapshot, so the LLM sees the parked context. The cause is taken from
	// immediateReasoningCause if set; otherwise it is the NEUTRAL superseded
	// cause — never Input, which would falsely tell the model the user typed.
	cause := w.immediateReasoningCause
	if cause == "" {
		cause = requesttracker.PreemptCauseSuperseded
	}
	w.immediateReasoningCause = ""
	w.parkPending(cause)

	// Program ledger settlement. Applied is the only input of the system prompt,
	// so it may only change at a moment whose cache cost is already being paid:
	// before the first request this worker ever sends (nothing is cached), or
	// after a reset boundary (a compaction committed — ApplyProgramsAtNextRound).
	// Folding here, inside the same critical section that builds the request, is
	// what keeps "new transcript with the old prompt" from ever being sent.
	if !w.promptSent || w.programs.ApplyPending {
		if ops := w.programs.Apply(); len(ops) > 0 {
			log.Printf("[reason %s] applied %d program change(s) to the system prompt", w.ID(), len(ops))
		}
	}
	w.promptSent = true

	traceID = w.currentTraceID
	tools := w.LLMToolDefs()
	// Snapshot the exact view this request is built from. The cursor anchors
	// the round's output: when it finishes, the output is placed here, before
	// any events that arrived while the request was in flight. That keeps the
	// transcript from implying the output was based on content the model never
	// saw.
	msgs, cursor, gen := w.transcript.Snapshot()
	w.roundCursor = cursor
	w.roundGen = gen
	w.roundCompactionGen = w.compactionGen
	w.roundAnchor = true
	// The request now carries every queued update: this is the consumption
	// point. The lock is held throughout, so anything arriving after the render
	// is queued for the next gate evaluation rather than being lost.
	w.clearUnhandled()
	// Send-time structural repair: check the snapshot against the transcript
	// contract and fix it copy-on-write before it reaches a provider — legacy /
	// restored state, duplicate call ids, dangling calls, empty messages. The
	// live transcript is not mutated here; Restore/FoldHead repair it in
	// place, and new output is already normalized at ingress.
	msgs, report := transcript.PrepareRequestMessages(msgs)
	if !report.Clean() {
		log.Printf("[reason %s] transcript repair before send (trace=%s): %s", w.ID(), traceID, report.Summary())
	}
	if !w.modelSupportsImages() {
		// A text-only model cannot ingest image content blocks; downgrade them to
		// a textual hint before handing the messages to the provider (the
		// transcript itself is untouched — this is a send-time copy).
		msgs = sanitizeImages(msgs)
	}
	c := &llm.Context{
		SystemPrompt:    w.buildInstruction(),
		Messages:        msgs,
		Tools:           tools,
		ReasoningEffort: w.effectiveReasoningEffort(),
	}
	// Ask for the model's declared output cap. Without it every round falls
	// back to the adapter's own default (Anthropic hardcodes 4096), which
	// silently truncates models that can write far more. The cap belongs to
	// the selected model, so a switch re-derives it (resolveMaxOutput).
	if w.maxOutput > 0 {
		maxTokens := w.maxOutput
		c.MaxTokens = &maxTokens
	}
	req = &llm.CompletionRequest{Context: c, Meta: w.requestMeta(traceID, "reason")}
	if len(tools) > 0 {
		req.ToolChoice = llm.ToolChoiceAuto
	}
	// Size the prompt's parts while the exact request is in hand: this is the
	// only moment the transcript state, tool list and program set all match the
	// bytes about to be sent.
	w.roundBreakdown = w.contextBreakdown(c)

	// Pre-flight hard-budget check: the last round's actual provider usage may
	// already be over the hard line even when the local prompt estimate still
	// looks sendable (tokenizer/estimator drift). Do not send another request at
	// that occupancy; yield the round to compaction, which wakes the worker on
	// the shrunk transcript. This runs before the window-fit check below.
	if w.contextWindow > 0 && w.lastUsageTokens > 0 && w.lastUsageCompactionGen == w.compactionGen {
		if ratio := float64(w.lastUsageTokens) / float64(w.contextWindow); ratio >= w.budgetHard {
			w.budgetReminded = false
			running := w.compaction != nil
			if running {
				log.Printf("[reason %s] pre-flight hard budget %.0f%% (%d/%d tokens) - waiting for running compaction before sending",
					w.ID(), ratio*100, w.lastUsageTokens, w.contextWindow)
			} else {
				log.Printf("[reason %s] pre-flight hard budget %.0f%% (%d/%d tokens) - requesting compress before sending",
					w.ID(), ratio*100, w.lastUsageTokens, w.contextWindow)
			}
			w.endRoundLocked(context.Background(), false, attemptCompacting, false)
			if !running {
				w.invokeContextCompress(context.Background(), ReasonPreflight)
			}
			w.broadcastReasonStart(traceID)
			w.broadcastReasonEnd(traceID, StopReasonCompacting, nil)
			return traceID, nil
		}
	}

	// Pre-flight window check. handleContextBudget runs only AFTER a round and
	// against that round's reported usage, so it cannot protect the first
	// request after a switch to a smaller model: the ledger still describes the
	// old model. The request built above is measured against the window now in
	// force, and when it cannot fit we shrink BEFORE the call instead of letting
	// the provider reject it with ErrorContextLength.
	//
	// A prompt that fits but leaves less than the preferred output reserve is
	// not a failure: the reserve is a preference, so the cap is clamped to what
	// the window still has room for and the round goes ahead.
	prompt := sumPromptTokens(w.roundBreakdown)
	over, shrinkable, outputCap := w.contextPreflightLocked(prompt)
	if outputCap > 0 {
		c.MaxTokens = &outputCap
	}
	if over {
		w.budgetReminded = false
		if shrinkable {
			w.endRoundLocked(context.Background(), false, attemptCompacting, false)
			log.Printf("[reason %s] pre-flight context ~%d tokens (+output) exceeds the %d-token model window - requesting compress before sending",
				w.ID(), prompt, w.contextWindow)
			w.invokeContextCompress(context.Background(), ReasonPreflight)
			// This round was attempted but never sent: it yields to the
			// compaction, which wakes the worker when it finishes. Pair the
			// lifecycle events so the pause is visible instead of the round
			// vanishing.
			w.broadcastReasonStart(traceID)
			w.broadcastReasonEnd(traceID, StopReasonCompacting, nil)
			return traceID, nil
		}
		// The transcript is already at (or below) the tail budget: compacting
		// would fold nothing, so the request would fail again on the next round.
		// Say why once, with the numbers, instead of looping or shipping a
		// request that cannot fit.
		w.broadcastReasonStart(traceID)
		w.broadcastErrorAndEnd(context.Background(), traceID, fmt.Errorf(
			"request is ~%d tokens (plus output reserve) but the selected model's window is %d; "+
				"the transcript cannot be shrunk further, so switch to a model with a larger context window",
			prompt, w.contextWindow), false)
		return traceID, nil
	}
	w.mu.Unlock()

	return traceID, req
}

// sumPromptTokens totals a round breakdown into the estimated prompt size.
func sumPromptTokens(sections []contextSection) int {
	total := 0
	for _, s := range sections {
		total += s.Tokens
	}
	return total
}

// contextPreflightLocked judges a request of promptTokens against the selected
// model's window. It returns whether the request cannot go out as-is, whether
// compressing the transcript could still make it fit, and -- when the prompt
// fits but the preferred output reserve does not -- the output cap to clamp to.
//
// over is judged by the hard budget line (the same 0.97 used for round usage),
// which also absorbs the estimator's error. Only the prompt is a hard
// requirement: the output cap is adjustable, so a prompt that fits is never
// refused over the reserve, it is clamped. shrinkable is false when even a
// perfectly compacted transcript (tailTokens, the compressor's retained tail)
// plus the non-transcript parts and a minimal output would still exceed the
// line -- compacting then is a no-op that only loops. Caller holds w.mu.
func (w *BaseReasonWorker) contextPreflightLocked(promptTokens int) (over, shrinkable bool, outputCap int) {
	return reasonctx.Preflight(promptTokens, w.transcript.EstimatedTokens(), w.contextWindow, w.maxOutput, w.budgetHard, w.tailTokens)
}

func (w *BaseReasonWorker) contextBreakdown(c *llm.Context) []contextSection {
	return reasonctx.Breakdown(c, reasonctx.Options{
		WorkerID:        w.ID(),
		Programs:        w.programs.Applied,
		IsOwnTool:       func(name string) bool { _, ok := w.capabilityByToolName(name); return ok },
		PreloadMarker:   preloadMarker,
		RequestToolName: string(TypeRequest),
	})
}

// modelSupportsImages reports whether the currently selected provider/model is
// expected to accept image content blocks. It is the runtime gate that decides
// whether image blocks are sanitized before a round is sent.
//
// Known modalities come from the provider sources' per-model InputTypes (the
// source of truth mirrors resolveContextWindow). When the selected model
// reports no modalities (an empty or unknown list), it defaults to true: better
// to send the image and let a capable model see it than to silently drop it,
// and a provider error on a genuinely text-only model is caught by normal error
// handling. Only an explicit modality list that excludes image turns the gate off.
func (w *BaseReasonWorker) modelSupportsImages() bool {
	if w.providers == nil {
		return true
	}
	model := w.providerModel
	for _, info := range w.providers.List() {
		if info.Name != w.providerName {
			continue
		}
		if model == "" {
			model = info.Default
		}
		for _, m := range info.ModelDetails {
			if m.ID != model {
				continue
			}
			if len(m.InputTypes) == 0 {
				return true // unknown -> assume image-capable
			}
			for _, in := range m.InputTypes {
				if isImageInputType(in) {
					return true
				}
			}
			return false
		}
	}
	return true
}

// isImageInputType reports whether a modality token describes image input.
func isImageInputType(t string) bool {
	switch t {
	case "image", "image_input", "image_url", "vision", "multimodal":
		return true
	}
	return false
}

// sanitizeImages returns a copy of messages with every image content block
// replaced by a textual hint, so a text-only model still learns what was
// attempted without receiving bytes it cannot consume. Text / thinking / tool
// blocks pass through unchanged. It never mutates the input slice.
func sanitizeImages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		needCopy := false
		for _, b := range m.Content {
			if b.Type == llm.ContentImage {
				needCopy = true
				break
			}
		}
		if !needCopy {
			out = append(out, m)
			continue
		}
		newContent := make([]llm.ContentBlock, len(m.Content))
		for i, b := range m.Content {
			if b.Type == llm.ContentImage {
				newContent[i] = llm.ContentBlock{Type: llm.ContentText,
					Text: "[image omitted: the active model does not support image inputs]"}
				continue
			}
			newContent[i] = b
		}
		m.Content = newContent
		out = append(out, m)
	}
	return out
}

// renderTranscriptLocked returns the current transcript for a caller that is
// NOT holding w.mu. It takes the lock itself: Render() is only safe under the
// mutex (transcripts are passive; the caller serializes access), so callers
// outside the lock must go through this wrapper rather than Render() directly.
func (w *BaseReasonWorker) renderTranscriptLocked() []llm.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.transcript.Render()
}
