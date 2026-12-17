// Provider catalog wiring: the startup gate, the model list helpers, and the
// Manager/Binding pair a reason worker reads its provider metadata from.
package provider

import (
	"context"
	"fmt"
	"log"
	"time"

	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/worker"
)

// EnsureLLMConfigured gates project startup on an LLM provider being configured
// when the declared worker set includes a reason worker. It returns an
// actionable error naming the config file, so the project exits before any
// worker starts. Seeding the example file is the caller's job (store owns IO).
func EnsureLLMConfigured(cfg *Config, cfgs []worker.WorkerConfig, path string) error {
	needsLLM := false
	for _, cfg := range cfgs {
		// Reason-family workers (reason / coding) both need an LLM.
		if cfg.Type == "reason" || cfg.Type == "coding" {
			needsLLM = true
			break
		}
	}
	if !needsLLM {
		return nil
	}
	if Configured(cfg) {
		return nil
	}
	return fmt.Errorf("no LLM provider configured: edit %s and re-run", path)
}

// listModelsTimeout bounds a single provider's live model-list call. Several
// providers are queried in sequence, so the whole provider.list round is
// roughly this times the number of configured providers.
const listModelsTimeout = 3 * time.Second

// modelsFor returns the model set for a provider as []llm.ModelInfo. A
// non-empty configured model list is authoritative: the user explicitly pinned
// the offered models (some providers report unwieldy lists), so the provider's
// API is not queried at all. Only when no models are configured does it fall
// back to a live API query. Per-model metadata (context window, max output,
// input modalities) comes from the model spec or, failing that, the provider
// level defaults.
func modelsFor(p Entry, resolve func(string) string) []llm.ModelInfo {
	// Configured list wins over discovery: serve it as-is, no API call.
	if len(p.Models) > 0 {
		details := make([]llm.ModelInfo, 0, len(p.Models))
		for _, ms := range p.Models {
			details = append(details, llm.ModelInfo{
				ID:               ms.Name,
				Name:             ms.Name,
				Provider:         p.Type,
				ContextWindow:    firstPositive(ms.ContextWindow, p.ContextWindow),
				MaxOutput:        firstPositive(ms.MaxOutput, p.MaxOutput),
				InputTypes:       firstNonEmpty(ms.InputTypes, p.InputTypes),
				Reasoning:        resolveReasoning(ms.Reasoning, p.Reasoning),
				ReasoningEfforts: normalizeEfforts(firstNonEmpty(ms.ReasoningEfforts, p.ReasoningEfforts)),
			})
		}
		return details
	}

	// No models configured: discover them from the provider's API. Bound the
	// live model-list call: this runs on the reason worker's event
	// loop while it holds its lock (worker.query provider.list), and provider
	// clients are built without an HTTP timeout, so an unresponsive endpoint
	// here would stall the whole worker indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), listModelsTimeout)
	defer cancel()
	apiModels, err := BuildWithRefs(p, resolve).ListModels(ctx)
	if err != nil {
		log.Printf("[project] provider %q: model list from API unavailable (%v)", p.Name, err)
		return nil
	}
	details := make([]llm.ModelInfo, 0, len(apiModels))
	for _, m := range apiModels {
		// Prefer the API-reported metadata; fall back to the provider config.
		m.ContextWindow = firstPositive(m.ContextWindow, p.ContextWindow)
		m.MaxOutput = firstPositive(m.MaxOutput, p.MaxOutput)
		m.InputTypes = firstNonEmpty(m.InputTypes, p.InputTypes)
		// A discovered model carries no reasoning metadata; the provider config
		// can still declare it, and undeclared means "supported" (backward
		// compatible with configs that predate the field).
		m.Reasoning = resolveReasoning(nil, p.Reasoning)
		m.ReasoningEfforts = normalizeEfforts(firstNonEmpty(m.ReasoningEfforts, p.ReasoningEfforts))
		m.Provider = p.Type
		details = append(details, m)
	}
	return details
}

// firstPositive returns v when set, else the fallback.
func firstPositive(v, fallback int) int {
	if v > 0 {
		return v
	}
	return fallback
}

// firstNonEmpty returns v when it declares anything, else the fallback.
func firstNonEmpty(v, fallback []string) []string {
	if len(v) > 0 {
		return v
	}
	return fallback
}

// normalizeEfforts canonicalizes a declared effort subset for capability
// reporting: whitespace/case fold, duplicates and unknown values drop. Empty
// stays nil/empty, which the worker and UI read as unrestricted.
func normalizeEfforts(v []string) []string {
	if len(v) == 0 {
		return nil
	}
	return llm.NormalizeReasoningEfforts(v)
}
