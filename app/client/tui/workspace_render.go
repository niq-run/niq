// Dedicated cards for the built-in workspace worker's tools.
//
// The workspace worker's file and shell capabilities carry payloads whose shape
// is known (a path, a command, an edit list), so the generic "$ event → target"
// card with a pretty-printed JSON payload hides the one thing a reader wants:
// which file was written and what went into it. Each renderer here promotes the
// subject (path, command, pattern) into the card header and lays the body out in
// a shape suited to that tool — a content preview for write, a +/- diff for
// edit, numbered lines for read, separated stdout/stderr for bash — while
// keeping the expand/collapse toggle and the green tool surface of the generic
// card.
package tui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/niq-run/niq/app/client/tui/text"
	"github.com/niq-run/niq/app/standalone/contract"
)

// Preview caps for collapsed workspace cards (expand hints reveal the rest).
const (
	wsWritePreview  = 3 // content lines of a write
	wsReadPreview   = 3 // numbered content lines of a read
	wsCmdPreview    = 3 // wrapped command rows of a bash call
	wsOutputPreview = 3 // output rows of a bash call
	wsEditPreview   = 6 // diff rows of an edit
	wsListPreview   = 4 // listing rows (ls / grep / find / skills)
)

// workspaceToolBlock renders a workspace worker tool call as its dedicated card.
// ok is false when the event is not one of those tools (or lacks the field its
// card is built on), leaving the generic tool card as the fallback.
func workspaceToolBlock(ev contract.Event, ans *contract.Event, width int, expanded map[string]bool, id string) (rendered, bool) {
	switch ev.Type {
	case "write":
		if _, ok := ev.Payload["path"]; !ok {
			return rendered{}, false
		}
		return writeBlock(ev, ans, width, expanded[expandKey(id, "c")]), true
	case "edit":
		if _, ok := ev.Payload["path"]; !ok {
			return rendered{}, false
		}
		if _, ok := ev.Payload["edits"]; !ok {
			return rendered{}, false
		}
		return editBlock(ev, ans, width, expanded[expandKey(id, "d")]), true
	case "read":
		if _, ok := ev.Payload["path"]; !ok {
			return rendered{}, false
		}
		return readBlock(ev, ans, width, expanded[expandKey(id, "r")]), true
	case "readImg":
		if _, ok := ev.Payload["path"]; !ok {
			return rendered{}, false
		}
		return readImgBlock(ev, ans, width), true
	case "bash":
		return bashBlock(ev, ans, width, expanded[expandKey(id, "c")], expanded[expandKey(id, "o")]), true
	case "ls":
		return lsBlock(ev, ans, width, expanded[expandKey(id, "r")]), true
	case "grep":
		if _, ok := ev.Payload["pattern"]; !ok {
			return rendered{}, false
		}
		return grepBlock(ev, ans, width, expanded[expandKey(id, "r")]), true
	case "find":
		if _, ok := ev.Payload["pattern"]; !ok {
			return rendered{}, false
		}
		return findBlock(ev, ans, width, expanded[expandKey(id, "r")]), true
	case "skills":
		return skillsBlock(ev, ans, width, expanded[expandKey(id, "r")]), true
	case "mount.add", "mount.remove", "mount.list":
		subject := text.StringField(ev.Payload, "path")
		return mountBlock(ev, ans, width, ev.Type, subject), true
	case "mode.set":
		return simpleWorkspaceBlock(ev, ans, width, "mode.set", text.StringField(ev.Payload, "mode")), true
	case "approver.set":
		subject := text.StringField(ev.Payload, "approver")
		if subject == "" {
			subject = "(none)"
		}
		return simpleWorkspaceBlock(ev, ans, width, "approver.set", subject), true
	}
	return rendered{}, false
}

// ── Shared card helpers ──

// wsInner is the width available inside a workspace card's band (one column of
// inset on each side).
func wsInner(width int) int {
	inner := width - 2
	if inner < 8 {
		inner = 8
	}
	return inner
}

// wsOneLine collapses any run of whitespace (including newlines) to one space,
// so a subject in a card header never breaks the single-line head.
func wsOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// wsTitle is the "$ tool subject" lead: the tool name in the tool-head tone and
// the subject (path, command, pattern) bright.
func wsTitle(tool, subject string) string {
	h := toolHead("$ " + tool)
	if s := wsOneLine(subject); s != "" {
		h += " " + toolCall(s)
	}
	return h
}

