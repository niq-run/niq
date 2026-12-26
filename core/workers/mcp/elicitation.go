package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// MCP elicitation approval bridge.
//
// niq has one unified elicitation protocol: elicitation.request/response/dismiss,
// served by the user worker and rendered by the WebUI (the same mechanism the
// workspace worker uses for boundary expansion). The mcp worker
// mirrors workspace's responder role: params.approver identifies who receives
// elicitation.request; the app builder defaults it to the user worker; an explicit
// empty value disables the flow. The configured responder answers through
// elicitation.response (plain reply or capability call), and the answer is turned
// into an MCP ElicitResult for the SDK's MRTR middleware.

const evtApproverSet event.EventType = "approver.set"

type elicitMetaCtxKey struct{}

type elicitMeta struct {
	Server string
	Tool   string
	Origin string
	CallID string
	Trace  string
}

func withElicitMeta(ctx context.Context, meta elicitMeta) context.Context {
	if old, ok := ctx.Value(elicitMetaCtxKey{}).(elicitMeta); ok {
		if meta.Server == "" {
			meta.Server = old.Server
		}
		if meta.Tool == "" {
			meta.Tool = old.Tool
		}
		if meta.Origin == "" {
			meta.Origin = old.Origin
		}
		if meta.CallID == "" {
			meta.CallID = old.CallID
		}
		if meta.Trace == "" {
			meta.Trace = old.Trace
		}
	}
	return context.WithValue(ctx, elicitMetaCtxKey{}, meta)
}

func elicitMetaFrom(ctx context.Context) elicitMeta {
	meta, _ := ctx.Value(elicitMetaCtxKey{}).(elicitMeta)
	return meta
}

type elicitDecision struct {
	Approved bool
	Action   string
	Note     string
	Content  map[string]any
}

type pendingElicit struct {
	ApprovalID string
	Approver   string
	decision   chan elicitDecision
}

func (w *Worker) registerElicitationExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	w.serve(baseworker.Extension{
		Event: evtApproverSet,
		Response: baseworker.ObjectSchema(map[string]any{
			"approver": map[string]any{"type": "string", "description": "the worker now receiving MCP elicitation approval requests (empty = disabled)"},
		}),
		Description: "Hand the MCP elicitation approval role to another worker (persisted to params.approver). Only the current approver may reassign it; when no approver is configured any worker may install one. An empty approver disables the flow: elicitation requests are immediately declined.",
		Parameters: obj(map[string]any{
			"approver": map[string]any{"type": "string", "description": "Worker id that receives elicitation.request for MCP elicitation; empty string disables the flow."},
			"reason":   map[string]any{"type": "string", "description": "Optional note for the log (not validated, not forwarded)."},
		}),
	}, w.handleApproverSet)
	w.serve(baseworker.Extension{
		Event: event.TypeElicitationResponse,
		Response: baseworker.ObjectSchema(map[string]any{
			"request_id": map[string]any{"type": "string"},
			"action":     map[string]any{"type": "string"},
			"resolved":   map[string]any{"type": "boolean", "description": "true when a pending elicitation was resolved by this response"},
		}),
		Description: "Answer one pending MCP elicitation (the request_id from the elicitation.request context.reply block). Call it as a capability or send elicitation.response directed to this worker. action=accept returns the content matching requested_schema; decline/cancel decline it. Only the responder that received the request (or the current approver) may answer it.",
		Parameters: obj(map[string]any{
			"request_id": map[string]any{"type": "string", "description": "request id from elicitation.request's context.reply block (capability-call form; optional for a plain directed response)"},
			"action":     map[string]any{"type": "string", "enum": []any{elicitation.ActionAccept, elicitation.ActionDecline, elicitation.ActionCancel}},
			"note":       map[string]any{"type": "string", "description": "optional note (logged; not sent to the remote server)"},
			"content":    map[string]any{"type": "object", "description": "optional form content matching the elicitation requested_schema, returned when accepted"},
		}),
	}, w.handleElicitationResponse)
}

