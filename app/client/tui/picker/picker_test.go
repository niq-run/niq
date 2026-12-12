package picker

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/client/gateways"
	"github.com/niq-run/niq/app/client/tui/term"
	"github.com/niq-run/niq/app/standalone/contract"
)

// TestMenuDrawMatchesHeight guards the redraw invariant: draw writes exactly as
// many lines as height() claims, so moving the cursor up by height() lands on
// the first line. A multi-line title (version + hints) used to be counted as
// one, which left the old title lines behind on every keypress.
func TestMenuDrawMatchesHeight(t *testing.T) {
	for _, m := range []*menu{
		{title: "single line", options: []string{"a", "b"}},
		{title: "line one\nline two", options: []string{"a", "b", "c"}},
		{title: "line one\nline two", options: []string{"only"}},
		{title: "heading\n", options: []string{"a", "b", "c"}, hint: "press enter"},
		{title: "heading\n", options: []string{"a", "b"}, statusLine: true},
		{title: "heading\n", options: []string{"a", "b"}, statusLine: true, status: "done", foot: "bye"},
	} {
		var buf bytes.Buffer
		m.draw(&buf)
		if got := strings.Count(buf.String(), "\r\n"); got != m.height() {
			t.Fatalf("title %q with %d options drew %d lines, height() = %d",
				m.title, len(m.options), got, m.height())
		}
	}
}

// TestMenuMoveSkipsDisabled pins the action menu's rule: the cursor never rests
// on an option the instance cannot perform, and a move that only finds disabled
// entries keeps the cursor where it was.
func TestMenuMoveSkipsDisabled(t *testing.T) {
	m := &menu{options: []string{"Start", "Stop", "Restart"}, disabled: []bool{false, true, true}}
	m.move(+1)
	if m.cursor != 0 {
		t.Fatalf("down from Start landed on %d, want 0 (the rest are disabled)", m.cursor)
	}
	m.move(-1)
	if m.cursor != 0 {
		t.Fatalf("up from Start landed on %d, want 0", m.cursor)
	}

	m.disabled = []bool{false, false, false}
	m.move(+2)
	if m.cursor != 2 {
		t.Fatalf("down with everything enabled landed on %d, want 2", m.cursor)
	}
	m.move(+1)
	if m.cursor != 0 {
		t.Fatalf("wrap-around landed on %d, want 0", m.cursor)
	}
}

// script turns a key sequence into the reader loop() expects. Running out of
// keys reads as quit, so a loop can never spin forever in a test.
func script(keys ...key) func() key {
	i := 0
	return func() key {
		if i >= len(keys) {
			return keyQuit
		}
		k := keys[i]
		i++
		return k
	}
}

// TestMenuLoop is run() without a terminal: scripted keys drive the same
// select, skip and quit rules the picker uses.
func TestMenuLoop(t *testing.T) {
	m := &menu{title: "pick", options: []string{"a", "b", "c"}, disabled: []bool{false, true, false}}
	got, err := m.loop(script(keyDown, keyEnter), io.Discard)
	if err != nil {
		t.Fatalf("loop: %v", err)
	}
	if got != 2 {
		t.Fatalf("chosen = %d, want 2 (the disabled option is stepped over)", got)
	}

	if got, err := (&menu{title: "one", options: []string{"only"}}).loop(script(keyEnter), io.Discard); err != nil || got != 0 {
		t.Fatalf("enter = %d, %v; want 0, nil", got, err)
	}
	if got, err := (&menu{title: "one", options: []string{"only"}}).loop(script(keyQuit), io.Discard); err != nil || got != -1 {
		t.Fatalf("quit = %d, %v; want -1, nil", got, err)
	}
}

