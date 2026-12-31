// Package eventrouter routes events inside a scope and exposes the
// first-party Publish/Subscribe API.
package eventrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/niq-run/niq/app/distributed/pkg/bus"
	"github.com/niq-run/niq/app/distributed/pkg/config"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/httpserver"
	"github.com/niq-run/niq/app/distributed/pkg/provider"
	"github.com/niq-run/niq/app/distributed/pkg/store"
)

type service struct {
	events    store.EventStore
	transport bus.Transport
}

// Run starts the event-router service.
func Run(ctx context.Context, cfg config.Config) error {
	p, err := provider.New(cfg.ProviderKind, cfg)
	if err != nil {
		return err
	}
	defer p.Close()

	s := &service{events: p.Events(), transport: p.Bus()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /publish", s.handlePublish)
	mux.HandleFunc("GET /subscribe", s.handleSubscribe)
	mux.HandleFunc("GET /events", s.handleEvents)
	log.Printf("[event-router] listening on %s", cfg.Addr)
	return httpserver.Serve(ctx, cfg.Addr, mux, cfg.ShutdownTimeout)
}

func (s *service) handlePublish(w http.ResponseWriter, r *http.Request) {
	var req contract.PublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	evt := contract.EventView{
		ID:       uuid.NewString(),
		Type:     req.Type,
		WorkerID: req.WorkerID,
		Payload:  req.Payload,
		Targets:  req.Targets,
	}
	// TODO: authenticate token, map to ingress LiteTopic, enforce ACL.
	if err := s.events.Append(evt); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.transport.Publish(r.Context(), evt, req.Targets...); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, contract.PublishResponse{Accepted: true, ID: evt.ID})
}

func (s *service) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	workerID := r.URL.Query().Get("worker_id")
	if workerID == "" {
		http.Error(w, "worker_id is required", http.StatusBadRequest)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, cancel, err := s.transport.Subscribe(r.Context(), workerID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case evt := <-ch:
			b, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}

func (s *service) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = n
	}
	writeJSON(w, contract.EventsResponse{Events: s.events.Query(q.Get("worker_id"), limit)})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
