package transcript

import (
	"fmt"
	"sort"
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// Transcript structural contract and its repairer.
//
// This is the one definition of "a message list a provider can replay":
//
//	role in {system, user, assistant, tool_result}
//	no empty message (a tool_result with no payload gets an explicit placeholder)
//	every assistant tool_call has a non-empty, globally unique call id
//	a tool_call is answered by exactly one tool_result, immediately following it
//	(results stay in the call order; no orphan tool_result)
//
// ValidateAndRepair checks those rules and returns a copy-on-write repaired
// view plus a report: repairable anomalies (Repaired) are fixed, issues that
// cannot be interpreted (Fatal) are reported and kept out of the output. Callers
// apply it at the transcript boundaries (Restore, FoldHead, before send) and
// the provider request guard; Apply stays cheap and trusts its sealed patches.

type RepairIssueKind string

const (
	RepairInvalidRole          RepairIssueKind = "invalid_role"
	RepairEmptyMessage         RepairIssueKind = "empty_message_dropped"
	RepairEmptyToolResult      RepairIssueKind = "empty_tool_result_filled"
	RepairMissingCallID        RepairIssueKind = "missing_call_id_assigned"
	RepairDuplicateCallID      RepairIssueKind = "duplicate_call_id_renamed"
	RepairToolResultRealigned  RepairIssueKind = "tool_result_id_realigned"
	RepairToolResultsReordered RepairIssueKind = "tool_results_reordered"
	RepairMissingToolResult    RepairIssueKind = "missing_tool_result_dropped_call"
	RepairOrphanToolResult     RepairIssueKind = "orphan_tool_result_converted"
)

// RepairIssue is one anomaly found by ValidateAndRepair. Index is the position
// in the input list, CallID the id involved (when any).
type RepairIssue struct {
	Kind   RepairIssueKind
	Index  int
	CallID string
	Detail string
}

func (i RepairIssue) String() string {
	s := string(i.Kind)
	if i.CallID != "" {
		s += " call_id=" + i.CallID
	}
	if i.Detail != "" {
		s += " (" + i.Detail + ")"
	}
	return s
}

// RepairReport lists what ValidateAndRepair changed and what it could not.
type RepairReport struct {
	Repaired []RepairIssue
	Fatal    []RepairIssue
}

func (r RepairReport) Clean() bool { return len(r.Repaired) == 0 && len(r.Fatal) == 0 }

// Summary renders counts per kind for logging: "repaired 2
// (duplicate_call_id_renamed=1, missing_tool_result_dropped_call=1)". Empty
// string when clean.
func (r RepairReport) Summary() string {
	if r.Clean() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "repaired %d", len(r.Repaired))
	describe := func(name string, list []RepairIssue) {
		if len(list) == 0 {
			return
		}
		counts := map[RepairIssueKind]int{}
		for _, i := range list {
			counts[i.Kind]++
		}
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, string(k))
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, " %s (", name)
		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s=%d", k, counts[RepairIssueKind(k)])
		}
		b.WriteString(")")
	}
	describe("repaired", r.Repaired)
	describe("fatal", r.Fatal)
	return b.String()
}

func (r *RepairReport) repaired(kind RepairIssueKind, index int, callID, detail string) {
	r.Repaired = append(r.Repaired, RepairIssue{Kind: kind, Index: index, CallID: callID, Detail: detail})
}

func (r *RepairReport) fatal(kind RepairIssueKind, index int, callID, detail string) {
	r.Fatal = append(r.Fatal, RepairIssue{Kind: kind, Index: index, CallID: callID, Detail: detail})
}

// repairedCallIDPrefix names ids synthesized by the validator; it avoids the
// worker's call_<seq> and the provider's niq_fallback_* namespaces by scanning
// every id already present before minting.
const repairedCallIDPrefix = "niq_fix_"

type idAllocator struct {
	reserved map[string]bool
	claimed  map[string]bool
	n        int
}

func newIDAllocator(msgs []llm.Message) *idAllocator {
	a := &idAllocator{reserved: map[string]bool{}, claimed: map[string]bool{}}
	for _, m := range msgs {
		if m.ToolCallID != "" {
			a.reserved[m.ToolCallID] = true
		}
		for _, b := range m.Content {
			if b.Type == llm.ContentToolCall && b.ToolCallID != "" {
				a.reserved[b.ToolCallID] = true
			}
		}
	}
	return a
}

// claim reports whether id can be used as-is (non-empty and not used by an
// earlier kept call); it marks it claimed when it can.
func (a *idAllocator) claim(id string) bool {
	if id == "" || a.claimed[id] {
		return false
	}
	a.claimed[id] = true
	return true
}

func (a *idAllocator) fresh() string {
	for {
		a.n++
		id := fmt.Sprintf("%s%d", repairedCallIDPrefix, a.n)
		if !a.reserved[id] && !a.claimed[id] {
			a.reserved[id] = true
			a.claimed[id] = true
			return id
		}
	}
}

