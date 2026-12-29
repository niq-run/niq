// Package console manages abstract scopes and manifests. In the distributed
// skeleton it persists declarations and asks the distributed LifecycleController
// adapter to ensure the worker is active (directory owner + worker-runtime
// activation).
package console

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/client"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	"github.com/niq-run/niq/app/distributed/pkg/lifecycle"
	"github.com/niq-run/niq/app/distributed/pkg/provider"
	"github.com/niq-run/niq/app/distributed/pkg/store"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type service struct {
	manifests store.ManifestStore
	lifecycle coreworker.LifecycleController
}

// Run starts the console service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	s := &service{manifests: p.Manifests()}
	s.lifecycle = lifecycle.New(lifecycle.Config{
		Directory: client.NewDirectory(cfg.WorkerDirectoryAddr),
		Runtimes:  client.NewRuntime(),
		Spec: func(_ context.Context, id string) (coreworker.WorkerSpec, bool, error) {
			m, ok := s.manifests.GetManifest(id)
			if !ok {
				return coreworker.WorkerSpec{}, false, nil
			}
			return coreworker.WorkerSpec{WorkerConfig: coreworker.WorkerConfig{
				ID:     m.ID,
				Type:   m.Type,
				Params: m.Params,
			}}, true, nil
		},
	})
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
	act, err := s.lifecycle.EnsureActive(r.Context(), m.ID, coreworker.WakeReason{
		Kind: coreworker.WakeControl,
		Note: "console deploy",
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, contract.DeployResponse{Accepted: true, Runtime: act.RuntimeID})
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
