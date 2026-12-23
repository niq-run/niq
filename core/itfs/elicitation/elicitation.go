// Package elicitation defines niq's unified human-interaction request protocol.
//
// A worker asks the user (or another configured responder) to make a decision,
// fill a form, or complete an external/URL flow by sending elicitation.request.
// The responder acknowledges receipt immediately, parks the request in its
// inbox when it is a human-facing worker, and later answers with
// elicitation.response. A requester may retract an unanswered request with
// elicitation.dismiss.
//
// The shape is deliberately close to MCP elicitation: mode=form carries a
// requested_schema; mode=url carries a URL; responses carry action
// accept|decline|cancel plus optional content. niq adds mode=decision for
// approve/deny flows and optional presentation/schema annotations for UI
// widgets such as secret entry and OAuth device authorization.
//
// Secret material must never be placed in a request, response content or bus
// event. A secret form field is marked with an x-niq-* extension; the human
// surface writes the value directly to the secret store and returns only a
// reference (vault://NAME) in response content.
package elicitation

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// Modes describe the interaction a request expects.
const (
	// ModeDecision asks for approve/decline/cancel (optionally with a note).
	ModeDecision = "decision"
	// ModeForm asks for structured content matching RequestedSchema.
	ModeForm = "form"
	// ModeURL asks the user to complete an external browser/device flow.
	ModeURL = "url"
)

// Response actions.
const (
	ActionAccept  = "accept"
	ActionDecline = "decline"
	ActionCancel  = "cancel"
)

// Well-known purposes let surfaces project/protect specific interaction kinds
// without changing the transport envelope.
const (
	PurposeWorkspaceApproval     = "workspace.mount_approval"
	PurposeMCPElicitation        = "mcp.elicitation"
	PurposeCredentialToken       = "credential.token"
	PurposeCredentialOAuthDevice = "credential.oauth_device"
)

// Schema/request presentation extensions understood by the niq WebUI. Other
// clients may ignore them and render the standard JSON Schema field.
const (
	SchemaWidget      = "x-niq-widget"
	SchemaSecretStore = "x-niq-secret-store"
	WidgetSecret      = "secret"
	WidgetOAuthDevice = "oauth_device"
)

