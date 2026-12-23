// Provider management: the selectable LLM providers a reason worker can
// switch between, exposed to the bus through the extension mechanism.
//
// Two halves meet here:
//   - the binding (llm.Binding: the global catalog plus this worker's
//     selection) and the selection logic (setActiveProvider /
//     resolveContextWindow), and
//   - the extensions that make providers controllable over the bus:
//     provider.switch / provider.list / provider.current (each its own event
//     type).
//
// The generic tools (send_message / request) and the context meta op
// (compress) are NOT here — they belong to the default reason worker
// implementation (pkg/worker/reason).
package reason

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// MinContextWindow is the smallest context-window cap a reason worker accepts.
// Below this a round's preflight (system prompt, tools, retained tail and an
// output reserve) cannot fit usefully, so provider.switch and declarations
// reject smaller caps. 0 still means "use the model maximum".
const MinContextWindow = 32768

// The provider management extensions use their own event types rather than
// multiplexing into a single shared update event — these are reason-worker
// specific, so they live here, not in core/event.
const (
	TypeProviderSwitch  event.EventType = "provider.switch"
	TypeProviderList    event.EventType = "provider.list"
	TypeProviderCurrent event.EventType = "provider.current"
)

// registerBaseExtensions registers the provider management extensions every
// reason worker has (provider.switch / provider.list / provider.current).
// Reason-family workers extend or replace these via Register; the default
// worker adds its own toolkit on top (send_message, request,
// context.compress) in pkg/worker/reason.
func (w *BaseReasonWorker) registerBaseExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	modelDetailProps := map[string]any{
		"id":                map[string]any{"type": "string"},
		"context_window":    map[string]any{"type": "number"},
		"max_output":        map[string]any{"type": "number"},
		"reasoning":         map[string]any{"type": "boolean"},
		"reasoning_efforts": baseworker.ArraySchema(map[string]any{"type": "string"}),
		"input_types":       baseworker.ArraySchema(map[string]any{"type": "string"}),
	}
	selectionProps := map[string]any{
		"provider":             map[string]any{"type": "string"},
		"model":                map[string]any{"type": "string"},
		"effort":               map[string]any{"type": "string"},
		"context_window":       map[string]any{"type": "number"},
		"context_window_cap":   map[string]any{"type": "number"},
		"model_context_window": map[string]any{"type": "number"},
		"model_detail":         baseworker.ObjectSchema(modelDetailProps),
	}

	w.Register(baseworker.Extension{
		Event:       TypeProviderSwitch,
		Response:    baseworker.StringSchema("confirmation naming the provider/model, thinking effort and/or context window now in effect"),
		Description: "Switch the active LLM provider/model, set the thinking intensity, and/or cap the context window. Pass provider+model to switch models, effort (none|minimal|low|medium|high|xhigh|max|ultra) to change thinking depth, and/or context_window (0 resets to the model maximum; otherwise at least 32768 tokens).",
		Parameters: obj(map[string]any{
			"provider":       map[string]any{"type": "string", "description": "Provider name (required together with model when switching)"},
			"model":          map[string]any{"type": "string", "description": "Model name (required together with provider when switching)"},
			"effort":         map[string]any{"type": "string", "description": "Thinking intensity: none, minimal, low, medium, high, xhigh, max, ultra"},
			"context_window": map[string]any{"type": "integer", "description": "Context-window cap in tokens (0 resets to the model maximum; otherwise at least 32768). Omit to leave unchanged."},
		}),
	}, func(evt event.Event) {
		w.handleSetLLMProvider(evt)
	})

	w.Register(baseworker.Extension{
		Event:       TypeProviderList,
		Response:    baseworker.ObjectSchema(map[string]any{"providers": baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "default": map[string]any{"type": "string"}, "models": baseworker.ArraySchema(map[string]any{"type": "string"}), "model_details": baseworker.ArraySchema(baseworker.ObjectSchema(modelDetailProps))})), "current": baseworker.ObjectSchema(selectionProps)}),
		Description: "List available providers, their models (with capability detail) and the current provider/model/thinking effort/context window.",
	}, func(evt event.Event) {
		w.handleStatusQuery(evt)
	})

	w.Register(baseworker.Extension{
		Event:       TypeProviderCurrent,
		Response:    baseworker.ObjectSchema(selectionProps),
		Description: "Current provider/model, thinking effort and context window.",
	}, func(evt event.Event) {
		w.handleStatusQuery(evt)
	})

	// Self-description (worker.readme + worker.readme.update): every reason-family
	// worker can be asked what it is for and can revise that answer.
	w.registerReadme()

	// Context accounting (context.status): how full the window is and what it is
	// made of. Read-only, and part of the persisted state (see contextstatus.go).
	w.registerContextStatus()

	// Activity facts (worker.activity.status): what the worker is doing right
	// now, for observers (see activity.go). Read-only.
	w.registerWorkerActivity()
}

