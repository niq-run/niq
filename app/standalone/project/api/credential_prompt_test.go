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
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/secret"
)

type promptBusHandle struct {
	mu       sync.Mutex
	prompts  []any
	requests []event.Event
	targets  []string
}

func (h *promptBusHandle) ID() string { return "user" }
func (h *promptBusHandle) Send(context.Context, event.Event, ...string) error {
	return nil
}
func (h *promptBusHandle) Broadcast(context.Context, event.Event) error { return nil }
func (h *promptBusHandle) Inbox() baseworker.Inbox                      { return nil }
func (h *promptBusHandle) Request(_ context.Context, target string, evt event.Event) (event.Event, error) {
	h.mu.Lock()
	h.requests = append(h.requests, evt)
	h.targets = append(h.targets, target)
	prompts := append([]any(nil), h.prompts...)
	h.mu.Unlock()
	reply := event.New(event.TypeRequestCompleted, "credential", map[string]any{})
	reply.RequestId = evt.RequestId
	switch evt.Type {
	case "credential.prompts.list":
		reply.Payload = map[string]any{"prompts": prompts}
	case "credential.prompt.complete":
		reply.Payload = map[string]any{
			"flow_id": evt.Payload["flow_id"], "status": evt.Payload["status"],
			"secret_ref": evt.Payload["secret_ref"],
		}
	}
	return reply, nil
}

func TestCredentialPromptEndpoints(t *testing.T) {
	store := credentials.New(t.TempDir())
	h := &promptBusHandle{prompts: []any{
		map[string]any{"kind": "token", "flow_id": "flow-1", "name": "token/api", "label": "API"},
	}}
	s := New(nil, nil, nil, nil, ":0", false)
	s.SetWorker(h)
	s.SetSecrets(store)

	// List returns pending prompts.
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
	h.mu.Lock()
	if len(h.targets) != 1 || h.targets[0] != "credential" || h.requests[0].Type != "credential.prompts.list" {
		t.Fatalf("ask target/event = %v %v", h.targets, h.requests)
	}
	h.mu.Unlock()

	// Submit writes the token directly to the store and sends only the ref.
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
	var complete event.Event
	for _, e := range h.requests {
		if e.Type == "credential.prompt.complete" {
			complete = e
		}
	}
	h.mu.Unlock()
	if complete.Type == "" {
		t.Fatal("no prompt.complete event sent")
	}
	if complete.Payload["flow_id"] != "flow-1" || complete.Payload["status"] != "saved" || complete.Payload["secret_ref"] != "vault://token/api" {
		t.Fatalf("complete payload = %#v", complete.Payload)
	}
	raw, _ := json.Marshal(complete.Payload)
	if strings.Contains(string(raw), "tok-secret-123") {
		t.Fatalf("token value leaked over the bus event: %s", raw)
	}

	// Reusing an existing token secret only passes its reference.
	if err := store.PutEntry("manual/existing", &secret.Secret{
		Kind: secret.KindToken, Data: map[string]any{"value": "existing-secret"},
	}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.prompts = []any{map[string]any{"kind": "token", "flow_id": "flow-2", "name": "token/other"}}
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

	// Cancel sends a cancelled completion.
	req = httptest.NewRequest(http.MethodPost, "/api/credentials/prompts/flow-2/cancel", strings.NewReader(`{}`))
	req.SetPathValue("id", "flow-2")
	rec = httptest.NewRecorder()
	s.handleCredentialPromptCancel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d: %s", rec.Code, rec.Body.String())
	}

	// Missing value/ref is rejected, unknown prompt is 404.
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
	h := &promptBusHandle{prompts: []any{
		map[string]any{"kind": "oauth", "flow_id": "flow-o", "name": "oauth/demo", "user_code": "ABCD"},
	}}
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
