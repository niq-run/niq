package transcript

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/llm"
)

func textMsg(role llm.Role, text string) llm.Message {
	return llm.Message{Role: role, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}}}
}

func userMsg(text string) llm.Message      { return textMsg(llm.RoleUser, text) }
func assistantMsg(text string) llm.Message { return textMsg(llm.RoleAssistant, text) }

func toolCall(callID, name string) llm.ContentBlock {
	return llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: callID, ToolName: name}
}

// resultContent wraps a plain-text tool result as a single content block, the
// shape a text-only ToolResultPatch carries.
func resultContent(text string) []llm.ContentBlock {
	return []llm.ContentBlock{{Type: llm.ContentText, Text: text}}
}

// TestParkReasonNeutralCauses verifies the reasoner-side park causes
// (nodispatch / superseded) read neutrally: they must never attribute the stop
// to a user input, or the model wrongly believes the user typed.
func TestParkReasonNeutralCauses(t *testing.T) {
	for _, c := range []string{"nodispatch", "superseded"} {
		got := parkReason(c)
		if strings.Contains(got, "new input") || strings.Contains(got, "user") {
			t.Fatalf("parkReason(%q) = %q leaks input/user attribution", c, got)
		}
		if !strings.Contains(got, "superseded") {
			t.Fatalf("parkReason(%q) = %q, want neutral superseded wording", c, got)
		}
	}
	// The genuine input cause still says input, so the distinction is real.
	if !strings.Contains(parkReason("input"), "new input") {
		t.Fatalf("parkReason(\"input\") = %q, want the input wording", parkReason("input"))
	}
}

// digestHead builds the caller-supplied head messages a compaction passes to
// Commit: a single user message carrying the digest under the [context digest]
// marker (mirroring what the worker's compactor builds).
func digestHead(text string) []llm.Message {
	return []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "[context digest] " + text}}}}
}

// TestApplyLifecycle walks the full lifecycle through Apply and asserts the
// transcript order and shapes: input, assistant output, placeholders,
// in-place result replacement, park replacement, late result.
func TestApplyLifecycle(t *testing.T) {
	b := NewAccumulateTranscript()

	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hi")}})
	b.Apply(AssistantOutputPatch{Message: assistantMsg("hello")})
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash"), toolCall("c2", "read")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent("0")})

	got := b.Render()
	if len(got) != 4 {
		t.Fatalf("got %d messages, want 4", len(got))
	}
	if got[0].Role != llm.RoleUser || got[1].Role != llm.RoleAssistant {
		t.Fatalf("order: got roles %q, %q", got[0].Role, got[1].Role)
	}
	// c1 resolved in place...
	if got[2].ToolCallID != "c1" || got[2].Content[0].Text != "0" {
		t.Fatalf("c1 not replaced in place: %+v", got[2])
	}
	// ...c2 still pending at its original position.
	if got[3].ToolCallID != "c2" || got[3].Content[0].Text != "[pending]" {
		t.Fatalf("c2 placeholder disturbed: %+v", got[3])
	}

	// Park c2: in-place replacement with the cause explanation.
	b.Apply(ToolParkedPatch{CallID: "c2", Name: "read", Cause: "timeout"})
	got = b.Render()
	if got[3].Content[0].Text != parkReason("timeout") {
		t.Fatalf("c2 park text: %q", got[3].Content[0].Text)
	}

	// Late result for parked c2: appended as a user message, not a second
	// tool_result for the same call_id.
	b.Apply(LateResultPatch{CallID: "c2", Name: "read", Content: resultContent("late-out"), Cause: "timeout"})
	got = b.Render()
	if len(got) != 5 {
		t.Fatalf("got %d messages, want 5", len(got))
	}
	last := got[4]
	if last.Role != llm.RoleUser {
		t.Fatalf("late result role = %q, want user", last.Role)
	}
}

// TestPartialOutputPreserved verifies interrupted-round content lands in the
// transcript like any assistant output.
func TestPartialOutputPreserved(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(PartialOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "interrupted",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "partial"}},
	}})
	got := b.Render()
	if len(got) != 1 || got[0].StopReason != "interrupted" {
		t.Fatalf("partial output lost: %+v", got)
	}
}

