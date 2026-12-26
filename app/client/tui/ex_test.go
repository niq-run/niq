package tui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/client/tui/term"
	"github.com/niq-run/niq/app/standalone/contract"
)

// TestExCommandLineOpensInNormalMode pins vim's ':': in normal mode it opens the
// command line, typed runes are its query, and Esc closes it without touching
// the composer draft.
func TestExCommandLineOpensInNormalMode(t *testing.T) {
	c, _ := newTestChat(t)
	c.in.setDraft("a draft")
	c.normal = true

	c.handleKey(context.Background(), press{Kind: pressRune, R: ':'}, nil)
	if !c.exMode {
		t.Fatal("':' in normal mode did not open the command line")
	}
	c.handleKey(context.Background(), press{Kind: pressRune, R: 'v'}, nil)
	c.handleKey(context.Background(), press{Kind: pressRune, R: 'i'}, nil)
	if c.exText != "vi" {
		t.Fatalf("command line text = %q, want vi", c.exText)
	}
	c.handleKey(context.Background(), press{Kind: pressEsc}, nil)
	if c.exMode || c.exText != "" {
		t.Fatalf("esc left the command line open: %q", c.exText)
	}
	if got := c.in.text(); got != "a draft" {
		t.Fatalf("the command line touched the draft: %q", got)
	}
}

// TestSlashIsACharacterInInsertMode pins the other half: inside the composer
// '/' is ordinary text, not a command menu.
func TestSlashIsACharacterInInsertMode(t *testing.T) {
	c, _ := newTestChat(t)
	c.normal = false

	c.handleKey(context.Background(), press{Kind: pressRune, R: '/'}, nil)
	if c.exMode {
		t.Fatal("'/' in insert mode opened the command line")
	}
	if got := c.in.text(); got != "/" {
		t.Fatalf("draft = %q, want /", got)
	}
}

// TestBriefModeFoldsProcess pins brief mode's two shapes: while a run of
// process blocks is still in flight its last block stays visible, and once the
// final reply lands the last block is folded away too, leaving only the count.
func TestBriefModeFoldsProcess(t *testing.T) {
	inFlight := []contract.Event{
		{ID: "e1", Type: "bash", WorkerID: "ws", TargetWorkerID: "workspace", RequestID: "r1", Payload: map[string]any{"command": "echo one"}},
		{ID: "e2", Type: "bash", WorkerID: "ws", TargetWorkerID: "workspace", RequestID: "r2", Payload: map[string]any{"command": "echo two"}},
		{ID: "e3", Type: "bash", WorkerID: "ws", TargetWorkerID: "workspace", RequestID: "r3", Payload: map[string]any{"command": "echo three"}},
	}
	answered := append(append([]contract.Event{}, inFlight...),
		contract.Event{ID: "a1", Type: "reason.response", WorkerID: "niq", Payload: map[string]any{"content": []any{"done"}}},
	)

	full, _, _ := renderTranscriptState(inFlight, "", 60, "", "", nil, false)
	brief, _, _ := renderTranscriptState(inFlight, "", 60, "", "", nil, true)
	if len(brief) >= len(full) {
		t.Fatalf("brief = %d rows, full = %d: nothing was folded", len(brief), len(full))
	}
	joined := stripANSI(strings.Join(brief, "\n"))
	if !strings.Contains(joined, "3 process events") {
		t.Fatalf("in-flight brief output carries no process count:\n%s", joined)
	}
	if strings.Contains(joined, "⋯") {
		t.Fatalf("folded summary keeps the leading dots:\n%s", joined)
	}
	if !strings.Contains(joined, "bash") || !strings.Contains(joined, "workspace") {
		t.Fatalf("folded summary lacks the event/target digest:\n%s", joined)
	}
	if strings.Contains(joined, "→") {
		t.Fatalf("folded summary draws the sender arrow:\n%s", joined)
	}
	if strings.Count(joined, "echo") == 0 {
		t.Fatalf("in-flight last process block was dropped:\n%s", joined)
	}

	brief, _, _ = renderTranscriptState(answered, "", 60, "", "", nil, true)
	joined = stripANSI(strings.Join(brief, "\n"))
	if !strings.Contains(joined, "3 process events") || !strings.Contains(joined, "done") {
		t.Fatalf("answered brief output lost its summary or reply:\n%s", joined)
	}
	if strings.Contains(joined, "echo") {
		t.Fatalf("answered run still shows its last process block:\n%s", joined)
	}

	// The folded summary sits on the tool surface like the cards it replaces,
	// not as a bare line of text.
	oldAnsi, oldTC := term.Ansi, term.Truecolor
	term.Ansi, term.Truecolor = true, true
	defer func() { term.Ansi, term.Truecolor = oldAnsi, oldTC }()
	banded, _, _ := renderTranscriptState(answered, "", 60, "", "", nil, true)
	found := false
	for _, ln := range banded {
		if !strings.Contains(stripANSI(ln), "3 process events") {
			continue
		}
		found = true
		if !strings.Contains(ln, "48;2;") {
			t.Fatalf("folded summary is not banded: %q", ln)
		}
		if w := visibleWidth(ln); w != 60 {
			t.Fatalf("folded summary width = %d, want 60: %q", w, ln)
		}
	}
	if !found {
		t.Fatalf("banded brief output lost its folded summary:\n%s", strings.Join(banded, "\n"))
	}
}

