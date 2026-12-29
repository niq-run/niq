// Package manifest serves the distributed declaration plane. The skeleton
// stores declarations through the provider's ManifestStore; the full service
// will move this behind Postgres and add generation/optimistic concurrency.
package manifest

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	"github.com/niq-run/niq/app/distributed/pkg/provider"
	"github.com/niq-run/niq/app/distributed/pkg/store"
)

type service struct {
	manifests store.ManifestStore
}

// Run starts the manifest service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()
	s := &service{manifests: p.Manifests()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /manifests", s.handleSave)
	mux.HandleFunc("GET /manifests", s.handleList)
	mux.HandleFunc("GET /manifests/{id}", s.handleGet)
	log.Printf("[manifest] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleSave(w http.ResponseWriter, r *http.Request) {
	var m contract.Manifest
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if m.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	if err := s.manifests.Save(m); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, m)
}

func (s *service) handleGet(w http.ResponseWriter, r *http.Request) {
	m, ok := s.manifests.GetManifest(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, m)
}

func (s *service) handleList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, struct {
		Manifests []contract.Manifest `json:"manifests"`
	}{s.manifests.ListManifests()})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
