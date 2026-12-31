package reason

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// Tool-argument diagnostics: when a model calls a tool with empty or unusable
// arguments the failure can originate at several layers (the model/provider
// response, a provider adapter losing/emptying the field, the reason worker's
// parse/normalization, or the target capability). These logs separate the
// boundaries without logging normal argument payloads.

const toolArgsPreviewLimit = 200

// toolArgsKind classifies the raw argument string handed over by a provider:
// empty/whitespace, malformed JSON, a non-object JSON value, an empty object,
// or a normal object with at least one key.
func toolArgsKind(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch {
	case raw == "":
		return "empty"
	case trimmed == "":
		return "whitespace"
	case trimmed[0] != '{':
		return "non-object"
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return "malformed-json"
	}
	if obj == nil {
		return "null-object"
	}
	if len(obj) == 0 {
		return "empty-object"
	}
	return "object"
}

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

func sortedArgKeys(args map[string]any) []string {
	if len(args) == 0 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// logRawToolArgs runs at model-response ingress (before transcript
// normalization), so the raw provider output is preserved in logs even when
// NormalizeToolCalls later rewrites it to "{}" for transcript replay.
func logRawToolArgs(w *BaseReasonWorker, traceID string, tc llm.ContentBlock) {
	kind := toolArgsKind(tc.ToolArguments)
	// A valid empty object is only an anomaly when a capability requires an
	// argument; the dispatch-time required-field check reports that case with
	// the exact capability/target, so it is not logged again here.
	if kind == "object" || kind == "empty-object" {
		return
	}
	log.Printf("[reason %s] raw tool-call arguments anomaly: trace=%s call=%s tool=%s provider=%s model=%s kind=%s len=%d raw=%s transcript=%s",
		w.ID(), traceID, tc.ToolCallID, tc.ToolName, w.providerName, w.activeModel(), kind, len(tc.ToolArguments),
		previewToolArgs(tc.ToolArguments), previewToolArgs(helper.NormalizeToolArguments(tc.ToolArguments)))
}

func missingRequiredArgs(params map[string]any, args map[string]any) []string {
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
		v, ok := args[name]
		if !ok || emptyRequiredValue(v) {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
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

const requestToolShapeHint = `Expected shape: {"target":"<worker id>","event":"<capability event>","payload":{...}} with payload as a JSON object; optional fields: async (boolean), timeout (positive integer seconds).`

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

// logDispatchToolArgs records calls that reach dispatch with zero parsed
// arguments or with a missing/empty schema-required argument. It runs right
// before the capability event is sent, so the log also states the exact
// event/target the reason worker would invoke.
func logDispatchToolArgs(w *BaseReasonWorker, traceID string, tc llm.ContentBlock, eventType, target string, args map[string]any, params map[string]any) {
	missing := missingRequiredArgs(params, args)
	if len(args) > 0 && len(missing) == 0 {
		return
	}
	log.Printf("[reason %s] tool-call dispatch arguments anomaly: trace=%s call=%s tool=%s event=%s target=%s args=%d keys=%v missing_required=%v raw=%s",
		w.ID(), traceID, tc.ToolCallID, tc.ToolName, eventType, target, len(args), sortedArgKeys(args), missing, previewToolArgs(tc.ToolArguments))
}

// logRequestNestedPayload records an empty nested payload object on the generic
// request tool: the outer request payload is valid (target/event present),
// but the capability being invoked receives no payload at all.
// logRequestToolSchema records the request tool schema the worker sends to the
// LLM, once per worker process. It makes schema-injection bugs distinguishable
// from a model omitting an optional argument.
func logRequestToolSchema(w *BaseReasonWorker, tools []llm.ToolDef) {
	for _, t := range tools {
		if t.Name != "request" {
			continue
		}
		props, _ := t.Parameters["properties"].(map[string]any)
		log.Printf("[reason %s] request tool schema: properties=%v required=%v additional_properties=%v",
			w.ID(), sortedArgKeys(props), t.Parameters["required"], t.Parameters["additionalProperties"])
		return
	}
	log.Printf("[reason %s] request tool schema missing from LLM tool list", w.ID())
}

// logRequestDispatch records every request tool dispatch's control fields. The
// raw tool arguments stay in the assistant transcript; this log makes it
// visible whether the model actually supplied async/timeout (the common
// forgetting failure mode) and which top-level keys reached dispatch.
func logRequestDispatch(w *BaseReasonWorker, traceID, callID, target, eventType string, reqArgs map[string]any, payload map[string]any, timeoutSec int) {
	asyncRaw, asyncPresent := reqArgs["async"]
	async, _ := asyncRaw.(bool)
	log.Printf("[reason %s] request dispatch: trace=%s call=%s target=%s event=%s keys=%v async_present=%v async=%v timeout=%d payload_keys=%d raw=%s",
		w.ID(), traceID, callID, target, eventType, sortedArgKeys(reqArgs), asyncPresent, async, timeoutSec, len(payload), previewToolArgs(reqArgsRaw(reqArgs)))
}

// reqArgsRaw is a compact JSON rendering for diagnostics (never used for
// dispatch); previewToolArgs bounds it.
func reqArgsRaw(args map[string]any) string {
	b, err := json.Marshal(args)
	if err != nil {
		return "<unmarshalable>"
	}
	return string(b)
}

func logRequestNestedPayload(w *BaseReasonWorker, traceID, callID, target, eventType string, nested map[string]any, rawOuter string) {
	if len(nested) > 0 {
		return
	}
	log.Printf("[reason %s] request tool-call nested payload empty: trace=%s call=%s target=%s event=%s raw=%s",
		w.ID(), traceID, callID, target, eventType, previewToolArgs(rawOuter))
}