// TestStateRestoreRoundTrip verifies the snapshot cache round-trips.
func TestStateRestoreRoundTrip(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hello")}})
	b.Apply(AssistantOutputPatch{Message: assistantMsg("hi")})

	state, err := b.State()
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	fresh := NewAccumulateTranscript()
	if err := fresh.Restore(state); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	a, b2 := b.Render(), fresh.Render()
	if len(a) != len(b2) {
		t.Fatalf("restored %d messages, want %d", len(b2), len(a))
	}
	for i := range a {
		if a[i].Role != b2[i].Role || a[i].StopReason != b2[i].StopReason ||
			a[i].ToolCallID != b2[i].ToolCallID {
			t.Fatalf("message %d mismatch:\n got %+v\nwant %+v", i, b2[i], a[i])
		}
	}
}

// TestToolResultUnknownCallIsSafe verifies a ToolResultPatch for an unknown
// call_id does not corrupt the transcript (no matching placeholder: no-op).
func TestToolResultUnknownCallIsSafe(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hi")}})
	b.Apply(ToolResultPatch{CallID: "ghost", Name: "x", Content: resultContent("y")})
	if got := b.Render(); len(got) != 1 {
		t.Fatalf("unknown tool result should be a no-op, got %d messages", len(got))
	}
}

// TestCompactAppliesDigestAndKeepsTail verifies Compact replaces everything
// before the retained tail with a digest message, keeps the tail within the
// token budget (not a fixed count), preserves order, and is a no-op when the
// whole transcript already fits within the budget.
func TestCompactAppliesDigestAndKeepsTail(t *testing.T) {
	b := NewAccumulateTranscript()
	for i := 0; i < 5; i++ {
		b.Apply(InputPatch{Messages: []llm.Message{userMsg(fmt.Sprintf("m%d", i))}})
	}
	// Each "mN" message estimates evenly; a budget covering ~2 of them retains
	// exactly the newest two (the budget, not a count, bounds the tail).
	twoMsgTokens := estimateMessageTokens(userMsg("m0")) * 2

	msgs := b.BeginEdit()
	b.Commit(digestHead("summary of m0-m2"), TailTokensBudget(msgs, twoMsgTokens))

	got := b.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3 (digest + 2 tail)", len(got))
	}
	if got[0].Role != llm.RoleUser || !strings.Contains(got[0].Content[0].Text, "summary of m0-m2") {
		t.Fatalf("digest head missing: %+v", got[0])
	}
	if got[1].Content[0].Text != "m3" || got[2].Content[0].Text != "m4" {
		t.Fatalf("tail order disturbed: %q, %q", got[1].Content[0].Text, got[2].Content[0].Text)
	}

	// No-op when everything fits in the budget: nothing folded, so no head is
	// applied (nil) and the retained tail is the whole transcript.
	msgs = b.BeginEdit()
	tail := TailTokensBudget(msgs, estimateMessageTokens(userMsg("m0"))*10)
	b.Commit(nil, tail)
	if len(b.Render()) != 3 {
		t.Fatal("compact within budget must be a no-op")
	}
}

// TestCompactAlignsCutToPairing verifies the cut never leaves orphan
// tool_results at the tail head: a budget that would cut between an
// assistant(tool_calls) and its placeholder drops the placeholder so the tail
// never opens with an orphan tool_result.
func TestCompactAlignsCutToPairing(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("q")}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}},
	}})
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	}})
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("after")}})

	// A tiny budget keeps only the newest message and its pairing; the tail must
	// not open with an orphan tool_result.
	msgs := b.BeginEdit()
	b.Commit(digestHead("digest"), TailTokensBudget(msgs, 1))

	got := b.Render()
	if got[0].Role != llm.RoleUser || !strings.Contains(got[0].Content[0].Text, "digest") {
		t.Fatalf("digest head missing: %+v", got[0])
	}
	// The tail must not open with an orphan tool_result (pairing invariant).
	if len(got) > 1 && got[1].Role == llm.RoleToolResult {
		t.Fatalf("tail must not start with orphan tool_result: %+v", got)
	}
	last := got[len(got)-1]
	if last.Content[0].Text != "after" {
		t.Fatalf("recent messages must be preserved: %+v", got)
	}
}

