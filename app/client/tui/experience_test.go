package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/contract"
)

func newRefTestChat(t *testing.T) *chat {
	t.Helper()
	c, _ := newTestChat(t)
	c.workers = []contract.Worker{
		{ID: "ws-alpha", Type: "workspace", Label: "Alpha 工作区", State: "running", Online: true},
		{ID: "ws-off", Type: "workspace", Label: "Offline", State: "stopped", Online: false},
		{ID: "niq", Type: "reason", Online: true},
	}
	c.skills = map[string][]contract.WorkerSkill{
		"ws-alpha": {
			{Name: "review", Description: "Review a diff", Path: "/work/review"},
			{Name: "changelog", Description: "Draft a changelog", Path: "/work/changelog"},
		},
	}
	c.skillsLoaded = map[string]bool{"ws-alpha": true}
	c.programs = []contract.Program{
		{Name: "ops/backup", ContentType: "playbook", Description: "Back up data", Tags: []string{"ops"}},
		{Name: "ops/deploy", ContentType: "playbook", Description: "Deploy a service", Tags: []string{"ops"}},
		{Name: "ptc/hello", ContentType: "playbook", Description: "PTC hello"},
		{Name: "test-simple", ContentType: "instruction", Description: "Simple test"},
	}
	c.programsLoaded = true
	return c
}

// indexOfValue is the row of a menu item by its value: the '@' root starts
// with the worker rows, so tests no longer address branches by position.
func indexOfValue(items []menuItem, value string) int {
	for i, it := range items {
		if it.value == value {
			return i
		}
	}
	return -1
}

func menuLabels(items []menuItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.label
	}
	return out
}

// TestExperienceAtRootIsCategories pins the '@' root: one directory row per
// reference kind (no flat worker rows and no '@' prefix in labels), with worker
// search flowing into the workers branch.
func TestExperienceAtRootIsCategories(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("@")
	labels := menuLabels(c.commandList())
	if strings.Join(labels, ",") != "skills,programs,workers" {
		t.Fatalf("@ root = %v, want skills,programs,workers", labels)
	}
	for _, it := range c.commandList() {
		if strings.Contains(it.label, "@") {
			t.Fatalf("reference row %q carries '@'", it.label)
		}
	}

	// Typing a worker name filters the root to the workers category, and the
	// category keeps the query while it opens.
	c.in.setDraft("@niq")
	if got := menuLabels(c.commandList()); len(got) != 1 || got[0] != "workers" {
		t.Fatalf("@niq root = %v, want workers", got)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil)
	if len(c.cmdPath) != 1 || c.cmdPath[0] != "workers" {
		t.Fatalf("path after workers category = %v", c.cmdPath)
	}
	rows := c.commandList()
	if len(rows) != 1 || rows[0].label != "niq" || rows[0].value != "worker:niq" {
		t.Fatalf("workers filtered by niq = %+v", rows)
	}
	if strings.Contains(rows[0].label, "@") {
		t.Fatalf("worker row %q carries '@'", rows[0].label)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil)
	if got := c.in.text(); got != "[worker id=niq; type=reason] " {
		t.Fatalf("draft after worker pick = %q", got)
	}
	inRows, _, _ := c.in.rows(80)
	if len(inRows) == 0 || !strings.Contains(inRows[0], "[worker niq]") {
		t.Fatalf("worker chip row = %q, want [worker niq]", inRows)
	}
}