// TestBriefSummaryCapsEventsAndWorkers pins the folded summary's digest: unique
// event/tool names and target workers (not the sender) in order, each capped
// with a "+N" remainder so the line stays compact.
func TestBriefSummaryCapsEventsAndWorkers(t *testing.T) {
	events := []contract.Event{
		{ID: "e1", Type: "write", WorkerID: "niq", TargetWorkerID: "workspace", RequestID: "r1", Payload: map[string]any{"path": "a", "content": "x"}},
		{ID: "e2", Type: "edit", WorkerID: "niq", TargetWorkerID: "workspace", RequestID: "r2", Payload: map[string]any{"path": "a", "edits": []any{map[string]any{"old_text": "x", "new_text": "y"}}}},
		{ID: "e3", Type: "read", WorkerID: "niq", TargetWorkerID: "workspace", RequestID: "r3", Payload: map[string]any{"path": "a"}},
		{ID: "e4", Type: "bash", WorkerID: "niq", TargetWorkerID: "workspace", RequestID: "r4", Payload: map[string]any{"command": "ls"}},
		{ID: "e5", Type: "ls", WorkerID: "niq", TargetWorkerID: "host", RequestID: "r5", Payload: map[string]any{}},
		{ID: "e6", Type: "grep", WorkerID: "niq", TargetWorkerID: "host", RequestID: "r6", Payload: map[string]any{"pattern": "x"}},
		{ID: "a1", Type: "reason.response", WorkerID: "niq", Payload: map[string]any{"content": []any{"done"}}},
	}
	lines, _, _ := renderTranscriptState(events, "", 100, "", "", nil, true)
	var summary string
	for _, ln := range lines {
		if p := stripANSI(ln); strings.Contains(p, "process events") {
			summary = p
			break
		}
	}
	want := "6 process events · write, edit, read, bash +2 · workspace, host"
	if !strings.Contains(summary, want) {
		t.Fatalf("brief summary = %q, want %q", summary, want)
	}
	if strings.Contains(summary, "niq") || strings.Contains(summary, "→") {
		t.Fatalf("brief summary should list target workers only: %q", summary)
	}
}

// TestStyleCommandSubmenu pins that brief/detail left the root command menu for
// a two-level "style" entry, with the active mode marked and choosing an option
// applying it and closing the command line.
func TestStyleCommandSubmenu(t *testing.T) {
	for _, it := range commandItems() {
		if it.value == "brief" || it.value == "detail" {
			t.Fatalf("root command menu still lists %q", it.value)
		}
	}
	if indexOfValue(commandItems(), "style") < 0 {
		t.Fatal("root command menu has no style entry")
	}

	c := &chat{brief: false}
	c.exMode = true
	c.exText = "style"
	root := c.commandList()
	if len(root) != 1 || root[0].value != "style" {
		t.Fatalf("root matches = %+v", root)
	}
	c.commitCommand(context.Background(), root, cmdToken{query: "style", whole: true})
	if len(c.cmdPath) != 1 || c.cmdPath[0] != "style" {
		t.Fatalf("style entry did not drill in: path=%v", c.cmdPath)
	}
	if c.exText != "" || !c.exMode {
		t.Fatalf("after entering style page: exText=%q exMode=%v", c.exText, c.exMode)
	}
	opts := c.commandList()
	if len(opts) != 2 || opts[0].value != "brief" || opts[1].value != "detail" {
		t.Fatalf("style options = %+v", opts)
	}
	if !strings.Contains(opts[1].note, "current") {
		t.Fatalf("active option not marked current: %+v", opts)
	}
	c.cmdCur = 0
	c.commitCommand(context.Background(), opts, cmdToken{whole: true})
	if !c.brief || c.exMode || c.exText != "" || c.cmdPath != nil {
		t.Fatalf("brief choice: brief=%v exMode=%v exText=%q path=%v", c.brief, c.exMode, c.exText, c.cmdPath)
	}
	if !c.linesDirty {
		t.Fatal("style choice did not dirty the transcript")
	}
}

