package acp

import (
	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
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
	update := map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    toolCallID(ev),
		"title":         toolTitle(ev),
		"kind":          toolKind(string(ev.Type)),
		"status":        "pending",
		"rawInput":      ev.Payload,
	}
	if p := payloadString(ev.Payload, "path"); p != "" {
		update["locations"] = []any{map[string]any{"path": p}}
	}
	s.notifyUpdate(sessionID, update)
}

func (s *server) sendToolUpdate(sessionID string, ev contract.Event) {
	update := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    toolCallID(ev),
	}
	switch string(ev.Type) {
	case "request.completed":
		update["status"] = "completed"
		update["rawOutput"] = ev.Payload
	case "request.failed", "request.rejected":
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
	for _, key := range []string{"result", "error", "reason"} {
		if s, ok := ev.Payload[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
