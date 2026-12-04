package wsbackend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// writeSkill writes a SKILL.md at <mount>/<rel>/SKILL.md with the given body.
func writeSkill(t *testing.T, mount, rel, body string) {
	t.Helper()
	dir := filepath.Join(mount, rel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, skillEntryFile), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", dir, err)
	}
}

// TestScanSkillsFindsMetadataAndPath verifies a skill directory is discovered
// with its frontmatter metadata and absolute directory path (flattened, one
// entry per skill).
func TestScanSkillsFindsMetadataAndPath(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/review", "---\nname: review\ndescription: Review a diff\n---\n\n# Review\n")

	skills := scanSkills(context.Background(), []string{mount})
	if len(skills) != 1 {
		t.Fatalf("skills = %d, want 1: %+v", len(skills), skills)
	}
	s := skills[0]
	if s.Name != "review" || s.Description != "Review a diff" {
		t.Fatalf("metadata = %+v", s)
	}
	if want := filepath.Join(mount, "skills", "review"); s.Path != want {
		t.Fatalf("path = %q, want %q", s.Path, want)
	}
	if s.Mount != mount {
		t.Fatalf("mount = %q, want %q", s.Mount, mount)
	}
}

// TestScanSkillsPrunesNestedSkill verifies a SKILL.md nested inside a skill
// directory is not reported as a second skill — a skill directory is a boundary.
func TestScanSkillsPrunesNestedSkill(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/outer", "---\nname: outer\n---\n")
	writeSkill(t, mount, "skills/outer/nested", "---\nname: nested\n---\n")

	skills := scanSkills(context.Background(), []string{mount})
	if len(skills) != 1 || skills[0].Name != "outer" {
		t.Fatalf("skills = %+v, want only outer", skills)
	}
}

// TestScanSkillsSkipsHeavyDirs verifies a SKILL.md under a heavy subtree
// (node_modules) is not surfaced: those trees are noise and expensive to walk.
func TestScanSkillsSkipsHeavyDirs(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "node_modules/pkg", "---\nname: noise\n---\n")
	writeSkill(t, mount, "skills/real", "---\nname: real\n---\n")

	skills := scanSkills(context.Background(), []string{mount})
	if len(skills) != 1 || skills[0].Name != "real" {
		t.Fatalf("skills = %+v, want only real", skills)
	}
}

// TestScanSkillsNameFallback verifies a SKILL.md without frontmatter is named
// after its directory.
func TestScanSkillsNameFallback(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/no-meta", "# Just a heading\n")

	skills := scanSkills(context.Background(), []string{mount})
	if len(skills) != 1 || skills[0].Name != "no-meta" {
		t.Fatalf("skills = %+v, want name from directory", skills)
	}
}

// TestEmbeddedSkillsUsesMounts verifies the backend implements SkillLister over
// its own mount set.
func TestEmbeddedSkillsUsesMounts(t *testing.T) {
	mount := t.TempDir()
	writeSkill(t, mount, "skills/review", "---\nname: review\n---\n")

	b := NewEmbeddedBackend([]string{mount})
	skills, err := b.Skills(context.Background())
	if err != nil {
		t.Fatalf("Skills: %v", err)
	}
	if len(skills) != 1 || skills[0].Name != "review" {
		t.Fatalf("skills = %+v", skills)
	}
}
