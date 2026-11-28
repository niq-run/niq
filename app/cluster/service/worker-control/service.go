// Package workercontrol handles deploy requests and starts workers on a
// specific worker-runtime. It is request-driven and stateless.
package workercontrol

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"

	"github.com/niq-run/niq/app/cluster/pkg/client"
	"github.com/niq-run/niq/app/cluster/pkg/config"
	"github.com/niq-run/niq/app/cluster/pkg/contract"
	"github.com/niq-run/niq/app/cluster/pkg/httpserver"
	"github.com/niq-run/niq/app/cluster/pkg/provider"
	"github.com/niq-run/niq/app/cluster/pkg/store"
)

type service struct {
	manifests   store.ManifestStore
	assignments store.AssignmentStore
	runtimes    []string
	mu          sync.Mutex
	next        int
}

// Run starts the worker-control service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	s := &service{
		manifests:   p.Manifests(),
		assignments: p.Assignments(),
		runtimes:    cfg.WorkerRuntimeAddrs,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /deploy", s.handleDeploy)
	mux.HandleFunc("GET /assignments", s.handleAssignments)
	log.Printf("[worker-control] listening on %s (runtimes=%d)", cfg.Addr, len(s.runtimes))
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var req contract.DeployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m, ok := s.manifests.GetManifest(req.WorkerID)
	if !ok {
		m = req.Manifest
		_ = s.manifests.Save(m)
	}
	runtime := s.pick()
	resp, err := client.NewWorkerRuntime(runtime).Start(r.Context(), contract.StartRequest{
		WorkerID: req.WorkerID,
		Manifest: m,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if !resp.Accepted {
		writeJSON(w, contract.DeployResponse{Accepted: false, Error: resp.Error})
		return
	}
	if err := s.assignments.Set(contract.Assignment{
		WorkerID: req.WorkerID, Runtime: runtime, Generation: m.Generation,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, contract.DeployResponse{Accepted: true, Runtime: runtime})
}

func (s *service) handleAssignments(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, contract.AssignmentsResponse{Assignments: s.assignments.ListAssignments()})
}

func (s *service) pick() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runtimes) == 0 {
		return ""
	}
	addr := s.runtimes[s.next%len(s.runtimes)]
	s.next++
	return addr
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
