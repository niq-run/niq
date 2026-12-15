package api

import (
	"context"
	"fmt"
	"log"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// This file is the api package's half on the bus: every WRITE the app makes goes
// through the handle installed by SetWorker, which is the project's user
// worker (core/workers/user). The app faces the user over HTTP; the worker
// faces the bus. Reads that are not about "who am I on the bus" (the global
// event stream, the identity table) stay on the app's own bus handles, because
// routing them through the worker would add a hop and hide what they are.

// BusHandle is the part of the user worker the app uses: sending input,
// asking a worker a question, and the approval inbox.
type BusHandle interface {
	ID() string
	Send(ctx context.Context, evt event.Event, targets ...string) error
	Broadcast(ctx context.Context, evt event.Event) error
	Request(ctx context.Context, target string, evt event.Event) (event.Event, error)
	Inbox() baseworker.Inbox
}

// SetWorker installs the human's worker as this app's bus handle. It is called
// by the assembly before the worker starts serving.
func (s *Server) SetWorker(h BusHandle) {
	s.busMu.Lock()
	s.bus = h
	s.busMu.Unlock()

	log.Printf("[webui] joined the bus as %s", h.ID())
}

// busHandler returns the installed handle, or an error explaining that the
// worker is not on the bus yet (the UI stays usable for reading, but nothing can
// be sent until it is).
func (s *Server) busHandler() (BusHandle, error) {
	s.busMu.RLock()
	defer s.busMu.RUnlock()
	if s.bus == nil {
		return nil, fmt.Errorf("the webui worker is not on the bus; retry once it is back")
	}
	return s.bus, nil
}

// ── The human's voice ──

// sendInput publishes a user message as this worker — the human's voice on the
// bus. Targets lists every worker the message is addressed to; an empty list
// broadcasts (callers normally require at least one @).
//
// The payload carries its content as a "content" array of llm-like blocks
// ({type: text|image|file}); the reason input converter interprets the shape, and
// the bus treats it as an ordinary payload.
func (s *Server) sendInput(ctx context.Context, content []map[string]any, targets []string, mode string) error {
	h, err := s.busHandler()
	if err != nil {
		return err
	}
	payload := map[string]any{}
	if len(content) > 0 {
		payload["content"] = content
	}
	if mode != "" && mode != "default" {
		payload["input_mode"] = mode
	}
	evt := event.New(event.TypeWorkerInput, h.ID(), payload)
	evt.TraceID = evt.ID
	if len(targets) > 0 {
		return h.Send(context.Background(), evt, targets...)
	}
	return h.Broadcast(context.Background(), evt)
}

// sendEvent publishes an arbitrary event as the human: driving a worker with one
// of the events it declared it responds to. It returns the request id (the
// event's own id) so the caller can pair the worker's reply with the card that
// raised it. The bus ACL still gates it — this identity may only publish what it
// has been granted.
func (s *Server) sendEvent(ctx context.Context, evtType event.EventType, target string, payload map[string]any, transient bool) (string, error) {
	h, err := s.busHandler()
	if err != nil {
		return "", err
	}
	evt := event.New(evtType, h.ID(), payload)
	evt.TraceID = evt.ID
	evt.RequestId = evt.ID
	evt.Transient = transient
	if err := h.Send(ctx, evt, target); err != nil {
		return "", err
	}
	return evt.ID, nil
}

// ── Approvals ──

// inbox returns the worker's approval inbox. The mechanism (parking, listing,
// publishing the decision, declaring the capability in the watch contract) lives
// in baseworker, because every surface needs the same inbox; the app renders and
// answers it.
func (s *Server) inbox() (baseworker.Inbox, error) {
	h, err := s.busHandler()
	if err != nil {
		return nil, err
	}
	in := h.Inbox()
	if in == nil {
		return nil, fmt.Errorf("this worker does not serve approvals")
	}
	return in, nil
}

// approvals returns the inbox contents for the UI: pending (oldest first) then
// the decided history (newest first), reshaped for the endpoint.
func (s *Server) approvals() []ApprovalEntry {
	in, err := s.inbox()
	if err != nil {
		return nil
	}
	out := make([]ApprovalEntry, 0, 8)
	for _, e := range in.Pending() {
		out = append(out, ApprovalEntry(e))
	}
	for _, e := range in.Decided() {
		out = append(out, ApprovalEntry(e))
	}
	return out
}

// ApprovalEntry is the worker's inbox entry, re-exported so the HTTP layer keeps
// talking in webui types.
type ApprovalEntry = baseworker.ApprovalEntry

// ApprovalDecision mirrors the worker's verdict.
type ApprovalDecision = baseworker.ApprovalDecision

// sendApprovalDecision answers a parked request.
func (s *Server) sendApprovalDecision(ctx context.Context, requestID string, approved bool, note string) error {
	in, err := s.inbox()
	if err != nil {
		return err
	}
	return in.Decide(ctx, requestID, approved, note)
}
