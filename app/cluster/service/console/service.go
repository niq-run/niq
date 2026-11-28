// Package console manages abstract scopes and manifests.
package console

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/niq-run/niq/app/cluster/pkg/client"
	"github.com/niq-run/niq/app/cluster/pkg/config"
	"github.com/niq-run/niq/app/cluster/pkg/contract"
	"github.com/niq-run/niq/app/cluster/pkg/httpserver"
	"github.com/niq-run/niq/app/cluster/pkg/provider"
	"github.com/niq-run/niq/app/cluster/pkg/store"
)

type service struct {
	manifests store.ManifestStore
	control   *client.WorkerControl
}

// Run starts the console service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	s := &service{
		manifests: p.Manifests(),
		control:   client.NewWorkerControl(cfg.WorkerControlAddr),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /manifests", s.handleManifest)
	mux.HandleFunc("GET /manifests", s.handleList)
	log.Printf("[console] listening on %s (provider=%s)", cfg.Addr, cfg.ProviderKind)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleManifest(w http.ResponseWriter, r *http.Request) {
	var m contract.Manifest
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if m.ID == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	if m.Generation == 0 {
		m.Generation = time.Now().Unix()
	}
	if err := s.manifests.Save(m); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp, err := s.control.Deploy(r.Context(), contract.DeployRequest{WorkerID: m.ID, Manifest: m})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, resp)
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