// wsMeta appends the dim metadata tail (values are joined with " · ").
func wsMeta(head string, parts ...string) string {
	keep := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		return head
	}
	return head + dim("  · "+strings.Join(keep, " · "))
}

// wsHeader builds one workspace card line: the styled title + dim metadata, the
// call's elapsed span, and the event's right-aligned date/time.
func wsHeader(ev contract.Event, ans *contract.Event, width int, tool, subject string, meta ...string) string {
	head := wsMeta(wsTitle(tool, subject), meta...)
	return headerWithTime(head+callSpan(ev, ans), wsInner(width), ev.Timestamp)
}

// wsReply appends a call's reply text under the card body: success in the
// success tone, failure/rejection in the fail tone, capped at toolResultLines
// rows with an ellipsis. Empty replies add nothing.
func wsReply(body []string, ans *contract.Event, width int, success func(string) string, blank bool) []string {
	if ans == nil {
		return body
	}
	txt := strings.TrimSpace(text.Sanitize(resultText(*ans)))
	if txt == "" {
		return body
	}
	style := success
	if ans.Type != "request.completed" {
		style = toolFail
	}
	lines := wrapMax(txt, wsInner(width), toolResultLines)
	if len(lines) == 0 {
		return body
	}
	if blank && len(body) > 0 {
		body = append(body, "")
	}
	for _, ln := range lines {
		body = append(body, style(ln))
	}
	return body
}

// wsFail appends only a failed/rejected call's error (nothing on success).
func wsFail(body []string, ans *contract.Event, width int, blank bool) []string {
	if ans == nil || ans.Type == "request.completed" {
		return body
	}
	return wsReply(body, ans, width, toolReply, blank)
}

// wsWrapLines wraps each source line to width, keeping blank lines as blank
// rows. Empty strings stay unstyled so they never carry stray escape codes.
func wsWrapLines(lines []string, width int) []string {
	var out []string
	for _, ln := range lines {
		ln = text.Sanitize(ln)
		if strings.TrimSpace(ln) == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapAll(ln, width)...)
	}
	return out
}

// wrapRowsLimited wraps source lines to width, returning at most limit rows
// plus the total wrapped row count. It counts without retaining rows past the
// limit, so a huge command (many lines or one very long line) stays cheap to
// render while collapsed.
func wrapRowsLimited(src []string, width, limit int) (shown []string, total int) {
	for _, ln := range src {
		ln = text.Sanitize(ln)
		if strings.TrimSpace(ln) == "" {
			total++
			if len(shown) < limit {
				shown = append(shown, "")
			}
			continue
		}
		rs := []rune(strings.TrimRight(ln, " \t"))
		for len(rs) > 0 {
			cut := breakAt(rs, width)
			row := strings.TrimRight(string(rs[:cut]), " ")
			total++
			if len(shown) < limit {
				shown = append(shown, row)
			}
			rs = trimLeadingSpaces(rs[cut:])
		}
	}
	return shown, total
}

// wsStyleLines applies a single style to every non-empty row.
func wsStyleLines(rows []string, style func(string) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		if r == "" {
			continue
		}
		out[i] = style(r)
	}
	return out
}

// wsCollapse appends a card section: a blank row, the rendered content lines,
// and — when the source exceeds limit lines — a click-to-expand/collapse hint
// whose row is recorded under kind. The cap applies to source lines rather than
// wrapped rows, so a long line still wraps inside the preview.
func wsCollapse(body []string, src []string, limit int, kind string, expanded bool, render func([]string) []string, toggles map[int]string) ([]string, map[int]string) {
	if len(src) == 0 {
		return body, toggles
	}
	body = append(body, "")
	switch {
	case len(src) > limit && !expanded:
		body = append(body, render(src[:limit])...)
		toggles = setToggle(toggles, len(body), kind)
		body = append(body, dim(moreLinesHint(len(src)-limit)))
	case len(src) > limit && expanded:
		body = append(body, render(src)...)
		toggles = setToggle(toggles, len(body), kind)
		body = append(body, dim("... click to collapse"))
	default:
		body = append(body, render(src)...)
	}
	return body, toggles
}

