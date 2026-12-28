package tui

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/contract"
)

// wsPlain joins a card's body with ANSI stripped, for readable assertions.
func wsPlain(r rendered) string {
	var b strings.Builder
	for i, ln := range r.body {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(stripANSI(ln))
	}
	return b.String()
}

// TestWorkspaceWriteCard pins the write tool's card: the path leads the header,
// the content is previewed under it instead of a raw JSON payload, and the
// preview collapses past a few lines with an independent expand hint.
func TestWorkspaceWriteCard(t *testing.T) {
	start := int64(1764600000000)
	call := contract.Event{ID: "c1", Type: "write", TargetWorkerID: "workspace", RequestID: "r1",
		Timestamp: start,
		Payload: map[string]any{
			"path":    "internal/api/server.go",
			"content": "package api\n\nfunc main() {}\nline4\nline5",
		}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Timestamp: start + 1500,
		Payload:   map[string]any{"result": "wrote 42 bytes to internal/api/server.go"}}
	r := toolBlock(call, &done, 80)
	if r.band != bandTool {
		t.Fatalf("write band = %v, want bandTool", r.band)
	}
	head := stripANSI(r.body[0])
	if !strings.Contains(head, "$ write") || !strings.Contains(head, "internal/api/server.go") {
		t.Fatalf("write header missing tool/path: %q", head)
	}
	if !strings.Contains(head, "5 lines") || !strings.Contains(head, "1.5s") {
		t.Fatalf("write header missing line count/span: %q", head)
	}
	if strings.Contains(head, `"path"`) || strings.Contains(head, `"content"`) {
		t.Fatalf("raw params leaked into the header: %q", head)
	}
	got := wsPlain(r)
	for _, want := range []string{"package api", "func main() {}", "wrote 42 bytes"} {
		if !strings.Contains(got, want) {
			t.Errorf("write card missing %q:\n%s", want, got)
		}
	}
	for _, hidden := range []string{"line4", "line5", `"content"`} {
		if strings.Contains(got, hidden) {
			t.Errorf("collapsed write card leaked %q:\n%s", hidden, got)
		}
	}
	if !strings.Contains(got, "2 more lines") || !strings.Contains(got, "click to expand") {
		t.Fatalf("write preview has no expand hint:\n%s", got)
	}
	if !hasKind(r.toggles, "c") {
		t.Fatalf("write preview recorded no content toggle: %v", r.toggles)
	}

	expanded := toolBlockState(call, &done, 80, map[string]bool{expandKey("c1", "c"): true})
	got = wsPlain(expanded)
	for _, want := range []string{"line4", "line5", "click to collapse"} {
		if !strings.Contains(got, want) {
			t.Errorf("expanded write card missing %q:\n%s", want, got)
		}
	}
}

// TestWorkspaceWriteEmptyAndFailure pins an empty write's placeholder and that a
// failed write keeps the tool surface with the error text.
func TestWorkspaceWriteEmptyAndFailure(t *testing.T) {
	empty := contract.Event{ID: "c1", Type: "write", RequestID: "r1",
		Payload: map[string]any{"path": "note.txt", "content": ""}}
	r := toolBlock(empty, nil, 60)
	if got := wsPlain(r); !strings.Contains(got, "empty") {
		t.Fatalf("empty write card lacks its placeholder:\n%s", got)
	}

	call := contract.Event{ID: "c2", Type: "write", RequestID: "r2",
		Payload: map[string]any{"path": "secret.txt", "content": "shh"}}
	failed := contract.Event{ID: "a2", Type: "request.failed", RequestID: "r2",
		Payload: map[string]any{"error": "read-only mode: write is not allowed"}}
	r = toolBlock(call, &failed, 60)
	if r.band != bandTool {
		t.Fatalf("failed write band = %v, want bandTool", r.band)
	}
	if got := wsPlain(r); !strings.Contains(got, "read-only mode") {
		t.Fatalf("failed write card missing error:\n%s", got)
	}
}