// TestExperienceProgramGroups pins the program branch: slash-prefixed names
// group by their first segment (ops, ptc) and flat names share the trailing
// "other" bucket; picking a program inserts a chip that expands to the sentence.
func TestExperienceProgramGroups(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("@")
	// The '@' root lists the workers first, then skills and programs.
	c.cmdCur = indexOfValue(c.commandList(), "programs")
	if c.cmdCur < 0 {
		t.Fatalf("no programs row in %v", menuLabels(c.commandList()))
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // programs
	if len(c.cmdPath) != 1 || c.cmdPath[0] != "programs" {
		t.Fatalf("path after root commit = %v", c.cmdPath)
	}
	if got := c.in.text(); got != "@" {
		t.Fatalf("draft after entering branch = %q, want @", got)
	}

	// Groups sorted with the ungrouped bucket last.
	groups := menuLabels(c.commandList())
	want := []string{"ops", "ptc", "other"}
	if strings.Join(groups, ",") != strings.Join(want, ",") {
		t.Fatalf("groups = %v, want %v", groups, want)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ops
	if got := menuLabels(c.commandList()); len(got) != 2 || got[0] != "ops/backup" || got[1] != "ops/deploy" {
		t.Fatalf("ops programs = %v", got)
	}
	c.handleKey(ctx, press{Kind: pressDown}, nil)
	c.handleKey(ctx, press{Kind: pressEnter}, nil)

	wantSentence := `Use the "ops/deploy" program.`
	if got := c.in.text(); got != wantSentence+" " {
		t.Fatalf("draft text = %q, want %q", got, wantSentence+" ")
	}
	rows, _, _ := c.in.rows(80)
	if len(rows) == 0 || !strings.Contains(rows[0], "[program ops/deploy]") {
		t.Fatalf("chip row = %q", rows)
	}
	if c.cmdPath != nil {
		t.Fatalf("menu path not cleared after insert: %v", c.cmdPath)
	}
}

// TestExperienceSlashNameFiltering pins that a typed slash-name filters down
// through the tree: "/ptc/" → programs → ptc → ptc/hello, replacing the whole
// token with the chip.
func TestExperienceSlashNameFiltering(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("@ptc/")
	if got := menuLabels(c.commandList()); len(got) != 1 || got[0] != "programs" {
		t.Fatalf("root filtered to %v, want just programs", got)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // programs branch
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ptc group (only match)
	if got := menuLabels(c.commandList()); len(got) != 1 || got[0] != "ptc/hello" {
		t.Fatalf("ptc page filtered to %v, want ptc/hello", got)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ptc/hello (only match)

	if got := c.in.text(); got != `Use the "ptc/hello" program. ` {
		t.Fatalf("draft text = %q", got)
	}
}

// TestExperienceSkillFlow pins skill → workspace worker → skill insertion,
// including the worker label/id in the sentence and the compact chip label.
func TestExperienceSkillFlow(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("@")
	c.cmdCur = indexOfValue(c.commandList(), "skills")
	if c.cmdCur < 0 {
		t.Fatalf("no skills row in %v", menuLabels(c.commandList()))
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // skills
	if len(c.cmdPath) != 1 || c.cmdPath[0] != "skills" {
		t.Fatalf("path after skills = %v", c.cmdPath)
	}
	// Only the online, running workspace worker is listed.
	workers := menuLabels(c.commandList())
	if len(workers) != 1 || workers[0] != "Alpha 工作区" {
		t.Fatalf("workers = %v", workers)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ws-alpha
	if got := menuLabels(c.commandList()); len(got) != 2 || got[0] != "review" {
		t.Fatalf("skills = %v", got)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil)

	wantSentence := `Use the "review" skill from workspace worker Alpha 工作区 (ws-alpha).`
	if got := c.in.text(); got != wantSentence+" " {
		t.Fatalf("draft text = %q, want %q", got, wantSentence+" ")
	}
	rows, _, _ := c.in.rows(80)
	if len(rows) == 0 || !strings.Contains(rows[0], "[skill review · Alpha 工作区]") {
		t.Fatalf("chip row = %q", rows)
	}
}

// TestExperienceMidSentence pins a reference picked after prose: only the slash
// token is replaced, the surrounding text stays, and one-shot commands are not
// offered mid-sentence.
func TestExperienceMidSentence(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("hello @mo")
	if got := c.commandList(); got != nil {
		t.Fatalf("one-shot commands offered mid-sentence: %v", menuLabels(got))
	}

	c.in.setDraft("please @ptc/")
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // programs branch
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ptc
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // ptc/hello
	got := c.in.text()
	if !strings.HasPrefix(got, "please ") || !strings.Contains(got, `Use the "ptc/hello" program.`) {
		t.Fatalf("mid-sentence draft = %q", got)
	}
}

// TestExperienceBackspaceWalksBack pins Backspace on an empty query steps out
// of a branch instead of deleting the slash, and Esc clears everything.
func TestExperienceBackspaceWalksBack(t *testing.T) {
	c := newRefTestChat(t)
	ctx := context.Background()

	c.in.setDraft("@")
	c.cmdCur = indexOfValue(c.commandList(), "skills")
	c.handleKey(ctx, press{Kind: pressEnter}, nil) // skills
	if len(c.cmdPath) != 1 {
		t.Fatalf("path = %v", c.cmdPath)
	}
	c.handleKey(ctx, press{Kind: pressBackspace}, nil)
	if len(c.cmdPath) != 0 {
		t.Fatalf("backspace did not walk back: path = %v", c.cmdPath)
	}
	if got := c.in.text(); got != "@" {
		t.Fatalf("draft after walking back = %q, want @", got)
	}
	root := menuLabels(c.commandList())
	if len(root) == 0 || indexOfValue(c.commandList(), "skills") < 0 || indexOfValue(c.commandList(), "programs") < 0 {
		t.Fatalf("root list after walking back = %v", root)
	}

	c.cmdCur = indexOfValue(c.commandList(), "skills")
	c.handleKey(ctx, press{Kind: pressEnter}, nil)
	c.handleKey(ctx, press{Kind: pressEsc}, nil)
	if c.cmdPath != nil {
		t.Fatalf("esc left path %v", c.cmdPath)
	}
	if got := c.in.text(); got != "" {
		t.Fatalf("esc left draft %q", got)
	}
}

// TestReferenceChipIsAtomic pins the chip deletes as one character and its
// sentence is only expanded when reading the message out.
func TestReferenceChipIsAtomic(t *testing.T) {
	in := newInput()
	r := in.addRefChip("program ops/deploy", `Use the "ops/deploy" program.`)
	in.ed.insert(r)
	in.ed.insert(' ')
	if got := in.text(); got != `Use the "ops/deploy" program. ` {
		t.Fatalf("expanded text = %q", got)
	}
	in.ed.backspace() // the trailing space
	in.ed.backspace() // the whole chip
	if got := in.text(); got != "" {
		t.Fatalf("chip was not atomic: %q", got)
	}
}

// TestReferenceTranscriptPlaceholder pins that the echoed user message renders
// the chip label instead of the raw skill/program sentence, in both languages
// and alongside surrounding prose.
func TestReferenceTranscriptPlaceholder(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "zh program",
			text: `请使用「ops/deploy」程序。`,
			want: "[program ops/deploy]",
		},
		{
			name: "en program",
			text: `Use the "ptc/hello" program.`,
			want: "[program ptc/hello]",
		},
		{
			name: "zh skill",
			text: `请使用工作区 worker Alpha 工作区 (ws-alpha) 的「review」技能。`,
			want: "[skill review · Alpha 工作区]",
		},
		{
			name: "en skill",
			text: `Use the "translate" skill from workspace worker Beta 工作区 (ws-beta).`,
			want: "[skill translate · Beta 工作区]",
		},
		{
			name: "worker mention",
			text: `[worker id=niq; type=reason] please look`,
			want: "[worker niq] please look",
		},
		{
			name: "mixed prose",
			text: `please 请使用「ops/deploy」程序。 and Use the "ptc/hello" program. thanks`,
			want: `please [program ops/deploy] and [program ptc/hello] thanks`,
		},
	}
	for _, tc := range cases {
		if got := replaceReferenceSentences(tc.text); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	ev := contract.Event{Type: "worker.input", WorkerID: "user", Payload: map[string]any{
		"content": []any{map[string]any{"type": "text", "text": `please 请使用「ops/deploy」程序。`}},
	}}
	r, ok := describe(ev, 80)
	if !ok {
		t.Fatal("user message not rendered")
	}
	joined := strings.Join(r.body, "\n")
	if !strings.Contains(joined, "[program ops/deploy]") || strings.Contains(joined, "请使用「ops/deploy」程序。") {
		t.Fatalf("transcript body = %q", joined)
	}
}

// TestExperienceFlatPrograms pins that a project with no slash-prefixed program
// names skips the group level: choosing programs lists them flat, without an
// "other" bucket row.
func TestExperienceFlatPrograms(t *testing.T) {
	c := newRefTestChat(t)
	c.programs = []contract.Program{
		{Name: "beta", ContentType: "playbook", Description: "Second"},
		{Name: "alpha", ContentType: "playbook", Description: "First"},
	}
	c.programsLoaded = true
	ctx := context.Background()

	c.in.setDraft("@")
	c.cmdCur = indexOfValue(c.commandList(), "programs")
	c.handleKey(ctx, press{Kind: pressEnter}, nil)
	if len(c.cmdPath) != 1 || c.cmdPath[0] != "programs" {
		t.Fatalf("path = %v", c.cmdPath)
	}
	rows := menuLabels(c.commandList())
	if strings.Join(rows, ",") != "alpha,beta" {
		t.Fatalf("flat programs = %v, want alpha,beta (no other group)", rows)
	}
	c.handleKey(ctx, press{Kind: pressEnter}, nil)
	if got := c.in.text(); got != `Use the "alpha" program. ` {
		t.Fatalf("draft = %q", got)
	}
	if c.cmdPath != nil {
		t.Fatalf("menu path not cleared: %v", c.cmdPath)
	}
}
