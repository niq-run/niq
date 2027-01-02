package api

import (
	"context"
	"fmt"
	"log"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
)

// This file is the api package's half on the bus: every WRITE the app makes goes
// through the handle installed by SetWorker, which is the project's user
// worker (core/workers/user). The app faces the user over HTTP; the worker
// faces the bus. Reads that are not about "who am I on the bus" (the global
// event stream, the identity table) stay on the app's own bus handles, because
// routing them through the worker would add a hop and hide what they are.

// UserWorker is the part of the user worker the app uses: sending input, asking
// a worker a question, and serving as the human's voice for responses.
type UserWorker interface {
	ID() string
	Send(ctx context.Context, evt event.Event, targets ...string) error
	Broadcast(ctx context.Context, evt event.Event) error
	Request(ctx context.Context, target string, evt event.Event) (event.Event, error)
}

// ElicitationOwner is the user worker's local human-action inbox. The API reads
// and answers it in-process, exactly like approvals always have: polling never
// generates bus traffic.
type ElicitationOwner interface {
	PendingElicitations() []*elicitation.Entry
	DecidedElicitations() []*elicitation.Entry
	ElicitationByID(id string) (*elicitation.Entry, bool)
	RespondElicitation(ctx context.Context, id string, resp elicitation.Response) error
}

// SetWorker installs the human's worker as this app's bus handle. It is called
// by the assembly before the worker starts serving.
func (s *Server) SetWorker(h UserWorker) {
	s.busMu.Lock()
	s.bus = h
	s.busMu.Unlock()
	if s.roster != nil {
		s.roster.SetRequester(h)
	}

	log.Printf("[webui] joined the bus as %s", h.ID())
}

// busHandler returns the installed handle, or an error explaining that the
// worker is not on the bus yet (the UI stays usable for reading, but nothing can
// be sent until it is).
func (s *Server) busHandler() (UserWorker, error) {
	s.busMu.RLock()
	defer s.busMu.RUnlock()
	if s.bus == nil {
		return nil, fmt.Errorf("the webui worker is not on the bus; retry once it is back")
	}
	return s.bus, nil
}

func (s *Server) elicitationOwner() (ElicitationOwner, error) {
	h, err := s.busHandler()
	if err != nil {
		return nil, err
	}
	owner, ok := h.(ElicitationOwner)
	if !ok {
		return nil, fmt.Errorf("this worker does not serve elicitations")
	}
	return owner, nil
}

func (s *Server) pendingElicitations() []*elicitation.Entry {
	owner, err := s.elicitationOwner()
	if err != nil {
		return nil
	}
	return owner.PendingElicitations()
}

func (s *Server) decidedElicitations() []*elicitation.Entry {
	owner, err := s.elicitationOwner()
	if err != nil {
		return nil
	}
	return owner.DecidedElicitations()
}

func (s *Server) respondElicitation(ctx context.Context, id string, resp elicitation.Response) error {
	owner, err := s.elicitationOwner()
	if err != nil {
		return err
	}
	return owner.RespondElicitation(ctx, id, resp)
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

// ── Elicitations (legacy approval projection) ──

// ApprovalDecision is the legacy UI's verdict on one approval elicitation.
type ApprovalDecision struct {
	Approved  bool   `json:"approved"`
	Note      string `json:"note,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// ApprovalEntry is the legacy /api/approvals row, projected from a decision
// elicitation owned by the user worker.
type ApprovalEntry struct {
	EventID   string            `json:"id"` // elicitation request id
	RequestID string            `json:"request_id"`
	WorkerID  string            `json:"worker_id"` // requester
	Action    string            `json:"action"`
	Tool      string            `json:"tool,omitempty"`
	Path      string            `json:"path,omitempty"`
	TraceID   string            `json:"trace_id,omitempty"`
	Timestamp int64             `json:"timestamp"`
	Payload   map[string]any    `json:"payload,omitempty"`
	Decision  *ApprovalDecision `json:"decision,omitempty"`
}

func approvalEntryFromElicitation(e *elicitation.Entry) ApprovalEntry {
	ctx := e.Context
	str := func(k string) string {
		if ctx == nil {
			return ""
		}
		s, _ := ctx[k].(string)
		return s
	}
	ae := ApprovalEntry{
		EventID:   e.ID,
		RequestID: e.ID,
		WorkerID:  e.Requester,
		Action:    str("action"),
		Tool:      str("tool"),
		Path:      str("path"),
		TraceID:   e.TraceID,
		Timestamp: e.Timestamp,
		Payload:   ctx,
	}
	if e.Response != nil {
		ae.Decision = &ApprovalDecision{
			Approved:  e.Response.Action == elicitation.ActionAccept,
			Note:      e.Response.Note,
			Timestamp: e.Response.Timestamp,
		}
	}
	return ae
}

// approvals returns the legacy approval view: pending decision elicitations
// oldest first, then decided durable history newest first.
func (s *Server) approvals() []ApprovalEntry {
	out := make([]ApprovalEntry, 0, 8)
	for _, e := range s.pendingElicitations() {
		if e.Mode == elicitation.ModeDecision {
			out = append(out, approvalEntryFromElicitation(e))
		}
	}
	for _, e := range s.decidedElicitations() {
		if e.Mode == elicitation.ModeDecision {
			out = append(out, approvalEntryFromElicitation(e))
		}
	}
	return out
}

// sendApprovalDecision answers a parked approval elicitation with a normalised
// accept/decline action through the user worker.
func (s *Server) sendApprovalDecision(ctx context.Context, requestID string, approved bool, note string) error {
	action := elicitation.ActionDecline
	if approved {
		action = elicitation.ActionAccept
	}
	return s.respondElicitation(ctx, requestID, elicitation.Response{Action: action, Note: note})
}
