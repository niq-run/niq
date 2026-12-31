// Package busidentity serves the distributed bus identity control plane. The
// skeleton ships an in-memory implementation of the public IdentityController
// operations; the full service will persist identities transactionally with
// the runtime projection.
package busidentity

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"sync"

	"github.com/google/uuid"

	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

type service struct {
	mu          sync.Mutex
	identities  map[string]corebus.Identity
	credentials map[string]string
}

func newService() *service {
	return &service{
		identities:  map[string]corebus.Identity{},
		credentials: map[string]string{},
	}
}

// Run starts the bus-identity service.
func Run(ctx context.Context, cfg config.Config) error {
	s := newService()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /identities", s.handleRegister)
	mux.HandleFunc("GET /identities", s.handleList)
	mux.HandleFunc("GET /identities/{id}", s.handleLookup)
	mux.HandleFunc("DELETE /identities/{id}", s.handleUnregister)
	mux.HandleFunc("PUT /identities/{id}/acl", s.handleUpdateACL)
	mux.HandleFunc("POST /identities/{id}/credential", s.handleIssueCredential)
	mux.HandleFunc("DELETE /identities/{id}/credential", s.handleRevokeCredential)
	log.Printf("[bus-identity] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleRegister(w http.ResponseWriter, r *http.Request) {
	var id corebus.Identity
	if err := json.NewDecoder(r.Body).Decode(&id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if id.WorkerID == "" {
		http.Error(w, "worker_id is required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.identities[id.WorkerID]; ok {
		http.Error(w, fmt.Sprintf("identity %s already exists", id.WorkerID), http.StatusConflict)
		return
	}
	s.identities[id.WorkerID] = id
	writeJSON(w, id)
}

func (s *service) handleLookup(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	id, ok := s.identities[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, id)
}

func (s *service) handleList(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.identities))
	for id := range s.identities {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]corebus.Identity, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.identities[id])
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *service) handleUnregister(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	delete(s.identities, id)
	delete(s.credentials, id)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleUpdateACL(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PublishAllow   []event.PublishPattern `json:"publish_allow"`
		SubscribeAllow []event.EventPattern   `json:"subscribe_allow"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	cur, ok := s.identities[id]
	if ok {
		cur.PublishAllow = in.PublishAllow
		cur.SubscribeAllow = in.SubscribeAllow
		s.identities[id] = cur
	}
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, cur)
}

func (s *service) handleIssueCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	_, ok := s.identities[id]
	if ok {
		s.credentials[id] = "skeleton." + uuid.NewString()
	}
	tok := s.credentials[id]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, struct {
		Credential string `json:"credential"`
	}{tok})
}

func (s *service) handleRevokeCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	_, ok := s.identities[id]
	if ok {
		delete(s.credentials, id)
	}
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