// TestCompactBudgetKeepsToolPairingTogether verifies the token-budget cut snaps
// back to include an assistant tool_call when a small budget would otherwise
// retain an orphan tool_result at the tail head. The tail must never split a
// tool call from its results, even if that keeps slightly more than the budget.
func TestCompactBudgetKeepsToolPairingTogether(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("older")}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}},
	}})
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	}})

	// A tiny budget would naturally fit only the newest tool_result; the cut
	// must snap back to keep its assistant tool_call so the pair survives.
	tailBudget := estimateMessageTokens(userMsg("older")) - 1
	msgs := b.BeginEdit()
	b.Commit(digestHead("digest"), TailTokensBudget(msgs, tailBudget))

	got := b.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3 (digest + tool pairing), got %+v", len(got), got)
	}
	if got[1].Role != llm.RoleAssistant {
		t.Fatalf("tail must open with the tool-call assistant, got %+v", got[1])
	}
	if got[2].Role != llm.RoleToolResult || got[2].ToolCallID != "c1" {
		t.Fatalf("tail must carry the paired tool_result for c1, got %+v", got[2])
	}
}

// TestCompactTurnsThePage verifies tailTokens <= 0 starts a fresh episode from
// the digest alone.
func TestCompactTurnsThePage(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
	b.Apply(AssistantOutputPatch{Message: assistantMsg("b")})

	msgs := b.BeginEdit()
	b.Commit(digestHead("episode summary"), TailTokensBudget(msgs, 0))

	got := b.Render()
	if len(got) != 1 {
		t.Fatalf("got %d messages, want 1 (digest only)", len(got))
	}
	if !strings.Contains(got[0].Content[0].Text, "episode summary") {
		t.Fatalf("digest missing: %+v", got[0])
	}
}

// TestEditBuffersApply verifies the meta-edit semantics: Apply inputs during
// BeginEdit..Commit are buffered (not appended), and are merged after the
// head on commit, so they are neither lost nor torn by the edit's overwrite.
func TestEditBuffersApply(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("b")}})

	// Begin an edit; the snapshot is the pre-edit messages.
	msgs := b.BeginEdit()

	// While editing, an external input arrives: it must be buffered, not
	// appended to the visible transcript.
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("during-edit")}})

	// Commit: the head (digest) is prepended, the tail (none, budget 0) is
	// empty, then the buffered input is appended after the head.
	b.Commit(digestHead("summary of a.."), TailTokensBudget(msgs, 0))

	got := b.Render()
	if len(got) != 2 {
		t.Fatalf("expected digest + buffered input, got %d: %+v", len(got), got)
	}
	if !strings.Contains(got[0].Content[0].Text, "summary of a..") {
		t.Fatalf("digest head missing: %+v", got[0])
	}
	if len(got[1].Content) == 0 || got[1].Content[0].Text != "during-edit" {
		t.Fatalf("buffered Apply input should be merged after digest: %+v", got[1])
	}
}

// TestAbortEditPreserves verifies AbortEdit clears the editing state and the
// transcript keeps its prior content (buffered inputs are preserved for a
// later commit, not silently dropped into the visible transcript).
func TestAbortEditPreserves(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})

	b.BeginEdit()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("during")}})
	b.AbortEdit()

	// Abort: no digest applied; the visible transcript is unchanged.
	got := b.Render()
	if len(got) != 1 || got[0].Content[0].Text != "a" {
		t.Fatalf("abort should leave transcript unchanged, got %+v", got)
	}
}

