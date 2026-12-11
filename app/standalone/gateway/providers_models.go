package gateway

// Live model discovery for the providers panel: POST /api/providers/models.
//
// The body is a provider entry (name, type, base_url, api_key, headers), not a
// config. Credentials may live in the vault, so a reference is resolved here
// exactly as a running worker would resolve it before the entry is used.

import (
	"encoding/json"
	"io"
	stdhttp "net/http"

	"github.com/niq-run/niq/app/standalone/provider"
)

func (c *Gateway) handleDiscoverModels(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		stdhttp.Error(w, err.Error(), 400)
		return
	}
	var entry provider.Entry
	if err := json.Unmarshal(body, &entry); err != nil {
		stdhttp.Error(w, "bad provider entry: "+err.Error(), 400)
		return
	}
	if entry.BaseURL == "" {
		stdhttp.Error(w, "provider entry missing base_url", 400)
		return
	}
	resolve := func(v string) string { return c.resolveRef(v) }
	models, err := provider.DiscoverModels(entry, resolve)
	if err != nil {
		stdhttp.Error(w, err.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"models": models})
}

// resolveRef resolves a configured credential reference exactly as a worker
// would: the vault handles `vault:`, and everything else (env/file/literal) is
// delegated to the vault's own fallback provider.
func (c *Gateway) resolveRef(v string) string {
	if c.vault == nil {
		return v
	}
	return c.vault.Resolve(v)
}
