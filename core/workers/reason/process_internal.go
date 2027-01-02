package reason

import (
	"context"
	"errors"
	"log"

	"github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// processInternal is the self-inbound branch of the unified process entry. Async
// executors return completion/progress events here; all state mutation stays on
// the serial process loop.
func (w *BaseReasonWorker) processInternal(ctx context.Context, evt coreworker.InternalEvent) {
	w.mu.Lock()
	act := w.activationID
	w.mu.Unlock()
	if evt.ActivationID != act {
		return
	}
	switch evt.Kind {
	case internalReasonProgress:
		w.handleReasonProgress(evt)
	case internalReasonCompleted:
		w.handleReasonCompleted(ctx, evt)
	case internalCompactionCompleted:
		w.handleCompactionCompleted(ctx, evt)
	default:
		log.Printf("[reason %s] unknown internal event %q", w.ID(), evt.Kind)
	}
}

func (w *BaseReasonWorker) handleReasonProgress(evt coreworker.InternalEvent) {
	p, ok := evt.Payload.(reasonProgressPayload)
	if !ok {
		return
	}
	w.mu.Lock()
	active := w.isReasoning && w.roundAttemptID == evt.AttemptID && w.attemptActiveLocked(evt.AttemptID)
	w.mu.Unlock()
	if !active {
		return
	}
	traceID := p.TraceID
	if traceID == "" {
		traceID = evt.Correlation
	}
	if p.Thinking != "" {
		w.broadcastThinkingDelta(p.Thinking, traceID)
	}
	if p.Text != "" {
		w.broadcastTextDelta(p.Text, traceID)
	}
}

func (w *BaseReasonWorker) handleReasonCompleted(ctx context.Context, evt coreworker.InternalEvent) {
	res, ok := evt.Payload.(reasonAttemptResult)
	if !ok {
		return
	}
	if res.StartErr != nil {
		w.handleReasonStartFailure(ctx, evt.AttemptID, res)
		return
	}

	w.mu.Lock()
	if !w.isReasoning || w.roundAttemptID != evt.AttemptID || !w.attemptActiveLocked(evt.AttemptID) {
		w.mu.Unlock()
		return
	}
	if res.StreamOpened {
		// Replaces the old openStream reset: a successful stream open clears
		// the rate-limit backoff chain.
		w.rateLimit = rateLimitState{}
	}
	w.cancelReason = nil
	if res.Outcome.Interrupted {
		if res.Outcome.PartialThinking != "" || res.Outcome.PartialText != "" {
			var blocks []llm.ContentBlock
			if res.Outcome.PartialThinking != "" {
				blocks = append(blocks, llm.ContentBlock{Type: llm.ContentThinking, Text: res.Outcome.PartialThinking})
			}
			if res.Outcome.PartialText != "" {
				blocks = append(blocks, llm.ContentBlock{Type: llm.ContentText, Text: res.Outcome.PartialText})
			}
			w.transcript.Apply(transcript.PartialOutputPatch{
				Message: llm.Message{
					Role:       llm.RoleAssistant,
					Content:    blocks,
					StopReason: "interrupted",
				},
				Before: w.roundInsertAt(),
			})
		}
		w.finishInterruptedLocked(ctx, res.TraceID, string(w.interruptReason), res.Outcome.PartialThinking+res.Outcome.PartialText)
		return
	}
	if res.Outcome.StreamErr != nil {
		retryable := res.Outcome.TTFT == 0 && retryableFailure(res.Outcome.StreamErr)
		w.broadcastErrorAndEnd(ctx, res.TraceID, res.Outcome.StreamErr, retryable)
		return
	}
	if res.FinalErr != nil {
		w.broadcastErrorAndEnd(ctx, res.TraceID, res.FinalErr, retryableFailure(res.FinalErr))
		return
	}
	w.finishReasoning(ctx, res.TraceID, res.FinalMsg, res.Timing)
}

func (w *BaseReasonWorker) handleReasonStartFailure(ctx context.Context, attemptID string, res reasonAttemptResult) {
	w.mu.Lock()
	if !w.isReasoning || w.roundAttemptID != attemptID || !w.attemptActiveLocked(attemptID) {
		w.mu.Unlock()
		return
	}
	w.cancelReason = nil
	if res.Canceled {
		w.finishInterruptedLocked(ctx, res.TraceID, string(w.interruptReason), "")
		return
	}

	var llmErr *llm.LLMError
	if errors.As(res.StartErr, &llmErr) {
		switch llmErr.Type {
		case llm.ErrorContextLength:
			w.invokeContextCompress(context.Background(), ReasonOverflow)
			w.broadcastReasonEnd(res.TraceID, StopReasonCompacting, nil)
			w.endRoundLocked(ctx, false, attemptCompacting, false)
			return
		case llm.ErrorRateLimit:
			w.mu.Unlock()
			err := w.scheduleRateLimitBackoff(res.TraceID, res.StartErr)
			w.mu.Lock()
			if !w.isReasoning || w.roundAttemptID != attemptID || !w.attemptActiveLocked(attemptID) {
				w.mu.Unlock()
				return
			}
			if errors.Is(err, errRateLimitBackoff) {
				w.broadcastReasonEndMeta(res.TraceID, StopReasonRateLimited, nil, map[string]any{"retryable": true})
				w.endRoundLocked(ctx, false, attemptRateLimited, true)
			} else {
				w.broadcastErrorAndEnd(ctx, res.TraceID, err, retryableFailure(err))
			}
			return
		}
	}
	w.broadcastErrorAndEnd(ctx, res.TraceID, res.StartErr, retryableFailure(res.StartErr))
}

func (w *BaseReasonWorker) handleCompactionCompleted(ctx context.Context, evt coreworker.InternalEvent) {
	res, ok := evt.Payload.(compactionTaskResult)
	if !ok {
		return
	}
	w.completeCompaction(ctx, evt.AttemptID, res)
}