// plural renders a count with its unit ("1 line" / "3 lines").
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// humanBytes abbreviates a byte count ("980 B", "1.2 KB", "3.4 MB").
func humanBytes(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// ── write ──

// writeBlock is the write tool as a file-content card: the code is the payload,
// so the path leads the header and the content preview sits under it (the first
// few lines, expandable), with the write confirmation trailing.
func writeBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	path := text.StringField(ev.Payload, "path")
	content := text.StringField(ev.Payload, "content")
	src := splitLines(content)
	meta := plural(len(src), "line", "lines")
	if len(src) == 0 {
		meta = "empty"
	}
	body := []string{wsHeader(ev, ans, width, "write", path, meta)}
	var toggles map[int]string
	if len(src) == 0 {
		body = append(body, "", toolReply("(empty file)"))
	} else {
		inner := wsInner(width)
		body, toggles = wsCollapse(body, src, wsWritePreview, "c", expanded, func(ls []string) []string {
			return wsStyleLines(wsWrapLines(ls, inner), toolOut)
		}, toggles)
	}
	body = wsReply(body, ans, width, toolReply, true)
	return rendered{body: body, band: bandTool, toggles: toggles}
}

// ── edit ──

type wsEdit struct{ oldText, newText string }

// parseEdits reads the edit tool's edits array ({old_text, new_text} entries).
func parseEdits(v any) []wsEdit {
	var out []wsEdit
	add := func(m map[string]any) {
		oldText, _ := m["old_text"].(string)
		newText, _ := m["new_text"].(string)
		out = append(out, wsEdit{oldText: text.Sanitize(oldText), newText: text.Sanitize(newText)})
	}
	switch arr := v.(type) {
	case []any:
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				add(m)
			}
		}
	case []map[string]any:
		for _, m := range arr {
			add(m)
		}
	}
	return out
}

// editDiffRows renders each edit as a -/+ hunk: old text in red, new text in
// green, wrapped to the card width.
func editDiffRows(edits []wsEdit, width int) []string {
	var rows []string
	add := func(mark, txt string, style func(string) string) {
		lines := splitLines(txt)
		if len(lines) == 0 {
			return
		}
		prefix := mark + " "
		w := width - displayWidth(prefix)
		if w < 8 {
			w = 8
		}
		for _, ln := range lines {
			if strings.TrimSpace(ln) == "" {
				rows = append(rows, style(prefix))
				continue
			}
			for _, r := range wrapAll(ln, w) {
				if r == "" {
					rows = append(rows, style(prefix))
					continue
				}
				rows = append(rows, style(prefix+r))
			}
		}
	}
	for _, ed := range edits {
		add("-", ed.oldText, red)
		add("+", ed.newText, green)
	}
	return rows
}

// editBlock is the edit tool as a diff card: the path and edit count lead the
// header, each edit is a red/green hunk (collapsed past a few rows), and the
// reply trails.
func editBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	path := text.StringField(ev.Payload, "path")
	edits := parseEdits(ev.Payload["edits"])
	body := []string{wsHeader(ev, ans, width, "edit", path, plural(len(edits), "edit", "edits"))}
	var toggles map[int]string
	if rows := editDiffRows(edits, wsInner(width)); len(rows) > 0 {
		body = append(body, "")
		toggles = collapseRows(&body, rows, wsEditPreview, "d", expanded, plain, toggles)
	}
	body = wsReply(body, ans, width, toolReply, true)
	return rendered{body: body, band: bandTool, toggles: toggles}
}

// ── read ──

// readSummaryRe matches FormatRead's header line: "<path> (N lines, M bytes)"
// with the optional truncation range.
var readSummaryRe = regexp.MustCompile(`\((\d+) lines, (\d+) bytes\)(?: — (lines \d+-\d+ \(truncated\)))?$`)

