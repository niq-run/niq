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
// FoldHead: a single user message carrying the digest under the [context
// digest] marker (mirroring what the worker's compactor builds).
func digestHead(text string) []llm.Message {
	return []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "[context digest] " + text}}}}
}

// foldAs runs a full fork → fold cycle the way a compactor does, with no
// positional write owed (writeAt = -1).
func foldAs(b *AccumulateTranscript, head []llm.Message, tailTokens int) FoldResult {
	f := b.Fork(-1)
	return b.FoldHead(f, head, tailTokens)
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

// TestFoldAppliesDigestAndKeepsTail verifies FoldHead replaces everything
// before the retained tail with a digest message, keeps the tail within the
// token budget (not a fixed count), preserves order, and is a no-op when the
// whole transcript already fits within the budget.
func TestFoldAppliesDigestAndKeepsTail(t *testing.T) {
	b := NewAccumulateTranscript()
	for i := 0; i < 5; i++ {
		b.Apply(InputPatch{Messages: []llm.Message{userMsg(fmt.Sprintf("m%d", i))}})
	}
	// Each "mN" message estimates evenly; a budget covering ~2 of them retains
	// exactly the newest two (the budget, not a count, bounds the tail).
	twoMsgTokens := estimateMessageTokens(userMsg("m0")) * 2

	res := foldAs(b, digestHead("summary of m0-m2"), twoMsgTokens)
	if !res.Applied || res.Cut != 3 || res.Kept != 3 {
		t.Fatalf("fold result = %+v, want applied with cut=3 kept=3", res)
	}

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

	// No-op when everything fits in the budget: nothing folded, no head applied,
	// and the generation must not advance (a warm prompt cache survives).
	_, before := b.Mark()
	res = foldAs(b, digestHead("should not apply"), estimateMessageTokens(userMsg("m0"))*10)
	if res.Applied || res.Stale {
		t.Fatalf("fold within budget must be a no-op, got %+v", res)
	}
	if len(b.Render()) != 3 {
		t.Fatal("fold within budget must not change the transcript")
	}
	if _, after := b.Mark(); after != before {
		t.Fatal("a no-op fold must not advance the generation")
	}
}

// TestFoldAlignsCutToPairing verifies the cut never leaves orphan tool_results
// at the tail head: a budget that would cut between an assistant(tool_calls)
// and its placeholder pulls the assistant into the tail.
func TestFoldAlignsCutToPairing(t *testing.T) {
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
	foldAs(b, digestHead("digest"), 1)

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

// TestFoldBudgetKeepsToolPairingTogether verifies the token-budget cut snaps
// back to include an assistant tool_call when a small budget would otherwise
// retain an orphan tool_result at the tail head. The tail must never split a
// tool call from its results, even if that keeps slightly more than the budget.
func TestFoldBudgetKeepsToolPairingTogether(t *testing.T) {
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
	foldAs(b, digestHead("digest"), tailBudget)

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

// TestFoldTurnsThePage verifies tailTokens <= 0 starts a fresh episode from the
// digest alone.
func TestFoldTurnsThePage(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
	b.Apply(AssistantOutputPatch{Message: assistantMsg("b")})

	foldAs(b, digestHead("episode summary"), 0)

	got := b.Render()
	if len(got) != 1 {
		t.Fatalf("got %d messages, want 1 (digest only)", len(got))
	}
	if !strings.Contains(got[0].Content[0].Text, "episode summary") {
		t.Fatalf("digest missing: %+v", got[0])
	}
}

// TestForkKeepsLiveWrites verifies a live fork changes nothing about Apply:
// a tool result landing on a pending placeholder is written in place
// immediately, the fence keeps that turn intact, and the fold preserves it.
func TestForkKeepsLiveWrites(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("b")}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{toolCall("c1", "bash")},
	}})
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})

	f := b.Fork(-1) // the summary starts here; the result arrives meanwhile
	if f.Safe() != 3 {
		t.Fatalf("fence = %d, want 3 (the pending placeholder's index)", f.Safe())
	}
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent("R")})
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("during")}})

	// The fork's view is the pre-write snapshot: the placeholder, not the result.
	if got := f.Messages(); !strings.Contains(got[3].Content[0].Text, "[pending]") {
		t.Fatalf("fork must be a snapshot: %+v", got[3])
	}

	res := b.FoldHead(f, digestHead("digest"), 0)
	if !res.Applied {
		t.Fatalf("fold should apply, got %+v", res)
	}
	if res.Cut != 2 {
		t.Fatalf("fold must stop at the fence, cut = %d, want 2", res.Cut)
	}
	got := b.Render()
	// digest + the whole current turn (assistant, resolved result) + the input.
	if len(got) != 4 {
		t.Fatalf("got %d messages, want 4 (digest + current turn): %+v", len(got), got)
	}
	if got[0].Role != llm.RoleUser || !strings.Contains(got[0].Content[0].Text, "digest") {
		t.Fatalf("digest head missing: %+v", got[0])
	}
	if got[2].Role != llm.RoleToolResult || got[2].Content[0].Text != "R" {
		t.Fatalf("the result that arrived during the fork must be preserved: %+v", got[2])
	}
	if got[3].Content[0].Text != "during" {
		t.Fatalf("live write lost: %+v", got[3])
	}
}