// setActiveProvider switches this worker's active LLM provider. It must be
// called with w.mu held. The binding validates the selection against the global
// catalog; no client is built here — every request builds one from the current
// metadata and credentials.
func (w *BaseReasonWorker) setActiveProvider(name, model string) error {
	if w.providers == nil {
		return errors.New("no provider binding configured on this worker")
	}
	if err := w.providers.Use(name, model); err != nil {
		return err
	}
	w.providerName = name
	w.providerModel = model
	w.resolveContextWindow()
	w.resolveMaxOutput()
	return nil
}

// resolveContextWindow sets w.contextWindow to the effective context-window
// size for the currently selected provider/model, read from that model's reported
// metadata and capped by the worker's selected context_window when set. Called
// at init and on every provider switch.
//
// Effective window = min(model max, worker cap); a worker cap of 0 disables the
// cap and uses the model max. The derivation must run on EVERY switch, not just
// when the field is still zero: the window is model-specific, and a previous
// resolution (say 1024k from the startup model) would otherwise survive a switch
// to a 262k model and keep reporting — and budgeting against — the old size.
//
// Only the exact selected model is consulted. Models on the same provider can
// have very different windows, so borrowing another model's would silently
// apply a wrong budget. If the selected model reports no window, w.contextWindow
// stays 0 and budget handling remains disabled: the window is a property of the
// model, so declaring one is provider.json's job (a per-model context_window),
// and a worker cap can only lower a known model maximum, never invent one.
func (w *BaseReasonWorker) resolveContextWindow() {
	w.contextWindow = 0
	w.modelContextWindow = 0
	if w.providers == nil {
		return
	}
	for _, info := range w.providers.List() {
		if info.Name != w.providerName {
			continue
		}
		model := w.providerModel
		if model == "" {
			model = info.Default
		}
		for _, m := range info.ModelDetails {
			if m.ID == model && m.ContextWindow > 0 {
				w.modelContextWindow = m.ContextWindow
				w.contextWindow = m.ContextWindow
				if w.contextWindowCap > 0 && w.contextWindowCap < w.contextWindow {
					w.contextWindow = w.contextWindowCap
				}
				return
			}
		}
	}
}

// resolveMaxOutput sets w.maxOutput from the selected model's declared output
// cap (0 = unknown, which leaves Context.MaxTokens nil so the adapter applies
// its own default). Like the context window it is re-derived on every switch:
// the cap belongs to the model, and reusing the previous model's number would
// either truncate a capable model or ask a small one for more than it allows.
// Expects w.mu held.
func (w *BaseReasonWorker) resolveMaxOutput() {
	w.maxOutput = 0
	if w.providers == nil {
		return
	}
	for _, info := range w.providers.List() {
		if info.Name != w.providerName {
			continue
		}
		model := w.providerModel
		if model == "" {
			model = info.Default
		}
		for _, m := range info.ModelDetails {
			if m.ID == model && m.MaxOutput > 0 {
				w.maxOutput = m.MaxOutput
				return
			}
		}
	}
}

// activeModel returns the model this worker's next round goes to: the explicit
// selection, or the provider's declared default when none is set. Empty means
// unknown (no sources and no configured model), which callers omit rather than
// guess. Expects w.mu held.
func (w *BaseReasonWorker) activeModel() string {
	if w.providers == nil {
		return w.providerModel
	}
	for _, info := range w.providers.List() {
		if info.Name != w.providerName {
			continue
		}
		if w.providerModel != "" {
			return w.providerModel
		}
		return info.Default
	}
	return w.providerModel
}