// TestSanitizeDanglingToolCalls verifies tool_calls are stripped from assistant
// messages lacking a following tool_result, while paired calls are kept.
func TestSanitizeDanglingToolCalls(t *testing.T) {
	// Dangling meta tool call (no following tool result): the tool_calls block
	// is dropped, thinking/text kept.
	msgs := []llm.Message{{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "think"},
			toolCall("c1", "context.compress"),
			{Type: llm.ContentText, Text: "text"},
		},
	}}
	sanitizeDanglingToolCalls(msgs)
	if len(msgs[0].Content) != 2 {
		t.Fatalf("want 2 blocks (thinking+text), got %d", len(msgs[0].Content))
	}
	for _, b := range msgs[0].Content {
		if b.Type == llm.ContentToolCall {
			t.Fatal("dangling tool_call not stripped")
		}
	}

	// Paired tool call (followed by a tool result): kept.
	msgs = []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{toolCall("c2", "bash")}},
		{Role: llm.RoleToolResult, ToolCallID: "c2", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}
	sanitizeDanglingToolCalls(msgs)
	if len(msgs[0].Content) != 1 || msgs[0].Content[0].Type != llm.ContentToolCall {
		t.Fatal("paired tool_call must be kept")
	}
}

// TestCommitStripsDanglingMetaToolCall verifies a compaction that keeps a
// meta tool call (which never produces a result) in its tail yields a valid
// transcript: the tool_calls block is stripped after the edit.
func TestCommitStripsDanglingMetaToolCall(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hi")}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{toolCall("m1", "context.compress")},
	}})

	msgs := b.BeginEdit()
	b.Commit(digestHead("digest"), TailTokensBudget(msgs, 1))
	msgs = b.Render()
	if len(msgs) != 2 {
		t.Fatalf("got %d messages, want 2 (digest + assistant)", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != llm.RoleAssistant {
		t.Fatalf("last message role = %q, want assistant", last.Role)
	}
	if len(last.Content) != 0 {
		t.Fatalf("dangling meta tool_call survived Commit: %+v", last.Content)
	}
}

// ── payload truncation ──

// TestPayloadTruncationToolResult verifies an oversized tool result is capped
// to the transcript's payload limit: head kept, truncation note appended,
// original size carried, and the kept text + note fit within the cap.
func TestPayloadTruncationToolResult(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent(strings.Repeat("x", 1000))})

	got := b.Render()
	if len(got) != 1 {
		t.Fatalf("got %d messages, want 1", len(got))
	}
	text := got[0].Content[0].Text
	if !strings.Contains(text, "[truncated, kept") {
		t.Fatalf("oversized tool result must carry a truncation note: %q", text)
	}
	if !strings.Contains(text, "of 1000 bytes") {
		t.Fatalf("note must carry the original size: %q", text)
	}
	if len(text) > 64 {
		t.Fatalf("truncated payload exceeds cap: %d bytes > 64", len(text))
	}
	if !strings.HasPrefix(text, strings.Repeat("x", 1)) {
		t.Fatalf("truncated payload must keep the head: %q", text)
	}
}

// TestPayloadTruncationRuneSafe verifies the byte-based cut never splits a
// multi-byte UTF-8 rune (e.g. Chinese).
func TestPayloadTruncationRuneSafe(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(32))
	b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("中", 100))}})

	text := b.Render()[0].Content[0].Text
	if !utf8.ValidString(text) {
		t.Fatalf("truncated payload must not split UTF-8: %q", text)
	}
	if !strings.Contains(text, "[truncated, kept") {
		t.Fatalf("oversized input must be truncated: %q", text)
	}
}

// TestPayloadTruncationInput verifies an oversized external input message is
// capped the same way as a tool result.
func TestPayloadTruncationInput(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("y", 200))}})

	text := b.Render()[0].Content[0].Text
	if !strings.Contains(text, "[truncated, kept") || len(text) > 64 {
		t.Fatalf("oversized input not truncated: %q (%d bytes)", text, len(text))
	}
}

