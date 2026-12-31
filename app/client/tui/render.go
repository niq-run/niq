// Conversation rendering for the terminal: how one bus event becomes a block of
// text, how that text is laid out, and how a chronological event slice becomes
// the transcript. Everything here is a pure function over an event or slice, so
// the layout rules can be tested without a TTY.
//
// Two shapes only:
//
//   - a conversation block (the human's input, a worker's response) is the
//     message itself: the speaker's prefix on the first line, and every wrapped
//     line flush left at column 0 so the body never drifts right by the width of
//     a long speaker name;
//   - an event line (thinking, a tool call, a request result) is one line of
//     noise-reduced context: a bold bracketed label naming the event, then a
//     dim, width-capped detail. It never wraps — overflow becomes an ellipsis —
//     so a long thinking trace cannot push the conversation off screen.
package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/niq-run/niq/app/client/tui/render"
	"github.com/niq-run/niq/app/client/tui/text"
	"github.com/niq-run/niq/app/standalone/contract"
)

// rendered is one block ready to print. plainPrefix is the unstyled prefix (its
// width is what a single non-chat line wraps around); prefix is its styled twin.
// chat marks a conversation block, which the view sets off with blank lines
// around it; markdown renders the body through the markup renderer (a worker's
// answer, or a message).
type rendered struct {
	plainPrefix string
	prefix      string
	// header is a pre-styled opening line (a response's speaker rule). When set it
	// replaces the prefix line.
	header string
	// inset is how many cells the whole block is indented by, so an unbanded block
	// lines its text up with the text inside the banded cards beside it.
	inset     int
	text      string
	textStyle func(string) string
	chat      bool
	markdown  bool
	// body is a fully laid-out, styled block (a tool card, or a chat message that
	// builds its own header + markdown body). When set it is used verbatim.
	body []string
	// footer is a dim trailing line under a chat body — a response's context-usage
	// label. Rendered at the block's inset.
	footer string
	// band is the background surface the block is painted on; bandNone keeps the
	// terminal's own background.
	band bandKind
	// toggles maps a body-line index to an expand kind ("s" for the script, "r" for
	// the result) where a run card's expand/collapse hint sits, so a click on that
	// row can flip it. nil when the block has no hints.
	toggles map[int]string
}

// evKind is the colour family of an event row's bracketed title.
type evKind int

const (
	evOther evKind = iota
	evThinking
	evWarn
	evDanger
)

// label colours the event title for its kind. Thinking is grey (secondary), tool
// rows plain bold (so they read on the green tool surface), warnings bright
// yellow on their amber surface.
func (k evKind) label(s string) string {
	switch k {
	case evThinking:
		return grayBold(s)
	case evWarn:
		return yellowBright(s)
	case evDanger:
		return redBold(s)
	default:
		return bold(s)
	}
}

// body is the detail style for the kind.
func (k evKind) body() func(string) string {
	switch k {
	case evThinking:
		return gray
	case evWarn:
		return warnText
	case evDanger:
		return red
	}
	return dim
}

// plain is the identity style: conversation text is left uncoloured so the
// styled prefixes stand out.
func plain(s string) string { return s }

// noisyEvent reports the events a conversation view drops: delivery markers,
// worker lifecycle presence, and live-only partials (streaming deltas, tool
// progress). Everything else is shown, so the terminal stays a readable event
// stream rather than a filtered one.
func noisyEvent(ev contract.Event) bool {
	if ev.Transient {
		return true
	}
	// Round-watchdog bookkeeping carries this request-id prefix (see
	// core/workers/reason capability.go watchdogCallIDPrefix). Its arm is transient,
	// but the timer's reply is not (the engine only keeps the reply out of durable
	// history), so filter by the prefix too rather than leaning on Transient alone.
	if strings.HasPrefix(ev.RequestID, "niq_wd_") {
		return true
	}
	// Preload's internal schema fetch is mechanism setup, not a tool the agent
	// chose to call.
	if strings.HasPrefix(ev.RequestID, "preload:") {
		return true
	}
	// A blacklist of known noise: anything else (worker.discover included)
	// renders, so a new event type is not silently swallowed.
	switch ev.Type {
	case "event.delivered", "worker.ready", "worker.gone", "worker.health",
		"reason.start", "reason.end",
		"reason.thinking_delta", "reason.text_delta", "request.progressed":
		return true
	}
	// Detail-panel housekeeping the human's interface sends to fill a panel
	// (the contract discover, a readme) is not conversation, matching the
	// WebUI's talk filter. An agent reading a peer's readme is kept.
	if ev.WorkerID == userWorkerID && (ev.Type == "worker.discover" || ev.Type == "worker.readme") {
		return true
	}
	return false
}

// userWorkerID is the human's voice on the bus: the app-hosted user worker every
// surface drives. A worker.input from it is the human; a worker.input from any
// other sender is a worker messaging another worker (the message tool delivers
// as worker.input too).
const userWorkerID = "user"