func (w *Worker) approverID() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.approver
}

func (w *Worker) handleApproverSet(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	raw, present := tc.Args["approver"]
	target, ok := raw.(string)
	if !present || !ok {
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			`approver is required (a worker id, or "" to disable the flow)`, evt.TraceID)
		return
	}
	target = strings.TrimSpace(target)
	if target == w.ID() {
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			"the mcp worker cannot be its own approver", evt.TraceID)
		return
	}
	w.mu.Lock()
	current := w.approver
	if current != "" && evt.WorkerId != current {
		w.mu.Unlock()
		w.ReplyFailed(evt.WorkerId, evt.RequestId,
			fmt.Sprintf("only the current approver (%s) may reassign it", current), evt.TraceID)
		return
	}
	w.approver = target
	w.mu.Unlock()

	if err := w.patchConfig(map[string]any{"approver": target}); err != nil {
		w.mu.Lock()
		w.approver = current
		w.mu.Unlock()
		w.ReplyFailed(evt.WorkerId, evt.RequestId, "persist approver: "+err.Error(), evt.TraceID)
		return
	}
	reason, _ := tc.Args["reason"].(string)
	if reason != "" {
		log.Printf("[mcp %s] approver %q -> %q (by %s): %s", w.ID(), current, target, evt.WorkerId, reason)
	} else {
		log.Printf("[mcp %s] approver %q -> %q (by %s)", w.ID(), current, target, evt.WorkerId)
	}
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, map[string]any{"approver": target}, evt.TraceID)
}