// readReplySummary splits a read result's header line from its numbered content.
// The first line of a successful read names the path plus line/byte counts; it is
// folded into the card's header metadata rather than repeating the path as body
// text. An unrecognized shape is returned untouched as content.
func readReplySummary(raw string) (meta, content string) {
	first, rest, _ := strings.Cut(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if strings.HasSuffix(strings.TrimSpace(first), "(empty)") {
		return "empty", ""
	}
	if m := readSummaryRe.FindStringSubmatch(strings.TrimSpace(first)); m != nil {
		n, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		parts := []string{plural(n, "line", "lines"), humanBytes(b)}
		if m[3] != "" {
			parts = append(parts, m[3])
		}
		return strings.Join(parts, " · "), rest
	}
	return "", raw
}

// readContentRows lays out FormatRead's numbered lines: the line number dim at
// the left and the content soft beside it, with wrapped continuations indented
// under the content.
func readContentRows(lines []string, width int) []string {
	var out []string
	for _, ln := range lines {
		num, body, numbered := strings.Cut(ln, "\t")
		if !numbered || strings.TrimSpace(num) == "" {
			plain := text.Sanitize(ln)
			if strings.TrimSpace(plain) == "" {
				out = append(out, "")
				continue
			}
			for _, r := range wrapAll(plain, width) {
				if r == "" {
					out = append(out, "")
				} else {
					out = append(out, toolOut(r))
				}
			}
			continue
		}
		// Strip FormatRead's width padding so the numbered line starts flush
		// left instead of indenting the content block.
		num = strings.TrimLeft(text.Sanitize(num), " ")
		body = text.Sanitize(body)
		pw := displayWidth(num) + 2
		w := width - pw
		if w < 8 {
			w = 8
		}
		var wrapped []string
		if strings.TrimSpace(body) == "" {
			wrapped = []string{""}
		} else {
			wrapped = wrapAll(strings.TrimRight(body, " "), w)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
		}
		for i, r := range wrapped {
			if i == 0 {
				if r == "" {
					out = append(out, toolReply(num))
				} else {
					out = append(out, toolReply(num)+"  "+toolOut(r))
				}
			} else if r == "" {
				out = append(out, "")
			} else {
				out = append(out, strings.Repeat(" ", pw)+toolOut(r))
			}
		}
	}
	return out
}

// readBlock is the read tool as a numbered-file card: path and range lead the
// header, the result's size summary joins the metadata, and the file preview
// sits below with line numbers (collapsed past a few lines).
func readBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	path := text.StringField(ev.Payload, "path")
	offset := numInt(ev.Payload["offset"])
	limit := numInt(ev.Payload["limit"])
	var meta []string
	switch {
	case offset > 0 && limit > 0:
		meta = append(meta, fmt.Sprintf("lines %d-%d", offset, offset+limit-1))
	case offset > 0:
		meta = append(meta, fmt.Sprintf("from line %d", offset))
	case limit > 0:
		meta = append(meta, fmt.Sprintf("first %d lines", limit))
	}

	var src []string
	if ans != nil && ans.Type == "request.completed" {
		summary, content := readReplySummary(resultText(*ans))
		if summary != "" {
			meta = append(meta, summary)
		}
		if strings.TrimSpace(content) != "" {
			src = strings.Split(strings.TrimRight(content, "\n"), "\n")
		}
	}
	body := []string{wsHeader(ev, ans, width, "read", path, meta...)}
	if ans != nil && ans.Type != "request.completed" {
		body = wsReply(body, ans, width, toolReply, true)
		return rendered{body: body, band: bandTool}
	}
	var toggles map[int]string
	if len(src) > 0 {
		inner := wsInner(width)
		body, toggles = wsCollapse(body, src, wsReadPreview, "r", expanded, func(ls []string) []string {
			return readContentRows(ls, inner)
		}, toggles)
	}
	return rendered{body: body, band: bandTool, toggles: toggles}
}

// ── readImg ──

// readImgInfo pulls the image's MIME type and decoded byte size out of a
// readImg reply (payload {"content":[{"type":"image","mime":…,"data":…}]}),
// never exposing the base64 blob itself.
func readImgInfo(ans contract.Event) (mime string, size int, ok bool) {
	m := ans.Payload
	if res, isMap := m["result"].(map[string]any); isMap {
		m = res
	}
	blocks, _ := m["content"].([]any)
	for _, b := range blocks {
		em, isMap := b.(map[string]any)
		if !isMap {
			continue
		}
		if t, _ := em["type"].(string); t != "image" {
			continue
		}
		mime, _ = em["mime"].(string)
		data, _ := em["data"].(string)
		trimmed := strings.TrimRight(data, "=")
		size = len(trimmed) * 3 / 4
		if mime == "" {
			mime = "image"
		}
		return text.Sanitize(mime), size, true
	}
	return "", 0, false
}

