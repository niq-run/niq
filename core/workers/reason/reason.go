// LLM reasoning round.
//
// reason: one-shot LLM call → text response or tool calls with placeholders
package reason

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// reason runs one reasoning round. It is spawned by tryReason (the only
// caller) on its own goroutine.
//
// The three context arguments have distinct jobs:
//
//   - ctx is the WAKE/FINALIZE context: passed in from tryReason's caller (the
//     watch loop's run context, an endRoundLocked re-entry, or the compaction
//     wake). It is handed to endRoundLocked / tryReason at the round's exit so
//     the next gate evaluation lives under the same run context, and to
//     handlers that broadcast / schedule outside the round's cancellation.
//   - reasonCtx is the ROUND context: derived in tryReason at open and stored
//     as cancelReason before this goroutine starts. It parents the LLM call
//     and the stream (abort/interrupt cancel it), so a cancellation at any
//     point — including before prepareReasoning — stops the request.
//   - cancel is reasonCtx's CancelFunc (installed in tryReason and cleared from
//     cancelReason by the exit paths); deferred here to release the context
//     once the round has fully unwound (calling it twice is harmless).
func (w *BaseReasonWorker) reason(ctx context.Context, reasonCtx context.Context, cancel context.CancelFunc) {
	defer cancel()
	// The round owns its cancelable context from the moment it opens
	// (tryReason installs cancelReason before spawning this goroutine). An
	// abort/interrupt that lands in this window cancels reasonCtx before the
	// request is built: never send it — close the round as interrupted.
	if reasonCtx.Err() != nil {
		w.mu.Lock()
		traceID := w.currentTraceID
		w.mu.Unlock()
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}

	// Phase 1: Setup (lock). Park leftover tools, snapshot state, build request.
	// A nil request means prepareReasoning handled a context-window overflow
	// before sending (it requested compression or ended the round with a clear
	// error); there is nothing to stream.
	traceID, req := w.prepareReasoning()
	if req == nil {
		return
	}
	// An abort may have landed while prepareReasoning held the lock (so the
	// handler waited), canceling reasonCtx before we got here. Do not send.
	if reasonCtx.Err() != nil {
		w.finishCanceledBeforeStart(ctx, traceID)
		return
	}

	// Phase 2: Streaming LLM call.
	w.broadcastReasonStart(traceID)

	// Wall-clock timing of the LLM request, measured from just before the call
	// is issued to the moment the final message lands. It rides on the round's
	// reason.response meta so consumers can render latency and TTFT.
	start := time.Now()
	stream, err := w.openStream(reasonCtx, req, traceID)
	if err != nil {
		w.handleStreamStartError(ctx, reasonCtx, traceID, err)
		return
	}

	outcome := w.consumeStream(reasonCtx, stream, traceID, start)

	// Phase 3: State update (lock).
	w.mu.Lock()
	w.cancelReason = nil

	if outcome.interrupted {
		w.finishInterrupted(ctx, traceID, outcome)
		return
	}
	if outcome.streamErr != nil {
		// A stream error is retryable only when no content was streamed yet
		// (ttft == 0): once deltas went out, the UI already showed partial
		// text that a re-run would duplicate, and the transcript does not
		// retain that partial.
		retryable := outcome.ttft == 0 && retryableFailure(outcome.streamErr)
		w.broadcastErrorAndEnd(ctx, traceID, outcome.streamErr, retryable)
		return
	}

	finalMsg, err := w.finalMessage(stream)
	if err != nil {
		w.broadcastErrorAndEnd(ctx, traceID, err, retryableFailure(err))
		return
	}
	w.finishReasoning(ctx, traceID, finalMsg, roundTiming{
		duration: time.Since(start),
		ttft:     outcome.ttft,
		thinking: outcome.thinking,
	})
}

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
	if !w.toolSchemaLogged {
		w.toolSchemaLogged = true
		logRequestToolSchema(w, tools)
	}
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