// TestWorkspaceEditCard pins the edit tool's diff card: old text is marked "-",
// new text "+", and the diff collapses independently of its header.
func TestWorkspaceEditCard(t *testing.T) {
	edits := []any{
		map[string]any{"old_text": "alpha", "new_text": "ALPHA"},
		map[string]any{"old_text": "beta", "new_text": "BETA"},
		map[string]any{"old_text": "gamma", "new_text": "GAMMA"},
		map[string]any{"old_text": "delta", "new_text": "DELTA"},
	}
	call := contract.Event{ID: "c1", Type: "edit", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"path": "pkg/foo.go", "edits": edits}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "applied 4 edit(s) to pkg/foo.go"}}
	r := toolBlock(call, &done, 60)
	header := stripANSI(r.body[0])
	if !strings.Contains(header, "$ edit") || !strings.Contains(header, "pkg/foo.go") || !strings.Contains(header, "4 edits") {
		t.Fatalf("edit header = %q", header)
	}
	got := wsPlain(r)
	for _, want := range []string{"- alpha", "+ ALPHA", "- beta", "+ BETA", "applied 4 edit(s)"} {
		if !strings.Contains(got, want) {
			t.Errorf("edit card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "DELTA") {
		t.Fatalf("collapsed edit diff shows beyond its cap:\n%s", got)
	}
	if !hasKind(r.toggles, "d") || !strings.Contains(got, "click to expand") {
		t.Fatalf("edit diff has no expand hint: %v\n%s", r.toggles, got)
	}
	expanded := toolBlockState(call, &done, 60, map[string]bool{expandKey("c1", "d"): true})
	if got := wsPlain(expanded); !strings.Contains(got, "+ DELTA") || !strings.Contains(got, "click to collapse") {
		t.Fatalf("expanded edit diff incomplete:\n%s", got)
	}
}

// TestWorkspaceReadCard pins the read tool's card: path/range plus the parsed
// size summary on the header, numbered content lines below, and collapse.
func TestWorkspaceReadCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "read", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"path": "code.go", "offset": float64(10), "limit": float64(50)}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "code.go (5 lines, 60 bytes)\n     1\tpackage main\n     2\t\n     3\tfunc a() {}\n     4\tfunc b() {}\n     5\tfunc c() {}"}}
	r := toolBlock(call, &done, 80)
	head := stripANSI(r.body[0])
	for _, want := range []string{"$ read code.go", "lines 10-59", "5 lines", "60 B"} {
		if !strings.Contains(head, want) {
			t.Errorf("read header missing %q: %q", want, head)
		}
	}
	got := wsPlain(r)
	if !strings.Contains(got, "package main") || !strings.Contains(got, "func a() {}") {
		t.Fatalf("read card missing content:\n%s", got)
	}
	if strings.Contains(got, "func b() {}") || !strings.Contains(got, "click to expand") {
		t.Fatalf("read preview not collapsed past three lines:\n%s", got)
	}
	if !hasKind(r.toggles, "r") {
		t.Fatalf("read card recorded no toggle: %v", r.toggles)
	}
	if strings.Contains(strings.Join(r.body[1:], "\n"), "code.go") {
		t.Fatalf("read summary line repeated in the body:\n%s", got)
	}
	flushLeft := false
	for _, ln := range r.body[1:] {
		plain := stripANSI(ln)
		if strings.HasPrefix(plain, "1  package main") {
			flushLeft = true
		} else if strings.Contains(plain, "package main") {
			t.Fatalf("read line keeps a left indent: %q", plain)
		}
	}
	if !flushLeft {
		t.Fatalf("read card lost its flush-left line number:\n%s", got)
	}
	expanded := toolBlockState(call, &done, 80, map[string]bool{expandKey("c1", "r"): true})
	if got := wsPlain(expanded); !strings.Contains(got, "func c() {}") || !strings.Contains(got, "click to collapse") {
		t.Fatalf("expanded read card incomplete:\n%s", got)
	}
}