// readImgBlock is the readImg tool as a compact image card: path, MIME type and
// decoded size in the header, no base64 dump in the transcript; a failure keeps
// its error text in the fail tone.
func readImgBlock(ev contract.Event, ans *contract.Event, width int) rendered {
	path := text.StringField(ev.Payload, "path")
	var meta []string
	if ans != nil && ans.Type == "request.completed" {
		if mime, size, ok := readImgInfo(*ans); ok {
			meta = append(meta, mime)
			if size > 0 {
				meta = append(meta, humanBytes(size))
			}
		}
	}
	body := []string{wsHeader(ev, ans, width, "readImg", path, meta...)}
	if ans != nil && ans.Type == "request.completed" && len(meta) == 0 {
		// An unexpected reply shape still shows its text rather than vanishing.
		body = wsReply(body, ans, width, toolReply, true)
	}
	body = wsFail(body, ans, width, true)
	return rendered{body: body, band: bandTool}
}

// ── bash ──

// bashOutput is a parsed bash result: the exit code, separated stdout/stderr
// lines, and free-form notices (timeout/cancellation preamble, truncation).
type bashOutput struct {
	exit    int
	hasExit bool
	stdout  []string
	stderr  []string
	notes   []string
}

// parseBashReply splits the bash tool's reply format
// ("Exit code: N", "STDOUT:", "STDERR:", truncation notice) into its parts.
// Anything unrecognized lands in stdout so nothing is silently dropped.
func parseBashReply(raw string) bashOutput {
	var out bashOutput
	section := 0 // 0 preamble/none, 1 stdout, 2 stderr
	for _, ln := range splitLines(raw) {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "Exit code: ") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, "Exit code: "))); err == nil {
				out.exit, out.hasExit = n, true
				section = 0
				continue
			}
		}
		switch trimmed {
		case "STDOUT:":
			section = 1
			continue
		case "STDERR:":
			section = 2
			continue
		}
		if strings.HasPrefix(trimmed, "[Output truncated:") {
			out.notes = append(out.notes, trimmed)
			section = 0
			continue
		}
		if section == 0 && strings.HasPrefix(trimmed, "command ") {
			// The timeout / cancellation preamble lines start with "command ".
			out.notes = append(out.notes, trimmed)
			continue
		}
		switch section {
		case 1:
			out.stdout = append(out.stdout, ln)
		case 2:
			out.stderr = append(out.stderr, ln)
		default:
			if trimmed != "" {
				out.stdout = append(out.stdout, ln)
			}
		}
	}
	return out
}

// bashRows lays a parsed bash result out as output rows: stdout in the soft
// output tone, stderr prefixed "! " in the fail tone, notices dim.
func bashRows(out bashOutput, width int) []string {
	var rows []string
	addLines := func(lines []string, prefix string, style func(string) string) {
		w := width - displayWidth(prefix)
		if w < 8 {
			w = 8
		}
		for _, ln := range lines {
			ln = text.Sanitize(ln)
			if strings.TrimSpace(ln) == "" {
				rows = append(rows, "")
				continue
			}
			for _, r := range wrapAll(ln, w) {
				if r == "" {
					rows = append(rows, "")
					continue
				}
				rows = append(rows, style(prefix+r))
			}
		}
	}
	addLines(out.stdout, "", toolOut)
	addLines(out.stderr, "! ", toolFail)
	for _, n := range out.notes {
		addLines([]string{n}, "", dim)
	}
	return rows
}

