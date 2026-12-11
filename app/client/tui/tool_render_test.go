package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/standalone/contract"
)

// TestMessageToolCard pins the message tool's shape: the first line names who
// spoke to whom, the body follows below, and it sits on the message surface
// rather than showing the raw {"target":…,"text":…} payload.
func TestMessageToolCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "message", WorkerID: "reason", RequestID: "r1",
		Payload: map[string]any{"target": "coding", "text": "please run the tests"}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "message sent to coding"}}
	r := toolBlock(call, &done, 60)
	got := strings.Join(r.body, "\n")

	if r.band != bandUser {
		t.Fatalf("message band = %v, want bandUser", r.band)
	}
	if !strings.Contains(r.body[0], "reason") || !strings.Contains(r.body[0], "→ coding") {
		t.Fatalf("message header = %q", r.body[0])
	}
	if !strings.Contains(got, "please run the tests") {
		t.Fatalf("message body missing:\n%s", got)
	}
	if strings.Contains(got, `"target"`) {
		t.Fatalf("raw payload leaked into the message card:\n%s", got)
	}
}

// TestRunToolCard pins the run tool's shape: the script from source is rendered
// on the yellow script surface, not the raw {"source":…} payload, and with no
// inner box.
func TestRunToolCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "run", WorkerID: "reason",
		TargetWorkerID: "program", RequestID: "r1",
		Payload: map[string]any{
			"source":          "const r = await sdk.call('coding', 'read', {path: 'x'});\nsdk.result(r);",
			"timeout_seconds": float64(30),
		}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": map[string]any{"output": "ok"}}}
	r := toolBlock(call, &done, 60)
	got := strings.Join(r.body, "\n")

	if r.band != bandScript {
		t.Fatalf("run band = %v, want bandScript", r.band)
	}
	if !strings.Contains(r.body[0], "$ run") || !strings.Contains(r.body[0], "→ program") {
		t.Fatalf("run header = %q", r.body[0])
	}
	for _, want := range []string{"sdk.call", "sdk.result"} {
		if !strings.Contains(got, want) {
			t.Errorf("run card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"source"`) {
		t.Fatalf("raw payload leaked into the run card:\n%s", got)
	}
	if strings.Contains(got, "┌") || strings.Contains(got, "└") {
		t.Fatalf("run source should have no inner box:\n%s", got)
	}
	if !strings.Contains(got, "ok") {
		t.Fatalf("run output missing:\n%s", got)
	}
}

// TestRunFailureKeepsScriptSurface pins that a failed run keeps its yellow band
// and only the output text switches to the fail tone.
func TestRunFailureKeepsScriptSurface(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "run", TargetWorkerID: "program", RequestID: "r1",
		Payload: map[string]any{"source": "sdk.result(1);"}}
	failed := contract.Event{ID: "a1", Type: "request.failed", RequestID: "r1",
		Payload: map[string]any{"error": "boom"}}
	r := toolBlock(call, &failed, 60)
	if r.band != bandScript {
		t.Fatalf("failed run band = %v, want bandScript", r.band)
	}
	if !strings.Contains(strings.Join(r.body, "\n"), "boom") {
		t.Fatalf("error text missing:\n%s", strings.Join(r.body, "\n"))
	}
}

// TestRunToolCardPath pins that a stored-program run names its path instead of
// inline source.
func TestRunToolCardPath(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "run", TargetWorkerID: "program", RequestID: "r1",
		Payload: map[string]any{"path": "programs/deploy.js"}}
	r := toolBlock(call, nil, 60)
	got := strings.Join(r.body, "\n")
	if !strings.Contains(got, "programs/deploy.js") {
		t.Fatalf("path missing:\n%s", got)
	}
	if strings.Contains(got, "┌") {
		t.Fatalf("a path run should not draw a box:\n%s", got)
	}
}

// TestRequestToolCardStaysGeneric pins that request keeps the plain one-line tool
// card on the green tool surface.
func TestRequestToolCardStaysGeneric(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "request", WorkerID: "reason",
		TargetWorkerID: "coding", RequestID: "r1",
		Payload: map[string]any{"target": "coding", "event": "read",
			"arguments": map[string]any{"path": "x"}}}
	r := toolBlock(call, nil, 60)

	if r.band != bandTool {
		t.Fatalf("request band = %v, want bandTool", r.band)
	}
	if !strings.HasPrefix(r.body[0], "$ request") || !strings.Contains(r.body[0], "→ coding") {
		t.Fatalf("request head = %q", r.body[0])
	}
}

