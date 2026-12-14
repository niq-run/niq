// Tests for the program attribute: the runtime attach/detach contract, the
// single-attribute restore rule, and the prompt-cache ledger — the system prompt
// renders only the applied set, so an operation reaches it at a cache-reset
// boundary instead of mid-episode. These are the invariants the prompt-cache
// optimization rests on.
package reason

import (
	"errors"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestProgramAttachDetach exercises the runtime program mutations: pure-add
// semantics (duplicate name rejected), locked protection on detach, and
// not-found errors.
func TestProgramAttachDetach(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	if _, err := w.AttachProgram(program.Program{
		Meta:         program.Meta{Name: "p1", ContentType: "instruction"},
		EntryContent: program.ProgramContent{Content: "x"},
	}); err != nil {
		t.Fatalf("attach p1: %v", err)
	}
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "p1", ContentType: "instruction"}}); err == nil {
		t.Fatal("duplicate attach should fail")
	}
	if _, err := w.DetachProgram("nope"); err == nil {
		t.Fatal("detach of missing program should fail")
	}

	// Locked programs may be attached but not detached via the meta-extension.
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "locked", ContentType: "playbook", Locked: true}}); err != nil {
		t.Fatalf("attach locked: %v", err)
	}
	if _, err := w.DetachProgram("locked"); err == nil {
		t.Fatal("detach of locked program should fail")
	}

	if _, err := w.DetachProgram("p1"); err != nil {
		t.Fatalf("detach p1: %v", err)
	}
	got := w.Programs()
	if len(got) != 1 || got[0].Name != "locked" {
		t.Fatalf("after ops: %+v", got)
	}
}