// handleSetLLMProvider applies a provider.switch request. It unifies three
// independent changes under one event:
//
//   - provider+model switch: both required together (an empty model is rejected
//     rather than silently defaulting to the provider's default); takes effect
//     from the next reasoning round.
//   - thinking effort: a canonical llm.ReasoningEffort; changing it alone does
//     not touch the provider.
//   - context_window: a worker cap (0 clears it back to the model maximum);
//     changing it alone does not touch the provider, and switching models keeps
//     the cap and recomputes the effective min(model max, cap).
//
// At least one of the three must be present. A successful change is durable —
// provider/model and context_window go through the declaration patch, effort
// through the state snapshot — and answers with request.completed; a rejected
// change changes nothing and replies request.failed.
func (w *BaseReasonWorker) handleSetLLMProvider(evt event.Event) {
	providerArg, _ := evt.Payload["provider"].(string)
	modelArg, _ := evt.Payload["model"].(string)
	effortArg, hasEffort := evt.Payload["effort"].(string)
	rawContextWindow, hasContextWindow := evt.Payload["context_window"]

	switchingProvider := providerArg != "" || modelArg != ""
	if !switchingProvider && !hasEffort && !hasContextWindow {
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			"provider.switch needs provider+model, effort, or context_window", evt.TraceID)
		return
	}
	if switchingProvider && (providerArg == "" || modelArg == "") {
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			"provider and model are required together", evt.TraceID)
		return
	}

	var newEffort *llm.ReasoningEffort
	if hasEffort {
		e, ok := llm.ParseReasoningEffort(effortArg)
		if !ok {
			w.ReplyFailed(evt.WorkerId, evt.RequestId,
				fmt.Sprintf("unknown reasoning effort %q (want none|minimal|low|medium|high|xhigh|max|ultra)", effortArg), evt.TraceID)
			return
		}
		newEffort = &e
	}

	newContextWindow := 0
	if hasContextWindow {
		v, err := parseContextWindowValue(rawContextWindow)
		if err == nil {
			err = validateContextWindow(v)
		}
		if err != nil {
			w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
			return
		}
		newContextWindow = v
	}

	oldName, oldModel := "", ""
	if w.providers != nil {
		oldName, oldModel = w.providers.Current()
	}
	oldCap := w.contextWindowCap
	oldEffort := w.reasoningEffort

	var providerChanged bool
	if switchingProvider {
		if err := w.setActiveProvider(providerArg, modelArg); err != nil {
			log.Printf("[reason %s] set provider=%s model=%s err=%v", w.ID(), providerArg, modelArg, err)
			w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
			return
		}
		providerChanged = true
	}
	if hasContextWindow {
		w.contextWindowCap = newContextWindow
		w.resolveContextWindow()
	}
	if hasEffort {
		w.reasoningEffort = newEffort
	}

	// The provider/model/context cap are configuration: write them to the
	// declaration. A failed write reverts the in-memory change so the worker
	// and its declaration never disagree.
	patch := map[string]any{}
	if switchingProvider {
		effName, effModel := w.providers.Current()
		patch["provider"] = effName
		patch["model"] = effModel
	}
	if hasContextWindow {
		if newContextWindow == 0 {
			patch["context_window"] = nil // delete the key: model maximum
		} else {
			patch["context_window"] = newContextWindow
		}
	}
	if len(patch) > 0 {
		err := w.PatchConfig(patch)
		if err != nil && !errors.Is(err, baseworker.ErrConfigUnavailable) {
			w.contextWindowCap = oldCap
			w.reasoningEffort = oldEffort
			if switchingProvider {
				_ = w.setActiveProvider(oldName, oldModel)
			} else {
				w.resolveContextWindow()
			}
			w.ReplyFailed(evt.WorkerId, evt.RequestId, "persist provider selection: "+err.Error(), evt.TraceID)
			return
		}
	}

	log.Printf("[reason %s] provider.switch provider=%s model=%s effort=%v context_window=%d cap=%d",
		w.ID(), w.providerName, w.providerModel, w.reasoningEffortValue(), w.contextWindow, w.contextWindowCap)

	// A provider switch starts on a fresh provider, whose prompt cache is cold
	// anyway: the cheapest moment to settle the program ledger. An effort-only
	// or context-window-only change leaves the prompt prefix intact, so it needs
	// no ledger work.
	if providerChanged {
		w.applyProgramsLocked()
	}
	// Provider/model/context cap went to the declaration above; the thinking
	// effort still rides the state snapshot, so only that half signals a
	// checkpoint.
	if hasEffort {
		w.NotifyDurableChange()
	}

	w.ReplyCompleted(evt.WorkerId, evt.RequestId, w.selectionSummary(providerChanged, hasEffort, hasContextWindow), evt.TraceID)
}

// parseContextWindowValue converts a provider.switch context_window payload to
// an integer. Event payloads decoded from JSON arrive as float64; direct tests
// may pass int/int64.
func parseContextWindowValue(raw any) (int, error) {
	switch v := raw.(type) {
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, errors.New("context_window must be an integer")
		}
		return int(v), nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, errors.New("context_window must be an integer")
		}
		return int(n), nil
	default:
		return 0, errors.New("context_window must be a number")
	}
}

// validateContextWindow enforces the worker-side cap guardrail: 0 clears the
// cap, and a positive cap must be at least MinContextWindow so a round still
// has room for the system prompt, tools, tail and a usable output reserve.
func validateContextWindow(v int) error {
	if v < 0 || (v > 0 && v < MinContextWindow) {
		return fmt.Errorf("context_window must be 0 or at least %d (got %d)", MinContextWindow, v)
	}
	return nil
}

// reasoningEffortValue returns the desired effort as a string, or "" when unset.
func (w *BaseReasonWorker) reasoningEffortValue() string {
	if w.reasoningEffort == nil {
		return ""
	}
	return string(*w.reasoningEffort)
}

