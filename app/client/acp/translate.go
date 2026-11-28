package acp

import (
	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
)

// eventText extracts the human-visible text of a reason event. A streaming
// delta carries "text"; a completed reason.response carries "content" as an
// array of strings. Both shapes are handled.
func eventText(ev contract.Event) string {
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
