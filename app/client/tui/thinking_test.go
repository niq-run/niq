package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/contract"
)

// TestThinkingBlockShort pins a trace that fits: all rows shown, grey, first row
// carrying the label.
func TestThinkingBlockShort(t *testing.T) {
	r := thinkingBlock("one\ntwo\nthree", 40)
	if len(r.body) != 3 {
		t.Fatalf("rows = %d, want 3: %q", len(r.body), r.body)
	}
	plain := stripANSI(strings.Join(r.body, "\n"))
	if !strings.HasPrefix(plain, "thinking: one\ntwo\nthree") {
		t.Fatalf("body = %q", plain)
	}
	if r.band != bandNone {
		t.Fatalf("band = %v, want bandNone", r.band)
	}
}

// TestThinkingBlockClipsToFive pins the display budget: a long trace keeps its
// first two rows and newest three (five content rows), with the hidden middle
// collapsed behind a click-to-expand hint; expanding shows the whole trace.
func TestThinkingBlockClipsToFive(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	text := strings.TrimSpace(b.String())
	r := thinkingBlock(text, 40)
	// 2 head + hint + 3 tail = five content rows plus the fold row.
	if len(r.body) != thinkingHead+1+thinkingTail {
		t.Fatalf("rows = %d, want %d: %q", len(r.body), thinkingHead+1+thinkingTail, r.body)
	}
	if kind, ok := r.toggles[thinkingHead]; !ok || kind != "t" {
		t.Fatalf("fold hint toggle = %v, want row %d kind t", r.toggles, thinkingHead)
	}
	plain := stripANSI(strings.Join(r.body, "\n"))
	for _, want := range []string{"line 1", "line 2", "25 lines hidden", "click to expand", "line 28", "line 30"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in:\n%s", want, plain)
		}
	}
	for _, gone := range []string{"line 3\n", "line 15\n"} {
		if strings.Contains(plain+"\n", gone) {
			t.Errorf("kept %q", gone)
		}
	}
	// The oldest head row comes first; the newest row comes last.
	if !strings.Contains(r.body[0], "line 1") || !strings.Contains(r.body[len(r.body)-1], "line 30") {
		t.Fatalf("head/tail order wrong: %q", r.body)
	}

	expanded := thinkingBlockState(text, 40, true)
	if len(expanded.body) != 31 { // 30 content rows + collapse hint
		t.Fatalf("expanded rows = %d, want 31", len(expanded.body))
	}
	eplain := stripANSI(strings.Join(expanded.body, "\n"))
	if !strings.Contains(eplain, "line 15") || !strings.Contains(eplain, "click to collapse") {
		t.Fatalf("expanded trace incomplete:\n%s", eplain)
	}
	if _, ok := expanded.toggles[len(expanded.body)-1]; !ok {
		t.Fatalf("expanded trace lost its collapse toggle: %v", expanded.toggles)
	}
}

// TestThinkingStreamsTail pins the streaming behavior: as deltas arrive the block
// grows, and past five rows the newest rows stay visible while the middle is
// folded behind the expand hint.
func TestThinkingStreamsTail(t *testing.T) {
	var live strings.Builder
	var last string
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&live, "step %d\n", i)
		last = strings.Join(thinkingBlock(live.String(), 40).body, "\n")
	}
	if !strings.Contains(stripANSI(last), "step 15") {
		t.Fatalf("newest step not visible:\n%s", stripANSI(last))
	}
	if !strings.Contains(stripANSI(last), "hidden") || !strings.Contains(stripANSI(last), "click to expand") {
		t.Fatalf("no fold hint:\n%s", stripANSI(last))
	}
}

// TestThinkingExpandsFromTranscript pins the transcript's toggle wiring: the
// collapsed thinking fold hint is clickable under its event key, and expanding
// re-renders the full trace.
func TestThinkingExpandsFromTranscript(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&b, "thought %d\n", i)
	}
	events := []contract.Event{{
		ID: "t1", Type: "reason.thinking", WorkerID: "niq",
		Payload: map[string]any{"content": []any{strings.TrimSpace(b.String())}},
	}}
	collapsed, _, toggles := renderTranscriptState(events, "", 80, "", "", nil, false)
	key := expandKey("t1", "t")
	row := -1
	for r, k := range toggles {
		if k == key {
			row = r
		}
	}
	if row < 0 || row >= len(collapsed) {
		t.Fatalf("thinking fold toggle missing: row=%d toggles=%v lines=%d", row, toggles, len(collapsed))
	}
	if got := stripANSI(collapsed[row]); !strings.Contains(got, "click to expand") {
		t.Fatalf("toggle row is not the fold hint: %q", got)
	}
	joined := stripANSI(strings.Join(collapsed, "\n"))
	if strings.Contains(joined, "thought 6") {
		t.Fatalf("collapsed thinking leaked its hidden middle:\n%s", joined)
	}

	expanded, _, _ := renderTranscriptState(events, "", 80, "", "", map[string]bool{key: true}, false)
	joined = stripANSI(strings.Join(expanded, "\n"))
	if !strings.Contains(joined, "thought 12") || !strings.Contains(joined, "click to collapse") {
		t.Fatalf("expanded thinking incomplete:\n%s", joined)
	}
}

// TestLiveThinkingRenders pins that unflushed deltas are drawn as the last block,
// and that the final trace event clears them so they are not shown twice.
func TestLiveThinkingRenders(t *testing.T) {
	events := []contract.Event{
		{ID: "r1", Type: "reason.response", WorkerID: "niq", Payload: map[string]any{"content": []any{"done"}}},
	}
	lines, _ := renderTranscript(events, "", 40, "still thinking", "niq")
	joined := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "still thinking") {
		t.Fatalf("live thinking missing:\n%s", joined)
	}
	if !strings.Contains(joined, "thinking: still thinking") {
		t.Fatalf("live thinking not labelled:\n%s", joined)
	}

	// A filter for another worker hides it.
	filtered, _ := renderTranscript(events, "other", 40, "x", "niq")
	if got := stripANSI(strings.Join(filtered, "\n")); strings.Contains(got, "thinking") {
		t.Fatalf("live thinking leaked through a filter:\n%s", got)
	}

	// The chat clears the buffer when the final trace arrives.
	c := &chat{seen: map[string]bool{}, in: newInput()}
	c.addLive(contract.Event{Type: "reason.thinking_delta", WorkerID: "niq", Payload: map[string]any{"text": "hmm"}})
	if c.liveThinking != "hmm" {
		t.Fatalf("delta not buffered: %q", c.liveThinking)
	}
	c.addLive(contract.Event{ID: "t1", Type: "reason.thinking", WorkerID: "niq",
		Payload: map[string]any{"content": []any{"hmm, final"}}})
	if c.liveThinking != "" {
		t.Fatalf("live buffer not cleared: %q", c.liveThinking)
	}
}