// TestPayloadTruncationLateResult verifies an oversized late-arriving tool
// result is capped as well.
func TestPayloadTruncationLateResult(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	b.Apply(LateResultPatch{CallID: "c1", Name: "bash", Content: resultContent(strings.Repeat("z", 300)), Cause: "timeout"})

	msgs := b.Render()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	// The late result is a user message: a leading label block then the outcome
	// content, whose oversized text is what gets truncated.
	if len(msgs[0].Content) != 2 {
		t.Fatalf("content blocks = %d, want label + result: %+v", len(msgs[0].Content), msgs[0].Content)
	}
	text := msgs[0].Content[1].Text
	if !strings.Contains(text, "[truncated, kept") || len(text) > 64 {
		t.Fatalf("oversized late result not truncated: %q (%d bytes)", text, len(text))
	}
}

// TestPayloadNotTruncatedAssistantOutput verifies model-produced output is
// applied verbatim: truncation is for external payloads only.
func TestPayloadNotTruncatedAssistantOutput(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	big := strings.Repeat("a", 500)
	b.Apply(AssistantOutputPatch{Message: assistantMsg(big)})

	got := b.Render()
	if len(got) != 1 || got[0].Content[0].Text != big {
		t.Fatalf("assistant output must be preserved verbatim: %+v", got)
	}
}

// TestPayloadUnderLimitUntouched verifies payloads within the cap pass through
// unchanged.
func TestPayloadUnderLimitUntouched(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	small := "ok"
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent(small)})

	got := b.Render()
	if len(got) != 1 || got[0].Content[0].Text != small {
		t.Fatalf("under-limit payload must be untouched: %+v", got)
	}
}

// TestPayloadDefaultLimit verifies the default transcript caps over-limit
// payloads at DefaultMaxPayloadBytes, and that max <= 0 falls back to it.
func TestPayloadDefaultLimit(t *testing.T) {
	for _, b := range []*AccumulateTranscript{
		NewAccumulateTranscript(),
		NewAccumulateTranscript(WithMaxPayloadBytes(0)),
		NewAccumulateTranscript(WithMaxPayloadBytes(-1)),
	} {
		b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("x", DefaultMaxPayloadBytes+1))}})
		text := b.Render()[0].Content[0].Text
		if !strings.Contains(text, "[truncated, kept") {
			t.Fatalf("default cap must truncate over-limit payload")
		}
		if len(text) > DefaultMaxPayloadBytes {
			t.Fatalf("truncated payload exceeds default cap: %d > %d", len(text), DefaultMaxPayloadBytes)
		}
	}
}

// TestPayloadTruncationDuringEdit verifies inputs buffered across an edit are
// truncated too — a large payload must not bypass the cap through the edit
// buffer.
func TestPayloadTruncationDuringEdit(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})

	msgs := b.BeginEdit()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("q", 300))}})
	b.Commit(digestHead("digest"), TailTokensBudget(msgs, 0))

	got := b.Render()
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2 (digest + buffered)", len(got))
	}
	text := got[1].Content[0].Text
	if !strings.Contains(text, "[truncated, kept") || len(text) > 64 {
		t.Fatalf("buffered input during edit must be truncated: %q (%d bytes)", text, len(text))
	}
}

// TestAnchoredOutputLandsBeforeMidRoundInput verifies a round's output can be
// inserted at the cursor it was built from: the assistant message and its tool
// placeholders land before an input that arrived while the round was in
// flight, keeping the transcript's causal order honest.
func TestAnchoredOutputLandsBeforeMidRoundInput(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("first")}})
	cursor := 1
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("mid")}})

	b.Apply(AssistantOutputPatch{Message: assistantMsg("answer"), Before: &cursor})
	ph := cursor + 1
	b.Apply(ToolPlaceholdersPatch{
		Calls:  []llm.ContentBlock{toolCall("c1", "bash")},
		Before: &ph,
	})

	got := b.Render()
	if len(got) != 4 {
		t.Fatalf("got %d messages, want 4: %+v", len(got), got)
	}
	if got[0].Content[0].Text != "first" || got[1].Content[0].Text != "answer" {
		t.Fatalf("leading order = %q, %q; want first, answer",
			got[0].Content[0].Text, got[1].Content[0].Text)
	}
	if got[2].Role != llm.RoleToolResult || got[2].ToolCallID != "c1" {
		t.Fatalf("placeholder should follow the assistant output: %+v", got[2])
	}
	if got[3].Content[0].Text != "mid" {
		t.Fatalf("mid-round input must stay after the output, got %q", got[3].Content[0].Text)
	}
}

