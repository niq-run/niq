package transcript

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func tc(id, name string) llm.ContentBlock {
	return llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: id, ToolName: name, ToolArguments: `{}`}
}

func tr(id, text string) llm.Message {
	return llm.Message{Role: llm.RoleToolResult, ToolCallID: id, ToolName: "bash",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}}}
}

func asst(blocks ...llm.ContentBlock) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: blocks}
}

func usr(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}}}
}

func TestValidateAndRepairCleanTranscriptUntouched(t *testing.T) {
	msgs := []llm.Message{usr("hi"), asst(llm.ContentBlock{Type: llm.ContentText, Text: "a"}, tc("c1", "bash")), tr("c1", "ok")}
	out, rep := ValidateAndRepair(msgs)
	if !rep.Clean() {
		t.Fatalf("clean transcript reported %s", rep.Summary())
	}
	if len(out) != len(msgs) {
		t.Fatalf("len = %d, want %d", len(out), len(msgs))
	}
}

func TestValidateAndRepairDuplicateIDsRenamedWithPair(t *testing.T) {
	msgs := []llm.Message{
		usr("hi"),
		asst(tc("dup", "bash")), tr("dup", "one"),
		asst(tc("dup", "bash")), tr("dup", "two"),
		// an existing id in the reserved repair namespace must be skipped
		asst(tc("niq_fix_1", "bash")), tr("niq_fix_1", "three"),
	}
	out, rep := ValidateAndRepair(msgs)
	if len(rep.Fatal) != 0 {
		t.Fatalf("fatal: %s", rep.Summary())
	}
	seen := map[string]bool{}
	for _, m := range out {
		for _, b := range m.Content {
			if b.Type != llm.ContentToolCall {
				continue
			}
			if b.ToolCallID == "" || seen[b.ToolCallID] {
				t.Fatalf("duplicate/empty call id %q survived", b.ToolCallID)
			}
			seen[b.ToolCallID] = true
		}
	}
	// The second pair got a fresh id distinct from the reserved niq_fix_1.
	var secondID string
	for _, b := range out[3].Content {
		if b.Type == llm.ContentToolCall {
			secondID = b.ToolCallID
		}
	}
	if secondID == "" || secondID == "dup" || secondID == "niq_fix_1" {
		t.Fatalf("second duplicate call id = %q, want fresh non-reserved id", secondID)
	}
	if out[4].ToolCallID != secondID {
		t.Fatalf("result id = %q, want %q (paired with renamed call)", out[4].ToolCallID, secondID)
	}
	if len(rep.Repaired) == 0 || !strings.Contains(rep.Summary(), string(RepairDuplicateCallID)) {
		t.Fatalf("report = %s, want %s", rep.Summary(), RepairDuplicateCallID)
	}
}

func TestValidateAndRepairMissingIDPositionalPair(t *testing.T) {
	msgs := []llm.Message{
		asst(tc("", "bash")),
		{Role: llm.RoleToolResult, Content: nil}, // empty result id + empty content
	}
	out, rep := ValidateAndRepair(msgs)
	callID := out[0].Content[0].ToolCallID
	if callID == "" {
		t.Fatal("missing call id not assigned")
	}
	if out[1].ToolCallID != callID {
		t.Fatalf("result id = %q, want paired %q", out[1].ToolCallID, callID)
	}
	if len(out[1].Content) == 0 || out[1].Content[0].Text != "[empty tool result]" {
		t.Fatalf("empty tool result content = %+v, want placeholder text", out[1].Content)
	}
	for _, k := range []RepairIssueKind{RepairMissingCallID, RepairEmptyToolResult} {
		if !strings.Contains(rep.Summary(), string(k)) {
			t.Fatalf("report %q missing %s", rep.Summary(), k)
		}
	}
}

func TestValidateAndRepairReordersResultPermutation(t *testing.T) {
	msgs := []llm.Message{
		asst(tc("c1", "a"), tc("c2", "b")),
		tr("c2", "two"), tr("c1", "one"),
	}
	out, rep := ValidateAndRepair(msgs)
	if out[1].ToolCallID != "c1" || out[2].ToolCallID != "c2" {
		t.Fatalf("results not reordered to call order: %q, %q", out[1].ToolCallID, out[2].ToolCallID)
	}
	if !strings.Contains(rep.Summary(), string(RepairToolResultsReordered)) {
		t.Fatalf("report = %s, want reorder", rep.Summary())
	}
}

func TestValidateAndRepairMismatchedCountsDropsCallAndConvertsOrphan(t *testing.T) {
	// Two calls, one result, plus a standalone orphan result later.
	msgs := []llm.Message{
		asst(llm.ContentBlock{Type: llm.ContentText, Text: "let me"}, tc("c1", "a"), tc("c2", "b")),
		tr("c1", "one"),
		usr("between"),
		tr("ghost", "late"),
	}
	out, rep := ValidateAndRepair(msgs)
	if len(out) != 4 {
		t.Fatalf("len = %d, want 4 (assistant, result, user, converted orphan): %+v", len(out), out)
	}
	// c2 was dropped from the assistant content, text kept.
	calls := 0
	for _, b := range out[0].Content {
		if b.Type == llm.ContentToolCall {
			calls++
			if b.ToolCallID != "c1" {
				t.Fatalf("unexpected surviving call %q", b.ToolCallID)
			}
		}
	}
	if calls != 1 {
		t.Fatalf("surviving calls = %d, want 1", calls)
	}
	// The orphan became an ordinary user message carrying the header.
	orphan := out[3]
	if orphan.Role != llm.RoleUser || !strings.Contains(orphan.Content[0].Text, "ghost") {
		t.Fatalf("orphan = %+v, want user message naming ghost", orphan)
	}
	for _, k := range []RepairIssueKind{RepairMissingToolResult, RepairOrphanToolResult} {
		if !strings.Contains(rep.Summary(), string(k)) {
			t.Fatalf("report %q missing %s", rep.Summary(), k)
		}
	}
}

