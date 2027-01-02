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
	w := New(Config{ID: "ws-skills", Events: ch, Backend: b})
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
	for _, want := range []string{"skills { query?, mount? }", "## Skills", "review", filepath.Join(mount, "skills", "review")} {
		if !strings.Contains(text, want) {
			t.Fatalf("readme missing %q:\n%s", want, text)
		}
	}
}

// TestSkillsMountParam verifies the skills tool honors a mount selector and
// returns an error for an unknown mount.
func TestSkillsMountParam(t *testing.T) {
	m1 := t.TempDir()
	m2 := t.TempDir()
	writeSkill(t, m1, "skills/one", "---\nname: one\n---\n")
	writeSkill(t, m2, "skills/two", "---\nname: two\ndescription: second mount\n---\n")

	b := backend.NewEmbeddedBackend([]string{m1, m2})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-skills-mount", Events: ch, Backend: b})
	w.buildHandlers()

	evt := event.New(TypeSkillList, "caller", map[string]any{"mount": m2})
	evt.RequestId = "r2"
	if !w.DispatchExtension(evt) {
		t.Fatal("workspace does not serve skills")
	}
	reply, ok := ch.waitForReplyTo("r2", event.TypeRequestCompleted, time.Second)
	if !ok {
		t.Fatalf("no reply, last = %v", ch.lastReplyType())
	}
	skills, _ := reply.Payload["skills"].([]backend.Skill)
	if len(skills) != 1 || skills[0].Name != "two" || skills[0].Mount != m2 {
		t.Fatalf("reply skills = %+v, want only two from m2", reply.Payload["skills"])
	}
	if reply.Payload["mount"] != m2 {
		t.Fatalf("reply mount = %v, want %q", reply.Payload["mount"], m2)
	}

	bad := event.New(TypeSkillList, "caller", map[string]any{"mount": filepath.Join(m1, "missing")})
	bad.RequestId = "r3"
	if !w.DispatchExtension(bad) {
		t.Fatal("workspace does not serve skills")
	}
	failed, ok := ch.waitForReplyTo("r3", event.TypeRequestFailed, time.Second)
	if !ok {
		t.Fatalf("unknown mount did not fail, last = %v", ch.lastReplyType())
	}
	errText, _ := failed.Payload["error"].(string)
	if !strings.Contains(errText, "not mounted") {
		t.Fatalf("error = %q, want not mounted", errText)
	}
}