// contentHasPayload reports whether any block carries real data. Empty text,
// empty thinking without signature/metadata, and empty images do not count.
func contentHasPayload(blocks []llm.ContentBlock) bool {
	for _, b := range blocks {
		switch b.Type {
		case llm.ContentText:
			if strings.TrimSpace(b.Text) != "" {
				return true
			}
		case llm.ContentThinking:
			if strings.TrimSpace(b.Text) != "" || b.Signature != "" || b.Redacted ||
				b.ReasoningID != "" || b.ReasoningEncryptedContent != "" {
				return true
			}
		case llm.ContentToolCall:
			return true
		case llm.ContentImage:
			if b.Data != "" || b.MIMEType != "" {
				return true
			}
		default:
			// Unknown block types are treated as payload: dropping data we do
			// not understand is worse than passing it through.
			return true
		}
	}
	return false
}

func messageIsEmpty(m llm.Message) bool { return !contentHasPayload(m.Content) }

func toolCallBlockIndexes(blocks []llm.ContentBlock) []int {
	var out []int
	for i, b := range blocks {
		if b.Type == llm.ContentToolCall {
			out = append(out, i)
		}
	}
	return out
}

func ensureToolResultContent(m llm.Message, idx int, callID string, rep *RepairReport) llm.Message {
	if contentHasPayload(m.Content) {
		return m
	}
	content := append([]llm.ContentBlock(nil), m.Content...)
	content = append(content, llm.ContentBlock{Type: llm.ContentText, Text: "[empty tool result]"})
	m.Content = content
	rep.repaired(RepairEmptyToolResult, idx, callID, "")
	return m
}

// orphanToolResult turns a tool_result that does not answer any kept assistant
// tool_call into an ordinary user message carrying its content, so providers
// never see an orphan result while the information is preserved.
func orphanToolResult(r llm.Message, idx int, rep *RepairReport) llm.Message {
	rep.repaired(RepairOrphanToolResult, idx, r.ToolCallID, r.ToolName)
	head := "[orphaned tool result"
	if r.ToolCallID != "" {
		head += " for " + r.ToolCallID
	}
	if r.ToolName != "" {
		head += " (" + r.ToolName + ")"
	}
	head += "]"
	content := make([]llm.ContentBlock, 0, len(r.Content)+1)
	content = append(content, llm.ContentBlock{Type: llm.ContentText, Text: head})
	content = append(content, r.Content...)
	return llm.Message{Role: llm.RoleUser, Content: content, Usage: r.Usage, Cost: r.Cost, StopReason: r.StopReason, Model: r.Model}
}

func finishAssistant(m llm.Message, content []llm.ContentBlock, idx int, rep *RepairReport) *llm.Message {
	if !contentHasPayload(content) {
		rep.repaired(RepairEmptyMessage, idx, "", "assistant")
		return nil
	}
	m.Content = content
	return &m
}

// ValidateAndRepair checks a message list against the transcript structural
// contract and returns a repaired copy-on-write view plus the report. The
// input slices and blocks are never mutated: only a message/block list that
// actually changes is cloned.
func ValidateAndRepair(msgs []llm.Message) ([]llm.Message, RepairReport) {
	var rep RepairReport
	ids := newIDAllocator(msgs)
	out := make([]llm.Message, 0, len(msgs))

	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		switch m.Role {
		case llm.RoleSystem, llm.RoleUser:
			if messageIsEmpty(m) {
				rep.repaired(RepairEmptyMessage, i, "", string(m.Role))
				continue
			}
			out = append(out, m)

		case llm.RoleToolResult:
			out = append(out, orphanToolResult(m, i, &rep))

		case llm.RoleAssistant:
			if len(toolCallBlockIndexes(m.Content)) == 0 {
				if messageIsEmpty(m) {
					rep.repaired(RepairEmptyMessage, i, "", "assistant")
					continue
				}
				out = append(out, m)
				continue
			}
			j := i + 1
			for j < len(msgs) && msgs[j].Role == llm.RoleToolResult {
				j++
			}
			assistant, results, orphans := pairToolGroup(m, msgs[i+1:j], i, ids, &rep)
			if assistant != nil {
				out = append(out, *assistant)
			}
			out = append(out, results...)
			out = append(out, orphans...)
			i = j - 1

		default:
			// An unknown role cannot be interpreted safely: report it and leave it
			// out of the output. Restore treats a fatal report as corruption.
			rep.fatal(RepairInvalidRole, i, "", fmt.Sprintf("role=%q", m.Role))
		}
	}
	return out, rep
}

type resultSlot struct {
	msg  llm.Message
	idx  int
	used bool
}