// describe turns one event into a block. Its second result is false for the
// events noisyEvent drops, so the caller can skip them entirely.
func describe(ev contract.Event, width int) (rendered, bool) {
	return describeState(ev, width, nil)
}

// describeState is describe with the transcript's expansion state for
// collapsible event blocks (thinking traces).
func describeState(ev contract.Event, width int, expanded map[string]bool) (rendered, bool) {
	if noisyEvent(ev) {
		return rendered{}, false
	}
	switch ev.Type {
	case "worker.input":
		// A message: the human's own (sender "you") or a worker's note to another
		// worker. The first line is the A → B head plus the time, and the message body
		// follows below, rendered as markdown like a worker's answer.
		inner := width - 2
		if inner < 8 {
			inner = 8
		}
		human := ev.WorkerID == "" || ev.WorkerID == userWorkerID
		speaker := greenBold("you")
		if !human {
			speaker = brandBold(workerLabel(ev.WorkerID))
		}
		head := speaker
		if to := inputRecipients(ev); len(to) > 0 {
			head += dim(" → ") + brandBold(strings.Join(to, ", "))
		}
		body := []string{headerWithTime(head, inner, ev.Timestamp)}
		if txt := text.StripSystemReminder(text.ContentText(ev.Payload["content"], ev.Payload["text"])); strings.TrimSpace(txt) != "" {
			// The human's echoed message shows the reference placeholder the
			// composer showed, not the full sentence that went over the wire.
			if human {
				txt = replaceReferenceSentences(txt)
			}
			body = append(body, "")
			body = append(body, render.RenderMarkdown(txt, inner)...)
		}
		return rendered{body: body, chat: true, band: bandUser}, true
	case "reason.response":
		// The answer: a speaker rule opens the section at the left edge, a blank row
		// sets the body off from it, and the body follows as rendered markdown flush
		// left, aligned with the rule. The round's context occupancy trails it as a
		// dim footer, like the WebUI's.
		label := workerLabel(ev.WorkerID)
		r := rendered{
			header:    sectionRule(label, width, ev.Timestamp),
			inset:     replyInset,
			text:      text.ContentText(ev.Payload["content"], nil),
			textStyle: plain,
			chat:      true,
			markdown:  true,
		}
		if u, ok := parseUsage(ev.Payload); ok {
			r.footer = u.footer()
		}
		// The round's wall clock trails the occupancy label, as on the WebUI.
		if dms, _, ok := parseRoundTiming(ev.Payload); ok {
			if r.footer != "" {
				r.footer += " · "
			}
			r.footer += formatDurationMS(dms)
		}
		return r, true
	case "reason.thinking":
		r := thinkingBlockState(text.ContentText(ev.Payload["content"], nil), width,
			expanded[expandKey(eventKey(ev), "t")])
		// The thinking block's own span (time to the last thinking delta) trails it
		// dim, mirroring the response's wall-clock footer.
		if dms, _, ok := parseRoundTiming(ev.Payload); ok {
			r.body = append(r.body, dim(formatDurationMS(dms)))
		}
		return r, true
	case "reason.interrupted":
		return eventLine("interrupted", text.StringField(ev.Payload, "reason"), evWarn, width), true
	case "worker.abort":
		return eventLine("abort", "", evWarn, width), true
	case "timer.timeout":
		return eventLine("timeout", timeoutDetail(ev), evWarn, width), true
	case "request.cancel":
		return eventLine("cancel", cancelDetail(ev), evWarn, width), true
	case "approval.request":
		return eventLine("approval", text.StringField(ev.Payload, "action"), evOther, width), true
	case "elicitation.request":
		detail := ""
		if ctx, ok := ev.Payload["context"].(map[string]any); ok {
			detail, _ = ctx["action"].(string)
		}
		if detail == "" {
			detail, _ = ev.Payload["purpose"].(string)
		}
		return eventLine("elicitation", detail, evOther, width), true
	}
	// Everything else is a tool invocation or a request result: a single labelled
	// line so the stream reads as an event log without flooding the conversation.
	kind := evOther
	if ev.Type == "request.failed" || ev.Type == "request.rejected" || ev.Type == "request.canceled" {
		kind = evDanger
	}
	return eventLine(ev.Type, text.JSONOneLine(ev.Payload), kind, width), true
}

// eventLine is one dim, single-line event row: a coloured label naming what
// happened, a colon, then the detail capped to the remaining width. The human and
// worker messages keep their `›` arrow; event rows use the plainer `label:` form.
// A long detail (a thinking trace, a large payload) is truncated with an ellipsis
// rather than wrapped, so one event can never occupy more than one line.
func eventLine(label, detail string, kind evKind, width int) rendered {
	label = strings.TrimSpace(label)
	band := bandTool
	switch kind {
	case evDanger:
		band = bandError
	case evWarn:
		band = bandWarn
	case evThinking:
		band = bandNone
	}
	if label == "" {
		return rendered{plainPrefix: "· ", prefix: dim("· "), text: fitOneLine(detail, width-2), textStyle: dim, band: band}
	}
	sep := ": "
	if detail == "" {
		sep = ""
	}
	plainPrefix := label + sep
	return rendered{
		plainPrefix: plainPrefix,
		prefix:      kind.label(label) + dim(sep),
		text:        fitOneLine(detail, width-displayWidth(plainPrefix)-1),
		textStyle:   kind.body(),
		band:        band,
	}
}