// TestRequestParamsCollapse pins that long request parameters collapse to four
// rows with a click-to-expand hint and expand independently.
func TestRequestParamsCollapse(t *testing.T) {
	req := contract.Event{Type: "request", TargetWorkerID: "coding",
		Payload: map[string]any{"event": "do", "arguments": map[string]any{
			"a": 1, "b": 2, "c": 3, "d": 4, "e": 5, "f": 6}}}

	coll := requestBlock(req, nil, 60, false, false)
	if !hasKind(coll.toggles, "p") {
		t.Fatalf("no params toggle: %v", coll.toggles)
	}
	got := strings.Join(coll.body, "\n")
	if !strings.Contains(got, "click to expand") {
		t.Fatalf("no expand hint:\n%s", got)
	}
	if strings.Contains(got, "\"f\"") {
		t.Fatalf("collapsed params show a hidden key:\n%s", got)
	}

	exp := requestBlock(req, nil, 60, true, false)
	got = strings.Join(exp.body, "\n")
	if !strings.Contains(got, "\"f\"") || !strings.Contains(got, "click to collapse") {
		t.Fatalf("expanded params wrong:\n%s", got)
	}
}

// TestRequestOutputExpand pins that the request reply collapses to two rows and
// expands independently.
func TestRequestOutputExpand(t *testing.T) {
	req := contract.Event{Type: "request", TargetWorkerID: "coding",
		Payload: map[string]any{"event": "read"}}
	done := contract.Event{Type: "request.completed",
		Payload: map[string]any{"result": "r1\nr2\nr3\nr4"}}

	coll := requestBlock(req, &done, 60, false, false)
	if !hasKind(coll.toggles, "r") {
		t.Fatalf("no reply toggle: %v", coll.toggles)
	}
	if got := strings.Join(coll.body, "\n"); strings.Contains(got, "r3") {
		t.Fatalf("collapsed reply shows a hidden row:\n%s", got)
	}
	exp := requestBlock(req, &done, 60, false, true)
	if got := strings.Join(exp.body, "\n"); !strings.Contains(got, "r4") {
		t.Fatalf("expanded reply incomplete:\n%s", got)
	}
}

// TestHeadersCarryTimestamp pins that message, request and input first lines all
// carry the event's date/time.
func TestHeadersCarryTimestamp(t *testing.T) {
	ts := int64(1764600000000) // Unix milliseconds, the bus's unit
	want := time.UnixMilli(ts).Format("2006-01-02 15:04")

	m := messageBlock(contract.Event{Type: "message", WorkerID: "niq", Timestamp: ts,
		Payload: map[string]any{"target": "coding", "text": "x"}}, nil, 60)
	if !strings.Contains(stripANSI(m.body[0]), want) {
		t.Fatalf("message header missing time: %q", stripANSI(m.body[0]))
	}

	rq := requestBlock(contract.Event{Type: "request", TargetWorkerID: "coding", Timestamp: ts,
		Payload: map[string]any{"event": "read"}}, nil, 60, false, false)
	if !strings.Contains(stripANSI(rq.body[0]), want) {
		t.Fatalf("request header missing time: %q", stripANSI(rq.body[0]))
	}

	in, _ := describe(contract.Event{Type: "worker.input", WorkerID: "webui", TargetWorkerID: "niq", Timestamp: ts,
		Payload: map[string]any{"content": []any{"hi"}}}, 60)
	if !strings.Contains(stripANSI(blockBody(in, 60)[0]), want) {
		t.Fatalf("input header missing time: %q", stripANSI(blockBody(in, 60)[0]))
	}
}

// TestCodeFrameGone guards that the run card no longer draws an inner box: a
// source run's body has no box-drawing frame characters.
func TestCodeFrameGone(t *testing.T) {
	r := toolBlock(contract.Event{Type: "run", Payload: map[string]any{"source": "a\nb"}}, nil, 40)
	for _, ln := range r.body {
		if strings.ContainsAny(ln, "┌┐└┘│") {
			t.Fatalf("box character still present: %q", ln)
		}
	}
}

