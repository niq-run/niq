// The conversation view: `niq -p <project>`, or the picker's Chat action.
//
// It is a full-screen alternate-buffer view in the shape pi uses: the transcript
// fills the frame and scrolls in a viewport, while the bottom two rows (a hint
// line and the input) stay pinned. The renderer repaints only changed rows, so a
// keystroke touches one row and an event touches the transcript it changed.
//
// The scope covers what a conversation needs and nothing more: send as the
// human's interface worker, watch the live stream, scroll back through paged
// history, and scope the view to one worker. It is not the WebUI's full talk
// view (no attachments, approvals, or per-event detail panes).
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/niq-run/niq/app/client/tui/layout"
	"github.com/niq-run/niq/app/client/tui/live"
	"github.com/niq-run/niq/app/client/tui/screen"
	"github.com/niq-run/niq/app/client/tui/stdin"
	"github.com/niq-run/niq/app/client/tui/text"
	"github.com/niq-run/niq/app/client/tui/ui"
	"github.com/niq-run/niq/app/standalone/contract"
)

// errNotTerminal means stdin is not a TTY (piped input, cron, a script), so the
// interactive view cannot run.
var errNotTerminal = errors.New("stdin is not a terminal")

const (
	// initialHistoryLimit is the first page loaded when the stream opens; a
	// later page is fetched each time scrolling reaches the top.
	initialHistoryLimit = 80
	historyPageLimit    = 60
)

// historyQuery keeps known noise out of paging, mirroring the WebUI's talk
// history. It is a blacklist, not a whitelist: an event type not named here
// (worker.discover, a future meta tool, …) pages in by default. Lifecycle
// presence is the exception worth dropping; the conversation-bearing worker
// events stay. scopeQuery adds the talk-partner worker scope on top.
var historyQuery = contract.HistoryQuery{
	Exclude: []string{
		"event.delivered",
		"worker.ready", "worker.gone", "worker.health",
		"reason.start", "reason.end",
		"reason.thinking_delta", "reason.text_delta", "request.progressed",
	},
}

type historyResult struct {
	events []contract.Event
	err    error
	limit  int
}

type sendResult struct {
	text  string
	draft *input
	err   error
}

// stopResult is one /api/abort reply, delivered back to the chat loop so the
// network call never blocks the input loop.
type stopResult struct {
	target string
	err    error
}

// providerResult is an async provider fetch or model switch, delivered back to
// the chat loop. switched distinguishes a switch reply (sw) from a list fetch
// (list).
type providerResult struct {
	worker   string
	list     contract.ProviderList
	sw       contract.ProviderSwitch
	switched bool
	err      error
}