// TestWorkspaceBashCard pins the bash tool's shell card: the info line carries
// cwd/timeout/exit without the command, a blank row separates it from the
// command line (no prompt prefix), stdout and stderr are separated (the stderr
// rows marked "! "), and the output collapses.
func TestWorkspaceBashCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "bash", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"command": "go test ./...", "cwd": "/repo", "timeout": float64(60)}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "Exit code: 1\nSTDOUT:\nok pkg/a\nFAIL pkg/b\nSTDERR:\nboom\nmore error"}}
	r := toolBlock(call, &done, 80)
	head := stripANSI(r.body[0])
	for _, want := range []string{"$ bash", "in /repo", "timeout 60s", "exit 1"} {
		if !strings.Contains(head, want) {
			t.Errorf("bash header missing %q: %q", want, head)
		}
	}
	if strings.Contains(head, "go test") {
		t.Fatalf("command leaked onto the info line: %q", head)
	}
	if len(r.body) < 3 {
		t.Fatalf("bash card has no command line:\n%s", wsPlain(r))
	}
	if stripANSI(r.body[1]) != "" {
		t.Fatalf("bash info and command are not separated by a blank row: %q", stripANSI(r.body[1]))
	}
	if cmdLine := stripANSI(r.body[2]); !strings.Contains(cmdLine, "go test ./...") || strings.HasPrefix(cmdLine, "$ ") {
		t.Fatalf("bash command line = %q", cmdLine)
	}
	got := wsPlain(r)
	for _, want := range []string{"ok pkg/a", "FAIL pkg/b", "! boom"} {
		if !strings.Contains(got, want) {
			t.Errorf("bash card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Exit code:") || strings.Contains(got, "STDOUT:") || strings.Contains(got, "STDERR:") {
		t.Fatalf("raw bash framing leaked into the card:\n%s", got)
	}
	if strings.Contains(got, "! more error") || !strings.Contains(got, "1 more line") {
		t.Fatalf("bash output not collapsed past three rows:\n%s", got)
	}
	if !hasKind(r.toggles, "o") {
		t.Fatalf("bash card recorded no output toggle: %v", r.toggles)
	}
	expanded := toolBlockState(call, &done, 80, map[string]bool{expandKey("c1", "o"): true})
	if got := wsPlain(expanded); !strings.Contains(got, "! more error") || !strings.Contains(got, "click to collapse") {
		t.Fatalf("expanded bash output incomplete:\n%s", got)
	}
}

// TestWorkspaceBashSuccessAndTimeout pins a zero exit code and the timeout
// preamble notice (kept as a notice, output still shown).
func TestWorkspaceBashSuccessAndTimeout(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "bash", RequestID: "r1",
		Payload: map[string]any{"command": "echo hi"}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "Exit code: 0\nSTDOUT:\nhi"}}
	r := toolBlock(call, &done, 80)
	if head := stripANSI(r.body[0]); !strings.Contains(head, "exit 0") {
		t.Fatalf("success header missing exit code: %q", head)
	}
	if len(r.body) < 3 || stripANSI(r.body[1]) != "" {
		t.Fatalf("bash info and command are not separated by a blank row:\n%s", wsPlain(r))
	}
	if cmdLine := stripANSI(r.body[2]); !strings.Contains(cmdLine, "echo hi") || strings.HasPrefix(cmdLine, "$ ") {
		t.Fatalf("bash command line = %q", cmdLine)
	}
	if got := wsPlain(r); !strings.Contains(got, "hi") {
		t.Fatalf("bash stdout missing:\n%s", got)
	}

	timedOut := contract.Event{ID: "a2", Type: "request.completed", RequestID: "r2",
		Payload: map[string]any{"result": "command timed out after 30s and was killed (process group); partial output preserved:\nExit code: -1\nSTDOUT:\npartial"}}
	r = toolBlock(contract.Event{ID: "c2", Type: "bash", RequestID: "r2", Payload: map[string]any{"command": "sleep 60"}}, &timedOut, 80)
	got := wsPlain(r)
	for _, want := range []string{"command timed out after 30s", "partial", "exit -1"} {
		if !strings.Contains(got, want) {
			t.Errorf("timeout card missing %q:\n%s", want, got)
		}
	}
}