// selectionSummary builds the human-readable confirmation for a switch.
func (w *BaseReasonWorker) selectionSummary(providerChanged, effortChanged, contextChanged bool) string {
	var parts []string
	if providerChanged {
		parts = append(parts, fmt.Sprintf("provider %s model %s", w.providerName, w.providerModel))
	}
	if effortChanged {
		parts = append(parts, fmt.Sprintf("thinking effort %s", w.reasoningEffortValue()))
	}
	if contextChanged {
		if w.contextWindowCap == 0 {
			parts = append(parts, fmt.Sprintf("context window %d (model maximum)", w.contextWindow))
		} else {
			parts = append(parts, fmt.Sprintf("context window %d", w.contextWindow))
		}
	}
	if len(parts) == 0 {
		return "nothing changed"
	}
	return "switched to " + strings.Join(parts, "; ")
}

// handleStatusQuery serves a provider.list / provider.current request: the
// former returns the configured providers (and their models) plus the current
// choice, the latter just the current choice. Both reply with
// request.completed whose "result" carries the snapshot as JSON — the same
// {"result"} / {"error"} shape every tool reply on the bus uses.
func (w *BaseReasonWorker) handleStatusQuery(evt event.Event) {
	var snapshot any
	switch evt.Type {
	case TypeProviderList:
		snapshot = map[string]any{
			"providers": w.availableProviders(),
			"current":   w.currentSnapshot(),
		}
	case TypeProviderCurrent:
		snapshot = w.currentSnapshot()
	default:
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			fmt.Sprintf("unknown provider query event: %q", evt.Type), evt.TraceID)
		return
	}
	// Read-only query: its result is transient, not durable history.
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, snapshot, evt.TraceID)
	log.Printf("[reason %s] provider query %s", w.ID(), evt.Type)
}

// currentSnapshot is the detailed description of the current selection: the
// provider/model, the desired thinking effort, and (when the model is known)
// its full capability record. This is the shape provider.current and the
// "current" half of provider.list return, so the UI can render the effort
// control and any capability hints from one object.
func (w *BaseReasonWorker) currentSnapshot() map[string]any {
	m := map[string]any{
		"provider":             w.providerName,
		"model":                w.providerModel,
		"context_window":       w.contextWindow,
		"context_window_cap":   w.contextWindowCap,
		"model_context_window": w.modelContextWindow,
	}
	if w.reasoningEffort != nil {
		m["effort"] = string(*w.reasoningEffort)
	}
	if info, ok := w.activeModelInfo(); ok {
		m["model_detail"] = info
	}
	return m
}

// activeModelInfo returns the capability record of the currently selected
// provider/model, mirroring resolveContextWindow's exact-model lookup. ok is
// false when no provider sources are configured or the selected model is not
// listed (then capabilities are simply unknown).
func (w *BaseReasonWorker) activeModelInfo() (llm.ModelInfo, bool) {
	if w.providers == nil {
		return llm.ModelInfo{}, false
	}
	for _, info := range w.providers.List() {
		if info.Name != w.providerName {
			continue
		}
		model := w.providerModel
		if model == "" {
			model = info.Default
		}
		for _, m := range info.ModelDetails {
			if m.ID == model {
				return m, true
			}
		}
	}
	return llm.ModelInfo{}, false
}

// effectiveReasoningEffort is the effort actually put on the next request:
// nil only when the worker has no preference or the model is EXPLICITLY declared
// as not supporting reasoning (ModelInfo.Reasoning false). Undeclared / unknown
// models are treated as supporting, preserving the pre-existing behavior of
// always sending an effort.
//
// The desired effort is reconciled with the model's declared support subset
// (ClampReasoningEffort), so a stored preference never sends an impossible value
// and is not lost across a switch.
//
// It does a single capability lookup, because Binding.List may hit a
// provider's model-list API when models are discovered rather than declared.
func (w *BaseReasonWorker) effectiveReasoningEffort() *llm.ReasoningEffort {
	if w.reasoningEffort == nil {
		return nil
	}
	if info, ok := w.activeModelInfo(); ok {
		if !info.Reasoning {
			return nil
		}
		e := llm.ClampReasoningEffort(*w.reasoningEffort, info.ReasoningEfforts)
		return &e
	}
	// No capability record (e.g. embedded single provider): default to sending.
	e := *w.reasoningEffort
	return &e
}

// availableProviders returns the configured LLM providers and their models
// (nil when no binding — a single fixed provider). Served via the
// provider.list / provider.current snapshots.
func (w *BaseReasonWorker) availableProviders() []llm.ProviderInfo {
	if w.providers != nil {
		return w.providers.List()
	}
	return nil
}