// scriptLines builds a source payload with n numbered lines.
func scriptLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "let a%d = %d;", i, i)
	}
	return b.String()
}

// TestRunCollapse pins the collapsed run card: the first three source lines, then
// a click-to-expand hint; everything past the third line is hidden.
func TestRunCollapse(t *testing.T) {
	run := contract.Event{Type: "run", TargetWorkerID: "program",
		Payload: map[string]any{"source": scriptLines(8)}}

	collapsed := runBlock(run, nil, 60, false, false)
	got := strings.Join(collapsed.body, "\n")
	if len(collapsed.toggles) == 0 {
		t.Fatal("expected an expand hint for an 8-line script")
	}
	for _, want := range []string{"a1", "a2", "a3", "click to expand"} {
		if !strings.Contains(got, want) {
			t.Errorf("collapsed card missing %q:\n%s", want, got)
		}
	}
	// The hint follows the third line (head-only collapse), so the 4th+ lines are
	// hidden until expanded.
	for i := 4; i <= 8; i++ {
		if hidden := fmt.Sprintf("a%d", i); strings.Contains(got, hidden) {
			t.Errorf("collapsed card shows hidden line %q:\n%s", hidden, got)
		}
	}

	expanded := runBlock(run, nil, 60, true, false)
	got = strings.Join(expanded.body, "\n")
	if len(expanded.toggles) == 0 {
		t.Fatal("expanded card lost its collapse hint")
	}
	if !strings.Contains(got, "click to collapse") {
		t.Errorf("expanded card missing collapse hint:\n%s", got)
	}
	for i := 1; i <= 8; i++ {
		if want := fmt.Sprintf("a%d", i); !strings.Contains(got, want) {
			t.Errorf("expanded card missing %q", want)
		}
	}
}

// TestRunShortSourceHasNoToggle pins that a script of three lines or fewer shows
// whole, with no expand hint.
func TestRunShortSourceHasNoToggle(t *testing.T) {
	r := runBlock(contract.Event{Type: "run", Payload: map[string]any{"source": scriptLines(3)}}, nil, 60, false, false)
	if len(r.toggles) != 0 {
		t.Fatalf("short source got a toggle: %v", r.toggles)
	}
	if strings.Contains(strings.Join(r.body, "\n"), "click to expand") {
		t.Fatal("short source shows an expand hint")
	}
}

// TestRunResultCapsAtTwo pins that the collapsed run output shows two rows, the
// rest behind a click-to-expand hint (it no longer ellipsizes).
func TestRunResultCapsAtTwo(t *testing.T) {
	run := contract.Event{Type: "run", Payload: map[string]any{"source": "a"}}
	done := contract.Event{Type: "request.completed", Payload: map[string]any{"result": map[string]any{
		"log": []any{"l1", "l2", "l3", "l4"}}}}
	r := runBlock(run, &done, 60, false, false)
	got := strings.Join(r.body, "\n")
	if !strings.Contains(got, "l1") || !strings.Contains(got, "l2") {
		t.Fatalf("result's first two rows missing:\n%s", got)
	}
	for _, extra := range []string{"l3", "l4"} {
		if strings.Contains(got, extra) {
			t.Fatalf("collapsed result shows beyond two rows (%q):\n%s", extra, got)
		}
	}
	if !strings.Contains(got, "click to expand") {
		t.Fatalf("collapsed result has no expand hint:\n%s", got)
	}
}

// TestRunResultSeparatedByBlank pins that source and result are set apart by a
// plain blank line, with no dashed divider.
func TestRunResultSeparatedByBlank(t *testing.T) {
	run := contract.Event{Type: "run", Payload: map[string]any{"source": "a\nb"}}
	done := contract.Event{Type: "request.completed", Payload: map[string]any{"result": map[string]any{"output": "OK"}}}
	r := runBlock(run, &done, 60, false, false)
	for _, ln := range r.body {
		if strings.Contains(ln, "╌") {
			t.Fatalf("a dashed divider is still drawn: %q", ln)
		}
	}
	si, oi := -1, -1
	for i, ln := range r.body {
		if ln == "b" {
			si = i
		}
		if ln == "OK" {
			oi = i
		}
	}
	if si < 0 || oi < 0 {
		t.Fatalf("source/result missing:\n%s", strings.Join(r.body, "\n"))
	}
	// Exactly one blank row between the last source line and the result.
	for i := si + 1; i < oi; i++ {
		if r.body[i] != "" {
			t.Fatalf("expected only a blank line between source and result, got %q", r.body[i])
		}
	}
}