// pairToolGroup repairs one assistant message's tool calls together with the
// contiguous tool_result messages that follow it. It returns the assistant
// (nil when it became empty), the results in call order, and converted orphan
// results (results that answer no kept call).
func pairToolGroup(m llm.Message, results []llm.Message, baseIdx int, ids *idAllocator, rep *RepairReport) (*llm.Message, []llm.Message, []llm.Message) {
	callIdx := toolCallBlockIndexes(m.Content)
	if len(callIdx) == 0 {
		return &m, nil, nil
	}
	content := append([]llm.ContentBlock(nil), m.Content...)
	slots := make([]resultSlot, len(results))
	for k := range results {
		slots[k] = resultSlot{msg: results[k], idx: baseIdx + 1 + k}
	}

	normalizeResult := func(s *resultSlot, callID string) llm.Message {
		r := s.msg
		if r.ToolCallID != callID {
			rep.repaired(RepairToolResultRealigned, s.idx, callID, fmt.Sprintf("was %q", r.ToolCallID))
			r.ToolCallID = callID
		}
		return ensureToolResultContent(r, s.idx, callID, rep)
	}

	// Fast pairing: same number of results as calls, and the result ids are a
	// permutation of the calls' non-empty ids. Results are reordered to call
	// order (the transcript convention) and each pair is checked for a
	// globally-free id.
	if len(slots) == len(callIdx) {
		byCall := make(map[string]int, len(callIdx))
		usable := true
		for _, ci := range callIdx {
			id := content[ci].ToolCallID
			if id == "" {
				usable = false
				break
			}
			if _, dup := byCall[id]; dup {
				usable = false
				break
			}
			byCall[id] = ci
		}
		var order []int
		if usable {
			for _, ci := range callIdx {
				id := content[ci].ToolCallID
				found := -1
				for si := range slots {
					if !slots[si].used && slots[si].msg.ToolCallID == id {
						found = si
						break
					}
				}
				if found == -1 {
					usable = false
					break
				}
				slots[found].used = true
				order = append(order, found)
			}
		}
		if usable {
			reordered := false
			for k := range order {
				if order[k] != k {
					reordered = true
					break
				}
			}
			if reordered {
				rep.repaired(RepairToolResultsReordered, baseIdx, "", "")
			}
			resultsOut := make([]llm.Message, 0, len(order))
			for k, ci := range callIdx {
				id := content[ci].ToolCallID
				if !ids.claim(id) {
					fresh := ids.fresh()
					rep.repaired(RepairDuplicateCallID, baseIdx, id, "renamed to "+fresh)
					id = fresh
					content[ci].ToolCallID = id
				}
				resultsOut = append(resultsOut, normalizeResult(&slots[order[k]], id))
			}
			return finishAssistant(m, content, baseIdx, rep), resultsOut, nil
		}
		// Not a clean permutation: fall through to positional pairing below.
		for si := range slots {
			slots[si].used = false
		}
	}

	// Positional pairing when counts match: the k-th result answers the k-th
	// call; mismatched ids are rewritten to the call's id.
	if len(slots) == len(callIdx) {
		resultsOut := make([]llm.Message, 0, len(callIdx))
		for k, ci := range callIdx {
			id := content[ci].ToolCallID
			switch {
			case id == "":
				id = ids.fresh()
				rep.repaired(RepairMissingCallID, baseIdx, id, "")
				content[ci].ToolCallID = id
			case !ids.claim(id):
				fresh := ids.fresh()
				rep.repaired(RepairDuplicateCallID, baseIdx, id, "renamed to "+fresh)
				id = fresh
				content[ci].ToolCallID = id
			}
			resultsOut = append(resultsOut, normalizeResult(&slots[k], id))
		}
		return finishAssistant(m, content, baseIdx, rep), resultsOut, nil
	}

	// Mismatched counts: match by id when possible; unmatched calls are dropped
	// from the assistant message and leftover results become user messages.
	keep := map[int]bool{}
	var resultsOut []llm.Message
	for _, ci := range callIdx {
		raw := content[ci].ToolCallID
		matched := -1
		if raw != "" {
			for si := range slots {
				if !slots[si].used && slots[si].msg.ToolCallID == raw {
					matched = si
					break
				}
			}
		}
		if matched == -1 {
			rep.repaired(RepairMissingToolResult, baseIdx, raw, content[ci].ToolName)
			continue
		}
		slots[matched].used = true
		id := raw
		if !ids.claim(id) {
			fresh := ids.fresh()
			rep.repaired(RepairDuplicateCallID, baseIdx, id, "renamed to "+fresh)
			id = fresh
			content[ci].ToolCallID = id
		}
		keep[ci] = true
		resultsOut = append(resultsOut, normalizeResult(&slots[matched], id))
	}
	keptContent := make([]llm.ContentBlock, 0, len(content))
	for bi, b := range content {
		if b.Type == llm.ContentToolCall && !keep[bi] {
			continue
		}
		keptContent = append(keptContent, b)
	}
	var orphans []llm.Message
	for si := range slots {
		if slots[si].used {
			continue
		}
		orphans = append(orphans, ensureToolResultContent(orphanToolResult(slots[si].msg, slots[si].idx, rep), slots[si].idx, slots[si].msg.ToolCallID, rep))
	}
	return finishAssistant(m, keptContent, baseIdx, rep), resultsOut, orphans
}

// PrepareRequestMessages is the provider request guard: a repaired,
// normalized copy of the messages for wire serialization. The worker's own
// transcript and a context's Messages share these slices, so every change is
// copy-on-write; the caller never needs to mutate its state.
func PrepareRequestMessages(msgs []llm.Message) ([]llm.Message, RepairReport) {
	out, rep := ValidateAndRepair(msgs)
	out = helper.NormalizeToolCallsCopy(out)
	return out, rep
}
