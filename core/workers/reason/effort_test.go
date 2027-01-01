package reason

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
)

// effortSources builds a binding whose one provider/model declares a reasoning
// capability with an optional allowed subset.
func effortSources(reasoning bool, efforts []string) *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{{
			Name:    "a",
			Default: "m1",
			Models:  []string{"m1"},
			ModelDetails: []llm.ModelInfo{{
				ID:               "m1",
				Name:             "m1",
				Reasoning:        reasoning,
				ReasoningEfforts: efforts,
			}},
		}},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}},
		name:  "a",
		model: "m1",
	}
}

func ptrEffort(e llm.ReasoningEffort) *llm.ReasoningEffort { return &e }

// TestProviderSwitchSetsEffortOnly verifies an effort-only provider.switch
// changes the desired effort without touching the provider selection, and is a
// durable change.
func TestProviderSwitchSetsEffortOnly(t *testing.T) {
	var durable atomic.Int32
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		Bus:             ch,
		OnDurableChange: func() { durable.Add(1) },
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })

	ch.in <- event.New(TypeProviderSwitch, w.ID(), map[string]any{"effort": "high"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestCompleted)) > 0
	}, "request.completed")

	w.mu.Lock()
	got := w.reasoningEffort
	w.mu.Unlock()
	if got == nil || *got != llm.ReasoningEffortHigh {
		t.Fatalf("effort = %v, want high", got)
	}
	if durable.Load() == 0 {
		t.Fatal("effort change must notify the durable-change callback")
	}
}

// TestProviderSwitchRejectsUnknownEffort verifies an out-of-vocabulary effort is
// rejected with request.failed and leaves the desired effort untouched.
func TestProviderSwitchRejectsUnknownEffort(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID:            "r1",
		Providers:     effortSources(true, nil),
		ProviderName:  "a",
		ProviderModel: "m1",
		Bus:           ch,
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })

	ch.in <- event.New(TypeProviderSwitch, w.ID(), map[string]any{"effort": "turbo"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestFailed)) > 0
	}, "request.failed")

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reasoningEffort == nil || *w.reasoningEffort != llm.DefaultReasoningEffort {
		t.Fatalf("rejected switch changed effort to %v", w.reasoningEffort)
	}
}

// TestEffortGatedByCapability verifies the effective effort sent on a round: nil
// when the model does not declare reasoning support, and the desired value when
// it does.
func TestEffortGatedByCapability(t *testing.T) {
	t.Run("no reasoning support sends nothing", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(false, nil),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Bus:             newTestChannel(),
		})
		if _, req := w.prepareReasoning(); req.Context.ReasoningEffort != nil {
			t.Fatalf("reasoning effort = %v, want nil for an explicitly-disabled model", req.Context.ReasoningEffort)
		}
	})

	t.Run("unknown capability still sends (default true)", func(t *testing.T) {
		// No ModelDetails: capability unknown — must default to sending so configs
		// written before the reasoning field existed keep working.
		src := &fakeBinding{
			infos: []llm.ProviderInfo{{Name: "a", Default: "m1", Models: []string{"m1"}}},
			provs: map[string]llm.LLMProvider{"a": &staticProvider{}},
			name:  "a",
			model: "m1",
		}
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       src,
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Bus:             newTestChannel(),
		})
		_, req := w.prepareReasoning()
		if req.Context.ReasoningEffort == nil || *req.Context.ReasoningEffort != llm.ReasoningEffortHigh {
			t.Fatalf("reasoning effort = %v, want high (unknown defaults to supported)", req.Context.ReasoningEffort)
		}
	})

	t.Run("reasoning model sends desired effort", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(true, nil),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Bus:             newTestChannel(),
		})
		_, req := w.prepareReasoning()
		if req.Context.ReasoningEffort == nil || *req.Context.ReasoningEffort != llm.ReasoningEffortHigh {
			t.Fatalf("reasoning effort = %v, want high", req.Context.ReasoningEffort)
		}
	})

	t.Run("clamped to declared subset", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(true, []string{"low", "high"}),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortMedium),
			Bus:             newTestChannel(),
		})
		_, req := w.prepareReasoning()
		e := req.Context.ReasoningEffort
		if e == nil {
			t.Fatal("expected a clamped effort, got nil")
		}
		if *e != llm.ReasoningEffortLow && *e != llm.ReasoningEffortHigh {
			t.Fatalf("clamped effort = %v, want one of [low high]", *e)
		}
	})
}

// TestEffortSurvivesSnapshot verifies the desired effort round-trips through a
// snapshot/restore, overriding the restored worker's config seed.
func TestEffortSurvivesSnapshot(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
		Bus:             newTestChannel(),
	})
	snap, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	w2 := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortLow),
		Bus:             newTestChannel(),
	})
	if err := w2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if w2.reasoningEffort == nil || *w2.reasoningEffort != llm.ReasoningEffortHigh {
		t.Fatalf("restored effort = %v, want high (snapshot overrides config)", w2.reasoningEffort)
	}
}

// TestCurrentSnapshotReportsEffortAndCapability verifies provider.current carries
// the effort and the selected model's capability detail.
func TestCurrentSnapshotReportsEffortAndCapability(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, []string{"low", "high"}),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
		Bus:             newTestChannel(),
	})
	snap := w.currentSnapshot()
	if snap["effort"] != "high" {
		t.Fatalf("effort = %v, want high", snap["effort"])
	}
	detail, ok := snap["model_detail"].(llm.ModelInfo)
	if !ok {
		t.Fatalf("model_detail = %T, want llm.ModelInfo", snap["model_detail"])
	}
	if !detail.Reasoning || len(detail.ReasoningEfforts) != 2 {
		t.Fatalf("model_detail = %+v, want reasoning with two efforts", detail)
	}
}