// TestExpandClickToggles pins that clicking a run card's expand hint flips it, and
// that a plain click row (not a hint) does nothing.
func TestExpandClickToggles(t *testing.T) {
	c, _ := newTestChat(t)
	run := contract.Event{ID: "c1", Type: "run", TargetWorkerID: "program",
		Payload: map[string]any{"source": scriptLines(8)}}
	c.events = []contract.Event{run}
	c.rebuild()
	c.vp.Follow = false
	c.vp.ScrollTo(0)

	var tl int
	for l := range c.toggles {
		tl = l
	}
	row := tl - c.vp.First()
	if row < 0 || row >= c.viewHeight() {
		t.Fatalf("expand hint not visible: line=%d first=%d", tl, c.vp.First())
	}
	c.expandClick(row)
	if !c.expanded[expandKey("c1", "s")] {
		t.Fatal("clicking the hint did not expand the run")
	}
	if c.expandClick(0) {
		t.Fatal("a click off the hint toggled something")
	}
}

// TestToggleExpandNoScroll pins that expanding a card at the bottom keeps the first
// visible line fixed: the page does not scroll, the card just grows downward.
func TestToggleExpandNoScroll(t *testing.T) {
	c, _ := newTestChat(t)
	run := contract.Event{ID: "c1", Type: "run", TargetWorkerID: "program", RequestID: "r1",
		Payload: map[string]any{"source": scriptLines(10)}}
	ans := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": map[string]any{"output": "ok"}}}
	evs := []contract.Event{run, ans}
	for i := 0; i < 30; i++ {
		evs = append(evs, contract.Event{Type: "worker.input", WorkerID: "x",
			Payload: map[string]any{"content": []any{"hi"}}})
	}
	c.events = evs
	c.rebuild()
	if len(c.toggles) == 0 {
		t.Fatal("no expand hint recorded")
	}

	c.vp.FollowBottom()
	first := c.vp.First()
	c.toggleExpand(expandKey("c1", "s"))
	if !c.expanded[expandKey("c1", "s")] {
		t.Fatal("run not expanded")
	}
	if c.vp.First() != first {
		t.Fatalf("expand scrolled the page: %d -> %d", first, c.vp.First())
	}
}

// hasKind reports whether any recorded hint is of the given kind ("s" / "r").
func hasKind(m map[int]string, kind string) bool {
	for _, k := range m {
		if k == kind {
			return true
		}
	}
	return false
}

// TestRunResultExpands pins that a long result shows two rows and an expand hint
// when collapsed, and all rows plus a collapse hint when expanded — independent of
// the script's own toggle.
func TestRunResultExpands(t *testing.T) {
	run := contract.Event{Type: "run", Payload: map[string]any{"source": "a"}}
	done := contract.Event{Type: "request.completed", Payload: map[string]any{"result": map[string]any{
		"log": []any{"l1", "l2", "l3", "l4"}}}}

	collapsed := runBlock(run, &done, 60, false, false)
	if !hasKind(collapsed.toggles, "r") {
		t.Fatal("result expand hint not recorded")
	}
	got := strings.Join(collapsed.body, "\n")
	if strings.Contains(got, "l3") || !strings.Contains(got, "click to expand") {
		t.Fatalf("collapsed result wrong:\n%s", got)
	}

	expanded := runBlock(run, &done, 60, false, true)
	got = strings.Join(expanded.body, "\n")
	for _, want := range []string{"l1", "l2", "l3", "l4", "click to collapse"} {
		if !strings.Contains(got, want) {
			t.Errorf("expanded result missing %q:\n%s", want, got)
		}
	}
}

