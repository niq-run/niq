package prompt

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/program"
)

func TestBuildInstructionEmpty(t *testing.T) {
	s := RenderWorker("r1", nil)
	if !strings.Contains(s, "r1") {
		t.Fatalf("prompt should mention worker ID r1, got: %q", s)
	}
	lower := strings.ToLower(s)
	for _, want := range []string{"request", "message", "search", "worker.discover", "readme", "directory", "discover"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("prompt should mention %q (missing): %q", want, s)
		}
	}
}

func TestBuildInstructionInstruction(t *testing.T) {
	s := RenderWorker("r1", []program.Program{
		{Meta: program.Meta{Name: "identity", ContentType: program.ContentTypeInstruction},
			EntryContent: program.ProgramContent{Content: "You are a code assistant."}},
		{Meta: program.Meta{Name: "policy", ContentType: program.ContentTypeInstruction, Locked: true},
			EntryContent: program.ProgramContent{Content: "Never delete data."}},
	})
	if !strings.Contains(s, "You are a code assistant.") {
		t.Fatalf("instruction content missing: %q", s)
	}
	if !strings.Contains(s, "[locked]") || !strings.Contains(s, "Never delete data.") {
		t.Fatalf("locked instruction should be marked [locked]: %q", s)
	}
}

func TestBuildInstructionPlaybook(t *testing.T) {
	s := RenderWorker("r1", []program.Program{
		{Meta: program.Meta{Name: "code-review", ContentType: program.ContentTypePlaybook,
			Description: "Review code", Tags: []string{"go", "review"}},
			Path: "vendor/code-review", EntryContent: program.ProgramContent{Content: "STEP: run linter"}},
		{Meta: program.Meta{Name: "release", ContentType: program.ContentTypePlaybook,
			Description: "Cut a release"}},
	})
	if !strings.Contains(s, "code-review") || !strings.Contains(s, "Review code") {
		t.Fatalf("playbook metadata missing: %q", s)
	}
	if !strings.Contains(s, "path: vendor/code-review") {
		t.Fatalf("playbook path missing: %q", s)
	}
	if !strings.Contains(s, "path: release") {
		t.Fatalf("playbook without Path should fall back to its name: %q", s)
	}
	if strings.Contains(s, "STEP: run linter") {
		t.Fatalf("playbook content should not be injected: %q", s)
	}
}