// TestExCommandLineReplacesThePrompt pins where the command line is drawn: the
// composer row itself, with ':' in place of the '›' prompt.
func TestExCommandLineReplacesThePrompt(t *testing.T) {
	c, _ := newTestChat(t)
	c.exMode = true
	c.exText = "view"

	rows, row, col := c.inputRows()
	if len(rows) == 0 || rows[0] != ":view" {
		t.Fatalf("command row = %q, want :view", rows)
	}
	if row != 0 || col != 5 {
		t.Fatalf("cursor = (%d,%d), want (0,5)", row, col)
	}
}

// TestWorkerMentionChipIsColoredBracket pins that choosing a worker from '@'
// renders the same compact, brand-coloured bracket chip as skill/program
// references instead of leaving a plain "@id" in the composer.
func TestWorkerMentionChipIsColoredBracket(t *testing.T) {
	oldAnsi, oldTC := term.Ansi, term.Truecolor
	term.Ansi, term.Truecolor = true, true
	defer func() { term.Ansi, term.Truecolor = oldAnsi, oldTC }()

	c := newRefTestChat(t)
	ctx := context.Background()
	c.in.setDraft("@niq")
	c.cmdCur = indexOfValue(c.commandList(), "workers")
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // workers
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // niq

	if got := c.in.text(); got != "[worker id=niq; type=reason] " {
		t.Fatalf("draft text = %q, want worker placeholder", got)
	}
	found := false
	for _, a := range c.in.atoms(c.in.ed.lines[0]) {
		if stripANSI(a.text) != "[worker niq]" {
			continue
		}
		found = true
		if !strings.Contains(a.text, "\x1b[") {
			t.Fatalf("worker chip is not coloured: %q", a.text)
		}
	}
	if !found {
		rows, _, _ := c.in.rows(80)
		t.Fatalf("worker chip [worker niq] missing: %q", rows)
	}
}

// TestStopKeyAbortsTarget pins ctrl+x as the stop action: it POSTs /api/abort
// with the current target, matching the WebUI's Stop button.
func TestStopKeyAbortsTarget(t *testing.T) {
	if p, ok := controlPress(0x18); !ok || p.Kind != pressStop {
		t.Fatalf("ctrl+x = %+v ok=%v, want pressStop", p, ok)
	}

	targets := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/p/proj/api/abort" {
			t.Errorf("abort request = %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Target string `json:"target"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		targets <- body.Target
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c, _ := newTestChat(t)
	c.client = contract.New(srv.URL)
	c.projectID = "proj"
	c.target = "niq"
	c.stops = make(chan stopResult, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c.handleKey(ctx, press{Kind: pressStop}, nil)
	select {
	case got := <-targets:
		if got != "niq" {
			t.Fatalf("abort target = %q, want niq", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctrl+x did not POST /api/abort")
	}
	select {
	case res := <-c.stops:
		if res.err != nil || res.target != "niq" {
			t.Fatalf("abort result = %+v", res)
		}
		c.applyStop(res)
		if !strings.Contains(c.status, "niq") {
			t.Fatalf("stop status = %q", c.status)
		}
	case <-time.After(time.Second):
		t.Fatal("abort result was not delivered")
	}
}

// TestStopCommand pins the:stop command as a second way to stop the current
// target.
func TestStopCommand(t *testing.T) {
	if indexOfValue(commandItems(), "stop") < 0 {
		t.Fatal("command menu has no stop entry")
	}
	c, _ := newTestChat(t)
	c.target = "niq"
	c.exMode = true
	c.exText = "stop"
	c.handleKey(context.Background(), press{Kind: pressEnter}, nil)
	if c.exMode {
		t.Fatal(":stop left the command line open")
	}
	if c.status != "stop → niq" {
		t.Fatalf(":stop status = %q, want stop → niq", c.status)
	}
}
