package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/secret"
)

type promptUserWorker struct {
	mu          sync.Mutex
	pending     []*elicitation.Entry
	responses   []elicitation.Response
	responseIDs []string
}

func (h *promptUserWorker) ID() string { return "user" }
func (h *promptUserWorker) Send(context.Context, event.Event, ...string) error {
	return nil
}
func (h *promptUserWorker) Broadcast(context.Context, event.Event) error { return nil }
func (h *promptUserWorker) Request(context.Context, string, event.Event) (event.Event, error) {
	return event.Event{}, nil
}
func (h *promptUserWorker) PendingElicitations() []*elicitation.Entry {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*elicitation.Entry, 0, len(h.pending))
	for _, e := range h.pending {
		out = append(out, e.Clone())
	}
	return out
}
func (h *promptUserWorker) DecidedElicitations() []*elicitation.Entry { return nil }
func (h *promptUserWorker) ElicitationByID(id string) (*elicitation.Entry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.pending {
		if e.ID == id {
			return e.Clone(), true
		}
	}
	return nil, false
}
func (h *promptUserWorker) RespondElicitation(_ context.Context, id string, resp elicitation.Response) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, e := range h.pending {
		if e.ID == id {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			h.responseIDs = append(h.responseIDs, id)
			h.responses = append(h.responses, resp)
			return nil
		}
	}
	return errUnknownElicitation
}

var errUnknownElicitation = &elicitationError{"unknown elicitation"}

type elicitationError struct{ msg string }

func (e *elicitationError) Error() string { return e.msg }

func tokenEntry(id, name string) *elicitation.Entry {
	return &elicitation.Entry{
		ID:        id,
		Requester: "credential",
		Mode:      elicitation.ModeForm,
		Purpose:   elicitation.PurposeCredentialToken,
		Context:   map[string]any{"kind": "token", "name": name, "label": "API"},
		Ephemeral: true,
	}
}

func TestCredentialPromptEndpoints(t *testing.T) {
	store := credentials.New(t.TempDir())
	h := &promptUserWorker{pending: []*elicitation.Entry{tokenEntry("flow-1", "token/api")}}
	s := New(nil, nil, nil, nil, ":0", false)
	s.SetWorker(h)
	s.SetSecrets(store)

	// List projects the user worker's local elicitation inbox, with no bus call.
	rec := httptest.NewRecorder()
	s.handleCredentialPrompts(rec, httptest.NewRequest(http.MethodGet, "/api/credentials/prompts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Prompts []map[string]any `json:"prompts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Prompts) != 1 || listed.Prompts[0]["flow_id"] != "flow-1" || listed.Prompts[0]["name"] != "token/api" {
		t.Fatalf("listed prompts = %#v", listed)
	}

	// Submit writes the token directly to the store, then answers the
	// elicitation through the user worker with only the brand-new reference.
	req := httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-1/submit",
		strings.NewReader(`{"value":"tok-secret-123"}`))
	req.SetPathValue("id", "flow-1")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d: %s", rec.Code, rec.Body.String())
	}
	entry, err := store.GetEntry("token/api")
	if err != nil {
		t.Fatalf("stored token missing: %v", err)
	}
	if v, ok := secret.TokenValue(entry); !ok || v != "tok-secret-123" {
		t.Fatalf("stored entry = %#v", entry)
	}
	h.mu.Lock()
	if len(h.responses) != 1 || h.responseIDs[0] != "flow-1" {
		h.mu.Unlock()
		t.Fatalf("responses = %#v ids=%v", h.responses, h.responseIDs)
	}
	resp := h.responses[0]
	h.mu.Unlock()
	if resp.Action != elicitation.ActionAccept || resp.Content["secret_ref"] != "vault://token/api" {
		t.Fatalf("response = %+v", resp)
	}
	raw, _ := json.Marshal(resp)
	if strings.Contains(string(raw), "tok-secret-123") {
		t.Fatalf("token value leaked over the bus response: %s", raw)
	}
	if got := h.PendingElicitations(); len(got) != 0 {
		t.Fatalf("submitted prompt still parked in user inbox: %#v", got)
	}

	// Reusing an existing token secret only passes its reference.
	if err := store.PutEntry("manual/existing", &secret.Secret{
		Kind: secret.KindToken, Data: map[string]any{"value": "existing-secret"},
	}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.pending = []*elicitation.Entry{tokenEntry("flow-2", "token/other")}
	h.mu.Unlock()
	req = httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-2/submit",
		strings.NewReader(`{"secret_ref":"vault://manual/existing"}`))
	req.SetPathValue("id", "flow-2")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit existing status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.Has("token/other") {
		t.Fatal("choosing an existing secret must not duplicate it under the target name")
	}

	// Cancel sends a cancel action response.
	h.mu.Lock()
	h.pending = []*elicitation.Entry{tokenEntry("flow-cancel", "token/other")}
	h.responses = nil
	h.responseIDs = nil
	h.mu.Unlock()
	req = httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-cancel/cancel", strings.NewReader(`{}`))
	req.SetPathValue("id", "flow-cancel")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptCancel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d: %s", rec.Code, rec.Body.String())
	}
	h.mu.Lock()
	if len(h.responses) != 1 || h.responses[0].Action != elicitation.ActionCancel {
		h.mu.Unlock()
		t.Fatalf("cancel response = %#v", h.responses)
	}
	h.mu.Unlock()

	// Missing value/ref is rejected, unknown prompt is 404.
	h.mu.Lock()
	h.pending = []*elicitation.Entry{tokenEntry("flow-2", "token/other")}
	h.mu.Unlock()
	req = httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-2/submit", strings.NewReader(`{}`))
	req.SetPathValue("id", "flow-2")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptSubmit(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty submit status = %d, want 400", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/unknown/submit", strings.NewReader(`{"value":"x"}`))
	req.SetPathValue("id", "unknown")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptSubmit(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown submit status = %d, want 404", rec.Code)
	}
}

