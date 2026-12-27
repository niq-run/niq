// The reference / command menu. Two tokens feed it:
//
//	'@' in the composer   references: a worker, skill or program. Picking one
//	                      inserts a compact reference chip.
//	':' or '/' in normal  the command line (vim's ':'): running a command --
//	mode                  target / stop / view / mode / model / theme /
//	                      style (brief | detail) / help / vim -- or drilling in.
//
// The list opens inline under the input; keep typing and it filters live, and
// Tab or Enter commits the highlighted row.
//
// The Experience branch mirrors the WebUI's tree: skill → workspace worker →
// its skills, and program → slash-name group → programs. Picking a worker, skill
// or program replaces the typed "@query" token with a compact reference chip;
// the draft expands that chip to the sentence or worker placeholder when sent.
//
// The option palette for one-shot commands is the shared dock list in menu.go,
// driven by c.palette.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/niq-run/niq/app/standalone/contract"
)

// commandItems is the root menu: the one-shot commands plus skills and
// programs as top-level entries, the same tree the WebUI's slash menu exposes
// (no separate Experience level on the slash popup).
func commandItems() []menuItem {
	return []menuItem{
		{label: "skills", value: "skills", note: "reference a skill from a workspace worker"},
		{label: "programs", value: "programs", note: "reference a program available to this project"},
		{label: "target", value: "target", note: "pick the worker to talk to"},
		{label: "view", value: "view", note: "filter the conversation by worker"},
		{label: "mode", value: "mode", note: "input delivery mode"},
		{label: "model", value: "model", note: "switch the worker's model"},
		{label: "stop", value: "stop", note: "stop the current target"},
		{label: "theme", value: "theme", note: "switch the terminal colour theme"},
		{label: "usage", value: "usage", note: "context usage detail"},
		{label: "style", value: "style", note: "view style: brief / detail process output"},
		{label: "help", value: "help", note: "keybindings"},
		{label: "vim", value: "vim", note: "toggle insert / normal"},
	}
}

