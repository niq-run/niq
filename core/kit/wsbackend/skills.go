// Skill discovery for the workspace backend abstraction.
//
// A skill is a directory whose entry file is SKILL.md carrying YAML frontmatter
// (name, description) and a body of instructions. This file is the backend-side
// convention: a backend that can see a filesystem implements SkillLister and
// returns the skills found in its own mounts. Discovery returns metadata only —
// loading a skill's instructions is the ordinary read operation on its path.
//
// The contract is deliberately minimal so any backend (a local filesystem, a
// daemon-side store, a remote sandbox) can satisfy it: list the skills you can
// see, each with the directory a caller reads to use it. Filtering is a caller
// concern and lives in the workspace worker, not here.
package wsbackend

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Skill is one discovered skill: its metadata and the directory a caller reads
// to load it. Mount is the mount root it was found under, so a caller can tell
// which boundary it belongs to.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	Mount       string `json:"mount"`
}

// SkillLister is the optional backend capability for skill discovery. A backend
// that does not implement it simply has no skills, and the workspace worker
// answers with an empty list.
type SkillLister interface {
	Skills(ctx context.Context) ([]Skill, error)
}

// Skill entry and scan bounds. They keep a scan over a large mount (a whole
// home directory) cheap and predictable: a depth limit, skipped heavy subtrees,
// and caps on directories visited and skills returned.
const (
	skillEntryFile      = "SKILL.md"
	skillMaxDepth       = 6
	skillMaxDirs        = 4000
	skillMaxEntries     = 200
	skillEntryReadLimit = 64 * 1024
)

// skillHeavyDirs are directory names never descended into: build/dependency
// trees where a SKILL.md would be noise, and walking them is what makes a scan
// slow on a large mount.
var skillHeavyDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
	".hg":          true,
	"vendor":       true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	".cache":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
}

// Skills implements SkillLister over the backend's current mounts.
func (b *EmbeddedBackend) Skills(ctx context.Context) ([]Skill, error) {
	roots := b.Mounts()
	return scanSkills(ctx, roots), nil
}

// scanSkills walks each mount and returns the skills found within it, sorted by
// name then path. A directory containing SKILL.md is a skill; its subtree is not
// descended into (a nested SKILL.md is not a second skill).
func scanSkills(ctx context.Context, mounts []string) []Skill {
	var out []Skill
	visited := 0
	for _, mount := range mounts {
		if mount == "" {
			continue
		}
		_ = filepath.WalkDir(mount, func(path string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil {
				// Unreadable entries are skipped; a scan is best-effort, never fatal.
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			// Depth relative to the mount root; prune past the limit.
			rel, relErr := filepath.Rel(mount, path)
			if relErr == nil && rel != "." && rel != "" {
				if strings.Count(rel, string(filepath.Separator)) >= skillMaxDepth {
					return filepath.SkipDir
				}
			}
			if skillHeavyDirs[d.Name()] {
				return filepath.SkipDir
			}
			visited++
			if visited > skillMaxDirs {
				return filepath.SkipAll
			}
			if len(out) >= skillMaxEntries {
				return filepath.SkipAll
			}

			entry := filepath.Join(path, skillEntryFile)
			if fi, statErr := os.Stat(entry); statErr != nil || fi.IsDir() {
				return nil
			}
			name, desc := readSkillMeta(entry)
			if name == "" {
				name = filepath.Base(path)
			}
			out = append(out, Skill{
				Name:        name,
				Description: desc,
				Path:        path,
				Mount:       mount,
			})
			// A skill directory is a boundary: don't look for skills inside it.
			return filepath.SkipDir
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Path < out[j].Path
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// skillFrontmatter is the subset of a SKILL.md frontmatter read here. Unknown
// fields are ignored.
type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// readSkillMeta reads an entry file's frontmatter for its name and description.
// A file without frontmatter or with malformed YAML yields empty values; the
// caller falls back to the directory name. Reading is bounded so a pathological
// entry cannot dominate a scan.
func readSkillMeta(entry string) (name, description string) {
	f, err := os.Open(entry)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, skillEntryReadLimit))
	if err != nil {
		return "", ""
	}
	var meta skillFrontmatter
	if block, ok := frontmatterBlock(string(raw)); ok {
		_ = yaml.Unmarshal([]byte(block), &meta)
	}
	return strings.TrimSpace(meta.Name), strings.TrimSpace(meta.Description)
}

// frontmatterBlock returns the YAML between a leading --- and the next --- line,
// when the content has that shape.
func frontmatterBlock(raw string) (string, bool) {
	content := strings.TrimSpace(raw)
	if !strings.HasPrefix(content, "---") {
		return "", false
	}
	rest := content[3:]
	idx := strings.Index(rest, "\n---")
	if idx == -1 {
		return "", false
	}
	return strings.TrimSpace(rest[:idx]), true
}