func TestValidateAndRepairDropsEmptyDanglingAssistant(t *testing.T) {
	msgs := []llm.Message{
		usr(""),
		asst(tc("dangling", "context.compress")), // no result -> call dropped, assistant empty -> dropped
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "   "}}},
	}
	out, rep := ValidateAndRepair(msgs)
	if len(out) != 0 {
		t.Fatalf("out = %+v, want empty", out)
	}
	if len(rep.Repaired) < 3 {
		t.Fatalf("report = %s, want drops recorded", rep.Summary())
	}
}

func TestValidateAndRepairFatalRoleAndCopyOnWrite(t *testing.T) {
	orig := []llm.Message{
		{Role: llm.Role("bogus"), Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "?"}}},
		asst(tc("dup", "a")), tr("dup", "one"),
		asst(tc("dup", "b")), tr("dup", "two"),
	}
	origSecondCall := orig[3].Content[0].ToolCallID
	out, rep := ValidateAndRepair(orig)
	if len(rep.Fatal) == 0 || rep.Fatal[0].Kind != RepairInvalidRole {
		t.Fatalf("fatal = %+v, want invalid_role", rep.Fatal)
	}
	if len(out) != 4 {
		t.Fatalf("out len = %d, want 4 without the bogus role", len(out))
	}
	// Copy-on-write: the input's content block was not mutated.
	if orig[3].Content[0].ToolCallID != origSecondCall || origSecondCall != "dup" {
		t.Fatalf("input mutated: %q, want dup", orig[3].Content[0].ToolCallID)
	}
	if out[2].Content[0].ToolCallID == "dup" {
		t.Fatalf("repaired output kept duplicate id %q", out[2].Content[0].ToolCallID)
	}
}

// TestValidateAndRepairRandomTranscripts checks the invariants hold after
// repair for randomly damaged message lists: every call has a unique non-empty
// id, exactly one immediately-following result in call order, no orphans, no
// empty messages, no unknown roles.
func TestValidateAndRepairRandomTranscripts(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	ids := []string{"", "a", "b", "a", "niq_fix_1"}
	names := []string{"bash", "", "read"}
	for iter := 0; iter < 300; iter++ {
		var msgs []llm.Message
		n := 1 + rng.Intn(8)
		for i := 0; i < n; i++ {
			switch rng.Intn(5) {
			case 0:
				text := ""
				if rng.Intn(2) == 0 {
					text = "u"
				}
				msgs = append(msgs, usr(text))
			case 1:
				msgs = append(msgs, asst(llm.ContentBlock{Type: llm.ContentText, Text: "t"}))
			case 2:
				calls := 1 + rng.Intn(2)
				var blocks []llm.ContentBlock
				for k := 0; k < calls; k++ {
					blocks = append(blocks, tc(ids[rng.Intn(len(ids))], names[rng.Intn(len(names))]))
				}
				msgs = append(msgs, asst(blocks...))
			case 3:
				msgs = append(msgs, tr(ids[rng.Intn(len(ids))], "r"))
			default:
				msgs = append(msgs, llm.Message{Role: llm.RoleToolResult, ToolCallID: ids[rng.Intn(len(ids))], Content: nil})
			}
		}
		out, rep := ValidateAndRepair(msgs)
		if len(rep.Fatal) != 0 {
			t.Fatalf("iter %d: unexpected fatal %s", iter, rep.Summary())
		}
		assertTranscriptInvariants(t, iter, out)
	}
}

func assertTranscriptInvariants(t *testing.T, iter int, msgs []llm.Message) {
	t.Helper()
	used := map[string]bool{}
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		switch m.Role {
		case llm.RoleSystem, llm.RoleUser:
			if !contentHasPayload(m.Content) {
				t.Fatalf("iter %d: empty %s message at %d", iter, m.Role, i)
			}
		case llm.RoleAssistant:
			if !contentHasPayload(m.Content) {
				t.Fatalf("iter %d: empty assistant at %d", iter, i)
			}
			var callIDs []string
			for _, b := range m.Content {
				if b.Type != llm.ContentToolCall {
					continue
				}
				if b.ToolCallID == "" || used[b.ToolCallID] {
					t.Fatalf("iter %d: bad/duplicate call id %q at %d", iter, b.ToolCallID, i)
				}
				used[b.ToolCallID] = true
				callIDs = append(callIDs, b.ToolCallID)
			}
			for k, cid := range callIDs {
				j := i + 1 + k
				if j >= len(msgs) || msgs[j].Role != llm.RoleToolResult || msgs[j].ToolCallID != cid {
					t.Fatalf("iter %d: call %q at %d not answered by result at %d", iter, cid, i, j)
				}
			}
			i += len(callIDs)
		case llm.RoleToolResult:
			t.Fatalf("iter %d: orphan tool_result at %d", iter, i)
		default:
			t.Fatalf("iter %d: invalid role %q at %d", iter, m.Role, i)
		}
	}
}