// TestForkFoldsSettledTail verifies the anti-deadlock property: a large but
// settled newest turn is foldable. Nothing about "the last turn" is protected —
// only what can still change.
func TestForkFoldsSettledTail(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("older")}})
	// The newest content: a huge input and a huge resolved tool result, both
	// final. If the fence were "the last turn", this would fold nothing.
	b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("big ", 200))}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{toolCall("c1", "bash")},
	}})
	b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent(strings.Repeat("R", 400))})

	f := b.Fork(-1)
	if f.Safe() != 4 {
		t.Fatalf("fence = %d, want 4 (nothing is pending, nothing is in flight)", f.Safe())
	}
	res := b.FoldHead(f, digestHead("digest"), 0)
	if !res.Applied || res.Cut != 4 {
		t.Fatalf("a settled tail must be foldable, got %+v", res)
	}
	if got := b.Render(); len(got) != 1 {
		t.Fatalf("everything settled should fold into the digest, got %+v", got)
	}
}

// TestForkFencesAtTheRoundCursor verifies the caller's fence: an in-flight
// round that will insert at a cursor caps the fold at that cursor, so its
// output can never be folded away.
func TestForkFencesAtTheRoundCursor(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("b")}})

	// The round was built when the transcript was 2 messages long and will
	// insert its output there.
	f := b.Fork(2)
	if f.Safe() != 2 {
		t.Fatalf("fence = %d, want 2", f.Safe())
	}
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("arrived during the round")}})
	at := 2
	b.Apply(AssistantOutputPatch{Message: assistantMsg("late output"), Before: &at})

	res := b.FoldHead(f, digestHead("digest"), 0)
	if res.Cut != 2 {
		t.Fatalf("cut = %d, want 2 (the fence)", res.Cut)
	}
	got := b.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(got), got)
	}
	if got[1].Content[0].Text != "late output" || got[2].Content[0].Text != "arrived during the round" {
		t.Fatalf("the round's output and the mid-round input must survive in order: %+v", got)
	}
}

// TestFoldStaleAfterRewrite verifies a fold taken before a rewrite is dropped:
// the digest describes history that no longer exists.
func TestFoldStaleAfterRewrite(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a"), userMsg("b")}})

	stale := b.Fork(-1)
	foldAs(b, digestHead("first"), 0) // rewrites the transcript, bumping generation

	res := b.FoldHead(stale, digestHead("second"), 0)
	if !res.Stale || res.Applied {
		t.Fatalf("a fold across a rewrite must be stale, got %+v", res)
	}
	got := b.Render()
	if len(got) != 1 || !strings.Contains(got[0].Content[0].Text, "first") {
		t.Fatalf("stale fold must not touch the transcript: %+v", got)
	}
}

// TestForkIsPureRead verifies a live fork does not change how Apply behaves:
// insertions and in-place replacements land exactly as they would without it.
func TestForkIsPureRead(t *testing.T) {
	plain := NewAccumulateTranscript()
	forked := NewAccumulateTranscript()
	for _, b := range []*AccumulateTranscript{plain, forked} {
		b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})
		b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
	}
	forked.Fork(-1) // held for the rest of the test
	before := 0
	for _, b := range []*AccumulateTranscript{plain, forked} {
		b.Apply(AssistantOutputPatch{Message: assistantMsg("out"), Before: &before})
		b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent("R")})
	}
	got := forked.Render()
	want := plain.Render()
	if len(got) != len(want) {
		t.Fatalf("a live fork changed Apply: %d vs %d messages", len(got), len(want))
	}
	for i := range got {
		if got[i].Role != want[i].Role || got[i].Content[0].Text != want[i].Content[0].Text {
			t.Fatalf("a live fork changed message %d: %+v vs %+v", i, got[i], want[i])
		}
	}
}

