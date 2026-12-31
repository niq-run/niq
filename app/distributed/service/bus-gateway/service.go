// Package busgateway adapts third-party workers over SSE/WS to the bus.
package busgateway

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/niq-run/niq/app/distributed/pkg/client"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
)

// Publisher is the write side of the bus. The skeleton uses the event-router
// client; a direct LiteTopic adapter can replace it.
type Publisher interface {
	Publish(ctx context.Context, req contract.PublishRequest) (contract.PublishResponse, error)
}

type service struct {
	publisher Publisher
}

// Run starts the bus-gateway service.
func Run(ctx context.Context, cfg config.Config) error {
	s := &service{publisher: client.NewEventRouter(cfg.EventRouterAddr)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /bus/publish", s.handlePublish)
	log.Printf("[bus-gateway] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handlePublish(w http.ResponseWriter, r *http.Request) {
	var req contract.PublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// TODO: authenticate the external worker, then bridge SSE/WS both ways.
	resp, err := s.publisher.Publish(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
