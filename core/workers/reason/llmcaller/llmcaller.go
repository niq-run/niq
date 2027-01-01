package llmcaller

import (
	"context"
	"fmt"
	"time"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

// Task is the immutable input for one LLM call.
type Task struct {
	Req       *llm.CompletionRequest
	NewClient func() (llm.LLMProvider, error)
}

// Progress is a coalesced stream delta chunk returned to the worker process.
type Progress struct {
	Thinking string
	Text     string
}

// Outcome summarizes how stream consumption ended.
type Outcome struct {
	Interrupted     bool
	StreamErr       error
	PartialThinking string
	PartialText     string
	TTFT            time.Duration
	Thinking        time.Duration
}

// Timing captures wall-clock observability for one call.
type Timing struct {
	Duration time.Duration
	TTFT     time.Duration
	Thinking time.Duration
}

// Result is the self-contained result returned to the worker process.
type Result struct {
	StreamOpened bool
	Outcome      Outcome
	FinalMsg     llm.Message
	FinalErr     error
	StartErr     error
	Canceled     bool
	Timing       Timing
}

// Execute runs one provider call and consumes its stream. It performs no
// worker-state mutation; progress and completion return through the caller.
func Execute(ctx context.Context, task Task, emit func(Progress)) Result {
	if task.NewClient == nil {
		return Result{StartErr: fmt.Errorf("llmcaller: no client factory configured")}
	}
	start := time.Now()
	stream, startErr := openStream(ctx, task.Req, task.NewClient)
	if startErr != nil {
		return Result{StartErr: startErr, Canceled: ctx.Err() != nil}
	}
	outcome := consumeStream(ctx, stream, start, func(thinking, text string) {
		if emit != nil && (thinking != "" || text != "") {
			emit(Progress{Thinking: thinking, Text: text})
		}
	})
	res := Result{StreamOpened: true, Outcome: outcome}
	if outcome.Interrupted {
		return res
	}
	if outcome.StreamErr != nil {
		res.Timing = Timing{Duration: time.Since(start), TTFT: outcome.TTFT, Thinking: outcome.Thinking}
		return res
	}
	finalMsg, finalErr := finalMessageFromStream(stream)
	res.FinalMsg = finalMsg
	res.FinalErr = finalErr
	res.Timing = Timing{Duration: time.Since(start), TTFT: outcome.TTFT, Thinking: outcome.Thinking}
	return res
}