func TestValidateRepairsDanglingToolCalls(t *testing.T) {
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
	out, rep := ValidateAndRepair(msgs)
	if len(out) != 1 || len(out[0].Content) != 2 {
		t.Fatalf("want 1 assistant with 2 blocks (thinking+text), got %+v (report %s)", out, rep.Summary())
	}
	for _, b := range out[0].Content {
		if b.Type == llm.ContentToolCall {
			t.Fatal("dangling tool_call not stripped")
		}
	}
	if !strings.Contains(rep.Summary(), string(RepairMissingToolResult)) {
		t.Fatalf("report = %s, want missing tool result", rep.Summary())
	}

	// Paired tool call (followed by its tool result): kept.
	msgs = []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{toolCall("c2", "bash")}},
		{Role: llm.RoleToolResult, ToolCallID: "c2", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}
	out, _ = ValidateAndRepair(msgs)
	if len(out) != 2 || out[0].Content[0].Type != llm.ContentToolCall || out[0].Content[0].ToolCallID != "c2" {
		t.Fatalf("paired tool_call must be kept, got %+v", out)
	}
}

// TestFoldStripsDanglingMetaToolCall verifies a compaction that keeps a
// meta tool call (which never produces a result) in its tail yields a valid
// transcript: the dangling tool_calls block is stripped after the fold and the
// now-empty assistant message is dropped by the structural repairer.
func TestFoldStripsDanglingMetaToolCall(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hi")}})
	b.Apply(AssistantOutputPatch{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{toolCall("m1", "context.compress")},
	}})

	foldAs(b, digestHead("digest"), 1)
	msgs := b.Render()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1 (digest; empty assistant dropped)", len(msgs))
	}
	if msgs[0].Role != llm.RoleUser || len(msgs[0].Content) == 0 {
		t.Fatalf("remaining message = %+v, want the digest", msgs[0])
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

// TestPayloadTruncationDuringFork verifies payloads that land while a fork is
// live are truncated the same way — a large payload must not bypass the cap
// because a compaction is running.
func TestPayloadTruncationDuringFork(t *testing.T) {
	b := NewAccumulateTranscript(WithMaxPayloadBytes(64))
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("a")}})

	f := b.Fork(-1)
	b.Apply(InputPatch{Messages: []llm.Message{userMsg(strings.Repeat("q", 300))}})
	b.FoldHead(f, digestHead("digest"), 0)

	got := b.Render()
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2 (digest + live write)", len(got))
	}
	text := got[1].Content[0].Text
	if !strings.Contains(text, "[truncated, kept") || len(text) > 64 {
		t.Fatalf("input during a fork must be truncated: %q (%d bytes)", text, len(text))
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

// TestMarkGenerationChangesOnRewrite verifies a fold bumps the generation, so a
// cursor recorded before it cannot be used for insertion.
func TestMarkGenerationChangesOnRewrite(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("first")}})
	cursor, gen := b.Mark()
	if cursor != 1 {
		t.Fatalf("mark cursor = %d, want 1", cursor)
	}

	foldAs(b, digestHead("digest"), 0)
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
// "since dispatch" (the span may include parked time), and that a late result
// arriving while a fork is live still lands (it is append-only, so the fold
// keeps it).
func TestLateResultElapsedFooter(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Fork(-1) // a late result arriving during a compaction must not be lost
	b.Apply(LateResultPatch{CallID: "c1", Name: "bash", Content: resultContent("late"),
		Cause: "timeout", Duration: 3 * time.Minute})

	msgs := b.Render()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	if f := footerText(msgs[0]); f != "\n\n[elapsed 3m0s since dispatch]" {
		t.Fatalf("late footer = %q", f)
	}
}

