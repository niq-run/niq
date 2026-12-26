package user

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// maxDecidedElicitations bounds the durable decision history kept in memory.
const maxDecidedElicitations = 100

// elicitationInbox is the human worker's unified pending-action store. Durable
// entries (approvals / decision asks) survive snapshots; ephemeral entries
// (credential prompts whose flows are memory-only) never enter snapshots.
type elicitationInbox struct {
	mu      sync.RWMutex
	pending map[string]*elicitation.Entry
	order   []string
	decided []*elicitation.Entry // durable responses, newest first
}

func newElicitationInbox() *elicitationInbox {
	return &elicitationInbox{pending: map[string]*elicitation.Entry{}}
}

func (in *elicitationInbox) put(e *elicitation.Entry) {
	in.mu.Lock()
	if _, exists := in.pending[e.ID]; !exists {
		in.order = append(in.order, e.ID)
	}
	in.pending[e.ID] = e.Clone()
	in.mu.Unlock()
}

func (in *elicitationInbox) take(id string) (*elicitation.Entry, int, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	e, ok := in.pending[id]
	if !ok {
		return nil, -1, false
	}
	delete(in.pending, id)
	idx := -1
	for i, oid := range in.order {
		if oid == id {
			idx = i
			in.order = append(in.order[:i], in.order[i+1:]...)
			break
		}
	}
	return e.Clone(), idx, true
}

func (in *elicitationInbox) restoreAt(e *elicitation.Entry, idx int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if _, exists := in.pending[e.ID]; exists {
		return
	}
	in.pending[e.ID] = e.Clone()
	if idx < 0 || idx > len(in.order) {
		idx = len(in.order)
	}
	in.order = append(in.order, "")
	copy(in.order[idx+1:], in.order[idx:])
	in.order[idx] = e.ID
}

func (in *elicitationInbox) addDecided(e *elicitation.Entry) {
	in.mu.Lock()
	in.decided = append([]*elicitation.Entry{e.Clone()}, in.decided...)
	if len(in.decided) > maxDecidedElicitations {
		in.decided = in.decided[:maxDecidedElicitations]
	}
	in.mu.Unlock()
}

func (in *elicitationInbox) remove(id string) *elicitation.Entry {
	e, _, ok := in.take(id)
	if !ok {
		return nil
	}
	return e
}

func (in *elicitationInbox) pendingList() []*elicitation.Entry {
	in.mu.RLock()
	defer in.mu.RUnlock()
	out := make([]*elicitation.Entry, 0, len(in.order))
	for _, id := range in.order {
		if e, ok := in.pending[id]; ok {
			out = append(out, e.Clone())
		}
	}
	return out
}

func (in *elicitationInbox) decidedList() []*elicitation.Entry {
	in.mu.RLock()
	defer in.mu.RUnlock()
	out := make([]*elicitation.Entry, 0, len(in.decided))
	for _, e := range in.decided {
		out = append(out, e.Clone())
	}
	return out
}

func (in *elicitationInbox) byID(id string) (*elicitation.Entry, bool) {
	in.mu.RLock()
	defer in.mu.RUnlock()
	e, ok := in.pending[id]
	if !ok {
		return nil, false
	}
	return e.Clone(), true
}

func (in *elicitationInbox) clear() {
	in.mu.Lock()
	in.pending = map[string]*elicitation.Entry{}
	in.order = nil
	in.decided = nil
	in.mu.Unlock()
}

type elicitationState struct {
	Pending []*elicitation.Entry `json:"pending"`
	Decided []*elicitation.Entry `json:"decided"`
}

func (in *elicitationInbox) snapshot() ([]byte, error) {
	in.mu.RLock()
	state := elicitationState{
		Pending: make([]*elicitation.Entry, 0, len(in.pending)),
		Decided: make([]*elicitation.Entry, 0, len(in.decided)),
	}
	for _, id := range in.order {
		e, ok := in.pending[id]
		if ok && !e.Ephemeral {
			state.Pending = append(state.Pending, e.Clone())
		}
	}
	for _, e := range in.decided {
		if !e.Ephemeral {
			state.Decided = append(state.Decided, e.Clone())
		}
	}
	in.mu.RUnlock()
	return json.Marshal(state)
}

