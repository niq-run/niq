// Package eventsapi serves scoped event queries over HTTP.
package eventsapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"github.com/niq-run/niq/app/distributed/pkg/client"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
)

// Querier is the read side of the event store. A Postgres-backed querier can
// replace the client later without changing this service.
type Querier interface {
	Events(ctx context.Context, workerID string, limit int) (contract.EventsResponse, error)
}

type service struct {
	querier Querier
}

// Run starts the events-api service.
func Run(ctx context.Context, cfg config.Config) error {
	s := &service{querier: client.NewEventRouter(cfg.EventRouterAddr)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /events", s.handleEvents)
	log.Printf("[events-api] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = n
	}
	// TODO: enforce a single-scope filter; the proxy is only for the skeleton.
	resp, err := s.querier.Events(r.Context(), q.Get("worker_id"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
