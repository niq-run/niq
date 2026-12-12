package reason

import (
	"strings"
	"testing"

	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// seedTranscript appends n messages of roughly size bytes each. The transcript
// caps a single payload (DefaultMaxPayloadBytes), so a large context has to be
// built from several messages.
func seedTranscript(w *BaseReasonWorker, n, size int) {
	for i := 0; i < n; i++ {
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("x", size)}},
		}}})
	}
}

// estimatedPrompt totalizes the exact request a worker would send right now:
// the same system prompt, tool definitions and transcript rendering that
// prepareReasoning hands to contextBreakdown.
func estimatedPrompt(t *testing.T, w *BaseReasonWorker) (prompt, transcriptTokens int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	c := &llm.Context{
		SystemPrompt: w.buildInstruction(),
		Messages:     w.transcript.Render(),
		Tools:        w.LLMToolDefs(),
	}
	return sumPromptTokens(w.contextBreakdown(c)), w.transcript.EstimatedTokens()
}

// TestContextPreflightDecisions pins the three outcomes of the pre-send check:
// a request that fits is left alone, one that does not fit is compressed first,
// and one that could not fit even after shrinking the transcript is reported
// instead of looped.
func TestContextPreflightDecisions(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: newTestChannel()})

	w.mu.Lock()
	// Fits comfortably.
	w.contextWindow = 100000 // hard line = 97000
	over, shrink := w.contextPreflightLocked(80000)
	w.mu.Unlock()
	if over || shrink {
		t.Fatalf("80000 in a 100000 window: over=%v shrink=%v, want false,false", over, shrink)
	}

	// Over the line, but the transcript can still be folded into its tail.
	seedTranscript(w, 12, 20000) // ~60000 tokens
	prompt, transcriptTokens := estimatedPrompt(t, w)
	w.mu.Lock()
	w.contextWindow = 65000 // hard line = 63050
	over, shrink = w.contextPreflightLocked(prompt)
	w.mu.Unlock()
	if !over || !shrink {
		t.Fatalf("%d in a 65000 window with a %d-token transcript: over=%v shrink=%v, want true,true",
			prompt, transcriptTokens, over, shrink)
	}

	// Over the line, and the non-transcript part alone (system prompt, tools,
	// output reserve) already exceeds it: compression would be a no-op.
	fresh := NewBaseReasonWorker(Config{ID: "r2", Bus: newTestChannel()})
	seedTranscript(fresh, 1, 100)
	fresh.mu.Lock()
	defer fresh.mu.Unlock()
	fresh.contextWindow = 20000 // hard line = 19400
	if over, shrink := fresh.contextPreflightLocked(18000); !over || shrink {
		t.Fatalf("18000 in a 20000 window with a tiny transcript: over=%v shrink=%v, want true,false", over, shrink)
	}
}

// TestPreflightCompressesBeforeSending verifies the first request after a
// switch to an undersized model is not shipped to the provider: prepareReasoning
// measures it against the window now in force and requests compression first.
func TestPreflightCompressesBeforeSending(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: ch, Provider: &staticProvider{}})
	seedTranscript(w, 12, 20000) // ~60000 tokens, well over the small tail

	prompt, transcriptTokens := estimatedPrompt(t, w)
	nonTranscript := prompt - transcriptTokens
	w.mu.Lock()
	w.tailTokens = 100
	// The window fits the best-case compacted request (non-transcript parts +
	// tail + output reserve) but not the current prompt.
	w.contextWindow = nonTranscript + w.tailTokens + preflightOutputReserve + 10000
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("an undersized window must not produce a request")
	}
	if w.isReasoning {
		t.Fatal("the aborted round must release the reasoning gate")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
}

// TestPreflightRejectsHopelessWindow verifies a window that cannot fit even a
// fully compacted transcript ends the round with an actionable error instead of
// compressing forever or sending a request that must fail.
func TestPreflightRejectsHopelessWindow(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: ch, Provider: &staticProvider{}})
	w.mu.Lock()
	w.contextWindow = 500
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("a hopeless window must not produce a request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("context.compress events = %d, want 0 (nothing to shrink)", got)
	}
	responses := ch.eventsOf(TypeReasonResponse)
	if len(responses) != 1 {
		t.Fatalf("reason.response events = %d, want 1", len(responses))
	}
	if stop, _ := responses[0].Payload["stop_reason"].(string); stop != string(StopReasonError) {
		t.Fatalf("stop_reason = %q, want error", stop)
	}
	content, _ := responses[0].Payload["content"].([]any)
	if len(content) == 0 || !strings.Contains(content[0].(string), "context window") {
		t.Fatalf("error content = %#v, want it to explain the window", content)
	}
}
