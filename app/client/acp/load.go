package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/niq-run/niq/app/standalone/contract"
)

// session/load rebuilds a conversation from persisted bus events. A session id
// is "<project>:<reason-worker>"; the worker's history is the conversation, so
// the replay filter is "events this worker sent or received", in chronological
// order.

func (s *server) handleLoadSession(m inMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		_ = s.tr.fail(m.ID, codeInvalidParams, "invalid session/load params: "+err.Error())
		return
	}
	id, err := s.loadSession(s.ctx, p.SessionID)
	if err != nil {
		s.log.Printf("session/load: %v", err)
		_ = s.tr.fail(m.ID, codeInternal, err.Error())
		return
	}
	resp := map[string]any{"configOptions": []any{}}
	if sess, ok := s.session(id); ok {
		if opts := s.modelConfigOptions(sess.projectID, sess.workerID); len(opts) > 0 {
			resp["configOptions"] = opts
		}
		addWorkspaceMeta(resp, sess)
	}
	_ = s.tr.respond(m.ID, resp)
}

func splitSessionID(id string) (projectID, workerID string, ok bool) {
	project, worker, found := strings.Cut(id, ":")
	if !found || project == "" || worker == "" {
		return "", "", false
	}
	return project, worker, true
}

func (s *server) loadSession(ctx context.Context, acpID string) (string, error) {
	if _, ok := s.session(acpID); ok {
		return acpID, nil
	}
	projectID, workerID, ok := splitSessionID(acpID)
	if !ok {
		return "", fmt.Errorf("invalid session id %q", acpID)
	}
	if err := s.ensureProject(ctx, projectID); err != nil {
		return "", err
	}
	workers, err := s.client.Workers(projectID)
	if err != nil {
		return "", fmt.Errorf("list workers: %w", err)
	}
	found := false
	for _, w := range workers {
		if w.ID == workerID {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("session %s: worker %q no longer exists", acpID, workerID)
	}

	streamCtx, cancel := context.WithCancel(context.Background())
	stream, err := s.client.Follow(streamCtx, projectID)
	if err != nil {
		cancel()
		return "", fmt.Errorf("open event stream: %w", err)
	}
	sess := &session{
		id:              acpID,
		srv:             s,
		projectID:       projectID,
		workerID:        workerID,
		stream:          stream,
		streamCancel:    cancel,
		events:          make(chan contract.Event, 256),
		streamErr:       make(chan error, 1),
		cancelRequested: make(chan struct{}, 1),
	}
	if s.clientCapabilities().any() {
		iw, err := startIDEWorker(ctx, s, projectID, acpID, workerID)
		if err != nil {
			cancel()
			_ = stream.Close()
			return "", err
		}
		sess.ide = iw
	}
	go sess.readLoop(streamCtx)

	s.mu.Lock()
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	if err := sess.replay(ctx); err != nil {
		s.mu.Lock()
		delete(s.sessions, sess.id)
		s.mu.Unlock()
		sess.close()
		return "", fmt.Errorf("replay session %s: %w", acpID, err)
	}
	return acpID, nil
}

// replay sends the worker's persisted events, oldest first, as session/update
// notifications. Live events after the subscription's watermark keep flowing
// through the stream; history is strictly before it.
func (s *session) replay(ctx context.Context) error {
	anchor := s.stream.Watermark()
	if anchor == "" {
		return nil
	}
	q := contract.HistoryQuery{
		Workers:       []string{s.workerID},
		Exclude:       []string{"event.delivered", "reason.start", "reason.end", "reason.thinking_delta", "reason.text_delta", "request.progressed"},
		ExcludePrefix: []string{"worker."},
		Keep:          []string{"worker.input"},
	}
	const page = 200
	var all []contract.Event
	for {
		batch, err := s.srv.client.EventsBefore(ctx, s.projectID, anchor, q, page)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)
		anchor = batch[len(batch)-1].ID
		if len(batch) < page {
			break
		}
	}
	for i := len(all) - 1; i >= 0; i-- {
		s.replayEvent(all[i])
	}
	return nil
}

func (s *session) replayEvent(ev contract.Event) {
	// Round-watchdog bookkeeping persisted before the transient change still
	// sits in the store; a replay must not turn it into tool cards either.
	if isWatchdogNoise(ev) {
		return
	}
	switch string(ev.Type) {
	case "worker.input":
		if targetsWorker(ev, s.workerID) {
			if text := eventText(ev); text != "" {
				s.srv.sendUserMessage(s.id, text)
			}
		}
		return
	case "reason.thinking":
		if ev.WorkerID == s.workerID {
			if text := eventText(ev); text != "" {
				s.srv.sendThought(s.id, ev.TraceID, text)
			}
		}
		return
	case "reason.response":
		if ev.WorkerID == s.workerID {
			if text := eventText(ev); text != "" {
				s.srv.sendMessage(s.id, ev.TraceID, text)
			}
		}
		return
	case "request.completed", "request.failed", "request.rejected", "request.canceled":
		if ev.TargetWorkerID == s.workerID {
			s.srv.sendToolUpdate(s.id, ev)
		}
		return
	}
	// Any other event with a RequestId that this worker sent is a tool call
	// (the capability's own event type).
	if ev.RequestID != "" && ev.WorkerID == s.workerID {
		s.srv.sendToolCall(s.id, ev)
	}
}

func targetsWorker(ev contract.Event, id string) bool {
	if ev.TargetWorkerID == id {
		return true
	}
	for _, r := range ev.Recipients {
		if r == id {
			return true
		}
	}
	return false
}