// TestProgramSnapshotRestoreOverrides verifies the single-attribute contract:
// once a worker has a snapshot, restore unconditionally overrides config, so a
// config-only program is dropped in favour of the snapshot's list.
// TestSnapshotCarriesNoProgramState: the program set is configuration now. A
// snapshot must not carry it, and a restore must leave the declaration's set in
// place instead of overriding it.
func TestSnapshotCarriesNoProgramState(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs = programState{Applied: []program.Program{
		{Meta: program.Meta{Name: "cfg-only", ContentType: "instruction"}, EntryContent: program.ProgramContent{Content: "c"}},
	}}
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "runtime", ContentType: "playbook"}}); err != nil {
		t.Fatal(err)
	}
	snap, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"program_state"`, `"programs"`} {
		if strings.Contains(string(snap), key) {
			t.Fatalf("snapshot carries %s: %s", key, snap)
		}
	}

	w2 := newTestWorker(&staticProvider{}, nil)
	w2.programs = programState{Applied: []program.Program{
		{Meta: program.Meta{Name: "other-cfg", ContentType: "instruction"}, EntryContent: program.ProgramContent{Content: "o"}},
	}}
	if err := w2.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := programNames(w2.Programs()); len(got) != 1 || got[0] != "other-cfg" {
		t.Fatalf("restore changed the configured programs: %v", got)
	}
}
func instrProgram(name, content string) program.Program {
	return program.Program{
		Meta:         program.Meta{Name: name, ContentType: program.ContentTypeInstruction},
		Path:         name,
		EntryContent: program.ProgramContent{Name: name, FormType: program.FormTypePrompt, Path: name, Content: content},
	}
}

func playbookProgram(name, desc string) program.Program {
	return program.Program{
		Meta: program.Meta{Name: name, ContentType: program.ContentTypePlaybook, Description: desc},
		Path: name,
	}
}

// mustAttachProgram records an attach through the handler-side entry point
// (which requires w.mu held).
func mustAttachProgram(t *testing.T, w *BaseReasonWorker, p program.Program) ProgramOp {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	op, err := w.AttachProgramLocked(p)
	if err != nil {
		t.Fatalf("attach %q: %v", p.Name, err)
	}
	return op
}

func mustDetachProgram(t *testing.T, w *BaseReasonWorker, name string) ProgramOp {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	op, err := w.DetachProgramLocked(name)
	if err != nil {
		t.Fatalf("detach %q: %v", name, err)
	}
	return op
}

func programNames(list []program.Program) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name)
	}
	return out
}

// TestFoldTranscriptArmsOnlyOnRewrite pins the boundary criterion: it is read
// from the fold itself (a head is the transcript's new front), not declared by
// the caller. A compression that folds nothing must therefore be harmless —
// were the caller's own "rewrote" verdict trusted instead, one wrong boolean
// would re-render the prompt and throw away a warm prefix cache.
func TestFoldTranscriptArmsOnlyOnRewrite(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	w.tailTokens = 1 // a tiny tail budget so a two-message transcript really folds
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}},
	}}})
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	// No-op fold: the whole transcript fits the tail budget, so nothing is
	// folded and the ledger is not armed.
	res := w.foldTranscript(w.transcript.Fork(-1), digestForTest("older history"))
	if res.Applied {
		t.Fatalf("expected a no-op fold, got %+v", res)
	}
	if w.programs.ApplyPending {
		t.Fatal("a fold with no head must not arm the ledger")
	}
	if got := w.buildInstruction(); strings.Contains(got, "EXTRA RULE") {
		t.Fatalf("prompt must stay unchanged after a no-op fold:\n%s", got)
	}

	// Real compression: the digest replaces the front, so the fold arms it.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "more"}},
	}}})
	res = w.foldTranscript(w.transcript.Fork(-1), digestForTest("older history"))
	if !res.Applied {
		t.Fatalf("expected the fold to apply, got %+v", res)
	}
	if !w.programs.ApplyPending {
		t.Fatal("a fold that installs a new head must arm the ledger")
	}
	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("the round after a rewrite should render the ledger:\n%s", req.Context.SystemPrompt)
	}
}

// digestForTest builds a digest head the way the compactor does.
func digestForTest(text string) []llm.Message {
	return []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "[context digest] " + text}}}}
}

// TestProgramLedgerDefersApply is the core contract: an operation is recorded,
// becomes effective immediately (the effective view and its checks see it), but
// the applied set — the only input of the system prompt — does not change.
func TestProgramLedgerDefersApply(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}

	before := w.buildInstruction()
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))
	mustAttachProgram(t, w, playbookProgram("book", "a procedure"))

	if got := w.buildInstruction(); got != before {
		t.Fatalf("system prompt changed with a pending ledger:\n%s", got)
	}
	if got := programNames(w.Programs()); len(got) != 3 || got[0] != "base" || got[1] != "extra" || got[2] != "book" {
		t.Fatalf("effective view should carry pending operations, got %v", got)
	}
	if len(w.programs.Delta) != 2 {
		t.Fatalf("ledger should hold 2 operations, got %d", len(w.programs.Delta))
	}
	if len(w.programs.Applied) != 1 {
		t.Fatalf("applied set must not change before an boundary, got %v", programNames(w.programs.Applied))
	}
}

// TestProgramLedgerFoldOrder pins the replay semantics: apply folds in issue
// order, so detach-then-attach is a replacement and attach-then-detach cancels.
func TestProgramLedgerFoldOrder(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}

	// Cancel a pending attach: attach then detach before any apply.
	mustAttachProgram(t, w, instrProgram("temp", "TEMP RULE"))
	mustDetachProgram(t, w, "temp")
	if ops := w.programs.Apply(); len(ops) != 2 {
		t.Fatalf("apply should report the 2 settled operations, got %d", len(ops))
	}
	if got := programNames(w.programs.Applied); len(got) != 1 || got[0] != "base" {
		t.Fatalf("attach+detach should cancel out, got %v", got)
	}

	// Replace an applied entry: detach then attach again.
	mustDetachProgram(t, w, "base")
	mustAttachProgram(t, w, instrProgram("base", "REPLACED RULE"))
	w.programs.Apply()
	if len(w.programs.Applied) != 1 || w.programs.Applied[0].EntryContent.Content != "REPLACED RULE" {
		t.Fatalf("detach+attach should replace in place, got %+v", w.programs.Applied)
	}
}

// TestProgramLedgerChecksRunOnEffectiveView keeps attach/detach's safety rules
// unchanged even while the operation is still pending.
func TestProgramLedgerChecksRunOnEffectiveView(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	mustAttachProgram(t, w, instrProgram("p1", "x"))
	// A pending attach already counts as present: attach stays purely additive.
	if _, err := w.AttachProgram(instrProgram("p1", "y")); err == nil {
		t.Fatal("duplicate attach should fail against the pending ledger")
	}
	// A locked program is protected from the moment it is recorded.
	locked := instrProgram("locked", "y")
	locked.Locked = true
	mustAttachProgram(t, w, locked)
	if _, err := w.DetachProgram("locked"); err == nil {
		t.Fatal("a pending locked program should not be detachable")
	}
}

// TestPromptFoldsLedgerAtResetBoundary covers the settlement: after a compaction
// arms it, the very next round renders the new applied set and consumes both the
// ledger and the arm.
func TestPromptFoldsLedgerAtResetBoundary(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true // a prompt is already cached at the provider
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	if got := w.buildInstruction(); strings.Contains(got, "EXTRA RULE") {
		t.Fatalf("pending program must not be in the prompt yet:\n%s", got)
	}

	w.ApplyProgramsAtNextRound()
	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("boundary should fold the ledger into the prompt:\n%s", req.Context.SystemPrompt)
	}
	if w.programs.ApplyPending {
		t.Fatal("the arm should be consumed by the fold")
	}
	if len(w.programs.Delta) != 0 {
		t.Fatalf("ledger should be settled, got %d operations", len(w.programs.Delta))
	}
	// The prompt is byte-stable for later rounds.
	_, req2 := w.prepareReasoning()
	if req2.Context.SystemPrompt != req.Context.SystemPrompt {
		t.Fatal("system prompt must stay byte-identical between rounds")
	}
}

// TestPromptKeepsLedgerWithoutBoundary is the negative half: rounds alone never
// fold a pending operation, because that would change the head of the request.
func TestPromptKeepsLedgerWithoutBoundary(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	for i := 0; i < 3; i++ {
		_, req := w.prepareReasoning()
		if strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
			t.Fatalf("round %d folded the ledger without a reset boundary", i)
		}
	}
	if len(w.programs.Delta) != 1 {
		t.Fatal("the ledger should still be pending")
	}
}

// TestPromptFoldsBeforeFirstRequest: with no cached prefix there is nothing to
// protect, so the first request simply renders everything.
func TestPromptFoldsBeforeFirstRequest(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("the first request should render the ledger:\n%s", req.Context.SystemPrompt)
	}
	if len(w.programs.Delta) != 0 {
		t.Fatal("the first request should settle the ledger")
	}
}

// TestProgramLedgerAppliesOnProviderSwitch: a switch starts on a cold cache, so
// the ledger is settled immediately rather than waiting for a compaction.
func TestProgramLedgerAppliesOnProviderSwitch(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	w.mu.Lock()
	w.applyProgramsLocked()
	w.mu.Unlock()

	if got := programNames(w.programs.Applied); len(got) != 1 || got[0] != "extra" {
		t.Fatalf("provider switch should settle the ledger, applied = %v", got)
	}
}

// TestProgramLedgerSurvivesSnapshot: the debt is persisted with the worker, so a
// restart still folds at the boundary rather than losing the change.
// TestAttachWritesProgramsToConfig: attach persists the effective set to the
// declaration; the prompt still lags behind it (the ledger defers the applied
// set to the next cache-reset boundary), but a restart reads the full set.
func TestAttachWritesProgramsToConfig(t *testing.T) {
	var patch map[string]any
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Bus:      newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("base", "BASE RULE")}}

	evt := event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "extra", "content_type": "instruction", "content": "EXTRA RULE",
	})
	evt.RequestId = "a1"
	w.mu.Lock()
	handleProgramAttach(w, evt)
	w.mu.Unlock()

	got, _ := patch["programs"].([]any)
	if len(got) != 2 {
		t.Fatalf("persisted programs = %v, want base + extra", patch["programs"])
	}
	names := map[string]bool{}
	for _, raw := range got {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	if !names["base"] || !names["extra"] {
		t.Fatalf("persisted programs = %v", got)
	}
	// The system prompt still renders the applied set; the effective set has both.
	if applied := programNames(w.programs.Applied); len(applied) != 1 || applied[0] != "base" {
		t.Fatalf("applied = %v, want the deferred one-entry set", applied)
	}
	if eff := programNames(w.Programs()); len(eff) != 2 {
		t.Fatalf("effective = %v, want base + extra", eff)
	}
}

// TestDetachLastWritesExplicitEmpty: detaching the final program writes an
// explicit empty list, which ParsePrograms reads as "no programs" rather than
// "seed the default".
func TestDetachLastWritesExplicitEmpty(t *testing.T) {
	var patch map[string]any
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Bus:      newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("only", "ONLY")}}

	evt := event.New(TypeProgramDetach, "tester", map[string]any{"name": "only"})
	evt.RequestId = "d1"
	w.mu.Lock()
	handleProgramDetach(w, evt)
	w.mu.Unlock()

	progs, ok := patch["programs"].([]any)
	if !ok || progs == nil || len(progs) != 0 {
		t.Fatalf("persisted programs = %#v, want an explicit empty list", patch["programs"])
	}
}

// TestAttachPersistFailureChangesNothing: a failed declaration write leaves the
// in-memory set (and the ledger) untouched and reports the error.
func TestAttachPersistFailureChangesNothing(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Bus:      newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("base", "BASE")}}

	evt := event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "extra", "content_type": "instruction", "content": "EXTRA",
	})
	evt.RequestId = "a2"
	w.mu.Lock()
	handleProgramAttach(w, evt)
	w.mu.Unlock()

	if got := programNames(w.Programs()); len(got) != 1 || got[0] != "base" {
		t.Fatalf("programs changed after a failed write: %v", got)
	}
	if len(w.programs.Delta) != 0 {
		t.Fatalf("ledger changed after a failed write: %+v", w.programs.Delta)
	}
}
