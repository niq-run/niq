// Provider management: the selectable LLM providers a reason worker can
// switch between, exposed to the bus through the extension mechanism.
//
// Two halves meet here:
//   - the sources model (ProviderSources / ProviderInfo) and the selection
//     logic (setActiveProvider / resolveContextWindow), and
//   - the extensions that make providers controllable over the bus:
//     provider.switch / provider.list / provider.current (each its own event
//     type).
//
// The generic tools (send_message / request) and the context meta op
// (compress) are NOT here — they belong to the default reason worker
// implementation (pkg/worker/reason).
package reason

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// ProviderInfo describes one selectable provider a reason worker can switch to
// at runtime: its name, the default model, and the full model list. Models is
// the list of model IDs (for display); ModelDetails carries the same models
// with metadata such as ContextWindow when known.
// The json tags are the wire format: these travel in the provider.list snapshot
// and are read by the WebUI, so they use the same snake_case naming as
// llm.ModelInfo rather than Go field names.
type ProviderInfo struct {
	Name         string          `json:"name"`
	Default      string          `json:"default"`
	Models       []string        `json:"models"`
	ModelDetails []llm.ModelInfo `json:"model_details,omitempty"`
}

// ProviderSources is the runtime selection point for a reason worker's LLM
// provider. A worker can be given many providers (instead of a single baked-in
// one) and switch the active provider/model later via provider.switch without
// depending on any concrete provider or config package.
type ProviderSources interface {
	// Default returns the initially active provider. It may be nil when no
	// provider is configured.
	Default() llm.LLMProvider

	// Build constructs a provider bound to name and an explicit model. An
	// empty model selects the provider's default model. An unknown provider
	// name or an invalid model is an error.
	Build(name, model string) (llm.LLMProvider, error)

	// List enumerates the available providers and their models.
	List() []ProviderInfo
}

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

	w.Register(baseworker.Extension{
		Event:       TypeProviderSwitch,
		Response:    baseworker.StringSchema("confirmation naming the provider/model and/or thinking effort now in effect"),
		Description: "Switch the active LLM provider/model and/or set the thinking intensity. Pass provider+model to switch models, effort (minimal|low|medium|high) to change thinking depth, or both.",
		Parameters: obj(map[string]any{
			"provider": map[string]any{"type": "string", "description": "Provider name (required together with model when switching)"},
			"model":    map[string]any{"type": "string", "description": "Model name (required together with provider when switching)"},
			"effort":   map[string]any{"type": "string", "description": "Thinking intensity: minimal, low, medium, high"},
		}),
	}, func(evt event.Event) {
		w.handleSetLLMProvider(evt)
	})

	w.Register(baseworker.Extension{
		Event:       TypeProviderList,
		Response:    baseworker.ObjectSchema(map[string]any{"providers": baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "default": map[string]any{"type": "string"}, "models": baseworker.ArraySchema(map[string]any{"type": "string"}), "model_details": baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"id": map[string]any{"type": "string"}, "reasoning": map[string]any{"type": "boolean"}, "reasoning_efforts": baseworker.ArraySchema(map[string]any{"type": "string"}), "input_types": baseworker.ArraySchema(map[string]any{"type": "string"})}))})), "current": baseworker.ObjectSchema(map[string]any{"provider": map[string]any{"type": "string"}, "model": map[string]any{"type": "string"}, "effort": map[string]any{"type": "string"}, "model_detail": baseworker.ObjectSchema(map[string]any{"id": map[string]any{"type": "string"}, "reasoning": map[string]any{"type": "boolean"}, "reasoning_efforts": baseworker.ArraySchema(map[string]any{"type": "string"}), "input_types": baseworker.ArraySchema(map[string]any{"type": "string"})})})}),
		Description: "List available providers, their models (with capability detail) and the current provider/model/thinking effort.",
	}, func(evt event.Event) {
		w.handleStatusQuery(evt)
	})

	w.Register(baseworker.Extension{
		Event:       TypeProviderCurrent,
		Response:    baseworker.ObjectSchema(map[string]any{"provider": map[string]any{"type": "string"}, "model": map[string]any{"type": "string"}, "effort": map[string]any{"type": "string"}, "model_detail": baseworker.ObjectSchema(map[string]any{"id": map[string]any{"type": "string"}, "reasoning": map[string]any{"type": "boolean"}, "reasoning_efforts": baseworker.ArraySchema(map[string]any{"type": "string"}), "input_types": baseworker.ArraySchema(map[string]any{"type": "string"})})}),
		Description: "Current provider/model and thinking effort.",
	}, func(evt event.Event) {
		w.handleStatusQuery(evt)
	})

	// Self-description (worker.readme + worker.readme.update): every reason-family
	// worker can be asked what it is for and can revise that answer.
	w.registerReadme()

	// Context accounting (context.status): how full the window is and what it is
	// made of. Read-only, and part of the persisted state (see contextstatus.go).
	w.registerContextStatus()
}

// setActiveProvider switches this worker's active LLM provider. It must be
// called with w.mu held. The provider is built from the configured sources.
// The default LLM-summary compactor reads the active provider lazily (via
// LLMProvider on every call), so no rebinding is needed here when the provider
// is switched.
func (w *BaseReasonWorker) setActiveProvider(name, model string) error {
	if w.providerSources == nil {
		return errors.New("no provider sources configured on this worker")
	}
	prov, err := w.providerSources.Build(name, model)
	if err != nil {
		return err
	}
	w.llmProvider = prov
	w.providerName = name
	w.providerModel = model
	w.resolveContextWindow()
	w.resolveMaxOutput()
	return nil
}

