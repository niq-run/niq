package anthropic

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestAnthropicThinkingBudgetLadder(t *testing.T) {
	want := []struct {
		effort llm.ReasoningEffort
		budget int
	}{
		{llm.ReasoningEffortNone, 0},
		{llm.ReasoningEffortMinimal, 1024},
		{llm.ReasoningEffortLow, 2048},
		{llm.ReasoningEffortMedium, 8192},
		{llm.ReasoningEffortHigh, 16384},
		{llm.ReasoningEffortXHigh, 32768},
		{llm.ReasoningEffortMax, 65536},
		{llm.ReasoningEffortUltra, 131072},
	}
	prev := 0
	for _, c := range want {
		got := anthropicThinkingBudget(c.effort)
		if got != c.budget {
			t.Fatalf("anthropicThinkingBudget(%q) = %d, want %d", c.effort, got, c.budget)
		}
		if got > 0 {
			if got <= prev {
				t.Fatalf("budget ladder not strictly increasing at %q: %d <= %d", c.effort, got, prev)
			}
			prev = got
		}
	}
	if got := anthropicThinkingBudget("turbo"); got != 0 {
		t.Fatalf("unknown effort budget = %d, want 0", got)
	}
}
