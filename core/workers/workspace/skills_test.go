package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// writeSkill writes a SKILL.md at <mount>/<rel>/SKILL.md with the given body.
func writeSkill(t *testing.T, mount, rel, body string) {
	t.Helper()
	dir := filepath.Join(mount, rel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", dir, err)
	}
}

// TestFilterSkills verifies the case-insensitive, all-terms keyword filter.
func TestFilterSkills(t *testing.T) {
	in := []backend.Skill{
		{Name: "review", Description: "Review a pull request"},
		{Name: "deploy", Description: "Ship to production"},
	}
	got := filterSkills(in, "REVIEW pull")
	if len(got) != 1 || got[0].Name != "review" {
		t.Fatalf("filter = %+v, want review", got)
	}
	if got := filterSkills(in, "nothing"); len(got) != 0 {
		t.Fatalf("filter = %+v, want empty", got)
	}
}

// TestHandleSkillsReplies verifies the skills event is registered and answered
// with the flattened metadata list from the backend.
func TestHandleSkillsReplies(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/review", "---\nname: review\ndescription: Review a diff\n---\n")

	b := backend.NewEmbeddedBackend([]string{mount})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-skills", Bus: ch, Backend: b})
	w.buildHandlers()

	evt := event.New(TypeSkillList, "caller", map[string]any{})
	evt.RequestId = "r1"
	if !w.DispatchExtension(evt) {
		t.Fatal("workspace does not serve skills")
	}
	reply, ok := ch.waitForReplyTo("r1", event.TypeRequestCompleted, time.Second)
	if !ok {
		t.Fatalf("no reply, last = %v", ch.lastReplyType())
	}
	skills, _ := reply.Payload["skills"].([]backend.Skill)
	if len(skills) != 1 || skills[0].Name != "review" {
		t.Fatalf("reply skills = %+v", reply.Payload["skills"])
	}
	if total, _ := reply.Payload["total"].(int); total != 1 {
		t.Fatalf("total = %v, want 1", reply.Payload["total"])
	}
}

// TestReadmeIncludesSkills verifies the guide surfaces skill discovery and the
// live skill summary.
func TestReadmeIncludesSkills(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/review", "---\nname: review\ndescription: Review a diff\n---\n")

	b := backend.NewEmbeddedBackend([]string{mount})
	w := New(Config{ID: "ws-skills", Backend: b})
	w.buildHandlers()

	text := w.readmeText()
	for _, want := range []string{"skills { query? }", "## Skills", "review", filepath.Join(mount, "skills", "review")} {
		if !strings.Contains(text, want) {
			t.Fatalf("readme missing %q:\n%s", want, text)
		}
	}
}