func (in *elicitationInbox) restore(data []byte) error {
	in.clear()
	if len(data) == 0 {
		return nil
	}
	var state elicitationState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	// Legacy approval snapshots used the same top-level pending/decided keys but
	// carried ApprovalEntry payloads (no mode / schema fields). Detect them and
	// convert into decision elicitations.
	legacyShape := false
	for _, e := range append(append([]*elicitation.Entry(nil), state.Pending...), state.Decided...) {
		if e != nil && e.Mode == "" {
			legacyShape = true
			break
		}
	}
	if legacyShape || (len(state.Pending) == 0 && len(state.Decided) == 0) {
		if legacy, ok := decodeLegacyApprovals(data); ok {
			state.Pending, state.Decided = legacy.Pending, legacy.Decided
		}
	}
	for _, e := range state.Pending {
		if e == nil || e.ID == "" || e.Ephemeral {
			continue
		}
		if e.Mode == "" {
			e.Mode = elicitation.ModeDecision
		}
		in.put(e)
	}
	for _, e := range state.Decided {
		if e == nil || e.ID == "" || e.Ephemeral {
			continue
		}
		if e.Mode == "" {
			e.Mode = elicitation.ModeDecision
		}
		in.decided = append(in.decided, e)
	}
	return nil
}

// decodeLegacyApprovals converts the old BaseWorker approval snapshot shape
// into unified decision elicitations.
func decodeLegacyApprovals(data []byte) (elicitationState, bool) {
	type legacyDecision struct {
		Approved  bool   `json:"approved"`
		Note      string `json:"note,omitempty"`
		Timestamp int64  `json:"timestamp"`
	}
	type legacyEntry struct {
		ID        string          `json:"id"`
		RequestID string          `json:"request_id"`
		WorkerID  string          `json:"worker_id"`
		Action    string          `json:"action"`
		Tool      string          `json:"tool"`
		Path      string          `json:"path"`
		TraceID   string          `json:"trace_id"`
		Timestamp int64           `json:"timestamp"`
		Payload   map[string]any  `json:"payload"`
		Decision  *legacyDecision `json:"decision"`
	}
	var old struct {
		Pending []legacyEntry `json:"pending"`
		Decided []legacyEntry `json:"decided"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return elicitationState{}, false
	}
	if len(old.Pending) == 0 && len(old.Decided) == 0 {
		return elicitationState{}, false
	}
	convert := func(x legacyEntry) *elicitation.Entry {
		id := x.RequestID
		if id == "" {
			id = x.ID
		}
		ctx := map[string]any{}
		for k, v := range x.Payload {
			ctx[k] = v
		}
		if x.Action != "" {
			ctx["action"] = x.Action
		}
		if x.Tool != "" {
			ctx["tool"] = x.Tool
		}
		if x.Path != "" {
			ctx["path"] = x.Path
		}
		e := &elicitation.Entry{
			ID:        id,
			Requester: x.WorkerID,
			TraceID:   x.TraceID,
			Mode:      elicitation.ModeDecision,
			Purpose:   elicitation.PurposeWorkspaceApproval,
			Context:   ctx,
			Timestamp: x.Timestamp,
		}
		if x.Decision != nil {
			action := elicitation.ActionDecline
			if x.Decision.Approved {
				action = elicitation.ActionAccept
			}
			e.Response = &elicitation.Response{
				Action: action, Note: x.Decision.Note, Timestamp: x.Decision.Timestamp,
			}
		}
		return e
	}
	out := elicitationState{}
	for _, x := range old.Pending {
		out.Pending = append(out.Pending, convert(x))
	}
	for _, x := range old.Decided {
		out.Decided = append(out.Decided, convert(x))
	}
	return out, true
}

// registerElicitationExtensions declares the unified human-action inbox on the
// user worker. Bus ACLs restrict which workers may publish requests/dismissals.
func (w *Worker) registerElicitationExtensions() {
	w.Register(baseworker.Extension{
		Event:       event.TypeElicitationRequest,
		Description: "Park a human elicitation (decision, form or URL/OAuth flow) in the user worker's inbox. The user worker acknowledges receipt immediately and answers later with elicitation.response; the requester may retract it with elicitation.dismiss. Payloads carry display/schema metadata only, never secrets.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"mode":             map[string]any{"type": "string", "enum": []any{elicitation.ModeDecision, elicitation.ModeForm, elicitation.ModeURL}},
				"purpose":          map[string]any{"type": "string"},
				"message":          map[string]any{"type": "string"},
				"requested_schema": map[string]any{"type": "object"},
				"url":              map[string]any{"type": "string"},
				"presentation":     map[string]any{"type": "object"},
				"context":          map[string]any{"type": "object"},
			},
			"required": []any{"mode"},
		},
	}, w.handleElicitationRequest)
	w.Register(baseworker.Extension{
		Event:       event.TypeElicitationDismiss,
		Description: "Retract a pending elicitation from the user worker's inbox after an external flow finishes, expires, is cancelled or becomes unreachable.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"elicitation_id": map[string]any{"type": "string"},
		}, "required": []any{"elicitation_id"}},
	}, w.handleElicitationDismiss)
}

func (w *Worker) handleElicitationRequest(evt event.Event) {
	entry, err := elicitation.EntryFromEvent(evt)
	if err != nil {
		if evt.RequestId != "" {
			w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		}
		return
	}
	w.elicitations.put(entry)
	if !entry.Ephemeral {
		w.NotifyDurableChange()
	}
	if evt.RequestId != "" {
		w.ReplyObjectTransient(evt.WorkerId, evt.RequestId, map[string]any{
			"status":         "received",
			"elicitation_id": entry.ID,
		}, evt.TraceID)
	}
}

func (w *Worker) handleElicitationDismiss(evt event.Event) {
	id := firstString(evt.Payload, "elicitation_id", "request_id", "flow_id")
	if id == "" {
		id = evt.RequestId
	}
	if id == "" {
		return
	}
	if removed := w.elicitations.remove(id); removed != nil && !removed.Ephemeral {
		w.NotifyDurableChange()
	}
}

func firstString(p map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, _ := p[k].(string); s != "" {
			return s
		}
	}
	return ""
}

// PendingElicitations returns all pending requests (durable and ephemeral),
// oldest first. It is an in-process read for the project API.
func (w *Worker) PendingElicitations() []*elicitation.Entry {
	return w.elicitations.pendingList()
}

// DecidedElicitations returns durable decided requests, newest first.
func (w *Worker) DecidedElicitations() []*elicitation.Entry {
	return w.elicitations.decidedList()
}

// ElicitationByID returns one pending request.
func (w *Worker) ElicitationByID(id string) (*elicitation.Entry, bool) {
	return w.elicitations.byID(id)
}

// RespondElicitation records the human's answer, removes the pending request
// and publishes elicitation.response to the requester. Durable requests keep a
// decided history entry; ephemeral requests are removed without history.
func (w *Worker) RespondElicitation(ctx context.Context, id string, resp elicitation.Response) error {
	if id == "" {
		return fmt.Errorf("elicitation id is required")
	}
	switch resp.Action {
	case elicitation.ActionAccept, elicitation.ActionDecline, elicitation.ActionCancel:
	default:
		return fmt.Errorf("invalid elicitation action %q (want accept, decline or cancel)", resp.Action)
	}
	resp.Timestamp = time.Now().UnixMilli()
	entry, idx, ok := w.elicitations.take(id)
	if !ok {
		return fmt.Errorf("no pending elicitation %s", id)
	}
	if !entry.Ephemeral {
		entry.Response = &elicitation.Response{
			Action: resp.Action, Content: resp.Content, Note: resp.Note, Timestamp: resp.Timestamp,
		}
	}
	evt := event.New(event.TypeElicitationResponse, w.ID(), resp.Payload())
	evt.RequestId = entry.ID
	evt.TraceID = entry.TraceID
	evt.OriginWorkerID = entry.OriginWorkerID
	if err := w.Send(ctx, evt, entry.Requester); err != nil {
		w.elicitations.restoreAt(entry, idx)
		return fmt.Errorf("send elicitation.response to %s: %w", entry.Requester, err)
	}
	if !entry.Ephemeral {
		w.elicitations.addDecided(entry)
		w.NotifyDurableChange()
	}
	return nil
}

// ClearElicitationsForTest/legacy API compatibility is intentionally omitted.