// chat is the whole view's state. Rendering is a pure function of it, so the
// main loop only mutates state and calls render.
type chat struct {
	scr       *screen.Screen
	client    *contract.Client
	projectID string
	sends     chan sendResult
	stops     chan stopResult

	width, height int
	in            *input
	inputN        int  // dock rows the input occupies, from the last render
	uploadFiles   bool // file attachments travel to the gateway (remote)

	partners []contract.Worker
	workers  []contract.Worker // the full roster (workspace workers hold the skills)
	// talkers is the set of conversation partner ids (reason / niq), the scope
	// the transcript shares with the WebUI's talk view: bus housekeeping between
	// non-partner workers (credential polls, workspace internals) stays out.
	// nil means the roster is not known yet, so nothing is filtered.
	talkers map[string]bool
	// uiQueries remembers request ids of the human interface's housekeeping
	// queries (transient panel fetches, discover/readme) so their replies stay
	// out of the transcript, like the WebUI's isUiHousekeeping.
	uiQueries map[string]bool
	targets   []menuItem // the target picker's rows
	target    string     // where the next message goes
	filter    string     // "" = all workers, else one worker

	events     []contract.Event
	seen       map[string]bool
	lines      []string
	userLines  []int // transcript line index where each user message starts
	linesDirty bool
	// toggles maps a transcript line to the id of the run card whose expand/collapse
	// hint sits on that line; expanded is the set of run cards shown in full.
	toggles  map[int]string
	expanded map[string]bool

	vp        layout.Viewport // transcript scroll window (standalone component)
	sel       selection       // mouse text selection over the transcript
	watermark string

	// menu is the modal list currently open (target picker or input mode); menuCur
	// is its highlighted row. menuStart/menuCount window it to the frame, and
	// menuTopY/menuX0/menuX1 are the screen cells of its first option row — recorded
	// by the last render so a mouse click can select an option.
	menu                     menuKind
	menuCur                  int
	menuStart, menuCount     int
	menuTopY, menuX0, menuX1 int
	// palette is the inline option list (menuNone = closed) raised by a
	// confirmed command; paletteCur is its highlighted row.
	palette    menuKind
	paletteCur int
	// exMode is the normal-mode command line: ':' or '/' opens it, its text
	// filters the command tree, Enter runs the highlighted row.
	exMode bool
	exText string
	// cmdAt records that the open command list is the composer's '@' reference
	// list (workers + experience) rather than the ':' command line.
	cmdAt bool
	// brief folds every process run into one summary block on the tool surface
	// (count plus a short digest of event/tool names and target workers, and the
	// last block only while the run has not been answered yet); detail is the
	// full transcript. The /style submenu toggles the two.
	brief bool
	// cmdCur is the highlighted row of the live command menu (the list shown while
	// the draft is a /command), an index into the filtered command list. cmdPath is
	// the open branch of the command tree: nil at the root, ["experience"], then
	// ["experience", "skills"|"programs", ...].
	cmdCur  int
	cmdPath []string
	// Experience data for the slash menu, fetched over refResults so opening the
	// picker never blocks the loop.
	programs         []contract.Program
	programsLoaded   bool
	programsFetching bool
	programsErr      string
	skills           map[string][]contract.WorkerSkill
	skillsLoaded     map[string]bool
	skillsFetching   map[string]bool
	skillsErr        map[string]string
	refResults       chan refResult
	// hintRow is the screen row of the status rule; spans is the clickable
	// segments on it, recorded by the last render.
	hintRow int
	spans   []hintSpan
	// cardRect is the block the open modal covers, so a click outside it closes
	// the modal.
	cardRect ui.Rect
	// normal is vim's normal mode: keys move through the transcript and do not
	// type. It starts off, so the view opens ready to write; esc enters it, i or a
	// click in the composer leaves it.
	normal bool
	// help is the keybinding popup. Any key closes it.
	help bool
	// focus is the status-rule button the keyboard focus is on (Tab / Shift+Tab
	// cycle them); hintNone means the composer has the keyboard. While a button is
	// focused, Enter activates it instead of sending.
	focus hintAct
	// ctxRow is the screen row of the context/model line; ctxModelX0/X1 bracket the
	// clickable model at its right, ctxPctX0/X1 the clickable context percentage at
	// its left. -1 when not drawn.
	ctxRow                 int
	ctxModelX0, ctxModelX1 int
	ctxPctX0, ctxPctX1     int
	// usagePanel is the context-usage detail popup; usageWorker is the worker whose
	// usage it shows.
	usagePanel  bool
	usageWorker string
	// providers caches each reason worker's selectable providers and current
	// model, keyed by worker id; modelWorker is the worker the model picker is
	// switching. provResults carries the async fetch/switch back to the loop.
	providers         map[string]contract.ProviderList
	fetchingProviders map[string]bool
	providerRetry     map[string]time.Time
	modelWorker       string
	provResults       chan providerResult

	initialLoaded bool
	historyDone   bool
	loading       bool

	// liveThinking is the reasoning streamed since the last final trace: deltas are
	// live-only, so they are buffered here and drawn as the transcript's last block.
	liveThinking       string
	liveThinkingWorker string

	status      string
	statusUntil time.Time // when a flashed status should clear itself
}

