package compactor

import (
	"strings"
	"testing"

	llm "github.com/niq-run/niq/core/itfs/llm"
)

func TestDigestMessageRoundTrip(t *testing.T) {
	msgs := []llm.Message{DigestMessage("summary")}
	if got := CurrentDigest(msgs); got != "summary" {
		t.Fatalf("CurrentDigest = %q, want summary", got)
	}
}

func TestProjectTranscriptCapsLongText(t *testing.T) {
	long := strings.Repeat("x", 300)
	got := ProjectTranscript([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: long}},
	}}, ProjectionLadder[len(ProjectionLadder)-1])
	if !strings.Contains(got, "...[truncated]") {
		t.Fatalf("ProjectTranscript did not truncate: %q", got)
	}
}

func TestPromptBudgetZeroForUnknownWindow(t *testing.T) {
	if got := PromptBudget(0, 0.97); got != 0 {
		t.Fatalf("PromptBudget(0) = %d, want 0", got)
	}
}