// TestMarkGenerationChangesOnRewrite verifies an edit commit bumps the
// generation, so a cursor recorded before it cannot be used for insertion.
func TestMarkGenerationChangesOnRewrite(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("first")}})
	cursor, gen := b.Mark()
	if cursor != 1 {
		t.Fatalf("mark cursor = %d, want 1", cursor)
	}

	b.BeginEdit()
	b.Commit(digestHead("digest"), nil)
	if _, after := b.Mark(); after == gen {
		t.Fatal("a rewrite must change the transcript generation")
	}
}

// TestFormatDuration pins the compact span vocabulary: sub-second in ms,
// sub-minute in one-decimal seconds, then m/s and h/m.
func TestFormatDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{400 * time.Microsecond, "<1ms"},
		{320 * time.Millisecond, "320ms"},
		{1500 * time.Millisecond, "1.5s"},
		{59*time.Second + 900*time.Millisecond, "59.9s"},
		{3*time.Minute + 12*time.Second, "3m12s"},
		{90 * time.Minute, "1h30m"},
	}
	for _, c := range cases {
		if got := formatDuration(c.in); got != c.want {
			t.Errorf("formatDuration(%s) = %q, want %q", c.in, got, c.want)
		}
	}
}

// footerText returns the trailing elapsed footer block of a message, or "".
func footerText(m llm.Message) string {
	for _, b := range m.Content {
		if strings.Contains(b.Text, "[elapsed ") {
			return b.Text
		}
	}
	return ""
}

// TestToolResultElapsedFooter verifies a resolved call with a measured
// duration gets a trailing footer block, and a zero duration adds nothing.
func TestToolResultElapsedFooter(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent("ok"), Duration: 1500 * time.Millisecond})

	got := b.Render()
	if n := len(got[0].Content); n != 2 {
		t.Fatalf("result with duration should carry 2 blocks, got %d: %+v", n, got[0].Content)
	}
	if f := footerText(got[0]); f != "\n\n[elapsed 1.5s]" {
		t.Fatalf("footer = %q, want %q", f, "\n\n[elapsed 1.5s]")
	}

	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c2", "read")}})
	b.Apply(ToolResultPatch{CallID: "c2", Name: "read", Content: resultContent("ok")})
	if n := len(b.Render()[1].Content); n != 1 {
		t.Fatalf("zero duration must add no footer, got %d blocks", n)
	}
}

// TestToolResultElapsedSurvivesTruncation verifies the footer is its own block
// so payload truncation (which trims oversized blocks) never eats it.
func TestToolResultElapsedSurvivesTruncation(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(100))
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash",
		Content: resultContent(strings.Repeat("x", 500)), Duration: 2 * time.Second})

	m := b.Render()[0]
	if f := footerText(m); f != "\n\n[elapsed 2.0s]" {
		t.Fatalf("footer lost after truncation: %+v", m.Content)
	}
	if !strings.Contains(m.Content[0].Text, "truncated") {
		t.Fatalf("payload should have been truncated: %q", m.Content[0].Text)
	}
}

// TestLateResultElapsedFooter verifies a late result words its footer as
// "since dispatch" (the span may include parked time), and the duration is
// carried through the buffered (edit-in-progress) path too.
func TestLateResultElapsedFooter(t *testing.T) {
	b := NewAccumulateTranscript()
	b.BeginEdit() // late results arriving during an edit are buffered
	b.Apply(LateResultPatch{CallID: "c1", Name: "bash", Content: resultContent("late"),
		Cause: "timeout", Duration: 3 * time.Minute})
	b.Commit(nil, nil)

	msgs := b.Render()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	if f := footerText(msgs[0]); f != "\n\n[elapsed 3m0s since dispatch]" {
		t.Fatalf("late footer = %q", f)
	}
}