// TestWorkspaceBashCommandCollapses pins the command preview cap: a command
// that wraps past three rows folds behind a click-to-expand hint (and expands
// on click), keeping the info line separate and wrapped rows within the width.
func TestWorkspaceBashCommandCollapses(t *testing.T) {
	cmd := "echo " + strings.Repeat("segment ", 15)
	call := contract.Event{ID: "c1", Type: "bash", RequestID: "r1", Payload: map[string]any{"command": cmd}}
	r := toolBlock(call, nil, 40)
	if got := stripANSI(r.body[0]); !strings.Contains(got, "$ bash") || strings.Contains(got, "segment") {
		t.Fatalf("info line leaked the command: %q", got)
	}
	if len(r.body) != 6 { // header, blank, 3 command rows, fold hint
		t.Fatalf("collapsed command rows = %d, want 6: %q", len(r.body), r.body)
	}
	if stripANSI(r.body[1]) != "" {
		t.Fatalf("bash info and command are not separated by a blank row: %q", stripANSI(r.body[1]))
	}
	if got := stripANSI(r.body[2]); !strings.HasPrefix(got, "echo ") {
		t.Fatalf("command first row = %q", got)
	}
	if got := stripANSI(r.body[5]); !strings.Contains(got, "click to expand") {
		t.Fatalf("command fold hint = %q", got)
	}
	if !hasKind(r.toggles, "c") {
		t.Fatalf("command preview recorded no toggle: %v", r.toggles)
	}
	for i := 2; i < len(r.body); i++ {
		if w := displayWidth(r.body[i]); w > 40 {
			t.Fatalf("command row %d width = %d > 40: %q", i, w, stripANSI(r.body[i]))
		}
		if got := stripANSI(r.body[i]); strings.HasPrefix(got, "$ ") {
			t.Fatalf("command row %d still carries a prompt prefix: %q", i, got)
		}
	}

	expanded := toolBlockState(call, nil, 40, map[string]bool{expandKey("c1", "c"): true})
	joined := wsPlain(expanded)
	if !strings.Contains(joined, "click to collapse") || len(expanded.body) <= len(r.body) {
		t.Fatalf("expanded command incomplete:\n%s", joined)
	}
	for i, ln := range expanded.body {
		if w := displayWidth(ln); w > 40 {
			t.Fatalf("expanded command row %d width = %d > 40: %q", i, w, stripANSI(ln))
		}
	}
}

// TestWorkspaceBashHugeCommandCapsRows pins that a very large command (many
// lines or one long line) still renders a bounded preview with the hidden line
// count, never flooding the transcript.
func TestWorkspaceBashHugeCommandCapsRows(t *testing.T) {
	many := strings.TrimSpace(strings.Repeat("echo line\n", 50))
	call := contract.Event{ID: "c1", Type: "bash", RequestID: "r1", Payload: map[string]any{"command": many}}
	r := toolBlock(call, nil, 60)
	if len(r.body) != 6 {
		t.Fatalf("multi-line command rows = %d, want 6: %q", len(r.body), r.body)
	}
	got := wsPlain(r)
	if !strings.Contains(got, "47 more lines · click to expand") {
		t.Fatalf("multi-line command hint wrong:\n%s", got)
	}
	if n := strings.Count(got, "echo line"); n != 3 {
		t.Fatalf("collapsed command shows %d command rows, want 3:\n%s", n, got)
	}

	oneLine := strings.Repeat("x", 1000)
	call = contract.Event{ID: "c2", Type: "bash", RequestID: "r2", Payload: map[string]any{"command": oneLine}}
	r = toolBlock(call, nil, 60)
	if len(r.body) != 6 {
		t.Fatalf("single-line huge command rows = %d, want 6", len(r.body))
	}
	for i, ln := range r.body {
		if w := displayWidth(ln); w > 60 {
			t.Fatalf("row %d width = %d > 60: %q", i, w, stripANSI(ln))
		}
	}
	if got := wsPlain(r); strings.Contains(got, strings.Repeat("x", 200)) || !strings.Contains(got, "click to expand") {
		t.Fatalf("huge single-line command leaked:\n%s", got)
	}
}

// TestWorkspaceLsCard pins the ls card: directory names in the listing, the
// counts summary, and no raw JSON payload.
func TestWorkspaceLsCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "ls", TargetWorkerID: "workspace", RequestID: "r1"}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "[dir]  cmd\n[file] README.md\n\n1 files, 1 directories"}}
	r := toolBlock(call, &done, 60)
	if head := stripANSI(r.body[0]); !strings.Contains(head, "$ ls .") {
		t.Fatalf("ls header = %q", head)
	}
	got := wsPlain(r)
	for _, want := range []string{"[dir]  cmd", "[file] README.md", "1 files, 1 directories"} {
		if !strings.Contains(got, want) {
			t.Errorf("ls card missing %q:\n%s", want, got)
		}
	}
}

