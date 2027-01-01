// Skill discovery capability.
//
// A skill is workspace content: a directory whose entry file is SKILL.md. This
// file is the worker side of the convention — it projects the backend's
// SkillLister (see kit/wsbackend) as the `skills` tool and keeps discovery
// inside the worker's own boundary. There is no first-class skill object and no
// global scan; a worker that wants detail asks, and reads the returned path with
// the ordinary read tool. The scanning contract itself belongs to the backend
// abstraction, so a substitute backend provides it without the worker changing.
package workspace

import (
	"context"
	"sort"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// TypeSkillList is the event type of the skill-discovery capability.
const TypeSkillList event.EventType = "skills"

// skillListToolSpec is the capability's declaration: its description, request
// parameters and reply shape. It is shared by the extension registration and by
// SchemaDump, so both describe the same contract.
type skillToolSpec struct {
	desc   string
	params map[string]any
	resp   map[string]any
}

var skillListSpec = skillToolSpec{
	desc: "List the skills available inside this workspace's mounts. A skill is a directory containing SKILL.md; this returns its name, description and absolute path (frontmatter metadata only, not the instructions). Use read on the returned path — and its sibling files — to load a skill when a task matches its description. Optionally filter by a query over name, description and path, and/or scan only one mount by passing its root path (from mount.list).",
	params: map[string]any{"type": "object", "properties": map[string]any{
		"query": map[string]any{"type": "string", "description": "Optional case-insensitive keyword filter over skill name, description and path."},
		"mount": map[string]any{"type": "string", "description": "Optional mount root path (from mount.list) to scan only that mounted directory; omit to scan all mounts."},
	}},
	resp: baseworker.ObjectSchema(map[string]any{
		"skills": baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{
			"name":        map[string]any{"type": "string"},
			"description": map[string]any{"type": "string", "description": "Absent when the entry has no description in frontmatter"},
			"path":        map[string]any{"type": "string", "description": "Absolute path of the skill directory; pass to read"},
			"mount":       map[string]any{"type": "string", "description": "The mount root the skill was found under"},
		})),
		"total": map[string]any{"type": "integer", "description": "Number of skills returned"},
		"mount": map[string]any{"type": "string", "description": "The mount the caller restricted the scan to, when one was given"},
	}),
}

// registerSkillsExtension declares the skills capability. It is registered
// unconditionally; a backend without a SkillLister simply yields no skills.
func (w *WorkspaceWorker) registerSkillsExtension() {
	w.Register(baseworker.Extension{
		Event:       TypeSkillList,
		Description: skillListSpec.desc,
		Parameters:  skillListSpec.params,
		Response:    skillListSpec.resp,
	}, func(evt event.Event) {
		// Discovery may walk a large mount; run it off the event loop like the
		// file tools, and reply through the thread-safe channel send.
		go w.handleSkills(evt)
	})
}

// handleSkills serves a skills request: it asks the backend for the skills in
// its mounts, applies an optional query filter, and replies with the list.
func (w *WorkspaceWorker) handleSkills(evt event.Event) {
	mount, _ := evt.Payload["mount"].(string)
	skills, err := w.listSkills(context.Background(), mount)
	if err != nil {
		w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		return
	}
	if query, _ := evt.Payload["query"].(string); strings.TrimSpace(query) != "" {
		skills = filterSkills(skills, query)
	}
	reply := map[string]any{
		"skills": skills,
		"total":  len(skills),
	}
	if strings.TrimSpace(mount) != "" {
		reply["mount"] = mount
	}
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, reply, evt.TraceID)
}

// listSkills asks the backend for its skills, optionally restricted to one
// mount. A backend without a SkillLister has no skills (empty, not an error) —
// discovery stays a backend capability, optional like every other interface in
// wsbackend.
func (w *WorkspaceWorker) listSkills(ctx context.Context, mount string) ([]backend.Skill, error) {
	sl, ok := w.backend.(backend.SkillLister)
	if !ok {
		return nil, nil
	}
	return sl.Skills(ctx, mount)
}

// filterSkills applies a case-insensitive keyword filter over name, description
// and path. Every whitespace-separated term must match somewhere, mirroring the
// directory worker's query semantics.
func filterSkills(skills []backend.Skill, query string) []backend.Skill {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return skills
	}
	out := make([]backend.Skill, 0, len(skills))
	for _, s := range skills {
		hay := strings.ToLower(s.Name + " " + s.Description + " " + s.Path)
		matched := true
		for _, term := range terms {
			if !strings.Contains(hay, term) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, s)
		}
	}
	return out
}

// skillSummary renders the current skill index as a compact list for the
// worker.readme guide: one "name — path" line per skill, or a hint when none are
// found.
func (w *WorkspaceWorker) skillSummary() string {
	skills, err := w.listSkills(context.Background(), "")
	if err != nil {
		return "(skills could not be read: " + err.Error() + ")"
	}
	if len(skills) == 0 {
		return "(none found under the current mounts)"
	}
	sort.SliceStable(skills, func(i, j int) bool {
		if skills[i].Name == skills[j].Name {
			return skills[i].Path < skills[j].Path
		}
		return skills[i].Name < skills[j].Name
	})
	lines := make([]string, 0, len(skills))
	for _, s := range skills {
		line := "- " + s.Name
		if s.Description != "" {
			line += ": " + s.Description
		}
		line += " (" + s.Path + ")"
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// skillSchemaEntry is the SchemaDump entry for the skills capability, so a
// reason worker seeding the workspace contract knows the tool exists.
func skillSchemaEntry() map[string]any {
	entry := map[string]any{"event": string(TypeSkillList), "desc": skillListSpec.desc}
	if len(skillListSpec.params) > 0 {
		entry["parameters"] = skillListSpec.params
	}
	if len(skillListSpec.resp) > 0 {
		entry["response"] = skillListSpec.resp
	}
	return entry
}