// preflightOutputReserve stands in for the adapter's default output cap when
// the model declares none (Anthropic falls back to 4096). The window must hold
// the prompt AND the reply, so a pre-flight check that ignored the reply would
// still let a near-full request overflow.
const preflightOutputReserve = 4096

// preflightMinOutput is the smallest clamped output cap worth sending. Below it
// the window has no room for a usable reply, so the round is treated as not
// fitting (compress or report) instead of shipping a request that can barely
// answer.
const preflightMinOutput = 512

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
	if w.contextWindow <= 0 {
		return false, false, 0
	}
	reserve := w.maxOutput
	if reserve <= 0 {
		reserve = preflightOutputReserve
	}
	limit := int(float64(w.contextWindow) * w.budgetHard)
	if promptTokens+reserve <= limit {
		return false, false, 0
	}
	transcriptTokens := w.transcript.EstimatedTokens()
	nonTranscript := promptTokens - transcriptTokens
	if nonTranscript < 0 {
		nonTranscript = 0
	}
	if promptTokens < limit && limit-promptTokens >= preflightMinOutput {
		return false, false, limit - promptTokens
	}
	if nonTranscript+w.tailTokens+preflightMinOutput > limit {
		return true, false, 0
	}
	return true, transcriptTokens > w.tailTokens, 0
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

