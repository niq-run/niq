// Skill and program references for the slash-command menu: the data behind the
// Experience branch, prefetched once so opening the picker is instant.
//
// The WebUI exposes the same tree (skill → workspace worker → skills, program →
// slash-name group → programs). Here the lists come straight from the project's
// gateway endpoints; an async result channel feeds the chat loop the same way the
// provider picker does.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
)

// refResult is one async fetch of the experience data, delivered back to the
// chat loop.
type refResult struct {
	kind     string // "programs" | "skills"
	worker   string
	programs []contract.Program
	skills   []contract.WorkerSkill
	err      error
}

// skillWorkers lists the workspace workers whose mounted skills can be
// referenced. Offline or suspended workers cannot answer the skills query, so
// they stay out of the picker (matching the WebUI's skillable set).
func (c *chat) skillWorkers() []contract.Worker {
	var out []contract.Worker
	for _, w := range c.workers {
		if w.Type != "workspace" || !w.Online {
			continue
		}
		if w.State == "suspended" || w.State == "stopped" {
			continue
		}
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := strings.ToLower(workerName(out[i])), strings.ToLower(workerName(out[j]))
		if li != lj {
			return li < lj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// prefetchExperienceData warms the program list and every skillable workspace's
// skills so the menu opens without waiting on the network.
func (c *chat) prefetchExperienceData(ctx context.Context) {
	if c.client == nil || c.refResults == nil {
		return
	}
	c.ensurePrograms(ctx)
	for _, w := range c.skillWorkers() {
		c.ensureWorkerSkills(ctx, w.ID)
	}
}

// ensureExperience warms whatever the page at path displays, retrying workers
// or programs whose earlier fetch failed.
func (c *chat) ensureExperience(ctx context.Context, path []string) {
	if c.client == nil || c.refResults == nil {
		return
	}
	if len(path) == 0 {
		c.ensurePrograms(ctx)
		for _, w := range c.skillWorkers() {
			c.ensureWorkerSkills(ctx, w.ID)
		}
		return
	}
	switch path[0] {
	case "skills":
		if len(path) >= 2 {
			c.ensureWorkerSkills(ctx, path[1])
			return
		}
		for _, w := range c.skillWorkers() {
			c.ensureWorkerSkills(ctx, w.ID)
		}
	case "programs":
		c.ensurePrograms(ctx)
	}
}

func (c *chat) ensurePrograms(ctx context.Context) {
	if c.client == nil || c.refResults == nil || c.programsLoaded || c.programsFetching {
		return
	}
	c.programsFetching = true
	c.programsErr = ""
	go func() {
		list, err := c.client.Programs(c.projectID)
		select {
		case c.refResults <- refResult{kind: "programs", programs: list, err: err}:
		case <-ctx.Done():
		}
	}()
}

func (c *chat) ensureWorkerSkills(ctx context.Context, workerID string) {
	if c.client == nil || c.refResults == nil || workerID == "" {
		return
	}
	if c.skillsLoaded[workerID] || c.skillsFetching[workerID] {
		return
	}
	if c.skillsFetching == nil {
		c.skillsFetching = map[string]bool{}
	}
	c.skillsFetching[workerID] = true
	delete(c.skillsErr, workerID)
	go func() {
		list, err := c.client.WorkerSkills(c.projectID, workerID)
		select {
		case c.refResults <- refResult{kind: "skills", worker: workerID, skills: list, err: err}:
		case <-ctx.Done():
		}
	}()
}

// applyRefResult folds one fetched list into the cache and clears its loading
// flag.
func (c *chat) applyRefResult(res refResult) {
	switch res.kind {
	case "programs":
		c.programsFetching = false
		if res.err != nil {
			c.programsErr = res.err.Error()
			return
		}
		c.programs = res.programs
		c.programsLoaded = true
		c.programsErr = ""
	case "skills":
		delete(c.skillsFetching, res.worker)
		if res.err != nil {
			if c.skillsErr == nil {
				c.skillsErr = map[string]string{}
			}
			c.skillsErr[res.worker] = res.err.Error()
			return
		}
		if c.skills == nil {
			c.skills = map[string][]contract.WorkerSkill{}
		}
		if c.skillsLoaded == nil {
			c.skillsLoaded = map[string]bool{}
		}
		c.skills[res.worker] = res.skills
		c.skillsLoaded[res.worker] = true
		delete(c.skillsErr, res.worker)
	}
}

// ── Matching and grouping ──

func queryTerms(q string) []string {
	return strings.Fields(strings.ToLower(q))
}

func skillMatches(s contract.WorkerSkill, q string) bool {
	terms := queryTerms(q)
	if len(terms) == 0 {
		return true
	}
	hay := strings.ToLower(s.Name + " " + s.Description + " " + s.Path)
	for _, t := range terms {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

func skillKey(s contract.WorkerSkill) string {
	if s.Path != "" {
		return s.Path
	}
	return s.Name
}

func programMatches(p contract.Program, q string) bool {
	terms := queryTerms(q)
	if len(terms) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		p.Name, p.Description, strings.Join(p.Tags, " "), p.ContentType, p.FormType,
	}, " "))
	for _, t := range terms {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

// programGroupOf splits a slash-name into its first path segment: "ops/deploy"
// belongs to group "ops"; a flat name belongs to no group (other=true).
func programGroupOf(name string) (prefix string, other bool) {
	i := strings.Index(name, "/")
	if i <= 0 {
		return "", true
	}
	return name[:i], false
}

// Group ids are encoded so the ungrouped ("other") group cannot collide with a
// real slash-name prefix.
func programGroupKey(prefix string, other bool) string {
	if other {
		return "g:"
	}
	return "g:" + prefix
}

func decodeProgramGroupKey(key string) (prefix string, other bool) {
	if key == "g:" || !strings.HasPrefix(key, "g:") {
		return "", true
	}
	return key[2:], false
}

type programGroup struct {
	key      string
	prefix   string
	other    bool
	programs []contract.Program
}

func (g programGroup) label() string {
	if g.other {
		return "other"
	}
	return g.prefix
}

// programGroups buckets the project's programs by their slash-name prefix,
// sorted alphabetically with the ungrouped bucket last.
func (c *chat) programGroups() []programGroup {
	byKey := map[string]*programGroup{}
	var keys []string
	for _, p := range c.programs {
		prefix, other := programGroupOf(p.Name)
		key := programGroupKey(prefix, other)
		g, ok := byKey[key]
		if !ok {
			g = &programGroup{key: key, prefix: prefix, other: other}
			byKey[key] = g
			keys = append(keys, key)
		}
		g.programs = append(g.programs, p)
	}
	out := make([]programGroup, 0, len(keys))
	for _, key := range keys {
		g := byKey[key]
		sort.SliceStable(g.programs, func(i, j int) bool { return g.programs[i].Name < g.programs[j].Name })
		out = append(out, *g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].other != out[j].other {
			return !out[i].other
		}
		return out[i].prefix < out[j].prefix
	})
	return out
}

// hasProgramGroups reports whether any program name carries a slash-name
// prefix ("ops/deploy"). With none, the picker skips the group level and lists
// programs flat instead of showing a lone "other" bucket.
func (c *chat) hasProgramGroups() bool {
	for _, p := range c.programs {
		if _, other := programGroupOf(p.Name); !other {
			return true
		}
	}
	return false
}

func (c *chat) programGroupByKey(key string) (programGroup, bool) {
	for _, g := range c.programGroups() {
		if g.key == key {
			return g, true
		}
	}
	return programGroup{}, false
}

// workerMatches keeps a workspace worker when its name/id matches the query, or
// any of its skills does. While the skill list is still loading it cannot be
// ruled out, so the worker stays visible.
func (c *chat) workerMatches(w contract.Worker, q string) bool {
	terms := queryTerms(q)
	if len(terms) == 0 {
		return true
	}
	hay := strings.ToLower(workerName(w) + " " + w.ID)
	hit := true
	for _, t := range terms {
		if !strings.Contains(hay, t) {
			hit = false
			break
		}
	}
	if hit {
		return true
	}
	if !c.skillsLoaded[w.ID] {
		return true
	}
	for _, s := range c.skills[w.ID] {
		if skillMatches(s, q) {
			return true
		}
	}
	return false
}

func (c *chat) programDescendantMatches(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	grouped := c.hasProgramGroups()
	for _, g := range c.programGroups() {
		if (g.other == false || grouped) && strings.Contains(strings.ToLower(g.label()), q) {
			return true
		}
		for _, p := range g.programs {
			if programMatches(p, q) {
				return true
			}
		}
	}
	return false
}

// skillDescendantMatches reports whether any skillable worker or one of its
// skills matches q, so typing a skill name at the root still surfaces /skills.
func (c *chat) skillDescendantMatches(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, w := range c.skillWorkers() {
		if c.workerMatches(w, q) {
			return true
		}
	}
	return false
}

// skillWorkerName is the worker identity written into a skill reference
// sentence: the display label with the id in parentheses when they differ, else
// the id (matching the WebUI's wording).
func skillWorkerName(w contract.Worker, id string) string {
	if w.ID == "" {
		return id
	}
	if w.Label != "" && w.Label != w.ID {
		return fmt.Sprintf("%s (%s)", w.Label, w.ID)
	}
	return w.ID
}

func skillChipWorkerName(w contract.Worker, id string) string {
	if w.ID == "" {
		return id
	}
	if w.Label != "" {
		return w.Label
	}
	return w.ID
}

func (c *chat) workerByID(id string) contract.Worker {
	for _, w := range c.workers {
		if w.ID == id {
			return w
		}
	}
	return contract.Worker{ID: id}
}