// handleElicit is the SDK ElicitationHandler: it forwards one elicitation/create
// to the configured responder as elicitation.request and waits for the response.
func (w *Worker) handleElicit(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	if req == nil || req.Params == nil {
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	approver := w.approverID()
	if approver == "" {
		// No approver: the flow is disabled. Decline without blocking.
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	meta := elicitMetaFrom(ctx)
	params := req.Params
	mode := params.Mode
	if mode == "" {
		mode = "form"
	}
	evt := event.New(event.TypeElicitationRequest, w.ID(), map[string]any{})
	evt.RequestId = evt.ID
	evt.TraceID = meta.Trace
	evt.ParentRequestID = meta.CallID
	evt.OriginWorkerID = meta.Origin
	ereq := elicitation.Request{
		Mode:    mode,
		Purpose: elicitation.PurposeMCPElicitation,
		Message: params.Message,
		Context: map[string]any{
			"action":     "mcp.elicitation",
			"server":     meta.Server,
			"tool":       meta.Tool,
			"origin":     meta.Origin,
			"request_id": evt.ID,
			"reply":      elicitationReplyHint(w.ID(), evt.ID),
		},
	}
	if mode == "url" {
		ereq.URL = params.URL
	} else if params.RequestedSchema != nil {
		ereq.RequestedSchema = schemaMap(params.RequestedSchema)
	}
	evt.Payload = ereq.Payload()

	pending := &pendingElicit{
		ApprovalID: evt.ID,
		Approver:   approver,
		decision:   make(chan elicitDecision, 1),
	}
	w.pendingMu.Lock()
	w.pendingElicitation[evt.ID] = pending
	w.pendingMu.Unlock()
	defer func() {
		w.pendingMu.Lock()
		if w.pendingElicitation[evt.ID] == pending {
			delete(w.pendingElicitation, evt.ID)
		}
		w.pendingMu.Unlock()
	}()

	if err := w.Channel.Send(ctx, evt, approver); err != nil {
		log.Printf("[mcp %s] approval request to %s: %v", w.ID(), approver, err)
		return nil, fmt.Errorf("mcp: approval request to %s: %w", approver, err)
	}
	select {
	case dec := <-pending.decision:
		action := dec.Action
		if action == "" {
			if dec.Approved {
				action = "accept"
			} else {
				action = "decline"
			}
		}
		res := &mcp.ElicitResult{Action: action}
		if action == "accept" && mode == "form" && dec.Content != nil {
			res.Content = dec.Content
		}
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func elicitationReplyHint(workerID, requestID string) map[string]any {
	toolName := workerID + "__" + strings.ReplaceAll(string(event.TypeElicitationResponse), ".", "_")
	return map[string]any{
		"event":  string(event.TypeElicitationResponse),
		"target": workerID,
		"payload_template": map[string]any{
			"request_id": requestID,
			"action":     "accept|decline|cancel",
			"note":       "<optional string>",
			"content":    "<optional object matching requested_schema>",
		},
		"accepted_effect": "the remote MCP server receives ElicitResult action=accept and the original request retries via MRTR",
		"declined_effect": "the remote MCP server receives ElicitResult action=decline",
		"hint": fmt.Sprintf(
			"Answer by calling this worker's elicitation.response capability (tool %s from a reason worker, or an elicitation.response "+
				"event sent to %s) with the payload above; request_id is this request's id and resolves it once.",
			toolName, workerID),
	}
}

func schemaMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func (w *Worker) handleElicitationResponse(ctx context.Context, evt event.Event) {
	capabilityCall := false
	requestID, _ := evt.Payload["request_id"].(string)
	if requestID != "" {
		capabilityCall = true
	} else {
		requestID = evt.RequestId
	}
	answer := func(result map[string]any, errStr string) {
		if !capabilityCall {
			return
		}
		if errStr != "" {
			w.ReplyFailed(evt.WorkerId, evt.RequestId, errStr, evt.TraceID)
			return
		}
		w.ReplyCompleted(evt.WorkerId, evt.RequestId, result, evt.TraceID)
	}
	resp, err := elicitation.ResponseFromEvent(evt)
	if err != nil {
		if rawApproved, ok := evt.Payload["approved"].(bool); ok {
			action := elicitation.ActionDecline
			if rawApproved {
				action = elicitation.ActionAccept
			}
			resp = elicitation.Response{Action: action}
			resp.Note, _ = evt.Payload["note"].(string)
			if m, ok := evt.Payload["content"].(map[string]any); ok {
				resp.Content = m
			}
		} else {
			answer(nil, err.Error())
			return
		}
	}
	action := resp.Action
	note := resp.Note
	content := resp.Content
	approved := action == elicitation.ActionAccept

	w.pendingMu.Lock()
	pending, ok := w.pendingElicitation[requestID]
	if !ok {
		w.pendingMu.Unlock()
		log.Printf("[mcp %s] approval decision for unknown request %s from %s (ignored)", w.ID(), requestID, evt.WorkerId)
		answer(nil, fmt.Sprintf("unknown approval request %q: it was already decided, cancelled, or never existed", requestID))
		return
	}
	current := w.approverID()
	if evt.WorkerId != pending.Approver && evt.WorkerId != current {
		w.pendingMu.Unlock()
		log.Printf("[mcp %s] approval decision for %s from %q ignored: not the approver", w.ID(), requestID, evt.WorkerId)
		answer(nil, fmt.Sprintf("not the approver of %s: only %q (or the current approver) may decide it", requestID, pending.Approver))
		return
	}
	delete(w.pendingElicitation, requestID)
	w.pendingMu.Unlock()

	select {
	case pending.decision <- elicitDecision{Approved: approved, Action: action, Note: note, Content: content}:
	default:
	}
	answer(map[string]any{"request_id": requestID, "action": action, "resolved": true}, "")
}

// rejectPendingElicitations is used at Stop: the remote calls' contexts are
// cancelled too, so waiting handlers return; this simply drops bookkeeping.
func (w *Worker) rejectPendingElicitations() {
	w.pendingMu.Lock()
	clear(w.pendingElicitation)
	w.pendingMu.Unlock()
}
