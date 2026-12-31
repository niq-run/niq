// Package workerruntime hosts workers from any scope inside one process. The
// activation path is mailbox-backed: each hosted worker gets an activation-
// local mailbox and delivery pump from pkg/runtimehost.
package workerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/client"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	"github.com/niq-run/niq/app/distributed/pkg/provider"
	"github.com/niq-run/niq/app/distributed/pkg/runtimehost"
	"github.com/niq-run/niq/app/distributed/pkg/store"
	"github.com/niq-run/niq/app/distributed/pkg/worker"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type service struct {
	hosted    store.RuntimeStore
	workers   worker.Factory
	mu        sync.Mutex
	instances map[string]worker.Instance
	runtime   *runtimehost.Controller
}

// Run starts the worker-runtime service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	dir := client.NewDirectory(cfg.WorkerDirectoryAddr)
	rt := runtimehost.New(runtimehost.Config{
		RuntimeID: cfg.RuntimeID,
		Endpoint:  cfg.RuntimeEndpoint,
		Directory: dir,
		TTL:       3 * cfg.HeartbeatInterval,
	})
	if err := rt.RegisterRuntime(ctx); err != nil {
		log.Printf("[worker-runtime] register runtime %s: %v", rt.RuntimeID(), err)
	}
	go heartbeat(ctx, dir, rt.RuntimeID(), cfg.HeartbeatInterval)
	defer rt.Shutdown()

	s := &service{
		hosted:    p.Hosted(),
		workers:   p.Workers(),
		instances: make(map[string]worker.Instance),
		runtime:   rt,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /activate", s.handleActivate)
	mux.HandleFunc("POST /deactivate", s.handleDeactivate)
	mux.HandleFunc("GET /activations", s.handleActivations)
	mux.HandleFunc("POST /deliver", s.handleDeliver)
	// Legacy skeleton endpoints retained for compatibility.
	mux.HandleFunc("POST /start", s.handleStart)
	mux.HandleFunc("GET /workers", s.handleWorkers)
	log.Printf("[worker-runtime] listening on %s (runtime=%s endpoint=%s)", cfg.Addr, rt.RuntimeID(), cfg.RuntimeEndpoint)
	err = httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
	s.stopAll()
	return err
}

func heartbeat(ctx context.Context, dir *client.Directory, runtimeID string, every time.Duration) {
	if every <= 0 {
		every = 5 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := dir.HeartbeatRuntime(ctx, runtimeID, 0); err != nil {
				log.Printf("[worker-runtime] heartbeat %s: %v", runtimeID, err)
			}
		}
	}
}

func (s *service) handleActivate(w http.ResponseWriter, r *http.Request) {
	var req runtimehost.ActivateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.WorkerID == "" {
		http.Error(w, "worker_id is required", http.StatusBadRequest)
		return
	}
	if s.runtime == nil {
		http.Error(w, "runtime host is not configured", http.StatusServiceUnavailable)
		return
	}
	info, err := s.runtime.Activate(r.Context(), req.WorkerID, req.Spec, req.Epoch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, info)
}

func (s *service) handleDeactivate(w http.ResponseWriter, r *http.Request) {
	var req runtimehost.DeactivateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.WorkerID == "" {
		http.Error(w, "worker_id is required", http.StatusBadRequest)
		return
	}
	if s.runtime == nil {
		http.Error(w, "runtime host is not configured", http.StatusServiceUnavailable)
		return
	}
	if err := s.runtime.Deactivate(r.Context(), req.WorkerID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleActivations(w http.ResponseWriter, _ *http.Request) {
	var out []coreworker.Activation
	if s.runtime != nil {
		out = s.runtime.List()
	}
	if out == nil {
		out = []coreworker.Activation{}
	}
	writeJSON(w, struct {
		Activations []coreworker.Activation `json:"activations"`
	}{out})
}

func (s *service) handleDeliver(w http.ResponseWriter, r *http.Request) {
	var req runtimehost.DeliverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.runtime == nil {
		http.Error(w, "runtime host is not configured", http.StatusServiceUnavailable)
		return
	}
	if err := s.runtime.Deliver(r.Context(), req.WorkerID, req.Event); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, runtimehost.ErrNotActive) {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