// TestRunBothToggles pins that a card with a long script and a long result records
// two independent hints, one for each.
func TestRunBothToggles(t *testing.T) {
	run := contract.Event{Type: "run", Payload: map[string]any{"source": scriptLines(6)}}
	done := contract.Event{Type: "request.completed", Payload: map[string]any{"result": map[string]any{
		"log": []any{"l1", "l2", "l3"}}}}
	r := runBlock(run, &done, 60, false, false)
	if !hasKind(r.toggles, "s") || !hasKind(r.toggles, "r") {
		t.Fatalf("expected both script and result hints, got %v", r.toggles)
	}
}

// TestWorkerInputFromWorker pins that a worker.input whose sender is not the
// interface worker (a worker-to-worker message) is labelled with the sender,
// not "you".
func TestWorkerInputFromWorker(t *testing.T) {
	ev := contract.Event{Type: "worker.input", WorkerID: "niq_dev", TargetWorkerID: "niq",
		Payload: map[string]any{"text": "four lines recorded"}}
	r, ok := describe(ev, 40)
	if !ok {
		t.Fatal("a worker message was dropped")
	}
	header := stripANSI(blockBody(r, 40)[0])
	if strings.Contains(header, "you") {
		t.Fatalf("worker message labelled as the human: %q", header)
	}
	if !strings.HasPrefix(header, "niq_dev") || !strings.Contains(header, "→ niq") {
		t.Fatalf("sender/target missing: %q", header)
	}

	// The human (interface worker) still reads as "you".
	hv := contract.Event{Type: "worker.input", WorkerID: "webui", TargetWorkerID: "niq",
		Payload: map[string]any{"content": []any{"hi there"}}}
	hr, ok := describe(hv, 40)
	if !ok || !strings.HasPrefix(stripANSI(blockBody(hr, 40)[0]), "you") {
		t.Fatalf("human input not labelled you: ok=%v", ok)
	}
}

// TestInputRendersMarkdown pins that the human's input goes through the markdown
// renderer like a worker's answer (a fenced block becomes a railed code line),
// while keeping the speaker prefix on the first line.
func TestInputRendersMarkdown(t *testing.T) {
	ev := contract.Event{Type: "worker.input", WorkerID: "webui", TargetWorkerID: "niq",
		Payload: map[string]any{"content": []any{"```\nhello world\n```"}}}
	r, ok := describe(ev, 40)
	if !ok {
		t.Fatal("input dropped")
	}
	body := blockBody(r, 40)
	plain := stripANSI(strings.Join(body, "\n"))
	if !strings.Contains(plain, "│ hello world") {
		t.Fatalf("input markdown code not rendered:\n%s", plain)
	}
	if !strings.HasPrefix(stripANSI(body[0]), "you") {
		t.Fatalf("prefix lost on first line: %q", stripANSI(body[0]))
	}
}

// TestToolCardShowsElapsed pins the elapsed span on a tool card's first line:
// it is the terminal answer's timestamp minus the invocation's, shown once the
// answer has landed, and absent (rather than bogus) while unanswered or when
// either stamp is missing.
func TestToolCardShowsElapsed(t *testing.T) {
	start := int64(1764600000000)
	call := contract.Event{Type: "bash", TargetWorkerID: "workspace", Timestamp: start}
	done := contract.Event{Type: "request.completed", Timestamp: start + 1500,
		Payload: map[string]any{"result": "ok"}}

	if got := stripANSI(toolBlock(call, &done, 80).body[0]); !strings.Contains(got, "1.5s") {
		t.Fatalf("tool header missing elapsed span: %q", got)
	}
	if got := stripANSI(toolBlock(call, nil, 80).body[0]); strings.Contains(got, "1.5s") {
		t.Fatalf("unanswered call should carry no span: %q", got)
	}
	if got := stripANSI(toolBlock(contract.Event{Type: "bash"}, &done, 80).body[0]); strings.Contains(got, "1.5s") {
		t.Fatalf("missing invocation stamp should carry no span: %q", got)
	}

	// The run card is a tool too: its header carries the same span.
	run := contract.Event{Type: "run", Timestamp: start, Payload: map[string]any{"source": "1+1"}}
	if got := stripANSI(toolBlock(run, &done, 80).body[0]); !strings.Contains(got, "1.5s") {
		t.Fatalf("run header missing elapsed span: %q", got)
	}
}