// bashBlock is the bash tool as a shell card: the first line carries the basic
// info (cwd, timeout, exit code, elapsed, time), a blank row sets the command
// line off below it (the command itself bright, wrapped to the card width with
// no prompt prefix so long commands read cleanly), then stdout and stderr sit
// separated below, collapsed past a few rows. The failure tone is kept for an
// actual call failure.
func bashBlock(ev contract.Event, ans *contract.Event, width int, cmdExpanded, outExpanded bool) rendered {
	inner := wsInner(width)
	cmd := text.StringField(ev.Payload, "command")
	cwd := text.StringField(ev.Payload, "cwd")
	timeout := numInt(ev.Payload["timeout"])
	var meta []string
	if cwd != "" {
		meta = append(meta, "in "+cwd)
	}
	if timeout > 0 {
		meta = append(meta, fmt.Sprintf("timeout %ds", timeout))
	}

	var parsed bashOutput
	completed := ans != nil && ans.Type == "request.completed"
	if completed {
		parsed = parseBashReply(resultText(*ans))
	}

	head := wsMeta(wsTitle("bash", ""), meta...)
	if completed && parsed.hasExit {
		if parsed.exit == 0 {
			head += dim("  · exit 0")
		} else {
			head += dim("  · ") + redBold(fmt.Sprintf("exit %d", parsed.exit))
		}
	}
	body := []string{headerWithTime(head+callSpan(ev, ans), inner, ev.Timestamp)}
	var toggles map[int]string
	if src := splitLines(cmd); len(src) > 0 {
		body = append(body, "")
		shown, total := wrapRowsLimited(src, inner, wsCmdPreview)
		switch {
		case total <= wsCmdPreview:
			body = append(body, wsStyleLines(shown, toolCall)...)
		case cmdExpanded:
			// Only re-wrap everything when the reader explicitly expanded it.
			body = append(body, wsStyleLines(wsWrapLines(src, inner), toolCall)...)
			toggles = setToggle(toggles, len(body), "c")
			body = append(body, dim("... click to collapse"))
		default:
			body = append(body, wsStyleLines(shown, toolCall)...)
			toggles = setToggle(toggles, len(body), "c")
			body = append(body, dim(moreLinesHint(total-len(shown))))
		}
	}

	if ans != nil && ans.Type != "request.completed" {
		body = wsReply(body, ans, width, toolReply, true)
		return rendered{body: body, band: bandTool, toggles: toggles}
	}
	if completed {
		if rows := bashRows(parsed, inner); len(rows) > 0 {
			body = append(body, "")
			toggles = collapseRows(&body, rows, wsOutputPreview, "o", outExpanded, plain, toggles)
		}
	}
	return rendered{body: body, band: bandTool, toggles: toggles}
}

// ── ls / grep / find ──

// lsRows lays a directory listing out with the [dir]/[file] tags coloured and
// the names aligned, the trailing counts line dim.
func lsRows(lines []string, width int) []string {
	var rows []string
	const col = 7 // "[dir]  " and "[file] " both end at column 7
	for _, ln := range lines {
		ln = strings.TrimRight(ln, " \t")
		if strings.TrimSpace(ln) == "" {
			rows = append(rows, "")
			continue
		}
		var tag, name string
		var tagStyle, nameStyle func(string) string
		switch {
		case strings.HasPrefix(ln, "[dir]"):
			tag, name = "[dir]", strings.TrimSpace(strings.TrimPrefix(ln, "[dir]"))
			tagStyle, nameStyle = cyanBold, toolCall
		case strings.HasPrefix(ln, "[file]"):
			tag, name = "[file]", strings.TrimSpace(strings.TrimPrefix(ln, "[file]"))
			tagStyle, nameStyle = toolReply, toolOut
		default:
			rows = append(rows, dim(text.Sanitize(ln)))
			continue
		}
		name = text.Sanitize(name)
		w := width - col
		if w < 8 {
			w = 8
		}
		wrapped := wrapAll(name, w)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		for i, r := range wrapped {
			if i == 0 {
				pad := col - displayWidth(tag)
				rows = append(rows, tagStyle(tag)+strings.Repeat(" ", pad)+nameStyle(r))
			} else if r == "" {
				rows = append(rows, "")
			} else {
				rows = append(rows, strings.Repeat(" ", col)+nameStyle(r))
			}
		}
	}
	return rows
}

// grepRows lays grep matches out as "file:line:content", the location bright
// and the matched line soft; an empty-result notice stays dim.
func grepRows(lines []string, width int) []string {
	var rows []string
	for _, ln := range lines {
		ln = text.Sanitize(strings.TrimRight(ln, " \t"))
		if strings.TrimSpace(ln) == "" {
			rows = append(rows, "")
			continue
		}
		if ln == "no matches found" || ln == "(empty result)" || ln == "no files found" {
			rows = append(rows, dim(ln))
			continue
		}
		if i := strings.IndexByte(ln, ':'); i >= 0 {
			if j := strings.IndexByte(ln[i+1:], ':'); j >= 0 {
				locLen := i + 1 + j + 1
				loc, rest := ln[:locLen], ln[locLen:]
				pw := displayWidth(loc)
				if pw < width/2 {
					w := width - pw
					if w < 8 {
						w = 8
					}
					wrapped := wrapAll(rest, w)
					if len(wrapped) == 0 {
						wrapped = []string{""}
					}
					for k, r := range wrapped {
						if k == 0 {
							rows = append(rows, toolCall(loc)+toolOut(r))
						} else if r == "" {
							rows = append(rows, "")
						} else {
							rows = append(rows, strings.Repeat(" ", pw)+toolOut(r))
						}
					}
					continue
				}
			}
		}
		for _, r := range wrapAll(ln, width) {
			if r == "" {
				rows = append(rows, "")
			} else {
				rows = append(rows, toolOut(r))
			}
		}
	}
	return rows
}

