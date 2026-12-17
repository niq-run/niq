// The slash-command menu: type '/' in the composer and the command list opens
// inline under the input; keep typing and it filters live (input-as-filter), so
// "/mo" leaves /mode and /model. Tab or Enter commits the highlighted row —
// opening that command's option palette (see menu.go), running a one-shot, or
// drilling into a branch.
//
// The Experience branch mirrors the WebUI's tree: skill → workspace worker →
// its skills, and program → slash-name group → programs. Picking a skill or
// program replaces the typed "/query" token with a compact reference chip; the
// draft expands that chip to the full sentence when the message is sent.
//
// The option palette for one-shot commands is the shared dock list in menu.go,
// driven by c.palette.
package tui

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/niq-run/niq/app/standalone/contract"
)

// commandItems is the root menu: the one-shot commands plus the Experience
// branch, the same tree the WebUI's slash menu exposes.
func commandItems() []menuItem {
	return []menuItem{
		{label: "/experience", value: "experience", note: "reference a skill or program"},
		{label: "/target", value: "target", note: "pick the worker to talk to"},
		{label: "/view", value: "view", note: "filter the conversation by worker"},
		{label: "/mode", value: "mode", note: "input delivery mode"},
		{label: "/model", value: "model", note: "switch the worker's model"},
		{label: "/usage", value: "usage", note: "context usage detail"},
		{label: "/help", value: "help", note: "keybindings"},
		{label: "/vim", value: "vim", note: "toggle insert / normal"},
	}
}

// cmdToken is the "/query" token ending at the composer cursor. start and end
// are rune offsets on the cursor's line; whole marks a token that is the entire
// draft (the only place one-shot commands are accepted, so they never wipe
// surrounding prose).
type cmdToken struct {
	query string
	start int
	end   int
	whole bool
}

// commandTokenInfo finds the slash token at the cursor: a word starting with
// '/' at the start of the line or after whitespace, with the cursor still
// inside/at the end of that word. A space or newline ends it, and normal mode
// never shows the menu. The query itself may contain slashes so a program's
// slash-name ("ptc/hello") can be typed through.
func (c *chat) commandTokenInfo() (cmdToken, bool) {
	if c.in == nil || c.normal {
		return cmdToken{}, false
	}
	c.in.ed.norm()
	row, col := c.in.ed.row, c.in.ed.col
	ln := c.in.ed.lines[row]
	start := col
	for start > 0 && !unicode.IsSpace(ln[start-1]) {
		start--
	}
	if start >= col || ln[start] != '/' {
		return cmdToken{}, false
	}
	whole := start == 0 && col == len(ln) && row == 0 && len(c.in.ed.lines) == 1
	return cmdToken{query: string(ln[start+1 : col]), start: start, end: col, whole: whole}, true
}

// commandToken is the partial command in the composer (the query without its
// leading slash), kept as a small helper for tests and callers that only need
// the text.
func (c *chat) commandToken() (string, bool) {
	tok, ok := c.commandTokenInfo()
	return tok.query, ok
}