// openStream starts the LLM stream, retrying on transient errors. Error
// policy (what to retry, and what recovery to schedule for a terminal error)
// lives in llmerror.go.
func (w *BaseReasonWorker) openStream(reasonCtx context.Context, req *llm.CompletionRequest, traceID string) (*llm.EventStream, error) {
	var stream *llm.EventStream
	err := retry(reasonCtx, 5, func() (bool, error) {
		client, buildErr := w.newClient()
		if buildErr != nil {
			return w.decideLLMError(reasonCtx, traceID, buildErr)
		}
		s, callErr := client.CompleteStream(reasonCtx, req)
		if callErr == nil {
			stream = s
			w.resetRateLimitBackoff()
			return false, nil
		}
		return w.decideLLMError(reasonCtx, traceID, callErr)
	})
	return stream, err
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

// retry executes fn up to maxRetries times with exponential backoff.
// fn returns (shouldRetry, error). If shouldRetry is true and error is
// non-nil, retries after backoff. Otherwise stops immediately.
func retry(ctx context.Context, maxRetries int, fn func() (bool, error)) error {
	for attempt := 0; attempt <= maxRetries; attempt++ {
		shouldRetry, err := fn()
		if err == nil {
			return nil
		}
		if !shouldRetry || attempt == maxRetries {
			return err
		}
		backoff := time.Duration(1<<uint(attempt)) * time.Second
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// streamOutcome summarizes the result of consuming an LLM stream.
type streamOutcome struct {
	interrupted     bool
	streamErr       error
	partialThinking string
	partialText     string
	// ttft is time-to-first-token: the delay from the request start to the
	// first thinking/text delta. Zero when no token was ever received.
	ttft time.Duration
	// thinking is the delay from the request start to the LAST thinking delta:
	// the span the model spent producing its thinking. Zero when no thinking
	// delta was streamed (a non-thinking round, or a provider that sent thinking
	// only in the final message).
	thinking time.Duration
}

// roundTiming captures the wall-clock measurements of one LLM round. It is
// purely an observability annotation carried on reason.response's meta — niq
// itself has no notion of a "turn" or a round budget; consumers (the app layer)
// are free to read these numbers however they like.
type roundTiming struct {
	duration time.Duration // the whole request, from issue to final message
	ttft     time.Duration // time to the first token (0 = never streamed a token)
	thinking time.Duration // time to the last thinking delta (0 = no thinking streamed)
}

// consumeStream reads deltas off the stream, batching them into periodic
// delta events, until the stream ends or the reasoning is interrupted. On
// interruption it drains the stream and preserves any partial content
// into the transcript so the next reasoning can continue from it.
func (w *BaseReasonWorker) consumeStream(reasonCtx context.Context, stream *llm.EventStream, traceID string, start time.Time) streamOutcome {
	var (
		thinkingBuf     strings.Builder
		textBuf         strings.Builder
		streamErr       error
		partialThinking string
		partialText     string
		ttft            time.Duration
		thinkingSpan    time.Duration
	)
	// recordTTFT stamps the first-token delay once, on whichever delta arrives
	// first. Wall-clock is measured from the request start passed in by the
	// caller, so connection/queueing latency is included.
	recordTTFT := func() {
		if ttft == 0 {
			ttft = time.Since(start)
		}
	}

	// Deltas are huddled into periodic batch events, so the webui streams live
	// text in coarse chunks rather than per-token. 3s keeps the back-and-forth
	// between the reason worker and the UI low while still feeling live for a
	// human reading the output; flush cadence is the only "sync" here.
	const batchInterval = 3 * time.Second
	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()

	flushBatches := func() {
		if thinkingBuf.Len() > 0 {
			w.broadcastThinkingDelta(thinkingBuf.String(), traceID)
			thinkingBuf.Reset()
		}
		if textBuf.Len() > 0 {
			w.broadcastTextDelta(textBuf.String(), traceID)
			textBuf.Reset()
		}
	}

	streamDone := false
	interrupted := false

	for !streamDone {
		select {
		case <-reasonCtx.Done():
			// Interrupted: abort or new input preempted the reasoning. Save
			// accumulated content before flushing (flush resets buffers).
			interrupted = true
			partialThinking = thinkingBuf.String()
			partialText = textBuf.String()
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
			stream.Drain(drainCtx)
			drainCancel()
			flushBatches()
			// Preserve partial content to the working context.
			if partialThinking != "" || partialText != "" {
				var blocks []llm.ContentBlock
				if partialThinking != "" {
					blocks = append(blocks, llm.ContentBlock{Type: llm.ContentThinking, Text: partialThinking})
				}
				if partialText != "" {
					blocks = append(blocks, llm.ContentBlock{Type: llm.ContentText, Text: partialText})
				}
				w.mu.Lock()
				// The partial output was produced from the round's snapshot;
				// anchor it before anything that arrived while it streamed.
				w.transcript.Apply(transcript.PartialOutputPatch{
					Message: llm.Message{
						Role:       llm.RoleAssistant,
						Content:    blocks,
						StopReason: "interrupted",
					},
					Before: w.roundInsertAt(),
				})
				w.mu.Unlock()
			}
			streamDone = true

		case <-ticker.C:
			// Interval elapsed (3s): flush accumulated deltas as batch events.
			flushBatches()

		case evt, ok := <-stream.C():
			if !ok {
				// Stream exhausted: flush remaining content, then get final message.
				flushBatches()
				streamDone = true
				break
			}
			switch e := evt.(type) {
			case llm.EventThinkingDelta:
				// Thinking delta: accumulate for batch flush.
				recordTTFT()
				thinkingSpan = time.Since(start)
				thinkingBuf.WriteString(e.Delta)
			case llm.EventTextDelta:
				// Text delta: accumulate for batch flush.
				recordTTFT()
				textBuf.WriteString(e.Delta)
			case llm.EventError:
				// Stream error: flush what we have, surface in Phase 3.
				streamErr = e.Err
				flushBatches()
				streamDone = true
			}
		}
	}

	return streamOutcome{
		interrupted:     interrupted,
		streamErr:       streamErr,
		partialThinking: partialThinking,
		partialText:     partialText,
		ttft:            ttft,
		thinking:        thinkingSpan,
	}
}

// finalMessage retrieves the final message from a completed stream.
//
// The 5s timeout is a hang-guard, not a normal path: End/Abort always populate
// the stream's result channel before closing its events channel, so by the time
// the stream is exhausted Result returns immediately. The bound only matters if
// a provider ends a stream without delivering a final message — it turns that
// into an error instead of hanging the reasoning goroutine forever.
func (w *BaseReasonWorker) finalMessage(stream *llm.EventStream) (llm.Message, error) {
	resultCtx, resultCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer resultCancel()
	return stream.Result(resultCtx)
}

// handleStreamStartError handles a failure to open the LLM stream. If the
// request was interrupted (abort or new input preempted the reasoning), it
// broadcasts the interrupted lifecycle quietly; otherwise it surfaces the error.
// ctx is the wake/finalize context (handed to endRoundLocked); reasonCtx is the
// round's cancelable context — its Err() tells an interruption from a failure.
// Expects w.mu to be held.
func (w *BaseReasonWorker) handleStreamStartError(ctx context.Context, reasonCtx context.Context, traceID string, err error) {
	w.mu.Lock()
	w.cancelReason = nil

	if errors.Is(err, errRateLimitBackoff) {
		// scheduleRateLimitBackoff already armed the retry timer; end the round
		// quietly (endRoundLocked records lastAttempt=rate_limited). The timer's
		// worker.retry (or a user retry / new input) triggers the next attempt —
		// no tryReason. retryable=true rides on the end event so a client can
		// offer the same "retry now" action while the backoff waits.
		w.broadcastReasonEndMeta(traceID, StopReasonRateLimited, nil, map[string]any{"retryable": true})
		w.endRoundLocked(ctx, false, attemptRateLimited, true)
		return
	}

	if errors.Is(err, errCompactionDeferred) {
		// The context overflowed and a compaction took over. End the round
		// quietly as "compacting": the compaction's completion wakes the worker
		// on the shrunk transcript. Scheduling a round here would only send the
		// same over-length request again.
		w.broadcastReasonEnd(traceID, StopReasonCompacting, nil)
		w.endRoundLocked(ctx, false, attemptCompacting, false)
		return
	}

	if reasonCtx.Err() != nil {
		log.Printf("[reason %s] reasoning interrupted", w.ID())
		w.finishInterruptedLocked(ctx, traceID, string(w.interruptReason), "")
		return
	}

	w.broadcastErrorAndEnd(ctx, traceID, err, retryableFailure(err))
}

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

// finishInterrupted closes a round canceled mid-stream, preserving the partial
// output the transcript already holds. Expects w.mu to be held; unlocks it and
// calls tryReason before returning.
func (w *BaseReasonWorker) finishInterrupted(ctx context.Context, traceID string, out streamOutcome) {
	w.finishInterruptedLocked(ctx, traceID, string(w.interruptReason), out.partialThinking+out.partialText)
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
	// Record raw provider argument anomalies before NormalizeToolCalls turns
	// empty/malformed arguments into "{}" for transcript replay.
	for _, tc := range toolCalls {
		logRawToolArgs(w, traceID, tc)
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
	if w.Channel != nil {
		evt := event.New(TypeReasonInvalidToolCall, w.ID(), map[string]any{
			"call_id":       tc.ToolCallID,
			"name":          tc.ToolName,
			"status":        "invalid",
			"error":         text,
			"raw_arguments": rawToolArgsForEvent(tc.ToolArguments),
		})
		evt.RequestId = tc.ToolCallID
		evt.TraceID = w.currentTraceID
		_ = w.Channel.Broadcast(context.Background(), evt)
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
			logRequestDispatch(w, traceID, tc.ToolCallID, target, eventType, reqArgs, args, timeoutSec)
			logRequestNestedPayload(w, traceID, tc.ToolCallID, target, eventType, args, tc.ToolArguments)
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
			logDispatchToolArgs(w, traceID, tc, string(programRunTool), provider, args, cap.Parameters)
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
		logDispatchToolArgs(w, traceID, tc, string(cap.Event), w.ID(), argsMap, cap.Parameters)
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
		"duration_ms": timing.duration.Milliseconds(),
		"tool_calls":  toolCalls,
	}
	if timing.ttft > 0 {
		meta["ttft_ms"] = timing.ttft.Milliseconds()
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
	d := timing.thinking
	if d <= 0 {
		d = timing.duration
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