// TestWorkspaceGrepAndFindCards pins grep/find cards: pattern and scope lead
// the header, matches/paths sit below and collapse as a list.
func TestWorkspaceGrepAndFindCards(t *testing.T) {
	grep := contract.Event{ID: "c1", Type: "grep", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"pattern": "func main", "path": "app", "include": "*.go"}}
	grepDone := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"result": "app/main.go:12:func main() {}\napp/x.go:3:func main() {}"}}
	r := toolBlock(grep, &grepDone, 80)
	head := stripANSI(r.body[0])
	for _, want := range []string{"$ grep func main", "in app", "include *.go"} {
		if !strings.Contains(head, want) {
			t.Errorf("grep header missing %q: %q", want, head)
		}
	}
	got := wsPlain(r)
	if !strings.Contains(got, "app/main.go:12:func main() {}") || strings.Contains(got, `"pattern"`) {
		t.Fatalf("grep card wrong:\n%s", got)
	}

	// Many matches collapse behind a list preview hint.
	many := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		many = append(many, "app/f.go:1:match")
	}
	grepDone.Payload["result"] = strings.Join(many, "\n")
	r = toolBlock(grep, &grepDone, 80)
	if !hasKind(r.toggles, "r") || !strings.Contains(wsPlain(r), "click to expand") {
		t.Fatalf("long grep result did not collapse: %v", r.toggles)
	}

	find := contract.Event{ID: "c2", Type: "find", TargetWorkerID: "workspace", RequestID: "r2",
		Payload: map[string]any{"pattern": "*.md", "path": "doc"}}
	findDone := contract.Event{ID: "a2", Type: "request.completed", RequestID: "r2",
		Payload: map[string]any{"result": "doc/a.md\ndoc/b.md"}}
	r = toolBlock(find, &findDone, 80)
	head = stripANSI(r.body[0])
	if !strings.Contains(head, "$ find *.md") || !strings.Contains(head, "in doc") {
		t.Fatalf("find header = %q", head)
	}
	if got := wsPlain(r); !strings.Contains(got, "doc/a.md") || !strings.Contains(got, "doc/b.md") {
		t.Fatalf("find card missing paths:\n%s", got)
	}
}

// TestWorkspaceReadImgCard pins that an image reply is summarized by MIME type
// and size rather than dumping base64 into the terminal.
func TestWorkspaceReadImgCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "readImg", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"path": "shots/ui.png"}}
	blob := strings.Repeat("QUFB", 400) // 1600 base64 chars ≈ 1.2 KB
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1",
		Payload: map[string]any{"content": []any{map[string]any{
			"type": "image", "mime": "image/png", "data": blob}}}}
	r := toolBlock(call, &done, 80)
	head := stripANSI(r.body[0])
	for _, want := range []string{"$ readImg shots/ui.png", "image/png", "KB"} {
		if !strings.Contains(head, want) {
			t.Errorf("readImg header missing %q: %q", want, head)
		}
	}
	got := wsPlain(r)
	if strings.Contains(got, blob) || strings.Contains(got, strings.Repeat("QUFB", 4)) {
		t.Fatalf("readImg card leaked base64:\n%s", got)
	}
}