// TestReadKey covers the keymap: both arrow spellings, the readline bindings,
// Enter, quit, and a lone Esc (which must not be mistaken for an arrow).
func TestReadKey(t *testing.T) {
	noDeadline := func(time.Time) error { return nil }
	for _, tc := range []struct {
		in   string
		want key
	}{
		{"j", keyDown}, {"k", keyUp},
		{"\x0e", keyDown}, {"\x10", keyUp}, // Ctrl+N / Ctrl+P
		{"\r", keyEnter}, {"\n", keyEnter},
		{"q", keyQuit}, {"\x03", keyQuit}, // q / Ctrl+C
		{"\x15", keyUp}, {"\x04", keyDown}, // Ctrl+U / Ctrl+D, as in less
		{"\x1b[A", keyUp}, {"\x1b[B", keyDown}, // CSI arrows
		{"\x1bOA", keyUp}, {"\x1bOB", keyDown}, // SS3 arrows
		{"\x1b[1;5A", keyUp}, {"\x1b[1;5B", keyDown}, // modified arrows
		{"\x1b[13u", keyEnter}, // Kitty Enter, if a terminal is left in it
		// A stray Esc is not a quit: an IME cancelling a composition sends one.
		{"\x1b", keyOther},
		{"\x1bx", keyOther},
		{"\x1b[Z", keyOther},
		{"z", keyOther},
	} {
		in := bufio.NewReader(strings.NewReader(tc.in))
		if got := readKey(in, noDeadline); got != tc.want {
			t.Errorf("readKey(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// flakyReader yields a deadline error once before the real bytes, the way a
// partial multi-byte read can surface.
type flakyReader struct {
	erred bool
	s     string
	pos   int
}

func (r *flakyReader) Read(p []byte) (int, error) {
	if !r.erred {
		r.erred = true
		return 0, os.ErrDeadlineExceeded
	}
	if r.pos >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.pos:])
	r.pos += n
	return n, nil
}

// TestReadKeySurvivesIdleTimeout pins that a read timeout is treated as a wait:
// the picker keeps listening instead of closing.
func TestReadKeySurvivesIdleTimeout(t *testing.T) {
	noDeadline := func(time.Time) error { return nil }
	in := bufio.NewReader(&flakyReader{s: "j"})
	if got := readKey(in, noDeadline); got != keyDown {
		t.Fatalf("after a timeout readKey = %v, want keyDown", got)
	}
}

// TestProjectRowsAlignWideIDs guards the id column: a CJK id and an ASCII one of
// the same width must produce rows of the same display width, or the state and
// port columns shift out of line.
func TestProjectRowsAlignWideIDs(t *testing.T) {
	rows := projectRows(
		[]contract.View{{ID: "值班"}, {ID: "demo"}},
		func(contract.View) string { return "" },
		-1,
	)
	if len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	if a, b := term.DisplayWidth(rows[0]), term.DisplayWidth(rows[1]); a != b {
		t.Fatalf("rows have different widths (%d vs %d):\n%s\n%s", a, b, rows[0], rows[1])
	}
}

// TestPickerRowsGatewayGroup pins the second group below projects: the cursor
// can move into the gateway rows, while the separator and label are skipped.
func TestPickerRowsGatewayGroup(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(gateways.Entry{ID: "work", URL: "https://gw.example", Auth: gateways.Auth{Token: "niq_t"}}); err != nil {
		t.Fatal(err)
	}
	projects := []contract.View{{ID: "a"}, {ID: "b"}}
	rows, disabled, ids, start := pickerRows(projects, f, 0)
	if start != len(projects)+2 || len(ids) != 2 || ids[0] != "" || ids[1] != "work" {
		t.Fatalf("start=%d ids=%v rows=%d", start, ids, len(rows))
	}
	if len(disabled) != len(rows) || !disabled[len(projects)] || !disabled[len(projects)+1] {
		t.Fatalf("separator/label not disabled: %v", disabled)
	}
	if disabled[start] || disabled[start+1] {
		t.Fatalf("gateway rows disabled: %v", disabled)
	}
	if !strings.Contains(rows[start+1], "work") || strings.Contains(strings.Join(rows, "\n"), "niq_t") {
		t.Fatalf("gateway rows = %v (must show id, never the token)", rows[start:])
	}
}

// TestPickerCursorReachesGateways checks that arrowing down from the last
// project lands on the first gateway row, not on the group label.
func TestPickerCursorReachesGateways(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(gateways.Entry{ID: "work", URL: "https://gw.example"}); err != nil {
		t.Fatal(err)
	}
	projects := []contract.View{{ID: "a", Running: true}, {ID: "b", Running: true}}
	rows, disabled, _, start := pickerRows(projects, f, 0)
	m := &menu{options: rows, disabled: disabled}
	m.refresh = func(c int) []string {
		r, _, _, _ := pickerRows(projects, f, c)
		return r
	}
	// From the first row, one Down per row; the last press should land on the
	// first gateway row and Enter should return its index.
	keys := []key{keyDown, keyDown, keyEnter}
	got, err := m.loop(script(keys...), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got != start {
		t.Fatalf("enter at index %d, want the first gateway row %d (cursor %d)", got, start, m.cursor)
	}
	// The gateway row under the cursor must look like a project row: same dot
	// and the same selection chip on a bracketed name.
	selectedRow, _, _, _ := pickerRows(projects, f, start)
	row := selectedRow[start]
	if !strings.Contains(row, cursorDot(true)) || !strings.Contains(row, term.Selected("[local]")) {
		t.Fatalf("gateway row style differs from project rows: %q", row)
	}
}

// TestGatewayManagerRowStyle pins the manager rows to the picker's table
// grammar: a cursor dot, a bracketed name with the selection chip, and an
// active marker that does not double as a cursor.
func TestGatewayManagerRowStyle(t *testing.T) {
	o := GatewayOption{ID: "work", Label: "work", Active: true}
	selected := gatewayOptionRow(o, 0, 0)
	idle := gatewayOptionRow(o, 0, -1)
	if !strings.Contains(selected, cursorDot(true)) || !strings.Contains(selected, term.Selected("[work]")) {
		t.Fatalf("selected row = %q", selected)
	}
	if strings.Contains(idle, cursorDot(true)) || !strings.Contains(idle, "active") {
		t.Fatalf("idle row = %q", idle)
	}
	if !strings.Contains(idle, "remote") {
		t.Fatalf("remote row does not name its kind: %q", idle)
	}
	local := gatewayOptionRow(GatewayOption{ID: "", Label: "local"}, 0, -1)
	if !strings.Contains(local, "built-in") {
		t.Fatalf("local row does not name its kind: %q", local)
	}
}

// TestGatewayManagerRowsAlignment pins the manager's initial cursor and the
// path to its last action: ids must stay aligned with rows even though the
// section headings, separator and empty hint are skipped.
func TestGatewayManagerRowsAlignment(t *testing.T) {
	opts := []GatewayOption{{ID: "", Label: "local", Active: true}, {ID: "work", Label: "work"}}
	creds := []ClientCredential{{Name: "laptop", CreatedAt: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}}
	rows, disabled, ids := gatewayManagerRows(opts, creds, 1)
	if len(rows) != len(ids) || len(rows) != len(disabled) {
		t.Fatalf("rows=%d ids=%d disabled=%d", len(rows), len(ids), len(disabled))
	}
	if !disabled[0] || !strings.Contains(rows[0], "[client]") {
		t.Fatalf("client heading misplaced: row=%q disabled=%v", rows[0], disabled)
	}
	if disabled[1] || !strings.Contains(rows[1], cursorDot(true)) {
		t.Fatalf("first gateway has no cursor dot: %q", rows[1])
	}
	export := len(opts) + len(creds) + 3
	server := -1
	for i, row := range rows {
		if strings.Contains(row, "[server]") {
			server = i
			break
		}
	}
	if ids[export] != gatewayExportID || server < 1 || !disabled[server] || !disabled[server-1] {
		t.Fatalf("export row misplaced: ids=%q disabled=%v rows=%q", ids, disabled, rows)
	}
	firstCred := export - len(creds)
	if ids[firstCred] != gatewayCredentialPrefix+"laptop" || disabled[firstCred] {
		t.Fatalf("credential row misplaced: ids=%q disabled=%v", ids, disabled)
	}
	if !strings.Contains(rows[firstCred], "[laptop]") || !strings.Contains(rows[firstCred], "issued 2026-12-11") {
		t.Fatalf("credential row = %q", rows[firstCred])
	}
	selectedRows, _, _ := gatewayManagerRows(opts, creds, export)
	selected := selectedRows[export]
	if !strings.Contains(selected, cursorDot(true)) || !strings.Contains(selected, term.Selected("[Generate a client credential]")) {
		t.Fatalf("export row has no visible cursor: %q", selected)
	}
	m := &menu{options: rows, disabled: disabled, cursor: 1}
	m.refresh = func(c int) []string {
		r, _, _ := gatewayManagerRows(opts, creds, c)
		return r
	}
	keys := []key{}
	for i := 0; i < len(opts)+len(creds); i++ {
		keys = append(keys, keyDown)
	}
	keys = append(keys, keyEnter)
	got, err := m.loop(script(keys...), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got != export {
		t.Fatalf("enter at %d, want the export row %d", got, export)
	}
}

func TestGatewayManagerNoCredentials(t *testing.T) {
	opts := []GatewayOption{{ID: "", Label: "local", Active: true}}
	rows, disabled, ids := gatewayManagerRows(opts, nil, 1)
	export := len(opts) + 4
	if ids[export] != gatewayExportID {
		t.Fatalf("export row misplaced: ids=%q", ids)
	}
	hint := export - 1
	if ids[hint] != gatewaySkipID || !disabled[hint] || !strings.Contains(rows[hint], "no client credentials yet") {
		t.Fatalf("empty hint misplaced: row=%q disabled=%v ids=%q", rows[hint], disabled, ids)
	}
}

func TestCredentialMenuRows(t *testing.T) {
	labels := []string{"Regenerate credential", "Revoke access", "Back"}
	rows := credentialMenuRows(labels, 1)
	if !strings.Contains(rows[1], cursorDot(true)) || !strings.Contains(rows[1], term.Selected("[Revoke access]")) {
		t.Fatalf("selected credential action = %q", rows[1])
	}
	if strings.Contains(rows[0], cursorDot(true)) {
		t.Fatalf("idle credential action has a cursor dot: %q", rows[0])
	}
}
