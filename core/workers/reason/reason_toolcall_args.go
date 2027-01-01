package reason

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/niq-run/niq/core/kit/helper"
)

const toolArgsPreviewLimit = 200

// previewToolArgs returns a bounded, quoted preview for diagnostics. Normal
// large arguments are never logged; this is only used for anomalies.
func previewToolArgs(raw string) string {
	if len(raw) == 0 {
		return `""`
	}
	if len(raw) <= toolArgsPreviewLimit {
		return quoteRunes(raw)
	}
	keep, _ := helper.TruncateRunes(raw, toolArgsPreviewLimit)
	return quoteRunes(keep) + "…"
}

func quoteRunes(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `<unquotable>`
	}
	return string(b)
}

// missingRequiredKeys is the stricter schema-required check used before
// dispatch: JSON Schema required means the key must be present, while an empty
// string remains a valid string value (e.g. write with empty content).
func missingRequiredKeys(params map[string]any, args map[string]any) []string {
	if len(params) == 0 {
		return nil
	}
	var names []string
	switch raw := params["required"].(type) {
	case []string:
		names = raw
	case []any:
		for _, v := range raw {
			if name, ok := v.(string); ok {
				names = append(names, name)
			}
		}
	}
	var missing []string
	for _, name := range names {
		if _, ok := args[name]; !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

func emptyRequiredValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}

// jsonValueTypeName names a decoded JSON value's type for error/diagnostic text.
func jsonValueTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	default:
		return fmt.Sprintf("%T", v)
	}
}

const requestToolShapeHint = `Expected shape: {"target":"<worker id>","event":"<capability event>","payload":{...}} with payload as a JSON object; optional fields: async (boolean), timeout (positive integer seconds).`

// requestPayload validates the generalized request tool's `payload` field.
// It must be a JSON object when present; a missing field is allowed only when
// no unexpected wrapper keys (e.g. request/params) were supplied, so a
// zero-payload event can still be invoked without payload.
func requestPayload(reqArgs map[string]any) (map[string]any, string, bool) {
	raw, present := reqArgs["payload"]
	if !present {
		var unknown []string
		for k := range reqArgs {
			switch k {
			case "target", "event", "async", "timeout":
			default:
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, `missing "payload" (unexpected key(s): ` + strings.Join(unknown, ", ") + `)`, false
		}
		return map[string]any{}, "", true
	}
	if raw == nil {
		return nil, "payload must be a JSON object, got null", false
	}
	args, ok := raw.(map[string]any)
	if !ok {
		return nil, "payload must be a JSON object, got " + jsonValueTypeName(raw), false
	}
	return args, "", true
}

// requestTimeoutSeconds validates the optional request.timeout field: a positive
// integer number of seconds. It is consumed by the reason worker to arm the
// round timer and is never forwarded in the target payload.
func requestTimeoutSeconds(reqArgs map[string]any) (int, string, bool) {
	raw, present := reqArgs["timeout"]
	if !present {
		return 0, "", true
	}
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v <= 0 || v > math.MaxInt32 {
			return 0, fmt.Sprintf("timeout must be a positive integer number of seconds, got %v", v), false
		}
		return int(v), "", true
	case int:
		if v <= 0 || v > math.MaxInt32 {
			return 0, fmt.Sprintf("timeout must be a positive integer number of seconds, got %d", v), false
		}
		return v, "", true
	case int64:
		if v <= 0 || v > math.MaxInt32 {
			return 0, fmt.Sprintf("timeout must be a positive integer number of seconds, got %d", v), false
		}
		return int(v), "", true
	default:
		return 0, "timeout must be a positive integer number of seconds, got " + jsonValueTypeName(raw), false
	}
}

// rawToolArgsForEvent is the form of raw tool arguments carried in the
// invalid-tool-call observation event: a bounded plain string (the event
// payload itself is JSON, so no extra quoting layer is needed).
func rawToolArgsForEvent(raw string) string {
	const limit = 4000
	if len(raw) <= limit {
		return raw
	}
	keep, _ := helper.TruncateRunes(raw, limit)
	return keep + "… (truncated, " + strconv.Itoa(len(raw)) + " bytes total)"
}

// rawToolArgsForResult renders the model's raw argument text for an error
// tool_result. The assistant transcript stores the wire-safe normalized copy
// (often "{}"), so the result is where the model/user can still see exactly
// what was emitted; keep it quoted and bounded to stay token-safe.
func rawToolArgsForResult(raw string) string {
	const limit = 2000
	if raw == "" {
		return `"" (empty)`
	}
	if len(raw) <= limit {
		return quoteRunes(raw)
	}
	keep, _ := helper.TruncateRunes(raw, limit)
	return quoteRunes(keep) + "… (truncated, " + strconv.Itoa(len(raw)) + " bytes total)"
}