// wsListBlock is the shared shape for a listing-returning tool (ls / grep /
// find): the subject leads the header, the reply body is styled by style and
// collapsed behind an expand hint.
func wsListBlock(ev contract.Event, ans *contract.Event, width int, expanded bool, tool, subject string, meta []string, style func([]string, int) []string) rendered {
	inner := wsInner(width)
	body := []string{wsHeader(ev, ans, width, tool, subject, meta...)}
	if ans != nil && ans.Type != "request.completed" {
		body = wsReply(body, ans, width, toolReply, true)
		return rendered{body: body, band: bandTool}
	}
	var toggles map[int]string
	if ans != nil {
		src := splitLines(resultText(*ans))
		if len(src) > 0 {
			rows := style(src, inner)
			body = append(body, "")
			toggles = collapseRows(&body, rows, wsListPreview, "r", expanded, plain, toggles)
		}
	}
	return rendered{body: body, band: bandTool, toggles: toggles}
}

func lsBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	subject := text.StringField(ev.Payload, "path")
	if subject == "" {
		subject = "."
	}
	return wsListBlock(ev, ans, width, expanded, "ls", subject, nil, lsRows)
}

func grepBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	pattern := text.StringField(ev.Payload, "pattern")
	var meta []string
	if p := text.StringField(ev.Payload, "path"); p != "" {
		meta = append(meta, "in "+p)
	}
	if inc := text.StringField(ev.Payload, "include"); inc != "" {
		meta = append(meta, "include "+inc)
	}
	if exc := text.StringField(ev.Payload, "exclude"); exc != "" {
		meta = append(meta, "exclude "+exc)
	}
	return wsListBlock(ev, ans, width, expanded, "grep", pattern, meta, grepRows)
}

func findBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	pattern := text.StringField(ev.Payload, "pattern")
	var meta []string
	if p := text.StringField(ev.Payload, "path"); p != "" {
		meta = append(meta, "in "+p)
	}
	return wsListBlock(ev, ans, width, expanded, "find", pattern, meta, func(lines []string, inner int) []string {
		return wsStyleLines(wsWrapLines(lines, inner), toolOut)
	})
}

// ── skills ──

type wsSkill struct{ name, desc, path string }

// skillsFromReply reads the structured skills reply ({skills:[...], total}) in
// either the object shape or the {"result":{...}} wrapper.
func skillsFromReply(ans contract.Event) ([]wsSkill, int, bool) {
	m := ans.Payload
	if res, isMap := m["result"].(map[string]any); isMap {
		m = res
	}
	arr, ok := m["skills"].([]any)
	if !ok {
		return nil, 0, false
	}
	out := make([]wsSkill, 0, len(arr))
	for _, it := range arr {
		em, isMap := it.(map[string]any)
		if !isMap {
			continue
		}
		name, _ := em["name"].(string)
		desc, _ := em["description"].(string)
		path, _ := em["path"].(string)
		out = append(out, wsSkill{name: text.Sanitize(name), desc: text.Sanitize(desc), path: text.Sanitize(path)})
	}
	total := numInt(m["total"])
	if total == 0 {
		total = len(out)
	}
	return out, total, true
}