// referenceCategories is the '@' root: a directory of reference kinds, like the
// WebUI's @ picker, instead of a flat list mixing workers with the skill and
// program branches.
func referenceCategories() []menuItem {
	return []menuItem{
		{label: "skills", value: "skills", note: "reference a skill from a workspace worker"},
		{label: "programs", value: "programs", note: "reference a program available to this project"},
		{label: "workers", value: "workers", note: "reference a worker in the message"},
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
	// at marks the composer's '@' reference token (as opposed to the
	// normal-mode ':' command line).
	at bool
}

// commandTokenInfo finds the slash token at the cursor: a word starting with
// '/' at the start of the line or after whitespace, with the cursor still
// inside/at the end of that word. A space or newline ends it, and normal mode
// never shows the menu. The query itself may contain slashes so a program's
// slash-name ("ptc/hello") can be typed through.
func (c *chat) commandTokenInfo() (cmdToken, bool) {
	// Normal mode owns the ':' command line; its text is the query and there is
	// nothing in the composer to replace.
	if c.exMode {
		return cmdToken{query: c.exText, whole: true}, true
	}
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
	// Typed '/' is an ordinary character in the composer now; only '@' opens
	// the reference list.
	if start >= col || ln[start] != '@' {
		return cmdToken{}, false
	}
	whole := start == 0 && col == len(ln) && row == 0 && len(c.in.ed.lines) == 1
	return cmdToken{query: string(ln[start+1 : col]), start: start, end: col, whole: whole, at: true}, true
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
		c.cmdAt = false
		return nil
	}
	c.cmdAt = tok.at
	items := c.commandListFor(c.cmdPath, tok.query)
	if len(c.cmdPath) == 0 && !tok.whole {
		// Mid-sentence only skills/programs are offered: a root one-shot
		// command would clear the surrounding message.
		filtered := make([]menuItem, 0, 2)
		for _, it := range items {
			if it.value == "skills" || it.value == "programs" || it.value == "workers" {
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

// mentionWorkerItems lists the roster filtered by q. Rows show the worker's
// display name (never a leading '@': the trigger already is one), with the id
// and type in the note when the two differ.
func (c *chat) mentionWorkerItems(q string) []menuItem {
	terms := queryTerms(q)
	out := make([]menuItem, 0, len(c.workers))
	for _, w := range c.workers {
		hay := strings.ToLower(workerName(w) + " " + w.ID + " " + w.Type)
		match := true
		for _, term := range terms {
			if !strings.Contains(hay, term) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		note := w.Type
		if w.ID != workerName(w) {
			note = w.ID + " · " + w.Type
		}
		out = append(out, menuItem{label: workerName(w), value: "worker:" + w.ID, note: note})
	}
	return out
}

// workerDescendantMatches reports whether any worker matches q, so typing a
// worker name at the '@' root keeps the workers category visible.
func (c *chat) workerDescendantMatches(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, w := range c.workers {
		if strings.Contains(strings.ToLower(workerName(w)+" "+w.ID+" "+w.Type), q) {
			return true
		}
	}
	return false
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
		switch {
		case c.exMode:
			// The command line is commands only; references live on '@'.
			kept := all[:0]
			for _, it := range all {
				if it.value != "skills" && it.value != "programs" {
					kept = append(kept, it)
				}
			}
			all = kept
		case c.cmdAt:
			// '@' is references only: one category per kind, drilled into
			// like the WebUI's picker (skills -> worker -> skill,
			// programs -> group -> program, workers -> worker).
			all = referenceCategories()
		}
		if q == "" {
			return all
		}
		out := make([]menuItem, 0, len(all))
		for _, it := range all {
			name := strings.TrimLeft(strings.ToLower(it.label), "@")
			name = strings.TrimPrefix(name, "/")
			if strings.HasPrefix(name, q) {
				out = append(out, it)
				continue
			}
			// A query that names a descendant (e.g. "@review", "@ptc/",
			// "@atlas") keeps its category visible so it can be opened
			// already filtered.
			switch it.value {
			case "skills":
				if c.skillDescendantMatches(q) {
					out = append(out, it)
				}
			case "programs":
				if c.programDescendantMatches(q) {
					out = append(out, it)
				}
			case "workers":
				if c.workerDescendantMatches(q) {
					out = append(out, it)
				}
			}
		}
		return out
	}
	switch path[0] {
	case "style":
		if len(path) == 1 {
			return c.styleItems(q)
		}
	case "workers":
		if len(path) == 1 {
			return c.mentionWorkerItems(q)
		}
	case "skills":
		if len(path) == 1 {
			return c.skillWorkerItems(q)
		}
		if len(path) == 2 {
			return c.skillItems(path[1], q)
		}
	case "programs":
		if len(path) == 1 {
			return c.programGroupItems(q)
		}
		if len(path) == 2 {
			return c.programItems(path[1], q)
		}
	}
	return nil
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
	if len(c.programs) == 0 {
		return []menuItem{{label: "this project exposes no programs"}}
	}
	if !c.hasProgramGroups() {
		// No slash-prefixed names: flat list, no "other" grouping row.
		return programRows(c.programs, q)
	}
	groups := c.programGroups()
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
	return programRows(g.programs, q)
}

// programRows lists the projects's programs matching q, sorted by name.
func programRows(programs []contract.Program, q string) []menuItem {
	sorted := append([]contract.Program(nil), programs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	out := make([]menuItem, 0, len(sorted))
	for _, p := range sorted {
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

// styleItems is the view-style submenu (/style): brief folds process output,
// detail shows every process block. The active mode is marked in its note.
func (c *chat) styleItems(q string) []menuItem {
	all := []menuItem{
		{label: "brief", value: "brief", note: "fold process output (count; last block only while in flight)"},
		{label: "detail", value: "detail", note: "show every process block"},
	}
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]menuItem, 0, len(all))
	for _, it := range all {
		if q != "" && !strings.HasPrefix(it.label, q) {
			continue
		}
		if (it.value == "brief") == c.brief {
			it.note = "current · " + it.note
		}
		out = append(out, it)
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
	c.ensureExperience(ctx, c.cmdPath)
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
	if tok.query != "" && !c.pathHasSelectable(next, tok.query) {
		if c.exMode {
			// The command line text was the page name (e.g. "style"); clear it
			// so the next page lists unfiltered.
			c.exText = ""
		} else if c.in != nil {
			c.in.replaceRange(tok.start, tok.end, []rune{'@'})
		}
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

// insertAtMention replaces the typed '@query' with a worker reference chip (and
// a trailing space, ready for more text). The chip expands on send to the same
// machine-readable placeholder the WebUI sends, naming the worker id and type.
func (c *chat) insertAtMention(id string, tok cmdToken) {
	if c.in == nil {
		return
	}
	w := c.workerByID(id)
	typ := w.Type
	if typ == "" {
		typ = "worker"
	}
	label := "worker " + id
	sentence := fmt.Sprintf("[worker id=%s; type=%s]", id, typ)
	c.insertRefChip(label, sentence, tok)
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
// a worker/skill/program leaf inserts a reference chip.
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
		if sel.value == "skills" {
			c.enterCommandPage(ctx, []string{"skills"}, tok)
			return
		}
		if sel.value == "programs" {
			c.enterCommandPage(ctx, []string{"programs"}, tok)
			return
		}
		if sel.value == "workers" {
			c.enterCommandPage(ctx, []string{"workers"}, tok)
			return
		}
		if sel.value == "style" {
			c.enterCommandPage(ctx, []string{"style"}, tok)
			return
		}
		// Root one-shot commands only run when the slash token is the whole
		// draft; mid-sentence the menu already filters them out.
		if !tok.whole {
			return
		}
		if c.cmdAt && strings.HasPrefix(sel.value, "worker:") {
			c.insertAtMention(strings.TrimPrefix(sel.value, "worker:"), tok)
			return
		}
		// The command line has no composer token to clear; clearing the draft
		// there would throw away the message being written.
		if !c.exMode && c.in != nil {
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
		case "stop":
			c.stopTarget(ctx)
		case "theme":
			c.openPalette(ctx, menuTheme)
		case "help":
			c.help = true
		case "usage":
			c.openUsage()
		case "vim":
			c.normal = !c.normal
			c.sel.clear()
		}
		// Running a command ends the command line, like vim's ':'.
		c.exMode = false
		c.exText = ""
		return
	}
	switch c.cmdPath[0] {
	case "style":
		c.brief = sel.value == "brief"
		c.linesDirty = true
		c.cmdPath = nil
		c.cmdCur = 0
		// Running a style choice ends the command line, like vim's ':'.
		c.exMode = false
		c.exText = ""
	case "workers":
		c.insertAtMention(strings.TrimPrefix(sel.value, "worker:"), tok)
	case "skills":
		if len(c.cmdPath) == 1 {
			c.enterCommandPage(ctx, []string{"skills", sel.value}, tok)
			return
		}
		c.insertSkillReference(c.cmdPath[1], sel.value, tok)
	case "programs":
		if len(c.cmdPath) == 1 && c.hasProgramGroups() {
			c.enterCommandPage(ctx, []string{"programs", sel.value}, tok)
			return
		}
		c.insertProgramReference(sel.value, tok)
	}
}
