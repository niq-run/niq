// Package agent hosts agent-facing services; webui/HIW is one form.
package agent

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

// Publisher is the write side of the bus used by the agent.
type Publisher interface {
	Publish(ctx context.Context, req contract.PublishRequest) (contract.PublishResponse, error)
}

type service struct {
	publisher Publisher
}

type inputBody struct {
	Text    string   `json:"text"`
	Targets []string `json:"targets"`
}

// Run starts the agent service.
func Run(ctx context.Context, cfg config.Config) error {
	s := &service{publisher: client.NewEventRouter(cfg.EventRouterAddr)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /input", s.handleInput)
	log.Printf("[agent] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handleInput(w http.ResponseWriter, r *http.Request) {
	var body inputBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Targets) == 0 {
		http.Error(w, "targets are required", http.StatusBadRequest)
		return
	}
	// TODO: derive worker_id from the authenticated HIW identity.
	resp, err := s.publisher.Publish(r.Context(), contract.PublishRequest{
		WorkerID: "hiw",
		Type:     "worker.input",
		Payload:  map[string]any{"text": body.Text},
		Targets:  body.Targets,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
