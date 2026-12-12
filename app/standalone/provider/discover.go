package provider

// Live model discovery for the providers panel. The same call the reason worker
// makes lazily (when a provider has no configured model list), exposed so the
// UI can fetch it on demand and write the result back to provider.json.

import (
	"context"
	"sort"
	"time"
)

// ModelDiscoveryTimeout bounds one discovery request. A model list is a small
// answer; a provider that cannot produce it in a few seconds is better reported
// as unreachable than left spinning in the UI.
const ModelDiscoveryTimeout = 15 * time.Second

// DiscoveredModel is one model as the UI needs it: the name to store plus the
// window when the provider reports one (0 = unknown, so the worker's own
// fallback applies).
type DiscoveredModel struct {
	Name          string `json:"name"`
	ContextWindow int    `json:"context_window,omitempty"`
	MaxOutput     int    `json:"max_output,omitempty"`
}

// DiscoverModels asks the provider for its model list using the entry's own
// credentials. It does not read or write the config; callers decide whether to
// persist the result.
func DiscoverModels(p Entry, resolve func(string) string) ([]DiscoveredModel, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ModelDiscoveryTimeout)
	defer cancel()
	models, err := BuildWithRefs(p, resolve).ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DiscoveredModel, 0, len(models))
	seen := map[string]bool{}
	for _, m := range models {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		// A list endpoint usually carries ids only; fill the window from the
		// known-model table so the saved list is usable without hand editing.
		window := m.ContextWindow
		if window == 0 {
			window = modelWindowFor(m.ID)
		}
		out = append(out, DiscoveredModel{Name: m.ID, ContextWindow: window, MaxOutput: m.MaxOutput})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
