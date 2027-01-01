package reason

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Internal event kinds delivered through the mailbox self-inbound stream.
const (
	internalReasonCompleted     = "reason.completed"
	internalReasonProgress      = "reason.progress"
	internalCompactionCompleted = "compaction.completed"
)

type outboundKind string

const (
	outboundReason     outboundKind = "reason"
	outboundCompaction outboundKind = "compaction"
)

type outboundAttempt struct {
	id     string
	kind   outboundKind
	cancel context.CancelFunc
}

// reasonProgressPayload is the ephemeral stream-progress payload. It is
// processed by emitting transient outbound events; it never mutates durable
// state.
type reasonProgressPayload struct {
	TraceID  string
	Thinking string
	Text     string
}

// reasonAttemptResult is the self-contained result produced by the reasoning
// runner. The process internal branch validates AttemptID and applies it.
type reasonAttemptResult struct {
	TraceID      string
	StreamOpened bool
	Outcome      streamOutcome
	FinalMsg     llm.Message
	FinalErr     error
	StartErr     error
	Canceled     bool
	Timing       roundTiming
}

// compactionTaskResult is the summarizer-only result; folding/applying the
// transcript remains in the process completion branch.
type compactionTaskResult struct {
	digest          string
	projectionLevel string
	promptTokens    int
	err             error
}

func (w *BaseReasonWorker) beginAttemptLocked(kind outboundKind, cancel context.CancelFunc) string {
	if w.attempts == nil {
		w.attempts = make(map[string]*outboundAttempt)
	}
	w.attemptSeq++
	id := fmt.Sprintf("%s-%d", kind, w.attemptSeq)
	w.attempts[id] = &outboundAttempt{id: id, kind: kind, cancel: cancel}
	return id
}

func (w *BaseReasonWorker) endAttemptLocked(id string) {
	if id == "" {
		return
	}
	if a, ok := w.attempts[id]; ok {
		if a.cancel != nil {
			a.cancel()
		}
		delete(w.attempts, id)
	}
}

func (w *BaseReasonWorker) hasAttemptLocked(id string) bool {
	_, ok := w.attempts[id]
	return ok
}

func (w *BaseReasonWorker) submitInternal(ctx context.Context, evt coreworker.InternalEvent) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := w.SubmitInternal(ctx, evt); err == nil {
		return
	}
	// Direct/embedded tests call process/tryReason without Start, so there is
	// no mailbox. Deliver synchronously in that case. A worker that was started
	// and is stopping (or restarted with a newer activation) drops late events.
	w.mu.Lock()
	act := w.activationID
	stopped := w.started || w.stopping
	w.mu.Unlock()
	if act != evt.ActivationID || stopped {
		return
	}
	w.processInternal(ctx, evt)
}

// reasonTaskInput is the immutable input passed to a reasoning executor. It
// deliberately carries no pointer to BaseReasonWorker mutable state.
type reasonTaskInput struct {
	workerID       string
	sessionID      string
	traceID        string
	attemptID      string
	activationID   uint64
	req            *llm.CompletionRequest
	providers      llm.Binding
	staticProvider llm.LLMProvider
	submitCtx      context.Context
	emit           func(reasonProgressPayload)
}

func (w *BaseReasonWorker) reasonTaskInput(req *llm.CompletionRequest, traceID, attemptID string) reasonTaskInput {
	w.mu.Lock()
	actID := w.activationID
	providers := w.providers
	staticProvider := w.staticProvider
	submitCtx := w.runCtx
	workerID := w.ID()
	sessionID := w.sessionID
	w.mu.Unlock()
	if submitCtx == nil {
		submitCtx = context.Background()
	}
	input := reasonTaskInput{
		workerID:       workerID,
		sessionID:      sessionID,
		traceID:        traceID,
		attemptID:      attemptID,
		activationID:   actID,
		req:            req,
		providers:      providers,
		staticProvider: staticProvider,
		submitCtx:      submitCtx,
	}
	input.emit = func(p reasonProgressPayload) {
		if p.Thinking == "" && p.Text == "" {
			return
		}
		w.submitInternal(submitCtx, coreworker.InternalEvent{
			Kind:         internalReasonProgress,
			ActivationID: actID,
			AttemptID:    attemptID,
			Correlation:  traceID,
			BestEffort:   true,
			Payload:      p,
		})
	}
	return input
}

func newLLMClient(providers llm.Binding, static llm.LLMProvider) (llm.LLMProvider, error) {
	if providers != nil {
		return providers.NewClient()
	}
	if static != nil {
		return static, nil
	}
	return nil, errors.New("no LLM provider configured")
}

// classifyLLMErrorRetry classifies a provider error for the pure retry loop. It
// performs no state mutation; recovery actions (backoff scheduling, compaction
// request) are applied by the completion branch in process.
func classifyLLMErrorRetry(err error) (bool, error) {
	var llmErr *llm.LLMError
	if !errors.As(err, &llmErr) {
		return true, err
	}
	switch llmErr.Type {
	case llm.ErrorContextLength, llm.ErrorRateLimit, llm.ErrorAuthFailed, llm.ErrorBadRequest:
		return false, err
	default:
		return true, err
	}
}

func openStreamTask(reasonCtx context.Context, req *llm.CompletionRequest, newClient func() (llm.LLMProvider, error)) (*llm.EventStream, error) {
	var stream *llm.EventStream
	err := retry(reasonCtx, 5, func() (bool, error) {
		client, buildErr := newClient()
		if buildErr != nil {
			return classifyLLMErrorRetry(buildErr)
		}
		s, callErr := client.CompleteStream(reasonCtx, req)
		if callErr == nil {
			stream = s
			return false, nil
		}
		return classifyLLMErrorRetry(callErr)
	})
	return stream, err
}

// executeReasonTask is the I/O-only reasoning executor. It never mutates
// worker state; all results and progress return through self-inbound.
func executeReasonTask(ctx context.Context, input reasonTaskInput) reasonAttemptResult {
	start := time.Now()
	newClient := func() (llm.LLMProvider, error) {
		return newLLMClient(input.providers, input.staticProvider)
	}
	stream, startErr := openStreamTask(ctx, input.req, newClient)
	if startErr != nil {
		return reasonAttemptResult{
			TraceID:  input.traceID,
			StartErr: startErr,
			Canceled: ctx.Err() != nil,
		}
	}
	outcome := consumeStreamTask(ctx, stream, start, func(thinking, text string) {
		input.emit(reasonProgressPayload{TraceID: input.traceID, Thinking: thinking, Text: text})
	})
	res := reasonAttemptResult{
		TraceID:      input.traceID,
		StreamOpened: true,
		Outcome:      outcome,
	}
	if outcome.interrupted {
		return res
	}
	if outcome.streamErr != nil {
		res.Timing = roundTiming{duration: time.Since(start), ttft: outcome.ttft, thinking: outcome.thinking}
		return res
	}
	finalMsg, finalErr := finalMessageFromStream(stream)
	res.FinalMsg = finalMsg
	res.FinalErr = finalErr
	res.Timing = roundTiming{duration: time.Since(start), ttft: outcome.ttft, thinking: outcome.thinking}
	return res
}