// timeoutDetail reads a fired timer's structured result — a JSON string in the
// payload — and names the timer by its purpose, falling back to the duration it
// was armed with when no purpose was given. It returns "" when the result is
// missing or unreadable, leaving the row as the bare label.
func timeoutDetail(ev contract.Event) string {
	raw := text.StringField(ev.Payload, "result")
	if raw == "" {
		return ""
	}
	var res struct {
		Purpose    string  `json:"purpose"`
		DurationMs float64 `json:"duration_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return ""
	}
	if p := strings.TrimSpace(res.Purpose); p != "" {
		return p
	}
	if res.DurationMs > 0 {
		return (time.Duration(res.DurationMs) * time.Millisecond).String()
	}
	return ""
}

// cancelDetail names what a request.cancel addressed: the timer being cancelled
// and, when the bus recorded a target, the worker it went to. Either part may be
// absent, so the row degrades to just the timer id or the target.
func cancelDetail(ev contract.Event) string {
	timer := text.StringField(ev.Payload, "timer_id")
	target := toolTarget(ev)
	switch {
	case target != "" && timer != "":
		return target + " · " + timer
	case timer != "":
		return timer
	default:
		return target
	}
}

// terminalAnswer reports whether a request type is the final answer to a call.
// request.cancel / request.progressed are lifecycle noise, not answers.
func terminalAnswer(t string) bool {
	switch t {
	case "request.completed", "request.failed", "request.rejected", "request.canceled":
		return true
	}
	return false
}

// toolLike reports whether an event renders as a tool card: a domain event the
// reason worker published (its type names the capability, its payload is the
// arguments) or anything else that is neither a message nor a lifecycle row.
// The dedicated types keep their own shapes, and answers pair with their calls.
func toolLike(ev contract.Event) bool {
	if noisyEvent(ev) || terminalAnswer(ev.Type) {
		return false
	}
	switch ev.Type {
	case "worker.input", "worker.abort", "timer.timeout", "request.cancel",
		"reason.interrupted", "reason.thinking", "reason.response",
		"approval.request", "elicitation.request":
		return false
	}
	return true
}

// resultText is an answer's reply as text: the error or rejection reason, the
// `result` wrapper, or — for replies that carry no wrapper — the payload itself
// (the bus rule for object replies).
func resultText(ev contract.Event) string {
	switch ev.Type {
	case "request.failed":
		if s := text.StringField(ev.Payload, "error"); s != "" {
			return s
		}
	case "request.rejected":
		if s := text.StringField(ev.Payload, "reason"); s != "" {
			return s
		}
	case "request.canceled":
		if s := text.StringField(ev.Payload, "error"); s != "" {
			return s
		}
		if s := text.StringField(ev.Payload, "status"); s != "" {
			return s
		}
	}
	if s, ok := ev.Payload["result"].(string); ok {
		return s
	}
	if v, ok := ev.Payload["result"]; ok && v != nil {
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	if content, ok := ev.Payload["content"]; ok {
		if s := text.PayloadText(content); s != "" {
			return s
		}
	}
	return text.JSONOneLine(ev.Payload)
}

// toolResultLines caps how many reply rows a card shows, after the call line.
const toolResultLines = 2

// requestParamLines caps how many rows of a request's parameters show before a
// click-to-expand hint.
const requestParamLines = 4

// headerWithTime is a card's first line: the speaker/target head at the left and
// the event's date/time dim at the right, within width. With no timestamp it is
// just the clipped head.
func headerWithTime(head string, width int, ts int64) string {
	if ts <= 0 {
		return clipStyled(head, width)
	}
	date := time.UnixMilli(ts).Format("2006-01-02 15:04")
	hw, dw := visibleWidth(head), displayWidth(date)
	if hw+dw+1 > width {
		return clipStyled(head, width)
	}
	return head + strings.Repeat(" ", width-hw-dw) + dim(date)
}

// callSpan is a call's elapsed time as a dim meta note: the terminal answer's
// timestamp minus the invocation's. Both are Unix milliseconds from the same
// event store, so the span is exact for live and historical cards alike. Empty
// while no answer has landed (the TUI redraws on events, so a live ticking
// value is the WebUI's job) and when either stamp is missing.
func callSpan(ev contract.Event, ans *contract.Event) string {
	if ans == nil || ev.Timestamp <= 0 || ans.Timestamp <= 0 {
		return ""
	}
	d := time.Duration(ans.Timestamp-ev.Timestamp) * time.Millisecond
	if d <= 0 {
		return ""
	}
	return dim(" · " + d.String())
}

// toolBlock turns one call (with its terminal answer) into a card.
func toolBlock(ev contract.Event, ans *contract.Event, width int) rendered {
	return toolBlockState(ev, ans, width, nil)
}

// eventKey is the stable id a run card's expansion state is keyed by: the event
// id, or its request id when no id was stored.
func eventKey(ev contract.Event) string {
	if ev.ID != "" {
		return ev.ID
	}
	return ev.RequestID
}

// expandKey scopes an expand kind ("s" script, "r" result) to one event, so a
// card's two hints toggle independently.
func expandKey(id, kind string) string { return id + "\x1f" + kind }

// toolBlockState is toolBlock with the run card's expansion state (a set of expand
// keys). The default reason tools get their own shapes: message is an addressed
// note, run is a script on the yellow script surface, and everything else (request
// and any foreign domain tool) keeps the generic one-line tool card. Each sits on
// its own surface so the three read differently at a glance.
func toolBlockState(ev contract.Event, ans *contract.Event, width int, expanded map[string]bool) rendered {
	id := eventKey(ev)
	switch ev.Type {
	case "message":
		return messageBlock(ev, ans, width)
	case "run":
		return runBlock(ev, ans, width, expanded[expandKey(id, "s")], expanded[expandKey(id, "r")])
	case "request":
		return requestBlock(ev, ans, width, expanded[expandKey(id, "p")], expanded[expandKey(id, "r")])
	}
	if r, ok := workspaceToolBlock(ev, ans, width, expanded, id); ok {
		return r
	}
	return genericToolBlock(ev, ans, width, expanded[expandKey(id, "p")], expanded[expandKey(id, "r")])
}

// genericToolBlock is any capability call as a card: an italic "$ name → target"
// header with the time, the input parameters (bold, bright) collapsing past four
// rows, then the reply collapsing past two — both expandable independently. It
// sits on the green tool surface, keeping it on a failure and turning only the
// reply red. This is what a request-routed call ends up as: the request is
// pre-expanded into the target capability's own event (e.g. "read"), so it arrives
// here rather than as a literal "request".
func genericToolBlock(ev contract.Event, ans *contract.Event, width int, paramsExpanded, resultExpanded bool) rendered {
	head := "$ " + ev.Type
	if to := toolTarget(ev); to != "" {
		head += " → " + to
	}
	return toolCallCard(ev, ans, width, head, prettyParams(ev.Payload), paramsExpanded, resultExpanded)
}

// requestParams is the request card's input: the target event and its arguments,
// the latter as brace-free pretty JSON. Falls back to the payload when the shape
// is unexpected.
func requestParams(ev contract.Event) string {
	event := text.StringField(ev.Payload, "event")
	args, hasArgs := ev.Payload["arguments"]
	var b strings.Builder
	if event != "" {
		b.WriteString("event: " + event)
	}
	if hasArgs && args != nil {
		if p := prettyParams(args); p != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(p)
		}
	}
	if b.Len() == 0 {
		return prettyParams(ev.Payload)
	}
	return b.String()
}

// requestBlock is the request tool as a card: "$ request → target" with the time,
// then its parameters and reply, each collapsing behind a click-to-expand hint.
func requestBlock(ev contract.Event, ans *contract.Event, width int, paramsExpanded, resultExpanded bool) rendered {
	head := "$ request"
	if to := toolTarget(ev); to != "" {
		head += " → " + to
	}
	return toolCallCard(ev, ans, width, head, requestParams(ev), paramsExpanded, resultExpanded)
}

// prettyParams renders a value as pretty JSON with its outer braces/brackets
// dropped, so a parameter list reads as entries rather than a wrapped object.
func prettyParams(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	s := string(b)
	if s == "null" {
		return ""
	}
	if len(s) >= 2 && ((s[0] == '{' && s[len(s)-1] == '}') || (s[0] == '[' && s[len(s)-1] == ']')) {
		inner := strings.Trim(s[1:len(s)-1], "\n")
		if strings.TrimSpace(inner) == "" {
			return ""
		}
		return dedentParams(inner)
	}
	return dedentParams(s)
}

// dedentParams strips one level (two spaces) of leading indentation from each
// line, so a parameter list is flush left with the card while nested entries keep
// their relative indent.
func dedentParams(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimPrefix(ln, "  ")
	}
	return strings.Join(lines, "\n")
}

// moreLinesHint is the collapsed-content hint: "... 2 more lines · click to
// expand", with a singular unit for one hidden row.
func moreLinesHint(n int) string {
	unit := "lines"
	if n == 1 {
		unit = "line"
	}
	return fmt.Sprintf("... %d more %s · click to expand", n, unit)
}

// Brief-mode digest limits: keep the folded summary line scannable by naming
// only the first few distinct entries and counting the rest.
const (
	briefMaxEvents  = 4
	briefMaxTargets = 2
)

// briefEventLabel is the compact name a process block contributes to the brief
// summary: the event/tool type, with reasoning shortened.
func briefEventLabel(ev contract.Event) string {
	if ev.Type == "reason.thinking" || ev.Type == "reason.thinking_delta" {
		return "thinking"
	}
	return ev.Type
}

// briefTarget is the worker a process event addressed — only the target side is
// summarised, never the sender. The message tool addresses its payload target.
func briefTarget(ev contract.Event) string {
	if ev.Type == "message" {
		return messageTarget(ev)
	}
	return toolTarget(ev)
}

// briefList dedupes items in order, keeps the first max, and appends "+N" when
// more distinct entries were omitted.
func briefList(items []string, max int) string {
	seen := make(map[string]bool, len(items))
	uniq := make([]string, 0, len(items))
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" || seen[it] {
			continue
		}
		seen[it] = true
		uniq = append(uniq, it)
	}
	if len(uniq) == 0 {
		return ""
	}
	extra := 0
	if max > 0 && len(uniq) > max {
		extra = len(uniq) - max
		uniq = uniq[:max]
	}
	s := strings.Join(uniq, ", ")
	if extra > 0 {
		s += fmt.Sprintf(" +%d", extra)
	}
	return s
}

// briefSummaryLine is the folded brief-mode block's single line: the process
// count followed by the event/tool names and target workers involved (capped),
// fitted to the card's inner width.
func briefSummaryLine(run int, labels, targets []string, width int) string {
	count := plural(run, "process event", "process events")
	var parts []string
	if s := briefList(labels, briefMaxEvents); s != "" {
		parts = append(parts, s)
	}
	if s := briefList(targets, briefMaxTargets); s != "" {
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return toolOut(fitOneLine(count, width))
	}
	plain := fitOneLine(count+" · "+strings.Join(parts, " · "), width)
	if strings.HasPrefix(plain, count) {
		return toolCall(count) + toolOut(plain[len(count):])
	}
	return toolOut(plain)
}

// collapseRows appends rows to body under a cap, adding a click-to-expand hint (or
// a collapse hint when expanded) and recording the hint's row in toggles under kind.
func collapseRows(body *[]string, rows []string, max int, kind string, expanded bool, style func(string) string, toggles map[int]string) map[int]string {
	switch {
	case len(rows) > max && !expanded:
		for _, r := range rows[:max] {
			*body = append(*body, style(r))
		}
		toggles = setToggle(toggles, len(*body), kind)
		*body = append(*body, dim(moreLinesHint(len(rows)-max)))
	case len(rows) > max && expanded:
		for _, r := range rows {
			*body = append(*body, style(r))
		}
		toggles = setToggle(toggles, len(*body), kind)
		*body = append(*body, dim("... click to collapse"))
	default:
		for _, r := range rows {
			*body = append(*body, style(r))
		}
	}
	return toggles
}

// toolCallCard lays one capability/request card out: an italic header with the
// time, the parameters (bold, bright) collapsing past requestParamLines, then the
// reply collapsing past toolResultLines. Both hints toggle independently.
func toolCallCard(ev contract.Event, ans *contract.Event, width int, head, params string, paramsExpanded, resultExpanded bool) rendered {
	inner := width - 2
	if inner < 8 {
		inner = 8
	}
	var toggles map[int]string
	body := []string{headerWithTime(toolHead(head)+callSpan(ev, ans), inner, ev.Timestamp)}
	if strings.TrimSpace(params) != "" {
		body = append(body, "")
		toggles = collapseRows(&body, wrapAll(params, inner), requestParamLines, "p", paramsExpanded, toolCall, toggles)
	}
	band := bandTool
	if ans != nil {
		style := toolReply
		if ans.Type != "request.completed" {
			style = toolFail
		}
		if all := wrapAll(resultText(*ans), inner); len(all) > 0 {
			body = append(body, "")
			toggles = collapseRows(&body, all, toolResultLines, "r", resultExpanded, style, toggles)
		}
	}
	return rendered{body: body, band: band, toggles: toggles}
}

// messageBlock is the message tool as an addressed note: the first line is who
// spoke to whom, the message body follows below, on the message surface. Only a
// failed delivery is shown under it — a successful send's "message sent" reply
// is noise, since the note itself is the content.
func messageBlock(ev contract.Event, ans *contract.Event, width int) rendered {
	inner := width - 2
	if inner < 8 {
		inner = 8
	}
	sender := workerLabel(ev.WorkerID)
	to := messageTarget(ev)
	head := brandBold(sender) + dim(" → ") + brandBold(orStr(to, "?"))
	body := []string{headerWithTime(head+callSpan(ev, ans), inner, ev.Timestamp)}

	if txt := text.StringField(ev.Payload, "text"); strings.TrimSpace(txt) != "" {
		body = append(body, "")
		body = append(body, render.RenderMarkdown(txt, inner)...)
	}

	band := bandUser
	if ans != nil && ans.Type != "request.completed" {
		if lines := wrapMax(resultText(*ans), inner, toolResultLines); len(lines) > 0 {
			body = append(body, "")
			for _, ln := range lines {
				body = append(body, toolFail(ln))
			}
		}
	}
	return rendered{body: body, band: band}
}

// runBlock is the run tool as a script card on the yellow script surface: the
// call on the first line, then the script from source (its first few lines when
// long, then a click-to-expand hint), a blank line, then the run's output (its
// first two rows when long, then its own click-to-expand hint). Both the script
// and the output expand independently. The script is a soft low-contrast tone on
// the yellow; a failed run keeps the surface and only turns its output text red.
// The returned toggles map each hint's body row to its kind ("s" / "r").
func runBlock(ev contract.Event, ans *contract.Event, width int, srcExpanded, outExpanded bool) rendered {
	inner := width - 2 // one column of surface inset each side
	if inner < 8 {
		inner = 8
	}

	head := toolCall("$ run")
	if to := toolTarget(ev); to != "" {
		head += toolOut(" → ") + toolCall(to)
	}
	if secs, ok := ev.Payload["timeout_seconds"].(float64); ok && secs > 0 {
		head += dim("  · " + strconv.FormatFloat(secs, 'f', -1, 64) + "s")
	}
	head += callSpan(ev, ans)
	body := []string{clipStyled(head, inner)}
	var toggles map[int]string

	src := text.StringField(ev.Payload, "source")
	path := text.StringField(ev.Payload, "path")
	if strings.TrimSpace(src) != "" {
		body = append(body, "")
		srcLines := splitLines(src)
		expandable := len(srcLines) > runSourceHead
		addSrc := func(ls []string) {
			for _, l := range ls {
				rows := wrapAll(l, inner)
				if len(rows) == 0 {
					body = append(body, "")
					continue
				}
				for _, row := range rows {
					body = append(body, warnText(row)) // low-contrast script tone
				}
			}
		}
		switch {
		case expandable && !srcExpanded:
			addSrc(srcLines[:runSourceHead])
			toggles = setToggle(toggles, len(body), "s")
			body = append(body, dim(fmt.Sprintf("... %d more lines · click to expand", len(srcLines)-runSourceHead)))
		case expandable && srcExpanded:
			addSrc(srcLines)
			toggles = setToggle(toggles, len(body), "s")
			body = append(body, dim("... click to collapse"))
		default:
			addSrc(srcLines)
		}
	} else if path != "" {
		body = append(body, "")
		body = append(body, codeText(path))
	}

	band := bandScript
	if ans != nil {
		failed := ans.Type != "request.completed"
		style := toolReply
		if failed {
			style = toolFail
		}
		all := wrapAll(runResult(*ans), inner)
		if len(all) > 0 {
			body = append(body, "") // a blank line separates the script from its result
			addOut := func(rows []string) {
				for _, r := range rows {
					body = append(body, style(r))
				}
			}
			switch {
			case len(all) > toolResultLines && !outExpanded:
				addOut(all[:toolResultLines])
				toggles = setToggle(toggles, len(body), "r")
				body = append(body, dim(fmt.Sprintf("... %d more lines · click to expand", len(all)-toolResultLines)))
			case len(all) > toolResultLines && outExpanded:
				addOut(all)
				toggles = setToggle(toggles, len(body), "r")
				body = append(body, dim("... click to collapse"))
			default:
				addOut(all)
			}
		}
	}
	return rendered{body: body, band: band, toggles: toggles}
}

// setToggle records one expand hint row in the toggles map, creating it on first
// use.
func setToggle(m map[int]string, row int, kind string) map[int]string {
	if m == nil {
		m = map[int]string{}
	}
	m[row] = kind
	return m
}

// runSourceHead is how many source lines a collapsed script shows before it
// offers to expand.
const runSourceHead = 3

// messageTarget is whom the message tool addressed: the payload's target, or the
// bus envelope as a fallback.
func messageTarget(ev contract.Event) string {
	if t := text.StringField(ev.Payload, "target"); t != "" {
		return t
	}
	return toolTarget(ev)
}

// runResult is a run's output as text: the reply's result object (output, then
// log lines), falling back to the generic reply text when its shape is unknown.
func runResult(ev contract.Event) string {
	m := ev.Payload
	if r, ok := ev.Payload["result"].(map[string]any); ok {
		m = r
	}
	var parts []string
	if out, ok := m["output"]; ok && out != nil {
		if s, ok := out.(string); ok && s != "" {
			parts = append(parts, s)
		} else if b, err := json.Marshal(out); err == nil {
			parts = append(parts, string(b))
		}
	}
	if logv, ok := m["log"].([]any); ok {
		for _, l := range logv {
			if s, ok := l.(string); ok {
				parts = append(parts, s)
			}
		}
	}
	if len(parts) == 0 {
		return resultText(ev)
	}
	return strings.Join(parts, "\n")
}

// replyInset is the worker's-answer left margin: zero, so prose starts flush
// left under its speaker rule rather than indented like the banded cards.
const replyInset = 0

// thinkingBlock renders a reasoning trace in its default collapsed state.
func thinkingBlock(text string, width int) rendered {
	return thinkingBlockState(text, width, false)
}

// thinkingBlockState renders a reasoning trace: grey, no surface, at most
// thinkingMaxRows content rows when collapsed. A longer trace keeps its first
// thinkingHead rows and its newest thinkingTail rows, with the hidden middle
// folded behind a click-to-expand hint in between; expanding shows every row
// with a collapse hint at the end, so a trace that grows without bound stays
// scannable while the latest reasoning stays visible.
func thinkingBlockState(text string, width int, expanded bool) rendered {
	const label = "thinking: "
	budget := bandInner(width) - displayWidth(label)
	if len(splitLines(text)) == 0 {
		return rendered{body: []string{grayBold("thinking")}, band: bandNone}
	}
	rows := wrapAll(text, budget)
	if len(rows) == 0 {
		return rendered{body: []string{grayBold("thinking")}, band: bandNone}
	}
	styled := make([]string, len(rows))
	for i, row := range rows {
		switch {
		case i == 0:
			styled[i] = grayBold(label) + gray(row)
		case row == "":
			styled[i] = ""
		default:
			styled[i] = gray(row)
		}
	}

	var toggles map[int]string
	body := make([]string, 0, len(styled)+1)
	switch {
	case len(styled) <= thinkingMaxRows:
		body = append(body, styled...)
	case expanded:
		body = append(body, styled...)
		toggles = setToggle(toggles, len(body), "t")
		body = append(body, gray("... click to collapse"))
	default:
		hidden := len(styled) - thinkingMaxRows
		body = append(body, styled[:thinkingHead]...)
		toggles = setToggle(toggles, len(body), "t")
		unit := "lines"
		if hidden == 1 {
			unit = "line"
		}
		body = append(body, gray(fmt.Sprintf("... %d %s hidden · click to expand", hidden, unit)))
		body = append(body, styled[len(styled)-thinkingTail:]...)
	}
	return rendered{body: body, band: bandNone, toggles: toggles}
}

// thinking display limits: five content rows when collapsed, keeping the head and
// the newest tail with a fold hint between them.
const (
	thinkingMaxRows = 5
	thinkingHead    = 2
	thinkingTail    = 3
)

// liveThinkingKey is the stable expansion key for the in-flight thinking block
// (which has no event id yet).
const liveThinkingKey = "\x00live-thinking"

// ── Transcript assembly ──

// renderEvents lays a chronological event slice out as transcript lines, scoped
// to filter. It is a pure function of the events and the width, so a filter
// change just re-renders the retained events instead of re-fetching.
//
// A tool call and its terminal answer are one card: the call on the first line,
// a blank spacer, then the reply. Cards always stand alone — unlike thinking
// traces, two calls are two panels with a gap between them.
func renderEvents(events []contract.Event, filter string, width int) []string {
	lines, _ := renderTranscript(events, filter, width, "", "")
	return lines
}

// renderTranscript is renderEvents plus the reasoning streamed but not yet final:
// it is live-only text, so it is drawn as one more block at the end rather than
// stored in the event list.
func renderTranscript(events []contract.Event, filter string, width int, liveThinking, liveWorker string) ([]string, []int) {
	lines, userLines, _ := renderTranscriptState(events, filter, width, liveThinking, liveWorker, nil, false)
	return lines, userLines
}

// renderTranscriptState is renderTranscript plus the set of expanded run cards (by
// event id). It also returns the transcript line index of each expand/collapse
// hint, so a mouse click can find the card it belongs to.
func renderTranscriptState(events []contract.Event, filter string, width int, liveThinking, liveWorker string, expanded map[string]bool, brief bool) ([]string, []int, map[int]string) {
	// Index calls and answers by request id so a card is assembled in one pass.
	calls := map[string]contract.Event{}
	answers := map[string]contract.Event{}
	for _, ev := range events {
		if ev.RequestID == "" {
			continue
		}
		if terminalAnswer(ev.Type) {
			answers[ev.RequestID] = ev
		} else if toolLike(ev) {
			calls[ev.RequestID] = ev
		}
	}

	type block struct {
		lines   []string
		band    bandKind
		chat    bool
		solo    bool
		user    bool
		toggles map[int]string // body-line index -> expand kind ("s" / "r")
		key     string         // event id the toggle hints belong to
		labels  []string       // event/tool names for the brief summary
		targets []string       // target workers for the brief summary
	}
	var blocks []block
	for _, ev := range events {
		if !matchesFilter(ev, filter) {
			continue
		}
		if toolLike(ev) {
			var ans *contract.Event
			if a, ok := answers[ev.RequestID]; ok && ev.RequestID != "" {
				ans = &a
			}
			r := toolBlockState(ev, ans, width, expanded)
			blk := block{lines: r.body, band: r.band, solo: true, toggles: r.toggles, key: eventKey(ev),
				labels: []string{briefEventLabel(ev)}}
			if t := briefTarget(ev); t != "" {
				blk.targets = []string{t}
			}
			blocks = append(blocks, blk)
			continue
		}
		if terminalAnswer(ev.Type) && ev.RequestID != "" {
			// Already drawn inside its call's card — unless that call is filtered
			// out of this view, in which case the reply stands on its own.
			if inv, ok := calls[ev.RequestID]; ok && matchesFilter(inv, filter) {
				continue
			}
		}
		r, ok := describeState(ev, width, expanded)
		if !ok {
			continue
		}
		body := blockBody(r, width)
		if r.chat {
			blocks = append(blocks, block{lines: body, band: r.band, chat: true, user: r.band == bandUser})
			continue
		}
		blk := block{lines: body, band: r.band, labels: []string{briefEventLabel(ev)}, toggles: r.toggles}
		if len(r.toggles) > 0 {
			blk.key = eventKey(ev)
		}
		if t := briefTarget(ev); t != "" {
			blk.targets = []string{t}
		}
		// Consecutive plain event rows on the same surface form one panel, so a
		// thinking trace is one block rather than a stripe per line. Collapsible
		// blocks (a folded thinking trace) stay on their own so their toggle rows
		// keep a single key and row offset.
		if n := len(blocks); n > 0 && !blocks[n-1].chat && !blocks[n-1].solo &&
			len(blocks[n-1].toggles) == 0 && len(blk.toggles) == 0 && blocks[n-1].band == r.band {
			blocks[n-1].lines = append(blocks[n-1].lines, body...)
			blocks[n-1].labels = append(blocks[n-1].labels, blk.labels...)
			blocks[n-1].targets = append(blocks[n-1].targets, blk.targets...)
			continue
		}
		blocks = append(blocks, blk)
	}

	if liveThinking != "" && (filter == "" || filter == liveWorker) {
		r := thinkingBlockState(liveThinking, width, expanded[expandKey(liveThinkingKey, "t")])
		blk := block{lines: r.body, band: r.band, labels: []string{"thinking"}, toggles: r.toggles}
		if len(r.toggles) > 0 {
			blk.key = liveThinkingKey
		}
		blocks = append(blocks, blk)
	}

	// Brief mode folds every run of process blocks (everything that is not the
	// conversation itself) into one summary block on the tool surface, so it
	// reads as a collapsed stack of the cards it replaced rather than a bare
	// line. Its one line is the event count plus a short digest of the event/tool
	// names and target workers involved. While a run is still in flight --
	// nothing has answered it yet -- the last block stays visible so the reader
	// keeps the shape of what is happening; once the final reply lands, the last
	// block is folded away too and only the summary remains.
	if brief {
		var folded []block
		run := 0
		var last block
		var runLabels, runTargets []string
		flush := func(keepLast bool) {
			if run == 0 {
				return
			}
			folded = append(folded, block{
				lines: []string{briefSummaryLine(run, runLabels, runTargets, bandInner(width))},
				band:  bandTool,
			})
			if keepLast {
				folded = append(folded, last)
			}
			run = 0
			runLabels, runTargets = nil, nil
		}
		for _, b := range blocks {
			if b.chat || b.user {
				// A final reply (a chat block that is not the human's message)
				// closes the run: its last process block joins the fold.
				flush(!(b.chat && !b.user))
				folded = append(folded, b)
				continue
			}
			run++
			last = b
			runLabels = append(runLabels, b.labels...)
			runTargets = append(runTargets, b.targets...)
		}
		// A trailing run has not been replied to yet: keep its last block.
		flush(true)
		blocks = folded
	}

	var out []string
	var userLines []int
	var toggles map[int]string
	for i, b := range blocks {
		if i > 0 {
			out = append(out, "") // gap between blocks
		}
		if b.user {
			// Record where this message's block begins, so ctrl+n/p can jump to it.
			userLines = append(userLines, len(out))
		}
		if b.key != "" && len(b.toggles) > 0 {
			padTop := 0
			if b.band.Bg() != "" {
				padTop = 1 // renderBlock pads one blank row above a banded block
			}
			if toggles == nil {
				toggles = map[int]string{}
			}
			for row, kind := range b.toggles {
				toggles[len(out)+padTop+row] = expandKey(b.key, kind)
			}
		}
		out = append(out, renderBlock(b.lines, b.band, width)...)
	}
	return out, userLines, toggles
}

// renderBlock paints one block's lines on its surface. A banded block is inset by
// one column and padded by one row top and bottom, like pi's Box; a plain block
// (a thinking trace or a worker's answer) is left on the terminal background.
func renderBlock(lines []string, band bandKind, width int) []string {
	bg := band.Bg()
	if bg == "" {
		return lines
	}
	bg = blockSurface(band)
	padX := 1
	if band == bandCode {
		padX = 0
	}
	padded := make([]string, 0, len(lines)+2)
	padded = append(padded, "")
	padded = append(padded, lines...)
	padded = append(padded, "")
	out := make([]string, len(padded))
	for i, ln := range padded {
		out[i] = bandLine(ln, width, padX, bg)
	}
	return out
}
