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

// TestContextPreflightDecisions pins the outcomes of the pre-send check: a
// request that fits is left alone, one whose prompt fits but leaves little for
// the reply is clamped instead of refused, one whose prompt does not fit is
// compressed first, and one that could not fit even after shrinking the
// transcript is reported instead of looped.
func TestContextPreflightDecisions(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: newTestChannel()})

	w.mu.Lock()
	// Fits comfortably.
	w.contextWindow = 100000 // hard line = 97000
	over, shrink, cap := w.contextPreflightLocked(80000)
	w.mu.Unlock()
	if over || shrink || cap != 0 {
		t.Fatalf("80000 in a 100000 window: over=%v shrink=%v cap=%d, want false,false,0", over, shrink, cap)
	}

	// The prompt fits, the output reserve does not: clamp, do not compress.
	w.mu.Lock()
	w.contextWindow = 85000 // hard line = 82450
	over, shrink, cap = w.contextPreflightLocked(80000)
	w.mu.Unlock()
	if over || shrink || cap != 2450 {
		t.Fatalf("80000 in a 85000 window: over=%v shrink=%v cap=%d, want false,false,2450", over, shrink, cap)
	}

	// The prompt itself is over the line, and the transcript can still be
	// folded into its tail.
	seedTranscript(w, 12, 20000) // ~60000 tokens
	prompt, transcriptTokens := estimatedPrompt(t, w)
	w.mu.Lock()
	w.contextWindow = prompt // hard line is below the prompt
	over, shrink, cap = w.contextPreflightLocked(prompt)
	w.mu.Unlock()
	if !over || !shrink || cap != 0 {
		t.Fatalf("%d in a %d window with a %d-token transcript: over=%v shrink=%v cap=%d, want true,true,0",
			prompt, prompt, transcriptTokens, over, shrink, cap)
	}

	// Over the line, and the non-transcript part alone (system prompt, tools,
	// minimal output) already exceeds it: compression would be a no-op.
	fresh := NewBaseReasonWorker(Config{ID: "r2", Bus: newTestChannel()})
	seedTranscript(fresh, 1, 100)
	fresh.mu.Lock()
	defer fresh.mu.Unlock()
	fresh.contextWindow = 20000 // hard line = 19400
	// 100 tokens left is below the minimal output, and the system prompt + tools
	// + that minimum already exceed the line, so folding the transcript cannot help.
	if over, shrink, cap := fresh.contextPreflightLocked(19300); !over || shrink || cap != 0 {
		t.Fatalf("19300 in a 20000 window with a tiny transcript: over=%v shrink=%v cap=%d, want true,false,0", over, shrink, cap)
	}
}

// TestPreflightClampsOutputCap: a prompt that fits but leaves less than the
// preferred output reserve is sent with a clamped cap, not compressed or
// refused. This is the small-window case (a big system prompt in an 8k window)
// where refusing used to break a perfectly sendable request.
func TestPreflightClampsOutputCap(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: newTestChannel(), Provider: &staticProvider{}})
	prompt, _ := estimatedPrompt(t, w)
	w.mu.Lock()
	// The line leaves ~1500 tokens after the prompt: no room for the full
	// reserve, plenty for a reply.
	w.contextWindow = int(float64(prompt+1500) / w.budgetHard)
	limit := int(float64(w.contextWindow) * w.budgetHard)
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req == nil {
		t.Fatal("a fitting prompt must still produce a request")
	}
	if req.Context.MaxTokens == nil {
		t.Fatal("expected the output cap to be clamped")
	}
	cap := *req.Context.MaxTokens
	if cap < preflightMinOutput || cap >= preflightOutputReserve {
		t.Fatalf("clamped cap = %d, want between %d and the %d reserve", cap, preflightMinOutput, preflightOutputReserve)
	}
	if prompt+cap > limit {
		t.Fatalf("prompt %d + cap %d exceeds the line %d", prompt, cap, limit)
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

// TestPreflightHardBudgetYieldsBeforeSending verifies the pre-flight hard
// budget check yields before building/sending a request when the last round's
// actual usage is already over the hard line, even though the local prompt
// estimate would fit.
func TestPreflightHardBudgetYieldsBeforeSending(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: ch, Provider: &staticProvider{},
		BudgetSoft: 0.85, BudgetHard: 0.97})
	w.mu.Lock()
	w.contextWindow = 1_000_000
	w.lastUsageTokens = 980_000 // 98% >= hard 97%
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("hard-budget pre-flight must not produce a request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
	ev := ch.eventsOf(TypeContextCompress)[0]
	if reason, _ := ev.Payload["reason"].(string); reason != string(ReasonPreflight) {
		t.Fatalf("context.compress reason = %q, want %q", reason, ReasonPreflight)
	}
	w.mu.Lock()
	outcome := w.lastAttempt.outcome
	w.mu.Unlock()
	if outcome != attemptCompacting {
		t.Fatalf("lastAttempt = %q, want %q", outcome, attemptCompacting)
	}
}

// TestPreflightIgnoresUsageFromOldCompactionGen verifies an applied compaction
// advances the compaction generation, so usage tagged with the previous
// generation no longer blocks pre-flight (the recorded value is preserved).
func TestPreflightIgnoresUsageFromOldCompactionGen(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: ch, Provider: &staticProvider{},
		BudgetSoft: 0.85, BudgetHard: 0.97})
	seedHistory(w, 2)
	w.tailTokens = 1
	w.mu.Lock()
	w.contextWindow = 1_000_000
	w.lastUsageTokens = 980_000
	w.lastUsageCompactionGen = 0
	w.mu.Unlock()

	res := w.foldTranscript(w.transcript.Fork(-1), digestForTest("digest"))
	if !res.Applied {
		t.Fatal("expected the fold to rewrite the transcript")
	}
	w.mu.Lock()
	w.compactionGen = 1 // an applied fold advanced the compaction generation
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req == nil {
		t.Fatal("usage from a previous compaction generation must not block the request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("context.compress events = %d, want 0", got)
	}
	w.mu.Lock()
	gotUsage, gotCompGen, current := w.lastUsageTokens, w.lastUsageCompactionGen, w.compactionGen
	w.mu.Unlock()
	if gotUsage != 980_000 || gotCompGen != 0 || current != 1 {
		t.Fatalf("usage state = (%d, compgen %d, current %d), want preserved (980000, 0, 1)",
			gotUsage, gotCompGen, current)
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
