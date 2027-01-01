package reason

import (
	"context"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestInternalReasonCompletionIgnoresStaleAttempt(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.isReasoning = true
	w.roundAttemptID = "reason-live"
	w.mu.Unlock()
	act := w.activationID

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalReasonCompleted,
		ActivationID: act,
		AttemptID:    "reason-stale",
		Payload: reasonAttemptResult{
			TraceID:  "tr",
			FinalMsg: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "stale"}}},
		},
	})

	w.mu.Lock()
	reasoning := w.isReasoning
	attempt := w.roundAttemptID
	w.mu.Unlock()
	if !reasoning || attempt != "reason-live" {
		t.Fatalf("stale completion changed round state: reasoning=%v attempt=%q", reasoning, attempt)
	}
	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("stale completion wrote transcript: %+v", msgs)
	}
}

func TestInternalCompletionIgnoresOldActivation(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.activationID = 7
	w.mu.Lock()
	w.isReasoning = true
	w.roundAttemptID = "reason-live"
	w.mu.Unlock()

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalReasonCompleted,
		ActivationID: 6,
		AttemptID:    "reason-live",
		Payload: reasonAttemptResult{
			TraceID:  "tr",
			FinalMsg: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "old"}}},
		},
	})

	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("old activation completion wrote transcript: %+v", msgs)
	}
}

func TestInternalCompactionCompletionIgnoresStaleAttempt(t *testing.T) {
	w := newTestWorker(nil, nil)
	c := &compaction{req: compactionRequest{reason: ReasonBudget}, attemptID: "comp-live"}
	w.compaction = c

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalCompactionCompleted,
		ActivationID: w.activationID,
		AttemptID:    "comp-stale",
		Payload:      compactionTaskResult{digest: "stale"},
	})

	w.mu.Lock()
	got := w.compaction
	w.mu.Unlock()
	if got != c {
		t.Fatalf("stale compaction completion retired live flight: %p != %p", got, c)
	}
	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("stale compaction wrote transcript: %+v", msgs)
	}
}

// deltaProvider streams a text delta before finishing, exercising the
// self-inbound progress path.
type deltaProvider struct{}

func (p *deltaProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, nil
}
func (p *deltaProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "hello"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}})
	return es, nil
}
func (p *deltaProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func TestStreamingProgressTravelsSelfInboundBeforeCompletion(t *testing.T) {
	_, ch, _ := startBaseWorker(t, &deltaProvider{})
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})

	waitCond(t, 2*time.Second, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) > 0
	}, "reason.response")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	deltaAt, responseAt := -1, -1
	for i, e := range ch.out {
		switch e.Type {
		case TypeReasonTextDelta:
			if deltaAt < 0 {
				deltaAt = i
			}
		case TypeReasonResponse:
			if responseAt < 0 {
				responseAt = i
			}
		}
	}
	if deltaAt < 0 {
		t.Fatal("expected a reason.text_delta event from stream progress")
	}
	if responseAt < 0 || deltaAt > responseAt {
		t.Fatalf("progress must be processed before completion: deltaAt=%d responseAt=%d", deltaAt, responseAt)
	}
}
