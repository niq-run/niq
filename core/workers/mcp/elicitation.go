package mcp

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// MCP elicitation approval bridge.
//
// niq has no built-in approval protocol: approval.request / approval.decision
// are events served by the user worker and rendered by the WebUI (the same
// mechanism the workspace worker uses for boundary expansion). The mcp worker
// mirrors workspace's approver role: params.approver identifies who receives
// approval.request; the app builder defaults it to the user worker; an explicit
// empty value disables the flow. The configured approver decides through
// approval.decision (plain reply or capability call), and the verdict is turned
// into an MCP ElicitResult for the SDK's MRTR middleware.

const evtApproverSet event.EventType = "approver.set"

type elicitMetaCtxKey struct{}

type elicitMeta struct {
	Server string
	Tool   string
	Origin string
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
			"approver": map[string]any{"type": "string", "description": "Worker id that receives approval.request for MCP elicitation; empty string disables the flow."},
			"reason":   map[string]any{"type": "string", "description": "Optional note for the log (not validated, not forwarded)."},
		}),
	}, w.handleApproverSet)
	w.serve(baseworker.Extension{
		Event: event.TypeApprovalDecision,
		Response: baseworker.ObjectSchema(map[string]any{
			"request_id": map[string]any{"type": "string"},
			"approved":   map[string]any{"type": "boolean"},
			"resolved":   map[string]any{"type": "boolean", "description": "true when a pending elicitation was resolved by this verdict"},
		}),
		Description: "Decide one pending MCP elicitation approval (the request_id from the approval.request reply block). Call it as a capability or reply with approval.decision echoing the approval request id. Only the approver that received the request (or the current approver) may decide it.",
		Parameters: obj(map[string]any{
			"request_id": map[string]any{"type": "string", "description": "request id from approval.request's reply block (capability-call form; optional for a plain directed reply)"},
			"approved":   map[string]any{"type": "boolean", "description": "true = accept, false = decline"},
			"note":       map[string]any{"type": "string", "description": "optional note (logged; not sent to the remote server)"},
			"content":    map[string]any{"type": "object", "description": "optional form content matching the elicitation requestedSchema, returned when approved"},
			"action":     map[string]any{"type": "string", "description": "optional explicit ElicitResult action: accept, decline or cancel"},
		}),
	}, w.handleApprovalDecision)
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
// to the configured approver as approval.request and waits for the verdict.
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
	payload := map[string]any{
		"action":  "mcp.elicitation",
		"server":  meta.Server,
		"tool":    meta.Tool,
		"mode":    mode,
		"message": params.Message,
		"origin":  meta.Origin,
	}
	if mode == "url" {
		payload["url"] = params.URL
	} else if params.RequestedSchema != nil {
		payload["requested_schema"] = params.RequestedSchema
	}
	evt := event.New(event.TypeApprovalRequest, w.ID(), payload)
	evt.RequestId = evt.ID
	evt.TraceID = meta.Trace
	payload["request_id"] = evt.ID
	payload["reply"] = elicitationReplyHint(w.ID(), evt.ID)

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
	toolName := workerID + "__" + strings.ReplaceAll(string(event.TypeApprovalDecision), ".", "_")
	return map[string]any{
		"event":  string(event.TypeApprovalDecision),
		"target": workerID,
		"payload_template": map[string]any{
			"request_id": requestID,
			"approved":   "<bool>",
			"note":       "<optional string>",
			"content":    "<optional object matching requested_schema>",
		},
		"approved_effect": "the remote MCP server receives ElicitResult action=accept and the original request retries via MRTR",
		"denied_effect":   "the remote MCP server receives ElicitResult action=decline",
		"hint": fmt.Sprintf(
			"Answer by calling this worker's approval.decision capability (tool %s from a reason worker, or an approval.decision "+
				"event sent to %s) with the payload above; request_id is this request's id and resolves it once.",
			toolName, workerID),
	}
}

func (w *Worker) handleApprovalDecision(ctx context.Context, evt event.Event) {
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
	approved, hasApproved := evt.Payload["approved"].(bool)
	if !hasApproved {
		answer(nil, "approved (bool) is required")
		return
	}
	note, _ := evt.Payload["note"].(string)
	action, _ := evt.Payload["action"].(string)
	if action != "" && action != "accept" && action != "decline" && action != "cancel" {
		answer(nil, fmt.Sprintf("invalid action %q: use accept, decline or cancel", action))
		return
	}
	var content map[string]any
	if raw, ok := evt.Payload["content"]; ok && raw != nil {
		m, ok := raw.(map[string]any)
		if !ok {
			answer(nil, "content must be an object")
			return
		}
		content = m
	}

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
	answer(map[string]any{"request_id": requestID, "approved": approved, "resolved": true}, "")
}

// rejectPendingElicitations is used at Stop: the remote calls' contexts are
// cancelled too, so waiting handlers return; this simply drops bookkeeping.
func (w *Worker) rejectPendingElicitations() {
	w.pendingMu.Lock()
	clear(w.pendingElicitation)
	w.pendingMu.Unlock()
}