// TestStabilityClassification pins the maintenance contract behind the fence:
// the sealed patch algebra has exactly one property that matters for a fold —
// whether a variant can still change history that already exists. The two
// "yes" kinds (a positional insert from a round, an in-place placeholder
// replacement) are what Fork's `safe` boundary accounts for; everything else
// only appends. Adding a variant that rewrites history without extending the
// fence rule must fail here.
func TestStabilityClassification(t *testing.T) {
	newFixture := func() *AccumulateTranscript {
		b := NewAccumulateTranscript()
		b.Apply(InputPatch{Messages: []llm.Message{userMsg("old")}})
		b.Apply(AssistantOutputPatch{Message: llm.Message{
			Role: llm.RoleAssistant, StopReason: "tool_calls",
			Content: []llm.ContentBlock{toolCall("c1", "bash")},
		}})
		b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c1", "bash")}})
		return b
	}

	cases := []struct {
		name       string
		apply      func(b *AccumulateTranscript)
		rewrites   bool // can it change history that already exists?
		positional bool // is it the in-flight round's positional insert?
	}{
		{"InputPatch", func(b *AccumulateTranscript) {
			b.Apply(InputPatch{Messages: []llm.Message{userMsg("new")}})
		}, false, false},
		{"LateResultPatch", func(b *AccumulateTranscript) {
			b.Apply(LateResultPatch{CallID: "c1", Name: "bash", Content: resultContent("late"), Cause: "timeout"})
		}, false, false},
		{"AssistantOutputPatch", func(b *AccumulateTranscript) {
			at := 1
			b.Apply(AssistantOutputPatch{Message: assistantMsg("out"), Before: &at})
		}, true, true},
		{"PartialOutputPatch", func(b *AccumulateTranscript) {
			at := 1
			b.Apply(PartialOutputPatch{Message: assistantMsg("partial"), Before: &at})
		}, true, true},
		{"ToolPlaceholdersPatch", func(b *AccumulateTranscript) {
			at := 1
			b.Apply(ToolPlaceholdersPatch{Calls: []llm.ContentBlock{toolCall("c2", "bash")}, Before: &at})
		}, true, true},
		{"ToolResultPatch", func(b *AccumulateTranscript) {
			b.Apply(ToolResultPatch{CallID: "c1", Name: "bash", Content: resultContent("R")})
		}, true, false},
		{"ToolParkedPatch", func(b *AccumulateTranscript) {
			b.Apply(ToolParkedPatch{CallID: "c1", Name: "bash", Cause: "timeout"})
		}, true, false},
	}

	for _, c := range cases {
		b := newFixture()
		before := b.Render()
		f := b.Fork(-1) // the fence for "no positional write owed"
		c.apply(b)
		after := b.Render()

		// "Rewrites history" means the prefix that already existed is no longer
		// the one it was: a replacement, or an insertion that shifted it. A pure
		// append leaves every earlier index untouched.
		changed := len(after) < len(before)
		for i := 0; !changed && i < len(before); i++ {
			if after[i].Role != before[i].Role || after[i].Content[0].Text != before[i].Content[0].Text ||
				after[i].ToolCallID != before[i].ToolCallID {
				changed = true
			}
		}
		if changed != c.rewrites {
			t.Errorf("%s: rewrites history = %v, want %v (the fence rule must match the algebra)",
				c.name, changed, c.rewrites)
		}
		if c.positional && f.Safe() < 0 {
			t.Errorf("%s: a positional insert must be cappable by the caller's writeAt", c.name)
		}
		if c.name == "ToolResultPatch" || c.name == "ToolParkedPatch" {
			if f.Safe() != 2 {
				t.Errorf("%s: the fence must stop at the pending placeholder (got %d, want 2)",
					c.name, f.Safe())
			}
		}
	}
}

// TestRestoreRepairsStructuralDamage verifies Restore runs the structural
// validator: duplicate call ids are renamed together with their paired
// results, and a blob with an uninterpretable role fails the restore.
func TestRestoreRepairsStructuralDamage(t *testing.T) {
	raw := []byte(`{"messages":[
		{"role":"assistant","content":[{"type":"tool_call","tool_call_id":"dup","tool_name":"bash","tool_arguments":"{}"}]},
		{"role":"tool","tool_call_id":"dup","content":[{"type":"text","text":"one"}]},
		{"role":"assistant","content":[{"type":"tool_call","tool_call_id":"dup","tool_name":"bash","tool_arguments":"{}"}]},
		{"role":"tool","tool_call_id":"dup","content":[{"type":"text","text":"two"}]}
	]}`)
	b := NewAccumulateTranscript()
	if err := b.Restore(raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	msgs := b.Render()
	if len(msgs) != 4 {
		t.Fatalf("restored %d messages, want 4: %+v", len(msgs), msgs)
	}
	id0 := msgs[0].Content[0].ToolCallID
	id2 := msgs[2].Content[0].ToolCallID
	if id0 == "" || id2 == "" || id0 == id2 {
		t.Fatalf("duplicate call ids not repaired: %q / %q", id0, id2)
	}
	if msgs[1].ToolCallID != id0 || msgs[3].ToolCallID != id2 {
		t.Fatalf("result pairing not realigned: calls %q/%q results %q/%q", id0, id2, msgs[1].ToolCallID, msgs[3].ToolCallID)
	}

	bad := []byte(`{"messages":[{"role":"bogus","content":[{"type":"text","text":"?"}]}]}`)
	if err := NewAccumulateTranscript().Restore(bad); err == nil {
		t.Fatal("restore of an unknown role must fail instead of trusting the blob")
	}
}

// TestFoldRepairsAcrossTheSeam verifies the fold validates the joined view: a
// dangling tool_call in the digest head is stripped instead of persisted.
func TestFoldRepairsAcrossTheSeam(t *testing.T) {
	b := NewAccumulateTranscript()
	b.Apply(InputPatch{Messages: []llm.Message{userMsg("hi")}})
	head := []llm.Message{{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{toolCall("h1", "bash")},
	}}
	foldAs(b, head, 0)
	for _, m := range b.Render() {
		for _, blk := range m.Content {
			if blk.Type == llm.ContentToolCall {
				t.Fatalf("dangling digest-head call survived fold: %+v", b.Render())
			}
		}
	}
}