// RunChat opens the conversation view for one project on a gateway.
func RunChat(cl *contract.Client, projectID string) error {
	baseURL := cl.BaseURL
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errNotTerminal
	}

	client := cl
	workers, err := client.Workers(projectID)
	if err != nil {
		return err
	}
	partners := talkPartners(workers)
	if len(partners) == 0 {
		return fmt.Errorf("project %s has no talk partner (a reason or niq worker)", projectID)
	}

	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, state)

	loadThemePreference()

	scr := screen.NewScreen(os.Stdout, fd)
	scr.Start()
	defer scr.Stop()
	scr.SetTitle("niq chat · " + projectID)

	c := &chat{
		scr:               scr,
		client:            client,
		projectID:         projectID,
		width:             scr.W,
		height:            scr.H,
		in:                newInput(),
		partners:          partners,
		workers:           workers,
		talkers:           talkerSet(workers),
		targets:           buildTargets(workers),
		target:            pickTarget(partners),
		uploadFiles:       uploadsFiles(baseURL),
		vp:                layout.Viewport{Follow: true},
		seen:              map[string]bool{},
		providers:         map[string]contract.ProviderList{},
		fetchingProviders: map[string]bool{},
		providerRetry:     map[string]time.Time{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events := make(chan contract.Event, 128)
	opened := make(chan string, 4)
	notes := make(chan string, 16)
	histories := make(chan historyResult, 4)
	c.sends = make(chan sendResult, 4)
	c.stops = make(chan stopResult, 4)
	c.provResults = make(chan providerResult, 8)
	c.refResults = make(chan refResult, 8)
	keys := make(chan press, 32)
	readDone := make(chan struct{})

	go live.Follow(ctx, client, projectID, events, opened, notes)
	go func() {
		defer close(readDone)
		readKeys(ctx, keys)
	}()
	c.prefetchExperienceData(ctx)

	c.render()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

loop:
	for {
		select {
		case ev := <-events:
			if c.addLive(ev) {
				c.render()
			}
		case wm := <-opened:
			c.status = ""
			c.watermark = wm
			if !c.initialLoaded {
				c.initialLoaded = true
				c.startHistory(ctx, wm, initialHistoryLimit, histories)
			}
			c.render()
		case res := <-histories:
			c.applyHistory(res)
			c.render()
		case msg := <-notes:
			c.status = msg
			c.render()
		case res := <-c.sends:
			c.applySend(res)
			c.render()
		case res := <-c.stops:
			c.applyStop(res)
			c.render()
		case res := <-c.provResults:
			c.applyProviderResult(res)
			c.render()
		case res := <-c.refResults:
			c.applyRefResult(res)
			c.render()
		case <-ticker.C:
			c.scr.Measure()
			if c.scr.W != c.width || c.scr.H != c.height {
				c.width, c.height = c.scr.W, c.scr.H
				c.linesDirty = true
				c.sel.clear() // re-wrapping invalidates line indices
				c.render()
			}
			if !c.statusUntil.IsZero() && time.Now().After(c.statusUntil) {
				c.status, c.statusUntil = "", time.Time{}
				c.render()
			}
			c.syncProviders(ctx)
		case p := <-keys:
			if d, ok := wheelDelta(p); ok {
				// A trackpad emits wheel reports far faster than frames can be
				// drawn, and one gesture can mix directions. Fold the queued
				// burst into a single move so the view settles once instead of
				// redrawing (and shaking) per tick.
				n := d
				var next press
				hasNext := false
			drain:
				for {
					select {
					case p2 := <-keys:
						if d2, ok := wheelDelta(p2); ok {
							n += d2
							continue
						}
						next, hasNext = p2, true
					default:
					}
					break drain
				}
				if n != 0 {
					c.vp.ScrollLines(n)
					if n < 0 {
						c.maybeLoadOlder(ctx, histories)
					}
					c.render()
				}
				if !hasNext {
					continue
				}
				p = next
			}
			quit := c.handleKey(ctx, p, histories)
			c.render()
			if quit {
				break loop
			}
		}
	}

	// Leave the alternate screen the moment the user quits. Waiting on the
	// network pump first would keep a dead chat frame up, which reads as "ctrl+c
	// did nothing" until the connection tears down.
	cancel()
	_ = stdin.SetDeadline(time.Now()) // wake a reader blocked in ReadRune
	<-readDone
	_ = stdin.SetDeadline(time.Time{})
	c.scr.Stop()
	return nil
}

// ── State transitions ──

// addLive appends one live event. Thinking deltas are transient and never stored:
// they accumulate into a buffer that is drawn as the last block, so a trace
// streams in as it is produced, and the final reason.thinking event (which carries
// the whole text) clears the buffer.
func (c *chat) addLive(ev contract.Event) bool {
	if c.housekeeping(ev) || !c.inTalkScope(ev) {
		return false
	}
	switch ev.Type {
	case "reason.thinking_delta":
		s := text.ContentText(ev.Payload["content"], ev.Payload["text"])
		if s == "" {
			return false
		}
		c.liveThinking += s
		c.liveThinkingWorker = ev.WorkerID
		c.linesDirty = true
		return true
	case "reason.thinking":
		c.liveThinking, c.liveThinkingWorker = "", ""
	}
	if ev.ID != "" {
		if c.seen[ev.ID] {
			return false
		}
		c.seen[ev.ID] = true
	}
	c.events = append(c.events, ev)
	c.linesDirty = true
	return true
}

// mergeHistory prepends older events (server order is newest-first, so it is
// reversed here) and returns how many were new. It is the dedupe point: an event
// may arrive both live and in a history page after a reconnect.
func (c *chat) mergeHistory(older []contract.Event) int {
	var batch []contract.Event
	for i := len(older) - 1; i >= 0; i-- {
		ev := older[i]
		if ev.ID != "" {
			if c.seen[ev.ID] {
				continue
			}
			c.seen[ev.ID] = true
		}
		if c.housekeeping(ev) || !c.inTalkScope(ev) {
			continue
		}
		batch = append(batch, ev)
	}
	if len(batch) == 0 {
		return 0
	}
	c.events = append(batch, c.events...)
	return len(batch)
}

func (c *chat) applyHistory(res historyResult) {
	c.loading = false
	if res.err != nil {
		c.status = "history: " + res.err.Error()
		return
	}
	if c.linesDirty {
		c.rebuild()
	}
	before := len(c.lines)
	c.mergeHistory(res.events)
	c.linesDirty = true
	c.rebuild()
	if !c.vp.Follow {
		// Keep the same content under the cursor when older lines are prepended.
		c.vp.ScrollLines(len(c.lines) - before)
	}
	if len(res.events) < res.limit {
		c.historyDone = true
	}
	c.sel.clear()
}

// send delivers one composed message. A file attachment is only a reference at
// the far end, so when the gateway is not on this machine the bytes are uploaded
// first and the reply's path is what the message names.
func (c *chat) send(ctx context.Context, in *input, target string) error {
	blocks := in.blocks()
	if c.uploadFiles {
		for i := range blocks {
			b := &blocks[i]
			if b.Type != "file" {
				continue
			}
			data, err := os.ReadFile(b.Path)
			if err != nil {
				return fmt.Errorf("read %s: %w", b.Name, err)
			}
			up, err := c.client.Upload(ctx, c.projectID, b.Name, data)
			if err != nil {
				return fmt.Errorf("upload %s: %w", b.Name, err)
			}
			b.Path = up.Path
			if up.Size > 0 {
				b.Size = up.Size
			}
		}
	}
	return c.client.SendInput(c.projectID, contract.Input{
		Content:   blocks,
		Targets:   []string{target},
		InputMode: in.mode,
	})
}

func (c *chat) applySend(res sendResult) {
	if res.err == nil {
		return
	}
	c.status = "send failed: " + res.err.Error()
	// Keep the draft if the user has not started another message.
	if c.in.empty() {
		c.in.setDraft(res.text)
	}
}

// stopTarget sends the same worker.abort signal as the WebUI's Stop button to
// the current target. The HTTP call runs in the background so the composer
// stays responsive; its result flashes in the rule when it returns.
func (c *chat) stopTarget(ctx context.Context) {
	target := c.target
	if target == "" {
		c.flash("no target to stop")
		return
	}
	if c.client == nil {
		c.flash("stop → " + target)
		return
	}
	client, projectID := c.client, c.projectID
	c.flash("stopping " + target + "…")
	go func() {
		err := client.Abort(projectID, target)
		res := stopResult{target: target, err: err}
		if c.stops == nil {
			return
		}
		select {
		case c.stops <- res:
		case <-ctx.Done():
		}
	}()
}

// applyStop folds an abort reply into the rule's status line.
func (c *chat) applyStop(res stopResult) {
	if res.err != nil {
		c.flash("stop failed: " + res.err.Error())
		return
	}
	c.flash("stop → " + res.target)
}

// syncProviders starts a fetch for the dock's bound worker when its providers
// are not cached yet. A failed fetch backs off for a few seconds so the ticker
// does not hammer an offline worker.
func (c *chat) syncProviders(ctx context.Context) {
	w := c.contextWorker()
	if w == "" || c.client == nil || c.provResults == nil {
		return
	}
	if _, ok := c.providers[w]; ok {
		return
	}
	if t, ok := c.providerRetry[w]; ok && time.Now().Before(t) {
		return
	}
	c.startProviders(ctx, w, c.provResults)
}

// startProviders fetches a worker's providers once, in the background.
func (c *chat) startProviders(ctx context.Context, worker string, out chan providerResult) {
	if worker == "" || c.client == nil || out == nil || c.fetchingProviders[worker] {
		return
	}
	if _, ok := c.providers[worker]; ok {
		return
	}
	if c.fetchingProviders == nil {
		c.fetchingProviders = map[string]bool{}
	}
	c.fetchingProviders[worker] = true
	client, projectID := c.client, c.projectID
	go func() {
		list, err := client.WorkerProviders(projectID, worker)
		select {
		case out <- providerResult{worker: worker, list: list, err: err}:
		case <-ctx.Done():
		}
	}()
}

// startSwitch asks a worker to change its active provider/model, in the
// background.
func (c *chat) startSwitch(ctx context.Context, worker, provider, model string, out chan providerResult) {
	if c.client == nil || out == nil {
		return
	}
	client, projectID := c.client, c.projectID
	go func() {
		sw, err := client.SetWorkerProvider(projectID, worker, provider, model)
		select {
		case out <- providerResult{worker: worker, sw: sw, switched: true, err: err}:
		case <-ctx.Done():
		}
	}()
}

// applyProviderResult folds a provider fetch or model switch back into the cache.
func (c *chat) applyProviderResult(res providerResult) {
	if res.switched {
		if res.err != nil {
			c.flash("model switch failed: " + res.err.Error())
			return
		}
		if !res.sw.Done || res.sw.Error != "" {
			msg := res.sw.Error
			if msg == "" {
				msg = "not applied"
			}
			c.flash("model: " + msg)
			return
		}
		list := c.providers[res.worker]
		list.Current = contract.ProviderSelection{Provider: res.sw.Provider, Model: res.sw.Model}
		if c.providers == nil {
			c.providers = map[string]contract.ProviderList{}
		}
		c.providers[res.worker] = list
		c.flash("model → " + res.sw.Model)
		return
	}

	delete(c.fetchingProviders, res.worker)
	if res.err != nil {
		// Back off so the ticker does not spin on an offline worker; retry later.
		c.providerRetry[res.worker] = time.Now().Add(5 * time.Second)
		return
	}
	if c.providers == nil {
		c.providers = map[string]contract.ProviderList{}
	}
	c.providers[res.worker] = res.list
	if c.menu == menuModel && c.modelWorker == res.worker {
		c.menuCur = c.menuIndex(menuModel)
	}
}

func (c *chat) startHistory(ctx context.Context, anchor string, limit int, out chan<- historyResult) {
	if anchor == "" || c.loading {
		return
	}
	c.loading = true
	go func() {
		evs, err := c.client.EventsBefore(ctx, c.projectID, anchor, c.scopeQuery(), limit)
		select {
		case out <- historyResult{events: evs, err: err, limit: limit}:
		case <-ctx.Done():
		}
	}()
}

func (c *chat) oldestAnchor() string {
	if len(c.events) > 0 {
		return c.events[0].ID
	}
	return c.watermark
}

// maybeLoadOlder asks for the previous page once the transcript is scrolled to
// its top, so every scroll path (page keys, line keys, wheel, drag) pages history
// the same way.
func (c *chat) maybeLoadOlder(ctx context.Context, histories chan<- historyResult) {
	if c.vp.AtTop() && !c.historyDone && !c.loading {
		c.startHistory(ctx, c.oldestAnchor(), historyPageLimit, histories)
	}
}

// cellAt maps a screen cell inside the transcript (0-based) to an absolute
// transcript point, clamping inside the content so a drag past either edge still
// has a target.
func (c *chat) cellAt(row, col int) (selPoint, bool) {
	if len(c.lines) == 0 || row < 0 || row >= c.viewHeight() {
		return selPoint{}, false
	}
	line := c.vp.First() + row
	if line >= len(c.lines) {
		line = len(c.lines) - 1
	}
	if line < 0 {
		return selPoint{}, false
	}
	w := visibleWidth(c.lines[line])
	if col < 0 {
		col = 0
	}
	if col > w {
		col = w
	}
	return selPoint{line: line, col: col}, true
}

// expandClick toggles the run card whose expand/collapse hint sits on the clicked
// screen row, and reports whether it did. It runs before text selection so a click
// on the hint flips the card instead of starting a drag.
func (c *chat) expandClick(row int) bool {
	if len(c.toggles) == 0 || row < 0 || row >= c.viewHeight() {
		return false
	}
	id, ok := c.toggles[c.vp.First()+row]
	if !ok {
		return false
	}
	c.toggleExpand(id)
	return true
}

// toggleExpand opens or closes a run card's source. The viewport's first line is
// held fixed so the page does not scroll: the card just grows downward, and the
// lines above it stay put.
func (c *chat) toggleExpand(id string) {
	if c.expanded == nil {
		c.expanded = map[string]bool{}
	}
	c.expanded[id] = !c.expanded[id]
	top := c.vp.First()
	c.vp.Follow = false
	c.linesDirty = true
	c.rebuild()
	c.vp.ScrollTo(top)
	c.sel.clear()
}

// dragTo extends the mouse selection, scrolling the transcript when the pointer
// is dragged past the top or the bottom edge so a selection can span more than
// one screen.
func (c *chat) dragTo(ctx context.Context, row, col int, histories chan<- historyResult) {
	if !c.sel.active {
		return
	}
	vh := c.viewHeight()
	for row < 0 {
		c.vp.LineUp()
		row++
	}
	for row >= vh {
		c.vp.LineDown()
		row--
	}
	if p, ok := c.cellAt(row, col); ok {
		c.sel.extend(p)
	}
	c.maybeLoadOlder(ctx, histories)
}

func orStr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// ── Worker roster and routing ──

// talkPartnerTypes are the worker types a terminal can converse with — the ones
// that consume worker.input and answer in the conversation. This mirrors the
// WebUI's TALK_PARTNER_TYPES so both interfaces agree on who is addressable.
var talkPartnerTypes = map[string]bool{"reason": true, "niq": true}

// talkPartners keeps the workers a message can be addressed to, in listing order.
func talkPartners(workers []contract.Worker) []contract.Worker {
	out := make([]contract.Worker, 0, len(workers))
	for _, w := range workers {
		if talkPartnerTypes[w.Type] {
			out = append(out, w)
		}
	}
	return out
}

// talkerSet returns the conversation partner ids in a roster (reason / niq),
// the set the transcript is scoped to, like the WebUI's talk view.
func talkerSet(workers []contract.Worker) map[string]bool {
	set := make(map[string]bool)
	for _, w := range workers {
		if talkPartnerTypes[w.Type] {
			set[w.ID] = true
		}
	}
	return set
}

// ensureTalkers lazily builds the partner set when a chat was constructed
// without one (tests, or a roster that arrived after construction). A nil
// roster leaves the set nil, which means "scope unknown, show everything".
func (c *chat) ensureTalkers() map[string]bool {
	if c.talkers == nil && len(c.workers) > 0 {
		c.talkers = talkerSet(c.workers)
	}
	return c.talkers
}

// isElicitationRequest reports whether ev is a human elicitation (new
// unified protocol, or legacy approval.request for old history pages).
func isElicitationRequest(ev contract.Event) bool {
	return ev.Type == "elicitation.request" || ev.Type == "approval.request"
}

// elicitationOrigin reads the origin from the unified envelope's context, or
// the legacy approval payload.
func elicitationOrigin(ev contract.Event) string {
	if ctx, ok := ev.Payload["context"].(map[string]any); ok {
		for _, key := range []string{"origin", "worker_id"} {
			if caller, _ := ctx[key].(string); caller != "" {
				return caller
			}
		}
	}
	for _, key := range []string{"origin", "worker_id"} {
		if caller, _ := ev.Payload[key].(string); caller != "" {
			return caller
		}
	}
	return ""
}

// inTalkScope mirrors the WebUI's relevantEvents scope: an event belongs to the
// conversation when a reason / niq partner sent it, is its target, or is among
// its recipients. The human's own approval requests are always in scope; worker
// approvals are scoped by their originating caller. Everything else on the bus
// (credential polling, workspace internals, UI panel queries and their replies)
// is housekeeping and stays out.
func (c *chat) inTalkScope(ev contract.Event) bool {
	talkers := c.ensureTalkers()
	if talkers == nil {
		return true
	}
	if isElicitationRequest(ev) {
		if ev.WorkerID == userWorkerID {
			return true
		}
		if caller := elicitationOrigin(ev); caller != "" {
			return talkers[caller]
		}
	}
	if talkers[ev.WorkerID] || talkers[ev.TargetWorkerID] {
		return true
	}
	for _, r := range ev.Recipients {
		if talkers[r] {
			return true
		}
	}
	return false
}

// housekeeping drops the human interface's own read-only queries and their
// replies: a discover/readme or any transient request the user worker sends to
// fill a detail panel, plus every event carrying that request id. This mirrors
// the WebUI's live isUiHousekeeping filter.
func (c *chat) housekeeping(ev contract.Event) bool {
	if ev.RequestID != "" && c.uiQueries[ev.RequestID] {
		return true
	}
	if ev.WorkerID == userWorkerID && (ev.Transient || ev.Type == "worker.discover" || ev.Type == "worker.readme") {
		if ev.RequestID != "" {
			if c.uiQueries == nil {
				c.uiQueries = map[string]bool{}
			}
			if len(c.uiQueries) >= 200 {
				c.uiQueries = map[string]bool{}
			}
			c.uiQueries[ev.RequestID] = true
		}
		return true
	}
	return false
}

// scopeQuery is the history query for the conversation: the shared noise
// blacklist plus the partner ids, so paging does not spend its budget on
// non-conversation traffic (the WebUI passes the same scope).
func (c *chat) scopeQuery() contract.HistoryQuery {
	q := historyQuery
	if talkers := c.ensureTalkers(); len(talkers) > 0 {
		q.Workers = make([]string, 0, len(talkers))
		for id := range talkers {
			q.Workers = append(q.Workers, id)
		}
		sort.Strings(q.Workers)
	}
	return q
}

// pickTarget chooses the worker a message goes to by default: the first online
// partner, falling back to the first partner when every one of them is offline
// (a send then surfaces the error). The user can change it at any time with the
// target selector.
func pickTarget(partners []contract.Worker) string {
	for _, w := range partners {
		if w.Online {
			return w.ID
		}
	}
	if len(partners) > 0 {
		return partners[0].ID
	}
	return ""
}

// workerName is a partner's display name: its label when set, else its id.
func workerName(w contract.Worker) string {
	if w.Label != "" {
		return w.Label
	}
	return w.ID
}

// indexOfWorker returns the index of id in ws, or 0 when it is not listed.
func indexOfWorker(ws []contract.Worker, id string) int {
	for i, w := range ws {
		if w.ID == id {
			return i
		}
	}
	return 0
}

// toolTarget is whom a call addressed: the single target, or the routed
// recipients when the bus only recorded those.
func toolTarget(ev contract.Event) string {
	if ev.TargetWorkerID != "" {
		return ev.TargetWorkerID
	}
	return strings.Join(ev.Recipients, ", ")
}

// inputRecipients is whom the bus recorded a worker.input as addressed to: the
// routed Recipients slice, or the single-target field on older events.
func inputRecipients(ev contract.Event) []string {
	if len(ev.Recipients) > 0 {
		return ev.Recipients
	}
	if ev.TargetWorkerID != "" {
		return []string{ev.TargetWorkerID}
	}
	return nil
}

// matchesFilter reports whether an event belongs in the transcript when the view
// is scoped to one worker. An empty filter means everything. Otherwise the event
// counts if that worker sent it, was its single target, or was among the routed
// recipients — the same envelope rule the WebUI's talk scope uses.
func matchesFilter(ev contract.Event, filter string) bool {
	if filter == "" {
		return true
	}
	if isElicitationRequest(ev) {
		if ev.WorkerID == userWorkerID {
			return true
		}
		if elicitationOrigin(ev) == filter {
			return true
		}
	}
	if ev.WorkerID == filter || ev.TargetWorkerID == filter {
		return true
	}
	for _, r := range ev.Recipients {
		if r == filter {
			return true
		}
	}
	return false
}

// workerLabel is the speaker name for the left side of a conversation block.
func workerLabel(id string) string {
	if id == "" {
		return "worker"
	}
	return id
}