// TestWorkspaceSkillsCard pins the skills card: the query and count lead the
// header and each skill reads as name — description with its path below.
func TestWorkspaceSkillsCard(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "skills", TargetWorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"query": "deploy"}}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1", Payload: map[string]any{
		"skills": []any{map[string]any{
			"name": "deploy", "description": "Ship the app", "path": "/repo/.niq/skills/deploy",
		}},
		"total": 1,
	}}
	r := toolBlock(call, &done, 80)
	head := stripANSI(r.body[0])
	for _, want := range []string{"$ skills", `query "deploy"`, "1 skill"} {
		if !strings.Contains(head, want) {
			t.Errorf("skills header missing %q: %q", want, head)
		}
	}
	got := wsPlain(r)
	for _, want := range []string{"deploy — Ship the app", "/repo/.niq/skills/deploy"} {
		if !strings.Contains(got, want) {
			t.Errorf("skills card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"skills"`) || strings.Contains(got, `"total"`) {
		t.Fatalf("raw skills JSON leaked into the card:\n%s", got)
	}
}

// TestWorkspaceMountAndModeCards pins the workspace config tools' compact
// cards: mount.* lists the resulting mount set with the primary marked, and
// mode.set / approver.set show their change in the header.
func TestWorkspaceMountAndModeCards(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "mount.list", TargetWorkerID: "workspace", RequestID: "r1"}
	done := contract.Event{ID: "a1", Type: "request.completed", RequestID: "r1", Payload: map[string]any{
		"mounts": []any{"/a", "/b"}, "primary": "/a",
	}}
	r := toolBlock(call, &done, 60)
	header := stripANSI(r.body[0])
	if !strings.Contains(header, "$ mount.list") {
		t.Fatalf("mount.list header = %q", header)
	}
	got := wsPlain(r)
	if !strings.Contains(got, "/a  (primary)") || !strings.Contains(got, "/b") || strings.Contains(got, `"mounts"`) {
		t.Fatalf("mount.list card wrong:\n%s", got)
	}

	add := contract.Event{ID: "c2", Type: "mount.add", RequestID: "r2", Payload: map[string]any{"path": "/c"}}
	addDone := contract.Event{ID: "a2", Type: "request.completed", RequestID: "r2", Payload: map[string]any{
		"mounts": []any{"/a", "/c"}, "primary": "/a", "added": "/c",
	}}
	r = toolBlock(add, &addDone, 60)
	if head := stripANSI(r.body[0]); !strings.Contains(head, "$ mount.add /c") {
		t.Fatalf("mount.add header = %q", head)
	}
	if got := wsPlain(r); !strings.Contains(got, "/c") || !strings.Contains(got, "/a  (primary)") {
		t.Fatalf("mount.add card missing mounts:\n%s", got)
	}

	mode := contract.Event{ID: "c3", Type: "mode.set", RequestID: "r3", Payload: map[string]any{"mode": "readonly"}}
	modeDone := contract.Event{ID: "a3", Type: "request.completed", RequestID: "r3", Payload: map[string]any{"mode": "readonly"}}
	r = toolBlock(mode, &modeDone, 60)
	if got := wsPlain(r); !strings.Contains(got, "$ mode.set readonly") || strings.Contains(got, "{") {
		t.Fatalf("mode.set card wrong:\n%s", got)
	}
}

// TestWorkspaceTranscriptPairsCallAndAnswer pins that a workspace tool call and
// its answer render as one specialized card in the transcript.
func TestWorkspaceTranscriptPairsCallAndAnswer(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "write", WorkerID: "reason", TargetWorkerID: "workspace",
		RequestID: "r1", Payload: map[string]any{"path": "hello.txt", "content": "hello"}}
	done := contract.Event{ID: "a1", Type: "request.completed", WorkerID: "workspace", RequestID: "r1",
		Payload: map[string]any{"result": "wrote 5 bytes to hello.txt"}}
	lines := renderEvents([]contract.Event{call, done}, "", 60)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "$ write hello.txt") || !strings.Contains(joined, "hello") || !strings.Contains(joined, "wrote 5 bytes") {
		t.Fatalf("transcript write card incomplete:\n%s", joined)
	}
	if strings.Contains(joined, `"path"`) || strings.Count(joined, "request.completed") > 0 {
		t.Fatalf("write call/answer did not fold into one card:\n%s", joined)
	}
}

// TestWorkspaceShapeFallback pins that an event whose payload does not match a
// workspace tool (e.g. a same-named event from another worker) keeps the
// generic tool card.
func TestWorkspaceShapeFallback(t *testing.T) {
	call := contract.Event{ID: "c1", Type: "write", TargetWorkerID: "other", RequestID: "r1",
		Payload: map[string]any{"something": "else"}}
	r := toolBlock(call, nil, 60)
	if head := stripANSI(r.body[0]); !strings.Contains(head, "$ write → other") {
		t.Fatalf("non-workspace-shaped write should fall back to the generic card: %q", head)
	}
}