// resolveContextWindow sets w.contextWindow to the effective context-window size
// for the currently selected provider/model, read from that model's reported
// metadata. Called at init and on every provider switch.
//
// The derivation must run on EVERY switch, not just when the field is still
// zero: the window is model-specific, and a previous resolution (say 1024k from
// the startup model) would otherwise survive a switch to a 262k model and keep
// reporting — and budgeting against — the old size.
//
// Only the exact selected model is consulted. Models on the same provider can
// have very different windows, so borrowing another model's would silently
// apply a wrong budget. If the selected model reports no window, w.contextWindow
// stays 0 and budget handling remains disabled: the window is a property of the
// model, so declaring one is provider.json's job (a per-model context_window),
// not something a worker overrides.
func (w *BaseReasonWorker) resolveContextWindow() {
	w.contextWindow = 0
	if w.providerSources == nil {
		return
	}
	for _, info := range w.providerSources.List() {
		if info.Name != w.providerName {
			continue
		}
		model := w.providerModel
		if model == "" {
			model = info.Default
		}
		for _, m := range info.ModelDetails {
			if m.ID == model && m.ContextWindow > 0 {
				w.contextWindow = m.ContextWindow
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
	if w.providerSources == nil {
		return
	}
	for _, info := range w.providerSources.List() {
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
	if w.providerSources == nil {
		return w.providerModel
	}
	for _, info := range w.providerSources.List() {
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

// handleSetLLMProvider applies a provider.switch request. It unifies two
// independent changes under one event:
//
//   - provider+model switch: both required together (an empty model is rejected
//     rather than silently defaulting to the provider's default); takes effect
//     from the next reasoning round.
//   - thinking effort: a canonical llm.ReasoningEffort; changing it alone does
//     not touch the provider.
//
// At least one of the two must be present. A successful change is durable — the
// worker notifies its persistence callback — and answers with
// request.completed; a rejected change changes nothing and replies
// request.failed.
func (w *BaseReasonWorker) handleSetLLMProvider(evt event.Event) {
	providerArg, _ := evt.Payload["provider"].(string)
	modelArg, _ := evt.Payload["model"].(string)
	effortArg, hasEffort := evt.Payload["effort"].(string)

	switchingProvider := providerArg != "" || modelArg != ""
	if !switchingProvider && !hasEffort {
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			"provider.switch needs provider+model or effort", evt.TraceID)
		return
	}

	var providerChanged bool
	if switchingProvider {
		if providerArg == "" || modelArg == "" {
			w.ReplyFailed(evt.WorkerId, evt.RequestId,
				"provider and model are required together", evt.TraceID)
			return
		}
		if err := w.setActiveProvider(providerArg, modelArg); err != nil {
			log.Printf("[reason %s] set provider=%s model=%s err=%v", w.ID(), providerArg, modelArg, err)
			w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
			return
		}
		providerChanged = true
	}

	if hasEffort {
		e, ok := llm.ParseReasoningEffort(effortArg)
		if !ok {
			w.ReplyFailed(evt.WorkerId, evt.RequestId,
				fmt.Sprintf("unknown reasoning effort %q (want minimal|low|medium|high)", effortArg), evt.TraceID)
			return
		}
		w.reasoningEffort = &e
	}

	log.Printf("[reason %s] provider.switch provider=%s model=%s effort=%v",
		w.ID(), w.providerName, w.providerModel, w.reasoningEffortValue())

	// A provider switch starts on a fresh provider, whose prompt cache is cold
	// anyway: the cheapest moment to settle the program ledger. An effort-only
	// change leaves the prompt prefix intact, so it needs no ledger work.
	if providerChanged {
		w.applyProgramsLocked()
	}
	// Both kinds of change are durable state (the selection / the effort ride in
	// the snapshot).
	w.NotifyDurableChange()

	w.ReplyCompleted(evt.WorkerId, evt.RequestId, w.selectionSummary(providerChanged, hasEffort), evt.TraceID)
}

// reasoningEffortValue returns the desired effort as a string, or "" when unset.
func (w *BaseReasonWorker) reasoningEffortValue() string {
	if w.reasoningEffort == nil {
		return ""
	}
	return string(*w.reasoningEffort)
}

// selectionSummary builds the human-readable confirmation for a switch.
func (w *BaseReasonWorker) selectionSummary(providerChanged, effortChanged bool) string {
	var parts []string
	if providerChanged {
		parts = append(parts, fmt.Sprintf("provider %s model %s", w.providerName, w.providerModel))
	}
	if effortChanged {
		parts = append(parts, fmt.Sprintf("thinking effort %s", w.reasoningEffortValue()))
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
		"provider": w.providerName,
		"model":    w.providerModel,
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
	if w.providerSources == nil {
		return llm.ModelInfo{}, false
	}
	for _, info := range w.providerSources.List() {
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
// It does a single capability lookup, because ProviderSources.List may hit a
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
// (nil when no ProviderSources — a single fixed provider). Served via the
// provider.list / provider.current snapshots.
func (w *BaseReasonWorker) availableProviders() []ProviderInfo {
	if w.providerSources != nil {
		return w.providerSources.List()
	}
	return nil
}
