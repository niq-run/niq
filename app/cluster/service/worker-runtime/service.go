// Package workerruntime hosts workers from any scope inside one process.
package workerruntime

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/niq-run/niq/app/cluster/pkg/config"
	"github.com/niq-run/niq/app/cluster/pkg/contract"
	"github.com/niq-run/niq/app/cluster/pkg/httpserver"
	"github.com/niq-run/niq/app/cluster/pkg/provider"
	"github.com/niq-run/niq/app/cluster/pkg/store"
	"github.com/niq-run/niq/app/cluster/pkg/worker"
)

type service struct {
	hosted    store.RuntimeStore
	workers   worker.Factory
	mu        sync.Mutex
	instances map[string]worker.Instance
}

// Run starts the worker-runtime service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	s := &service{
		hosted:    p.Hosted(),
		workers:   p.Workers(),
		instances: make(map[string]worker.Instance),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /start", s.handleStart)
	mux.HandleFunc("GET /workers", s.handleWorkers)
	log.Printf("[worker-runtime] listening on %s", cfg.Addr)
	err = httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
	s.stopAll()
	return err
}

func (s *service) handleStart(w http.ResponseWriter, r *http.Request) {
	var req contract.StartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.WorkerID == "" {
		http.Error(w, "worker_id is required", http.StatusBadRequest)
		return
	}
	view := contract.WorkerView{
		WorkerID:   req.WorkerID,
		Type:       req.Manifest.Type,
		Generation: req.Manifest.Generation,
		StartedAt:  time.Now().Unix(),
	}
	if !s.hosted.Start(view) {
		writeJSON(w, contract.StartResponse{Accepted: true})
		return
	}
	inst, err := s.workers.Build(req.Manifest)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := inst.Start(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.instances[req.WorkerID] = inst
	s.mu.Unlock()
	writeJSON(w, contract.StartResponse{Accepted: true})
}

func (s *service) handleWorkers(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, contract.WorkersResponse{Workers: s.hosted.ListWorkers()})
}

func (s *service) stopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, inst := range s.instances {
		_ = inst.Stop()
		delete(s.instances, id)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
