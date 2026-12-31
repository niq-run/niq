// Package workerdirectory serves the distributed worker-directory contract:
// owner leases (single activation), runtime membership and endpoint lookup.
package workerdirectory

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/directory"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type service struct {
	dir coreworker.Directory
}

// Run starts the worker-directory service.
func Run(ctx context.Context, cfg config.Config) error {
	s := &service{dir: directory.NewMemory()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /owners/ensure", s.handleEnsureOwner)
	mux.HandleFunc("POST /owners/renew", s.handleRenewOwner)
	mux.HandleFunc("POST /owners/release", s.handleReleaseOwner)
	mux.HandleFunc("GET /owners/{worker_id}", s.handleLookupOwner)
	mux.HandleFunc("POST /runtimes", s.handleRegisterRuntime)
	mux.HandleFunc("POST /runtimes/heartbeat", s.handleHeartbeatRuntime)
	mux.HandleFunc("GET /runtimes", s.handleRuntimes)
	mux.HandleFunc("GET /runtimes/{runtime_id}", s.handleRuntime)
	log.Printf("[worker-directory] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleEnsureOwner(w http.ResponseWriter, r *http.Request) {
	var req directory.EnsureOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	o, err := s.dir.EnsureOwner(r.Context(), req.WorkerID, time.Duration(req.TTLMillis)*time.Millisecond)
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, o)
}

func (s *service) handleRenewOwner(w http.ResponseWriter, r *http.Request) {
	var req directory.RenewOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.dir.RenewOwner(r.Context(), req.WorkerID, req.Epoch, time.Duration(req.TTLMillis)*time.Millisecond); err != nil {
		writeDirectoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleReleaseOwner(w http.ResponseWriter, r *http.Request) {
	var req directory.ReleaseOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.dir.ReleaseOwner(r.Context(), req.WorkerID, req.Epoch); err != nil {
		writeDirectoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleLookupOwner(w http.ResponseWriter, r *http.Request) {
	o, ok, err := s.dir.Lookup(r.Context(), r.PathValue("worker_id"))
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, o)
}

func (s *service) handleRegisterRuntime(w http.ResponseWriter, r *http.Request) {
	var info coreworker.RuntimeInfo
	if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.dir.RegisterRuntime(r.Context(), info); err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, info)
}

func (s *service) handleHeartbeatRuntime(w http.ResponseWriter, r *http.Request) {
	var req directory.HeartbeatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.dir.HeartbeatRuntime(r.Context(), req.RuntimeID, req.Capacity); err != nil {
		writeDirectoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleRuntime(w http.ResponseWriter, r *http.Request) {
	rt, ok, err := s.dir.Runtime(r.Context(), r.PathValue("runtime_id"))
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, rt)
}

func (s *service) handleRuntimes(w http.ResponseWriter, r *http.Request) {
	rts, err := s.dir.Runtimes(r.Context())
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, directory.RuntimesResponse{Runtimes: rts})
}

func writeDirectoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, directory.ErrNoRuntime):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, directory.ErrNoOwner), errors.Is(err, directory.ErrEpochMismatch):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
