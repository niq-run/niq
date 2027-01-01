package llmcaller

import (
	"context"
	"errors"
	"strings"
	"time"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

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

// consumeStream reads deltas off the stream, batching them into periodic
// delta events, until the stream ends or the reasoning is Interrupted. On
// interruption it drains the stream and preserves any partial content
// into the transcript so the next reasoning can continue from it.
func consumeStream(reasonCtx context.Context, stream *llm.EventStream, start time.Time, emit func(thinking, text string)) Outcome {
	var (
		thinkingBuf     strings.Builder
		textBuf         strings.Builder
		StreamErr       error
		PartialThinking string
		PartialText     string
		ttft            time.Duration
		thinkingSpan    time.Duration
	)
	recordTTFT := func() {
		if ttft == 0 {
			ttft = time.Since(start)
		}
	}

	const batchInterval = 3 * time.Second
	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()

	flushBatches := func() {
		if thinkingBuf.Len() > 0 {
			if emit != nil {
				emit(thinkingBuf.String(), "")
			}
			thinkingBuf.Reset()
		}
		if textBuf.Len() > 0 {
			if emit != nil {
				emit("", textBuf.String())
			}
			textBuf.Reset()
		}
	}

	streamDone := false
	Interrupted := false

	for !streamDone {
		select {
		case <-reasonCtx.Done():
			Interrupted = true
			PartialThinking = thinkingBuf.String()
			PartialText = textBuf.String()
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
			stream.Drain(drainCtx)
			drainCancel()
			flushBatches()
			streamDone = true

		case <-ticker.C:
			flushBatches()

		case evt, ok := <-stream.C():
			if !ok {
				flushBatches()
				streamDone = true
				break
			}
			switch e := evt.(type) {
			case llm.EventThinkingDelta:
				recordTTFT()
				thinkingSpan = time.Since(start)
				thinkingBuf.WriteString(e.Delta)
			case llm.EventTextDelta:
				recordTTFT()
				textBuf.WriteString(e.Delta)
			case llm.EventError:
				StreamErr = e.Err
				flushBatches()
				streamDone = true
			}
		}
	}

	return Outcome{
		Interrupted:     Interrupted,
		StreamErr:       StreamErr,
		PartialThinking: PartialThinking,
		PartialText:     PartialText,
		TTFT:            ttft,
		Thinking:        thinkingSpan,
	}
}

// finalMessage retrieves the final message from a completed stream.
//
// The 5s timeout is a hang-guard, not a normal path: End/Abort always populate
// the stream's result channel before closing its events channel, so by the time
// the stream is exhausted Result returns immediately. The bound only matters if
// a provider ends a stream without delivering a final message — it turns that
// into an error instead of hanging the reasoning goroutine forever.
func finalMessageFromStream(stream *llm.EventStream) (llm.Message, error) {
	resultCtx, resultCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer resultCancel()
	return stream.Result(resultCtx)
}

// ClassifyError classifies a provider error for the pure retry loop. It
// performs no state mutation; recovery actions (backoff scheduling, compaction
// request) are applied by the completion branch in process.
func ClassifyError(err error) (bool, error) {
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

func openStream(reasonCtx context.Context, req *llm.CompletionRequest, newClient func() (llm.LLMProvider, error)) (*llm.EventStream, error) {
	var stream *llm.EventStream
	err := retry(reasonCtx, 5, func() (bool, error) {
		client, buildErr := newClient()
		if buildErr != nil {
			return ClassifyError(buildErr)
		}
		s, callErr := client.CompleteStream(reasonCtx, req)
		if callErr == nil {
			stream = s
			return false, nil
		}
		return ClassifyError(callErr)
	})
	return stream, err
}
