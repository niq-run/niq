package context

import "testing"

// TestScaleBreakdownClampsToActual verifies estimates are rescaled to the
// provider's count even when the heuristic overshoots, and that an empty
// breakdown yields nil rather than an empty array.
func TestScaleBreakdownClampsToActual(t *testing.T) {
	sections := []Section{
		{Key: BreakdownSystem, Tokens: 4000},
		{Key: BreakdownMessagesUser, Tokens: 1000},
	}
	got := ScaleBreakdown(sections, 250, 0)
	if len(got) != 2 {
		t.Fatalf("got %d sections, want 2", len(got))
	}
	sum := 0
	for _, s := range got {
		sum += s["tokens"].(int)
	}
	if sum != 250 {
		t.Fatalf("sections sum to %d, want 250", sum)
	}
	if got[0]["tokens"].(int) <= got[1]["tokens"].(int) {
		t.Fatalf("the larger estimate should stay the larger section: %+v", got)
	}

	if b := ScaleBreakdown(nil, 100, 10); b != nil {
		t.Fatalf("empty breakdown should be nil, got %+v", b)
	}
}
