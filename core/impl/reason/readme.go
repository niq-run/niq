package reason

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/niq-run/niq/core/impl/baseworker"
	"github.com/niq-run/niq/core/itfs/event"
)

// TypeReadmeUpdate is the write half of a reason worker's self-description: it
// updates whoami (one-line identity), focus (Markdown current work), and —
// when the worker allows it — the declaration label. worker.readme is the read
// half.
const TypeReadmeUpdate event.EventType = "worker.readme.update"

// whoamiMaxRunes caps the one-line identity. It is broadcast as the presence
// description, so it must stay a single short line; the Markdown detail lives
// in focus.
const whoamiMaxRunes = 120

// registerReadme registers both halves of the self-description:
//
//   - worker.readme — the generic read capability (baseworker), so peers, the
//     WebUI and the worker itself can recall what it is for.
//   - worker.readme.update — update whoami / focus, and optionally label.
//
// The readme is IDENTITY plus CURRENT FOCUS, not policy: who the worker is and
// what it has recently been working on. Rules, procedures and standing
// instructions belong to programs, so the descriptions say so.
//
// whoami and focus are runtime state (the snapshot); label is the declaration's
// display name and goes through PatchConfig, which the assembly owns. The
// worker sees one capability; the two fields persist in different places.
func (w *BaseReasonWorker) registerReadme() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.RegisterReadme(
		"Read this worker's readme: a short first-person statement of what it is "+
			"responsible for (one line) and what it has been working on lately "+
			"(Markdown). Use it to recall a worker's purpose and current focus before "+
			"delegating to it. It is not a rulebook: instructions and procedures live "+
			"in programs.",
		w.ReadmeLocked, nil)

	labelHelp := "Display name shown in the worker list (the declaration's label)."
	if !w.allowLabelUpdate {
		labelHelp = "Not available: label updates are disabled for this worker."
	}

	w.Register(baseworker.Extension{
		Event:    TypeReadmeUpdate,
		Response: baseworker.StringSchema("confirmation that the readme was updated"),
		Description: "Update this worker's self-description. Pass whoami (one line: " +
			"what it is responsible for, at most 120 characters), focus (Markdown: what " +
			"it has recently been working on), and/or label (display name). Omitted " +
			"fields stay as they are. Rules, policies and procedures do NOT belong here " +
			"— author them as programs through the program worker.",
		Parameters: obj(map[string]any{
			"whoami": map[string]any{"type": "string",
				"description": "One-line identity: what this worker is responsible for. No newlines or Markdown. Empty clears it (presence falls back to the worker type)."},
			"focus": map[string]any{"type": "string",
				"description": "Markdown note about what this worker has recently been working on. Empty clears it."},
			"label": map[string]any{"type": "string",
				"description": labelHelp},
		}),
	}, w.handleReadmeUpdate)
}

// Readme returns the rendered Markdown self-description.
func (w *BaseReasonWorker) Readme() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.readmeMarkdown()
}

// ReadmeLocked is Readme without taking w.mu. Extension handlers must use it:
// they are invoked from process(), which holds w.mu for the whole dispatch, and
// sync.Mutex is not reentrant — locking here would self-deadlock the event loop.
func (w *BaseReasonWorker) ReadmeLocked() string { return w.readmeMarkdown() }

// identityText is the full one-line identity, falling back to the worker type
// when the model has not set one.
func (w *BaseReasonWorker) identityText() string {
	if s := strings.TrimSpace(w.whoami); s != "" {
		return s
	}
	return w.workerType + " worker"
}

// identityLine is the presence description: identityText capped to
// whoamiMaxRunes. A configured seed may be longer than an update allows.
func (w *BaseReasonWorker) identityLine() string {
	return truncateRunes(w.identityText(), whoamiMaxRunes)
}

// readmeMarkdown renders the read half: the identity as a heading, then focus.
func (w *BaseReasonWorker) readmeMarkdown() string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(w.identityText())
	if focus := strings.TrimSpace(w.focus); focus != "" {
		b.WriteString("\n\n")
		b.WriteString(focus)
	}
	return b.String()
}

// handleReadmeUpdate updates whoami / focus and, when enabled, the declaration
// label. It runs inside process() with w.mu held, so it writes the fields
// directly instead of taking the lock.
func (w *BaseReasonWorker) handleReadmeUpdate(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}

	whoamiArg, hasWhoami := tc.Args["whoami"].(string)
	focusArg, hasFocus := tc.Args["focus"].(string)
	labelArg, hasLabel := tc.Args["label"].(string)
	if !hasWhoami && !hasFocus && !hasLabel {
		w.ReplyFailed(tc.CallerID, tc.CallID,
			"worker.readme.update needs whoami, focus, or label", tc.TraceID)
		return
	}

	whoami, focus := w.whoami, w.focus
	if hasWhoami {
		v, err := normalizeWhoami(whoamiArg)
		if err != nil {
			w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
			return
		}
		whoami = v
	}
	if hasFocus {
		focus = strings.TrimSpace(focusArg)
	}

	labelUpdated := false
	labelNote := ""
	if hasLabel {
		if !w.allowLabelUpdate {
			w.ReplyFailed(tc.CallerID, tc.CallID,
				"label updates are disabled for this worker", tc.TraceID)
			return
		}
		label := strings.TrimSpace(labelArg)
		switch err := w.PatchConfig(map[string]any{"label": label}); {
		case err == nil:
			labelUpdated = true
		case errors.Is(err, baseworker.ErrConfigUnavailable):
			labelNote = "label not persisted: this host has no declaration store"
		default:
			w.ReplyFailed(tc.CallerID, tc.CallID,
				"label not saved: "+err.Error(), tc.TraceID)
			return
		}
	}

	oldIdentity := w.identityLine()
	changed := whoami != w.whoami || focus != w.focus
	w.whoami, w.focus = whoami, focus
	if changed {
		w.NotifyDurableChange()
	}
	if now := w.identityLine(); now != oldIdentity {
		w.SetDescription(now)
		w.AnnounceReady()
	}

	msg := "readme updated"
	if labelUpdated {
		msg = "readme and label updated"
	}
	if labelNote != "" {
		msg += "; " + labelNote
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, msg, tc.TraceID)
}

// normalizeWhoami trims and validates the one-line identity. Empty is valid
// (it clears the value, and presence falls back to the worker type).
func normalizeWhoami(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "\r\n") {
		return "", fmt.Errorf("whoami must be a single line")
	}
	if utf8.RuneCountInString(s) > whoamiMaxRunes {
		return "", fmt.Errorf("whoami must be at most %d characters", whoamiMaxRunes)
	}
	if strings.HasPrefix(s, "#") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "*") {
		return "", fmt.Errorf("whoami must be plain text, not Markdown")
	}
	return s, nil
}

// truncateRunes caps s to n runes, appending an ellipsis when it cuts.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n-1]) + "…"
}
