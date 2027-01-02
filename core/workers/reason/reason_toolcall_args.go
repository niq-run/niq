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

// normalizeRequestArgs repairs the shape drift seen with generalized request
// calls before strict validation runs. Models frequently:
//   - flatten capability arguments at the top level ({"event":"bash","command":"ls"});
//   - use params/arguments/args/input/request as the payload wrapper;
//   - put the event name in `request` instead of `event`;
//   - encode payload as a JSON object string.
//
// Each repair is explicit in the returned list for logging; truly ambiguous
// shapes (e.g. no event at all) are left untouched for the validator to reject.
func normalizeRequestArgs(reqArgs map[string]any) (map[string]any, []string) {
	args := make(map[string]any, len(reqArgs)+1)
	for k, v := range reqArgs {
		args[k] = v
	}
	var repairs []string

	// Event-name alias: {"request":"bash", ...} is common when the model
	// conflates the tool name `request` with its event field.
	if ev, _ := args["event"].(string); strings.TrimSpace(ev) == "" {
		if alias, ok := args["request"].(string); ok && strings.TrimSpace(alias) != "" {
			args["event"] = alias
			delete(args, "request")
			repairs = append(repairs, "request->event")
		}
	}

	control := map[string]bool{
		"target": true, "event": true, "async": true, "timeout": true, "payload": true,
	}
	// Remaining non-control keys are candidate capability arguments. Wrapper
	// aliases get unwrapped when their value is (or encodes) an object; other
	// keys are flat arguments that belong inside payload.
	wrappers := []string{"params", "arguments", "args", "input", "request"}
	objFrom := func(v any) (map[string]any, bool) {
		switch x := v.(type) {
		case map[string]any:
			return x, true
		case string:
			var obj map[string]any
			if json.Unmarshal([]byte(x), &obj) == nil && obj != nil {
				return obj, true
			}
		}
		return nil, false
	}

	// Normalize a JSON-object string payload in place (models sometimes still
	// double-encode the value even though the schema asks for an object literal).
	if raw, ok := args["payload"]; ok {
		if s, isStr := raw.(string); isStr {
			if obj, ok := objFrom(s); ok {
				args["payload"] = obj
				repairs = append(repairs, `payload string->object`)
			}
		}
	}

	// If payload is already present, fold any stray flat keys into it without
	// overwriting explicit payload fields.
	if base, ok := args["payload"].(map[string]any); ok {
		var extras []string
		for k := range args {
			if control[k] {
				continue
			}
			if _, exists := base[k]; !exists {
				base[k] = args[k]
			}
			delete(args, k)
			extras = append(extras, k)
		}
		if len(extras) > 0 {
			sort.Strings(extras)
			repairs = append(repairs, "flat->payload("+strings.Join(extras, ",")+")")
		}
		return args, repairs
	}
	if _, exists := args["payload"]; exists {
		// Present but invalid (null/array/unparseable string): leave it for
		// requestPayload to report a precise validation error.
		return args, repairs
	}

	// No payload: unwrap exactly one known wrapper first, then collect the
	// remaining flat keys as payload. Multiple wrappers are ambiguous; leave
	// them for the validator to reject.
	var foundWrapper string
	var wrapperObj map[string]any
	for _, name := range wrappers {
		if v, ok := args[name]; ok {
			if foundWrapper != "" {
				return args, repairs
			}
			if obj, ok := objFrom(v); ok {
				foundWrapper = name
				wrapperObj = obj
			}
		}
	}
	payload := map[string]any{}
	if wrapperObj != nil {
		for k, v := range wrapperObj {
			payload[k] = v
		}
		delete(args, foundWrapper)
		repairs = append(repairs, foundWrapper+"->payload")
	}
	var flat []string
	for k := range args {
		if control[k] {
			continue
		}
		flat = append(flat, k)
		if _, exists := payload[k]; !exists {
			payload[k] = args[k]
		}
		delete(args, k)
	}
	if len(flat) > 0 {
		sort.Strings(flat)
		repairs = append(repairs, "flat->payload("+strings.Join(flat, ",")+")")
	}
	if len(payload) > 0 || len(repairs) > 0 {
		args["payload"] = payload
	}
	return args, repairs
}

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
