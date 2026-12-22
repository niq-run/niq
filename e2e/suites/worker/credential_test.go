//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
)

// unwrapResult returns the worker reply payload, tolerating both the direct
// map shape and the legacy {"result": {...}} envelope.
func unwrapResult(t *testing.T, evt event.Event) map[string]any {
	t.Helper()
	raw, err := json.Marshal(evt.Payload)
	if err != nil {
		t.Fatalf("marshal reply payload: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode reply payload: %v\n%s", err, raw)
	}
	if nested, ok := out["result"].(map[string]any); ok {
		return nested
	}
	return out
}

func streamPayloads(stream interface{ Events() []event.Event }) []string {
	evts := stream.Events()
	out := make([]string, 0, len(evts))
	for _, evt := range evts {
		out = append(out, payloadOf(evt))
	}
	return out
}

func assertNoBusLeak(t *testing.T, stream interface{ Events() []event.Event }, secrets ...string) {
	t.Helper()
	for _, payload := range streamPayloads(stream) {
		for _, secret := range secrets {
			if strings.Contains(payload, secret) {
				t.Fatalf("secret %q leaked into a bus event: %s", secret, payload)
			}
		}
	}
}

// TestE2ECredentialTokenPromptAndOAuthClientCredentials drives the real
// credential worker through the project API: a missing token raises a prompt
// (metadata only), the API submit writes the token directly to the vault, the
// completion event carries only the reference, and the stored token secret is
// then resolved locally for an OAuth client_credentials exchange. None of the
// secret values appear on the bus.
func TestE2ECredentialTokenPromptAndOAuthClientCredentials(t *testing.T) {
	t.Parallel()
	s, g, project := newProject(t)
	stream := g.Watch(t, project, "")

	const tokenName = "token/e2e"
	const tokenValue = "tok-e2e-secret-value"

	reqID := sendEvent(t, g, project, "credential", "credential.ensure", map[string]any{
		"kind":   "token",
		"name":   tokenName,
		"label":  "E2E Token",
		"reason": "e2e credential prompt",
	})
	reply := stream.Await(t, "credential.ensure pending reply", 15*time.Second, repliesTo(reqID))
	ensure := unwrapResult(t, reply)
	if ensure["status"] != "pending" || ensure["flow_id"] == "" {
		t.Fatalf("ensure missing token = %#v, want pending flow", ensure)
	}
	// The credential worker proactively parked the prompt on the user worker;
	// no polling request should exist on the bus.
	stream.Await(t, "credential token elicitation.request", 5*time.Second, func(evt event.Event) bool {
		return evt.Type == event.TypeElicitationRequest && containsText(payloadOf(evt), elicitation.PurposeCredentialToken)
	})

	// The WebUI prompt list exposes display metadata only.
	code, body := g.Get(t, "/p/"+project+"/api/credentials/prompts")
	if code != http.StatusOK {
		t.Fatalf("GET credential prompts: %d %s", code, body)
	}
	var listed struct {
		Prompts []map[string]any `json:"prompts"`
	}
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatalf("decode credential prompts: %v\n%s", err, body)
	}
	if len(listed.Prompts) != 1 {
		t.Fatalf("credential prompts = %#v, want 1 pending prompt", listed.Prompts)
	}
	for _, evt := range stream.Events() {
		if evt.Type == "credential.prompts.list" {
			t.Fatalf("GET credential prompts queried the bus: %s", payloadOf(evt))
		}
	}
	prompt := listed.Prompts[0]
	if prompt["flow_id"] == "" || prompt["kind"] != "token" || prompt["name"] != tokenName || prompt["label"] != "E2E Token" {
		t.Fatalf("prompt = %#v", prompt)
	}
	if !containsText(body, "pending") && !containsText(payloadOf(reply), "pending") {
		t.Fatalf("prompt status missing: %s", body)
	}

	// The user's submission is written directly to the vault and only the
	// secret_ref crosses the bus completion event.
	flowID, _ := prompt["flow_id"].(string)
	code, body = g.PostJSON(t, "/p/"+project+"/api/credentials/prompts/"+flowID+"/submit", map[string]any{
		"value": tokenValue,
	})
	if code != http.StatusOK {
		t.Fatalf("submit credential prompt: %d %s", code, body)
	}
	var submitted struct {
		FlowID    string `json:"flow_id"`
		SecretRef string `json:"secret_ref"`
	}
	if err := json.Unmarshal([]byte(body), &submitted); err != nil {
		t.Fatalf("decode submit reply: %v\n%s", err, body)
	}
	if submitted.FlowID != flowID || submitted.SecretRef != "vault://"+tokenName {
		t.Fatalf("submit reply = %+v, want flow %s and vault://%s", submitted, flowID, tokenName)
	}
	completed := stream.Await(t, "elicitation.response event", 10*time.Second, func(evt event.Event) bool {
		return evt.Type == event.TypeElicitationResponse &&
			evt.WorkerId == "user" &&
			containsText(payloadOf(evt), "vault://"+tokenName)
	})
	if strings.Contains(payloadOf(completed), tokenValue) {
		t.Fatalf("token value leaked in elicitation response: %s", payloadOf(completed))
	}
	stream.Await(t, "elicitation.dismiss", 5*time.Second, func(evt event.Event) bool {
		return evt.Type == event.TypeElicitationDismiss && containsText(payloadOf(evt), flowID)
	})

	// The vault now holds the structured kind=token envelope, owner-only.
	vaultPath := filepath.Join(s.Home, "common", "vault", filepath.FromSlash(tokenName))
	vaultRaw, ok := s.ReadFile(filepath.Join("common", "vault", filepath.FromSlash(tokenName)))
	if !ok {
		t.Fatalf("vault entry missing at %s", vaultPath)
	}
	var stored struct {
		Schema string         `json:"schema"`
		Kind   string         `json:"kind"`
		Data   map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(vaultRaw), &stored); err != nil {
		t.Fatalf("decode vault entry: %v\n%s", err, vaultRaw)
	}
	if stored.Schema != "niq.secret.v1" || stored.Kind != "token" || stored.Data["value"] != tokenValue {
		t.Fatalf("stored token entry = %#v", stored)
	}
	if info, err := os.Stat(vaultPath); err != nil {
		t.Fatalf("stat vault entry: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("vault entry mode = %v, want 0600", info.Mode().Perm())
	}

	// The pending prompt is resolved, and ensure is now ready with the ref.
	code, body = g.Get(t, "/p/"+project+"/api/credentials/prompts")
	if code != http.StatusOK {
		t.Fatalf("GET credential prompts after submit: %d %s", code, body)
	}
	listed.Prompts = nil
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatalf("decode prompts after submit: %v\n%s", err, body)
	}
	if len(listed.Prompts) != 0 {
		t.Fatalf("resolved prompt still listed: %#v", listed.Prompts)
	}
	reqID = sendEvent(t, g, project, "credential", "credential.ensure", map[string]any{
		"kind": "token", "name": tokenName,
	})
	reply = stream.Await(t, "credential.ensure ready reply", 15*time.Second, repliesTo(reqID))
	ensure = unwrapResult(t, reply)
	if ensure["status"] != "ready" || ensure["secret_ref"] != "vault://"+tokenName {
		t.Fatalf("ensure existing token = %#v, want ready vault://%s", ensure, tokenName)
	}

	// OAuth client_credentials uses the vault token as its client secret
	// reference and stores the returned bundle as kind=oauth.
	forms := make(chan url.Values, 1)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		forms <- r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "oauth-e2e-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer stub.Close()

	const oauthName = "oauth/e2e-cc"
	reqID = sendEvent(t, g, project, "credential", "credential.ensure", map[string]any{
		"kind":              "oauth",
		"name":              oauthName,
		"provider":          "e2e",
		"grant":             "client_credentials",
		"token_endpoint":    stub.URL + "/token",
		"client_id":         "e2e-client",
		"client_secret_ref": "vault://" + tokenName,
		"scopes":            []any{"api.read"},
	})
	reply = stream.Await(t, "credential.ensure oauth reply", 15*time.Second, repliesTo(reqID))
	ensure = unwrapResult(t, reply)
	if ensure["status"] != "ready" || ensure["secret_ref"] != "vault://"+oauthName {
		t.Fatalf("oauth ensure = %#v, want ready vault://%s", ensure, oauthName)
	}

	select {
	case form := <-forms:
		if form.Get("grant_type") != "client_credentials" || form.Get("client_id") != "e2e-client" ||
			form.Get("client_secret") != tokenValue || form.Get("scope") != "api.read" {
			t.Fatalf("oauth token form = %v", form)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("oauth token endpoint was never called")
	}

	oauthRaw, ok := s.ReadFile(filepath.Join("common", "vault", filepath.FromSlash(oauthName)))
	if !ok {
		t.Fatalf("oauth vault entry missing")
	}
	var oauthStored struct {
		Kind string         `json:"kind"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(oauthRaw), &oauthStored); err != nil {
		t.Fatalf("decode oauth vault entry: %v\n%s", err, oauthRaw)
	}
	tokens, _ := oauthStored.Data["tokens"].(map[string]any)
	if oauthStored.Kind != "oauth" || tokens["access_token"] != "oauth-e2e-access-token" {
		t.Fatalf("stored oauth entry = %#v", oauthStored)
	}

	// Neither the pasted token nor the OAuth access token appeared on the bus,
	// and polling never issued credential.prompts.list.
	time.Sleep(50 * time.Millisecond) // let the SSE handler flush the last reply
	assertNoBusLeak(t, stream, tokenValue, "oauth-e2e-access-token")
	for _, evt := range stream.Events() {
		if evt.Type == "credential.prompts.list" {
			t.Fatalf("credential prompts polling leaked to the bus: %s", payloadOf(evt))
		}
	}
}
