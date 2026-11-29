package acp

import (
	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
)

// eventText extracts the human-visible text of a reason event. A streaming
// delta carries "delta" (both thinking and text); worker.input carries "text";
// a completed reason.response / reason.thinking carries "content" as an array
// of strings. All shapes are handled. Missing the delta key here silently
// blanks the live stream — the fallback then renders only the durable
// response, which reads as "no streaming, no thinking" in the editor.
func eventText(ev contract.Event) string {
	if s := blockText(ev.Payload["delta"]); s != "" {
		return s
	}
	if s := blockText(ev.Payload["text"]); s != "" {
		return s
	}
	return blockText(ev.Payload["content"])
}

func blockText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, x := range t {
			switch e := x.(type) {
			case string:
				b.WriteString(e)
			case map[string]any:
				if s, ok := e["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	case map[string]any:
		if s, ok := t["text"].(string); ok {
			return s
		}
	}
	return ""
}
