package acp

import (
	"encoding/json"

	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
	"github.com/niq-run/niq/core/kit/helper"
)

// Tool calls on niq's bus are ordinary events: the reason worker dispatches the
// capability's own event type with RequestId = the model's tool-call id, and the
// owner answers with request.completed/failed/rejected carrying the same id.
// This file lifts that pair into ACP's tool_call / tool_call_update.

// toolCallID pairs a bus invocation with its reply. The model's id is unique
// within a turn, so the trace prefix keeps it unique across turns.
func toolCallID(ev contract.Event) string {
	if ev.TraceID != "" {
		return ev.TraceID + ":" + ev.RequestID
	}
	return ev.RequestID
}

func (s *server) sendToolCall(sessionID string, ev contract.Event) {
	id := toolCallID(ev)
	title, kind := toolPresentation(ev)
	// A program run's argument IS the script: present the source itself as the
	// invocation parameter instead of a {"source": …} wrapper, so the card
	// reads like any other tool call whose input is the thing being run.
	var rawInput any = ev.Payload
	if ev.Type == "run" {
		if src := payloadString(ev.Payload, "source"); src != "" {
			rawInput = src
		} else if p := payloadString(ev.Payload, "path"); p != "" {
			rawInput = map[string]any{"path": p}
		}
	}
	update := map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    id,
		"title":         title,
		"kind":          kind,
		"status":        "pending",
		"rawInput":      rawInput,
	}
	if sess, ok := s.session(sessionID); ok {
		sess.recordToolCard(id, toolCard{title: title, kind: kind, rawInput: rawInput})
	}
	// Editors render content blocks, not rawInput: without this the tool card
	// shows only its title and the invocation's arguments (a run's script, a
	// request's arguments) are invisible to the user. A run's script is fenced
	// markdown so clients that render content as markdown show it as code.
	if body := toolArgsSummary(ev.Payload); body != "" {
		if ev.Type == "run" {
			if src := payloadString(ev.Payload, "source"); src != "" {
				body = "```js\n" + body + "\n```"
			}
		}
		update["content"] = []any{map[string]any{
			"type":    "content",
			"content": map[string]any{"type": "text", "text": body},
		}}
	}
	if p := payloadString(ev.Payload, "path"); p != "" {
		update["locations"] = []any{map[string]any{"path": p}}
	}
	s.notifyUpdate(sessionID, update)
}

// toolArgsSummary renders the invocation's arguments as compact JSON for the
// tool card. A run's script is the interesting part and gets a slightly
// friendlier shape. Truncated so a huge program does not flood the card.
func toolArgsSummary(payload map[string]any) string {
	if len(payload) == 0 {
		return ""
	}
	if src, ok := payload["source"].(string); ok && len(payload) == 1 {
		body := src
		if keep, cut := helper.TruncateRunes(body, 2000); cut {
			body = keep + "\n… (truncated)"
		}
		return body
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	out := string(b)
	if keep, cut := helper.TruncateRunes(out, 2000); cut {
		out = keep + "… (truncated)"
	}
	return out
}

func (s *server) sendToolUpdate(sessionID string, ev contract.Event) {
	id := toolCallID(ev)
	update := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    id,
	}
	// Editors merge the update into the card by id and reset every omitted
	// field: an update without title/kind/rawInput turns the card into a bare
	// "Tool" showing only the result. Carry the recorded metadata back.
	if sess, ok := s.session(sessionID); ok {
		if card, known := sess.toolCardMeta(id); known {
			update["title"] = card.title
			update["kind"] = card.kind
			update["rawInput"] = card.rawInput
		}
	}
	switch string(ev.Type) {
	case "request.completed":
		update["status"] = "completed"
		update["rawOutput"] = ev.Payload
	case "request.failed", "request.rejected", "request.canceled":
		update["status"] = "failed"
		update["rawOutput"] = ev.Payload
	case "request.progressed":
		update["status"] = "in_progress"
	}
	if text := toolResultText(ev); text != "" {
		update["content"] = []any{map[string]any{
			"type":    "content",
			"content": map[string]any{"type": "text", "text": text},
		}}
	}
	s.notifyUpdate(sessionID, update)
}

func (s *server) notifyUpdate(sessionID string, update map[string]any) {
	if err := s.tr.notify("session/update", map[string]any{
		"sessionId": sessionID,
		"update":    update,
	}); err != nil {
		s.log.Printf("send %s: %v", update["sessionUpdate"], err)
	}
}

func toolTitle(ev contract.Event) string {
	name := string(ev.Type)
	target := ev.TargetWorkerID
	if target == "" && len(ev.Recipients) > 0 {
		target = strings.Join(ev.Recipients, ", ")
	}
	if target != "" {
		return name + " → " + target
	}
	return name
}

// toolPresentation picks a card's title and kind. The generic mapping is
// toolTitle + toolKind, with one exception: a program run. Zed renders kind
// "execute" as a Run Command card and treats the title as a shell command —
// a sandboxed script is neither, so it gets kind "other" and stays a plain
// tool call whose input parameter is the script itself (set in sendToolCall).
func toolPresentation(ev contract.Event) (string, string) {
	title, kind := toolTitle(ev), toolKind(string(ev.Type))
	if ev.Type == "run" {
		kind = "other"
	}
	return title, kind
}

// toolKind maps a niq event name to ACP's coarse presentation category.
func toolKind(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "delete") || strings.Contains(n, "remove"):
		return "delete"
	case strings.Contains(n, "search") || strings.Contains(n, "find") || strings.Contains(n, "glob"):
		return "search"
	case strings.Contains(n, "read") || strings.Contains(n, "get") || strings.Contains(n, "list"):
		return "read"
	case strings.Contains(n, "write") || strings.Contains(n, "edit") || strings.Contains(n, "create") || strings.Contains(n, "update"):
		return "edit"
	case strings.Contains(n, "exec") || strings.Contains(n, "run") || strings.Contains(n, "shell") || n == "message" || n == "request":
		return "execute"
	}
	return "other"
}

func payloadString(p map[string]any, key string) string {
	if s, ok := p[key].(string); ok {
		return s
	}
	return ""
}

// toolResultText is what the IDE shows inside the tool card: the reply text when
// there is one, otherwise the failure reason.
func toolResultText(ev contract.Event) string {
	if s := eventText(ev); s != "" {
		return s
	}
	for _, key := range []string{"result", "error", "reason", "status"} {
		if s, ok := ev.Payload[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