// commandList is the filtered command menu, or nil when the draft is not a
// command or nothing matches at the root (so the menu hides and Enter sends the
// draft). Inside a branch the list never goes nil: a placeholder row keeps the
// menu open so Enter cannot send a bare "/" as a message.
func (c *chat) commandList() []menuItem {
	tok, ok := c.commandTokenInfo()
	if !ok {
		c.cmdPath = nil
		return nil
	}
	items := c.commandListFor(c.cmdPath, tok.query)
	if len(c.cmdPath) == 0 && !tok.whole {
		// Mid-sentence only the Experience branch is offered: a root one-shot
		// command would clear the surrounding message.
		filtered := make([]menuItem, 0, 1)
		for _, it := range items {
			if it.value == "experience" {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	if len(c.cmdPath) == 0 && len(items) == 0 {
		return nil
	}
	return items
}

func noMatchItem() menuItem {
	return menuItem{label: "no matching result", note: "esc cancel"}
}

func loadingItem(label string) menuItem {
	return menuItem{label: label, note: "fetching"}
}

// commandListFor resolves one page of the command tree into rows, filtered by
// the typed query.
func (c *chat) commandListFor(path []string, query string) []menuItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if len(path) == 0 {
		all := commandItems()
		if q == "" {
			return all
		}
		out := make([]menuItem, 0, len(all))
		for _, it := range all {
			name := strings.TrimPrefix(strings.ToLower(it.label), "/")
			if strings.HasPrefix(name, q) {
				out = append(out, it)
				continue
			}
			if it.value == "experience" && c.experienceDescendantMatches(q) {
				out = append(out, it)
			}
		}
		return out
	}
	if path[0] != "experience" {
		return nil
	}
	switch {
	case len(path) == 1:
		return c.experiencePageItems(q)
	case path[1] == "skills" && len(path) == 2:
		return c.skillWorkerItems(q)
	case path[1] == "skills" && len(path) == 3:
		return c.skillItems(path[2], q)
	case path[1] == "programs" && len(path) == 2:
		return c.programGroupItems(q)
	case path[1] == "programs" && len(path) == 3:
		return c.programItems(path[2], q)
	}
	return nil
}

func (c *chat) experiencePageItems(q string) []menuItem {
	all := []menuItem{
		{label: "skills", value: "skills", note: "reference a skill exposed by a workspace worker"},
		{label: "programs", value: "programs", note: "reference a program available to this project"},
	}
	if q == "" {
		return all
	}
	out := make([]menuItem, 0, len(all))
	for _, it := range all {
		if strings.Contains(strings.ToLower(it.label), q) || strings.Contains(strings.ToLower(it.note), q) {
			out = append(out, it)
			continue
		}
		if it.value == "skills" {
			for _, w := range c.skillWorkers() {
				if c.workerMatches(w, q) {
					out = append(out, it)
					break
				}
			}
			continue
		}
		if c.programDescendantMatches(q) {
			out = append(out, it)
		}
	}
	if len(out) == 0 {
		return []menuItem{noMatchItem()}
	}
	return out
}

func (c *chat) skillWorkerItems(q string) []menuItem {
	workers := c.skillWorkers()
	if len(workers) == 0 {
		return []menuItem{{label: "no workspace worker available"}}
	}
	out := make([]menuItem, 0, len(workers))
	for _, w := range workers {
		if q != "" && !c.workerMatches(w, q) {
			continue
		}
		note := "workspace"
		if w.Label != "" && w.Label != w.ID {
			note = w.ID
		}
		out = append(out, menuItem{label: workerName(w), value: w.ID, note: note})
	}
	if len(out) == 0 {
		return []menuItem{noMatchItem()}
	}
	return out
}

func (c *chat) skillItems(workerID, q string) []menuItem {
	if !c.skillsLoaded[workerID] {
		if err := c.skillsErr[workerID]; err != "" {
			return []menuItem{{label: "could not load skills", note: err}}
		}
		return []menuItem{loadingItem("loading skills…")}
	}
	list := c.skills[workerID]
	if len(list) == 0 {
		return []menuItem{{label: "this workspace exposes no skills"}}
	}
	out := make([]menuItem, 0, len(list))
	for _, s := range list {
		if !skillMatches(s, q) {
			continue
		}
		out = append(out, menuItem{label: s.Name, value: skillKey(s), note: s.Description})
	}
	if len(out) == 0 {
		return []menuItem{noMatchItem()}
	}
	return out
}

func (c *chat) programGroupItems(q string) []menuItem {
	if !c.programsLoaded {
		if c.programsErr != "" {
			return []menuItem{{label: "could not load programs", note: c.programsErr}}
		}
		return []menuItem{loadingItem("loading programs…")}
	}
	groups := c.programGroups()
	if len(groups) == 0 {
		return []menuItem{{label: "this project exposes no programs"}}
	}
	out := make([]menuItem, 0, len(groups))
	for _, g := range groups {
		matched := q == "" || strings.Contains(strings.ToLower(g.label()), q)
		if !matched {
			for _, p := range g.programs {
				if programMatches(p, q) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		note := fmt.Sprintf("%d programs", len(g.programs))
		if len(g.programs) == 1 {
			note = "1 program"
		}
		out = append(out, menuItem{label: g.label(), value: g.key, note: note})
	}
	if len(out) == 0 {
		return []menuItem{noMatchItem()}
	}
	return out
}

func (c *chat) programItems(groupKey, q string) []menuItem {
	if !c.programsLoaded {
		if c.programsErr != "" {
			return []menuItem{{label: "could not load programs", note: c.programsErr}}
		}
		return []menuItem{loadingItem("loading programs…")}
	}
	g, ok := c.programGroupByKey(groupKey)
	if !ok || len(g.programs) == 0 {
		return []menuItem{noMatchItem()}
	}
	out := make([]menuItem, 0, len(g.programs))
	for _, p := range g.programs {
		if !programMatches(p, q) {
			continue
		}
		note := p.Description
		if note == "" {
			note = p.ContentType
		}
		out = append(out, menuItem{label: p.Name, value: p.Name, note: note})
	}
	if len(out) == 0 {
		return []menuItem{noMatchItem()}
	}
	return out
}

// pathHasSelectable reports whether the next page has at least one real row for
// the typed query; used to keep or clear the query when drilling into a branch.
func (c *chat) pathHasSelectable(path []string, q string) bool {
	for _, it := range c.commandListFor(path, q) {
		if it.value != "" {
			return true
		}
	}
	return false
}

// handleCommandKey consumes the keys the command menu owns — navigation, commit,
// back-one-level on empty Backspace and cancel — and lets everything else
// (typing, editing) fall through so the composer keeps filtering the list.
func (c *chat) handleCommandKey(ctx context.Context, p press) bool {
	tok, ok := c.commandTokenInfo()
	if !ok {
		c.cmdPath = nil
		c.cmdCur = 0
		return false
	}
	matches := c.commandList()
	if matches == nil {
		return false
	}
	n := len(matches)
	if c.cmdCur < 0 || c.cmdCur >= n {
		c.cmdCur = 0
	}
	if p.Kind == pressBackspace && len(c.cmdPath) > 0 && tok.query == "" {
		// Backspace on an empty query walks back one level instead of deleting
		// the slash, matching the WebUI's slash menu.
		c.cmdPath = c.cmdPath[:len(c.cmdPath)-1]
		c.cmdCur = 0
		c.ensureExperience(ctx, c.cmdPath)
		return true
	}
	switch p.Kind {
	case pressEsc:
		if c.in != nil {
			c.in.clear()
		}
		c.cmdCur = 0
		c.cmdPath = nil
		return true
	case pressUp, pressLineUp, pressPrevUser:
		c.cmdCur = (c.cmdCur - 1 + n) % n
		return true
	case pressDown, pressLineDown, pressNextUser:
		c.cmdCur = (c.cmdCur + 1) % n
		return true
	case pressTab, pressEnter:
		c.commitCommand(ctx, matches, tok)
		return true
	}
	return false
}

// enterCommandPage pushes one level into the command tree. The typed query is
// kept when it still matches something on the next page (so "/ptc/" can flow
// skills/programs → group → leaf); otherwise only the slash stays, ready for the
// next filter, and any surrounding prose is untouched.
func (c *chat) enterCommandPage(ctx context.Context, next []string, tok cmdToken) {
	c.cmdPath = next
	c.cmdCur = 0
	c.ensureExperience(ctx, next)
	if tok.query != "" && !c.pathHasSelectable(next, tok.query) && c.in != nil {
		c.in.replaceRange(tok.start, tok.end, []rune{'/'})
	}
}

// insertRefChip replaces the slash token with a reference chip (plus a trailing
// space when needed so typing can continue) and closes the menu.
func (c *chat) insertRefChip(label, sentence string, tok cmdToken) {
	if c.in == nil {
		return
	}
	r := c.in.addRefChip(label, sentence)
	repl := []rune{r}
	c.in.ed.norm()
	ln := c.in.ed.lines[c.in.ed.row]
	if tok.end >= len(ln) || !unicode.IsSpace(ln[tok.end]) {
		repl = append(repl, ' ')
	}
	c.in.replaceRange(tok.start, tok.end, repl)
	c.cmdPath = nil
	c.cmdCur = 0
}

func (c *chat) insertSkillReference(workerID, key string, tok cmdToken) {
	var skill contract.WorkerSkill
	found := false
	for _, s := range c.skills[workerID] {
		if skillKey(s) == key {
			skill = s
			found = true
			break
		}
	}
	if !found {
		return
	}
	w := c.workerByID(workerID)
	sentence := fmt.Sprintf("Use the \"%s\" skill from workspace worker %s.", skill.Name, skillWorkerName(w, workerID))
	label := "skill " + skill.Name + " · " + skillChipWorkerName(w, workerID)
	c.insertRefChip(label, sentence, tok)
}

func (c *chat) insertProgramReference(name string, tok cmdToken) {
	var prog contract.Program
	found := false
	for _, p := range c.programs {
		if p.Name == name {
			prog = p
			found = true
			break
		}
	}
	if !found {
		return
	}
	sentence := fmt.Sprintf("Use the \"%s\" program.", prog.Name)
	label := "program " + prog.Name
	c.insertRefChip(label, sentence, tok)
}

// commitCommand runs the highlighted row: a root one-shot opens its option
// palette or runs at once (clearing the draft), a branch row drills deeper, and
// a skill/program leaf inserts a reference chip.
func (c *chat) commitCommand(ctx context.Context, matches []menuItem, tok cmdToken) {
	idx := c.cmdCur
	if idx < 0 || idx >= len(matches) {
		idx = 0
	}
	sel := matches[idx]
	c.cmdCur = 0
	if sel.value == "" {
		// A loading/empty/error placeholder is not selectable.
		return
	}
	if len(c.cmdPath) == 0 {
		if sel.value == "experience" {
			c.enterCommandPage(ctx, []string{"experience"}, tok)
			return
		}
		// Root one-shot commands only run when the slash token is the whole
		// draft; mid-sentence the menu already filters them out.
		if !tok.whole {
			return
		}
		if c.in != nil {
			c.in.clear()
		}
		switch sel.value {
		case "target":
			c.openPalette(ctx, menuTarget)
		case "view":
			c.openPalette(ctx, menuView)
		case "mode":
			c.openPalette(ctx, menuMode)
		case "model":
			c.openPalette(ctx, menuModel)
		case "help":
			c.help = true
		case "usage":
			c.openUsage()
		case "vim":
			c.normal = !c.normal
			c.sel.clear()
		}
		return
	}
	if len(c.cmdPath) == 1 {
		switch sel.value {
		case "skills":
			c.enterCommandPage(ctx, []string{"experience", "skills"}, tok)
		case "programs":
			c.enterCommandPage(ctx, []string{"experience", "programs"}, tok)
		}
		return
	}
	switch c.cmdPath[1] {
	case "skills":
		if len(c.cmdPath) == 2 {
			c.enterCommandPage(ctx, []string{"experience", "skills", sel.value}, tok)
			return
		}
		c.insertSkillReference(c.cmdPath[2], sel.value, tok)
	case "programs":
		if len(c.cmdPath) == 2 {
			c.enterCommandPage(ctx, []string{"experience", "programs", sel.value}, tok)
			return
		}
		c.insertProgramReference(sel.value, tok)
	}
}