func TestCredentialPromptSubmitRejectsNonTokenPrompt(t *testing.T) {
	h := &promptUserWorker{pending: []*elicitation.Entry{{
		ID: "flow-o", Requester: "credential", Mode: elicitation.ModeURL,
		Purpose: elicitation.PurposeCredentialOAuthDevice, Ephemeral: true,
		Context: map[string]any{"kind": "oauth", "name": "oauth/demo", "user_code": "ABCD"},
	}}}
	s := New(nil, nil, nil, nil, ":0", false)
	s.SetWorker(h)
	s.SetSecrets(credentials.New(t.TempDir()))
	req := httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-o/submit", strings.NewReader(`{"value":"x"}`))
	req.SetPathValue("id", "flow-o")
	rec := httptest.NewRecorder()
	s.handleCredentialPromptSubmit(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oauth submit status = %d, want 400", rec.Code)
	}
}

func TestElicitationEndpoints(t *testing.T) {
	h := &promptUserWorker{pending: []*elicitation.Entry{{
		ID: "dec-1", Requester: "ws", Mode: elicitation.ModeDecision,
		Purpose: elicitation.PurposeWorkspaceApproval,
		Context: map[string]any{"action": "mount.add", "path": "/tmp/x", "origin": "niq"},
	}, tokenEntry("tok-1", "token/a")}}
	s := New(nil, nil, nil, nil, ":0", false)
	s.SetWorker(h)
	rec := httptest.NewRecorder()
	s.handleElicitations(rec, httptest.NewRequest(http.MethodGet, "/api/elicitations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET elicitations: %d %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Pending []*elicitation.Entry `json:"pending"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Pending) != 2 || listed.Pending[0].ID != "dec-1" {
		t.Fatalf("pending = %#v", listed.Pending)
	}
	// A decision can be answered through the generic endpoint.
	req := httptest.NewRequest(http.MethodPost, "/api/elicitations/dec-1/respond", strings.NewReader(`{"action":"accept","note":"ok"}`))
	req.SetPathValue("id", "dec-1")
	rec = httptest.NewRecorder()
	s.handleElicitationRespond(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("respond decision: %d %s", rec.Code, rec.Body.String())
	}
	// Credential token prompts must use the secret-writing endpoint.
	req = httptest.NewRequest(http.MethodPost, "/api/elicitations/tok-1/respond", strings.NewReader(`{"action":"accept"}`))
	req.SetPathValue("id", "tok-1")
	rec = httptest.NewRecorder()
	s.handleElicitationRespond(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("generic token response status = %d, want 400", rec.Code)
	}
}
