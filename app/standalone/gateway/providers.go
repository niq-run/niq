package gateway

// Provider config management: the control plane serves ~/.niq/common/providers/
// provider.json (the same common layer as templates) so the WebUI can view and
// edit it. The whole config is one resource — GET returns it, PUT replaces it.

import (
	"encoding/json"
	"io"
	stdhttp "net/http"
	"os"

	"github.com/niq-run/niq/app/standalone/provider"
	"github.com/niq-run/niq/app/standalone/store"
)

// handleGetProviders returns the provider config verbatim (including api_key
// values — it is the user's own file on their own machine, and ${VAR}
// references only make sense if the raw text is preserved). When no config
// exists yet, it answers with the built-in skeleton (see provider.Example)
// instead of an empty list, so the providers panel opens on an editable
// deepseek template rather than a blank page. Nothing is written: the file
// appears only when the user saves.
func (c *Gateway) handleGetProviders(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if _, err := os.Stat(store.ProviderConfigPath()); os.IsNotExist(err) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(provider.Example())
		return
	}
	cfg, err := store.LoadProvider()
	if err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(cfg)
}

// handleUpdateProviders replaces the provider config with the request body.
// Validation is structural: every entry needs a name, and names must be
// unique — the config's entries are referenced by name (the active field and
// runtime provider switches).
func (c *Gateway) handleUpdateProviders(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		stdhttp.Error(w, err.Error(), 400)
		return
	}
	var cfg provider.Config
	if err := json.Unmarshal(body, &cfg); err != nil {
		stdhttp.Error(w, "bad provider config: "+err.Error(), 400)
		return
	}
	seen := map[string]bool{}
	for _, p := range cfg.Providers {
		if p.Name == "" {
			stdhttp.Error(w, "provider entry missing name", 400)
			return
		}
		if seen[p.Name] {
			stdhttp.Error(w, "duplicate provider name: "+p.Name, 400)
			return
		}
		seen[p.Name] = true
		// A reference must point at something usable: a missing vault entry or
		// unreadable file is a config error, not a surprise at request time.
		if err := c.vault.Check(p.APIKey); err != nil {
			stdhttp.Error(w, "provider "+p.Name+": api_key: "+err.Error(), 400)
			return
		}
		for k, v := range p.Headers {
			if err := c.vault.Check(v); err != nil {
				stdhttp.Error(w, "provider "+p.Name+": header "+k+": "+err.Error(), 400)
				return
			}
		}
	}
	if err := store.SaveProvider(&cfg); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(stdhttp.StatusNoContent)
}