// Request is the payload of an elicitation.request event.
type Request struct {
	Mode            string         `json:"mode"`
	Purpose         string         `json:"purpose,omitempty"`
	Message         string         `json:"message,omitempty"`
	RequestedSchema map[string]any `json:"requested_schema,omitempty"`
	URL             string         `json:"url,omitempty"`
	Presentation    map[string]any `json:"presentation,omitempty"`
	Context         map[string]any `json:"context,omitempty"`
	ExpiresAt       string         `json:"expires_at,omitempty"`
	// Ephemeral marks a request whose inbox state must stay in memory only
	// (e.g. credential flows whose worker-side state is itself memory-only).
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// Payload lowers r to the JSON-generic map carried by the bus.
func (r Request) Payload() map[string]any {
	out := map[string]any{"mode": r.Mode}
	if r.Purpose != "" {
		out["purpose"] = r.Purpose
	}
	if r.Message != "" {
		out["message"] = r.Message
	}
	if len(r.RequestedSchema) > 0 {
		out["requested_schema"] = r.RequestedSchema
	}
	if r.URL != "" {
		out["url"] = r.URL
	}
	if len(r.Presentation) > 0 {
		out["presentation"] = r.Presentation
	}
	if len(r.Context) > 0 {
		out["context"] = r.Context
	}
	if r.ExpiresAt != "" {
		out["expires_at"] = r.ExpiresAt
	}
	if r.Ephemeral {
		out["ephemeral"] = true
	}
	return out
}

// Response is the payload of an elicitation.response event. Content carries
// only non-secret form values, or references (e.g. vault://NAME) for fields
// explicitly marked as secret-backed.
type Response struct {
	Action    string         `json:"action"`
	Content   map[string]any `json:"content,omitempty"`
	Note      string         `json:"note,omitempty"`
	Timestamp int64          `json:"timestamp,omitempty"`
}

// Payload lowers r to the bus payload.
func (r Response) Payload() map[string]any {
	out := map[string]any{"action": r.Action}
	if len(r.Content) > 0 {
		out["content"] = r.Content
	}
	if r.Note != "" {
		out["note"] = r.Note
	}
	if r.Timestamp != 0 {
		out["timestamp"] = r.Timestamp
	}
	return out
}

// Entry is one parked elicitation in a human-facing inbox.
type Entry struct {
	ID        string `json:"id"` // elicitation/request id
	Requester string `json:"worker_id"`
	TraceID   string `json:"trace_id,omitempty"`
	// OriginWorkerID is the flat conversation attribution carried by the
	// request event; the response echoes it so the decision joins that
	// conversation even though the responder (usually the user worker) sends it.
	OriginWorkerID string `json:"origin_worker_id,omitempty"`

	Mode            string         `json:"mode"`
	Purpose         string         `json:"purpose,omitempty"`
	Message         string         `json:"message,omitempty"`
	RequestedSchema map[string]any `json:"requested_schema,omitempty"`
	URL             string         `json:"url,omitempty"`
	Presentation    map[string]any `json:"presentation,omitempty"`
	Context         map[string]any `json:"context,omitempty"`
	ExpiresAt       string         `json:"expires_at,omitempty"`
	Ephemeral       bool           `json:"ephemeral,omitempty"`

	Timestamp int64     `json:"timestamp"`
	Response  *Response `json:"response,omitempty"`
}

// EntryFromEvent projects an elicitation.request event into an inbox Entry.
func EntryFromEvent(evt event.Event) (*Entry, error) {
	if evt.Type != event.TypeElicitationRequest {
		return nil, fmt.Errorf("elicitation: event type %q is not a request", evt.Type)
	}
	p := evt.Payload
	if p == nil {
		return nil, fmt.Errorf("elicitation.request: payload is required")
	}
	mode, _ := p["mode"].(string)
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil, fmt.Errorf("elicitation.request: mode is required")
	}
	switch mode {
	case ModeDecision, ModeForm, ModeURL:
	default:
		return nil, fmt.Errorf("elicitation.request: unsupported mode %q", mode)
	}
	id := evt.RequestId
	if id == "" {
		id = evt.ID
	}
	if id == "" {
		return nil, fmt.Errorf("elicitation.request: request id is required")
	}
	if evt.WorkerId == "" {
		return nil, fmt.Errorf("elicitation.request: requester is required")
	}
	e := &Entry{
		ID:             id,
		Requester:      evt.WorkerId,
		TraceID:        evt.TraceID,
		OriginWorkerID: evt.OriginWorkerID,
		Mode:           mode,
		Timestamp:      evt.Timestamp,
	}
	if e.Timestamp == 0 {
		e.Timestamp = time.Now().UnixMilli()
	}
	e.Purpose, _ = p["purpose"].(string)
	e.Message, _ = p["message"].(string)
	e.URL, _ = p["url"].(string)
	e.ExpiresAt, _ = p["expires_at"].(string)
	e.Ephemeral, _ = p["ephemeral"].(bool)
	if m, ok := p["requested_schema"].(map[string]any); ok {
		e.RequestedSchema = cloneMap(m)
	}
	if m, ok := p["presentation"].(map[string]any); ok {
		e.Presentation = cloneMap(m)
	}
	if m, ok := p["context"].(map[string]any); ok {
		e.Context = cloneMap(m)
	}
	if mode == ModeForm && len(e.RequestedSchema) == 0 {
		return nil, fmt.Errorf("elicitation.request: form mode requires requested_schema")
	}
	if mode == ModeURL && e.URL == "" && stringField(e.Presentation, "verification_uri") == "" {
		return nil, fmt.Errorf("elicitation.request: url mode requires url")
	}
	return e, nil
}

// ResponseFromEvent parses an elicitation.response payload.
func ResponseFromEvent(evt event.Event) (Response, error) {
	p := evt.Payload
	if p == nil {
		return Response{}, fmt.Errorf("elicitation.response: payload is required")
	}
	action, _ := p["action"].(string)
	action = strings.TrimSpace(action)
	switch action {
	case ActionAccept, ActionDecline, ActionCancel:
	case "":
		return Response{}, fmt.Errorf("elicitation.response: action is required")
	default:
		return Response{}, fmt.Errorf("elicitation.response: invalid action %q", action)
	}
	resp := Response{Action: action}
	if raw, ok := p["content"]; ok && raw != nil {
		m, ok := raw.(map[string]any)
		if !ok {
			return Response{}, fmt.Errorf("elicitation.response: content must be an object")
		}
		resp.Content = cloneMap(m)
	}
	resp.Note, _ = p["note"].(string)
	if n, ok := numberInt64(p["timestamp"]); ok {
		resp.Timestamp = n
	}
	return resp, nil
}

// Clone returns a copy of e safe for handing to another owner.
func (e *Entry) Clone() *Entry {
	if e == nil {
		return nil
	}
	cp := *e
	cp.RequestedSchema = cloneMap(e.RequestedSchema)
	cp.Presentation = cloneMap(e.Presentation)
	cp.Context = cloneMap(e.Context)
	if e.Response != nil {
		r := *e.Response
		r.Content = cloneMap(e.Response.Content)
		cp.Response = &r
	}
	return &cp
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	// JSON round-trip yields independent nested maps/slices and keeps the
	// generic wire shape (numbers as float64 etc., same as the bus payload).
	raw, err := json.Marshal(in)
	if err != nil {
		out := make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
	}
	return out
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func numberInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}