// skillRows lays each skill out as "name — description" with its path indented
// dim underneath, so a list of skills reads without any raw JSON.
func skillRows(skills []wsSkill, width int) []string {
	var rows []string
	for _, s := range skills {
		name := s.name
		if name == "" {
			name = s.path
		}
		if s.desc != "" {
			w := width - displayWidth(name) - 3 // " — "
			if w < 8 {
				w = 8
			}
			wrapped := wrapAll(s.desc, w)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			rows = append(rows, toolCall(name)+dim(" — ")+toolOut(wrapped[0]))
			for _, r := range wrapped[1:] {
				if r == "" {
					rows = append(rows, "")
				} else {
					rows = append(rows, strings.Repeat(" ", displayWidth(name)+3)+toolOut(r))
				}
			}
		} else {
			rows = append(rows, toolCall(name))
		}
		if s.path != "" && s.path != name {
			w := width - 2
			if w < 8 {
				w = 8
			}
			for _, r := range wrapAll(s.path, w) {
				if r == "" {
					rows = append(rows, "")
				} else {
					rows = append(rows, "  "+toolReply(r))
				}
			}
		}
	}
	return rows
}

func skillsBlock(ev contract.Event, ans *contract.Event, width int, expanded bool) rendered {
	query := text.StringField(ev.Payload, "query")
	var meta []string
	if query != "" {
		meta = append(meta, fmt.Sprintf("query %q", query))
	}
	var (
		skills  []wsSkill
		total   int
		gotList bool
	)
	if ans != nil && ans.Type == "request.completed" {
		skills, total, gotList = skillsFromReply(*ans)
		if gotList {
			meta = append(meta, plural(total, "skill", "skills"))
		}
	}
	body := []string{wsHeader(ev, ans, width, "skills", "", meta...)}
	if ans != nil && ans.Type != "request.completed" {
		body = wsReply(body, ans, width, toolReply, true)
		return rendered{body: body, band: bandTool}
	}
	var toggles map[int]string
	if ans != nil && ans.Type == "request.completed" {
		if gotList {
			if len(skills) == 0 {
				body = append(body, "", toolReply("(no skills)"))
			} else {
				body = append(body, "")
				rows := skillRows(skills, wsInner(width))
				toggles = collapseRows(&body, rows, wsListPreview, "r", expanded, plain, toggles)
			}
		} else {
			body = wsReply(body, ans, width, toolReply, true)
		}
	}
	return rendered{body: body, band: bandTool, toggles: toggles}
}

// ── mount.* / mode.set / approver.set ──

// mountsFromReply extracts the mount list and primary mount from a mount.*
// reply (an object payload, or the {"result":{...}} wrapper).
func mountsFromReply(ans contract.Event) (mounts []string, primary string, ok bool) {
	m := ans.Payload
	if res, isMap := m["result"].(map[string]any); isMap {
		m = res
	}
	switch mv := m["mounts"].(type) {
	case []any:
		for _, it := range mv {
			if s, isStr := it.(string); isStr {
				mounts = append(mounts, text.Sanitize(s))
			}
		}
	case []string:
		for _, s := range mv {
			mounts = append(mounts, text.Sanitize(s))
		}
	default:
		return nil, "", false
	}
	primary, _ = m["primary"].(string)
	primary = text.Sanitize(primary)
	if primary == "" && len(mounts) > 0 {
		primary = mounts[0]
	}
	return mounts, primary, true
}

// mountBlock renders mount.list / mount.add / mount.remove: the path (for
// add/remove) leads the header, the resulting mount set lists below with the
// primary mount marked.
func mountBlock(ev contract.Event, ans *contract.Event, width int, tool, subject string) rendered {
	body := []string{wsHeader(ev, ans, width, tool, subject)}
	if ans != nil && ans.Type != "request.completed" {
		body = wsReply(body, ans, width, toolReply, true)
		return rendered{body: body, band: bandTool}
	}
	if ans != nil {
		if mounts, primary, ok := mountsFromReply(*ans); ok {
			if len(mounts) == 0 {
				body = append(body, "", toolReply("(none)"))
			} else {
				body = append(body, "")
				for _, m := range mounts {
					if m == primary {
						body = append(body, toolCall(m)+dim("  (primary)"))
					} else {
						body = append(body, toolOut(m))
					}
				}
			}
		}
	}
	return rendered{body: body, band: bandTool}
}

// simpleWorkspaceBlock is the one-line config card (mode.set / approver.set):
// the change in the header, and only a failure shown as body text.
func simpleWorkspaceBlock(ev contract.Event, ans *contract.Event, width int, tool, subject string) rendered {
	body := []string{wsHeader(ev, ans, width, tool, subject)}
	body = wsFail(body, ans, width, true)
	return rendered{body: body, band: bandTool}
}
