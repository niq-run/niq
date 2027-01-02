package credential

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/secret"
)

type captureChannel struct {
	mu   sync.Mutex
	sent []event.Event
	ack  func(event.Event)
}

func (c *captureChannel) ID() string { return "capture" }
func (c *captureChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	ack := c.ack
	c.mu.Unlock()
	if ack != nil {
		go ack(evt)
	}
	return nil
}
func (c *captureChannel) Broadcast(context.Context, event.Event) error { return nil }
func (c *captureChannel) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (c *captureChannel) Close() error { return nil }

func (c *captureChannel) reply(t *testing.T, requestID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i := len(c.sent) - 1; i >= 0; i-- {
			evt := c.sent[i]
			if evt.RequestId == requestID && (evt.Type == event.TypeRequestCompleted || evt.Type == event.TypeRequestFailed) {
				c.mu.Unlock()
				if evt.Type == event.TypeRequestFailed {
					msg, _ := evt.Payload["error"].(string)
					t.Fatalf("request %s failed: %s", requestID, msg)
				}
				return evt.Payload
			}
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no reply for request %s", requestID)
	return nil
}

func (c *captureChannel) replyFailed(t *testing.T, requestID string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i := len(c.sent) - 1; i >= 0; i-- {
			evt := c.sent[i]
			if evt.RequestId == requestID && evt.Type == event.TypeRequestFailed {
				c.mu.Unlock()
				msg, _ := evt.Payload["error"].(string)
				return msg
			}
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no failure reply for request %s", requestID)
	return ""
}

func (c *captureChannel) findSent(pred func(event.Event) bool) (event.Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, evt := range c.sent {
		if pred(evt) {
			return evt, true
		}
	}
	return event.Event{}, false
}

func newTestWorker(t *testing.T, resolve func(string) string) (*Worker, *captureChannel, *credentials.Store) {
	t.Helper()
	store := credentials.New(t.TempDir())
	ch := &captureChannel{}
	if resolve == nil {
		resolve = store.Resolve
	}
	w := New(Config{
		ID:      "credential",
		Events:  ch,
		Secrets: store,
		Resolve: resolve,
	})
	// The user worker's immediate "received" ack for elicitation.request.
	ch.ack = func(evt event.Event) {
		if evt.Type != event.TypeElicitationRequest || evt.RequestId == "" {
			return
		}
		ack := event.New(event.TypeRequestCompleted, "user", map[string]any{
			"elicitation_id": evt.RequestId,
			"status":         "received",
		})
		ack.RequestId = evt.RequestId
		ack.TraceID = evt.TraceID
		w.Step(ack)
	}
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })
	return w, ch, store
}

func ensure(t *testing.T, w *Worker, ch *captureChannel, rid string, payload map[string]any) map[string]any {
	t.Helper()
	evt := event.New(EvtEnsure, "mcp", payload)
	evt.RequestId = rid
	w.handleEnsure(context.Background(), evt)
	return ch.reply(t, rid)
}

func respondPrompt(w *Worker, flowID string, resp elicitation.Response) {
	evt := event.New(event.TypeElicitationResponse, "user", resp.Payload())
	evt.RequestId = flowID
	w.handleElicitationResponse(context.Background(), evt)
}

func TestEnsureTokenPromptReusesStore(t *testing.T) {
	w, ch, store := newTestWorker(t, nil)

	// A manually configured token is used directly, without any prompt/flow.
	if err := store.PutEntry("manual/api", &secret.Secret{
		Kind: secret.KindToken, Data: map[string]any{"value": "manual-token"},
	}); err != nil {
		t.Fatal(err)
	}
	ready := ensure(t, w, ch, "manual", map[string]any{"kind": "token", "name": "manual/api"})
	if ready["status"] != "ready" || ready["secret_ref"] != "vault://manual/api" {
		t.Fatalf("manual ensure = %#v", ready)
	}

	// Missing token: create a pending prompt and list it (metadata only).
	pending := ensure(t, w, ch, "prompt", map[string]any{
		"kind": "token", "name": "token/notion", "label": "Notion", "provider": "notion", "reason": "MCP server auth",
	})
	if pending["status"] != "pending" || pending["kind"] != "token" {
		t.Fatalf("ensure missing token = %#v", pending)
	}
	flowID, _ := pending["flow_id"].(string)
	if flowID == "" {
		t.Fatalf("missing flow_id: %#v", pending)
	}
	// The prompt action was submitted to the user worker as an elicitation
	// request (and acked by the fake channel helper in newTestWorker).
	promptReq, ok := ch.findSent(func(e event.Event) bool {
		return e.Type == event.TypeElicitationRequest && e.RequestId == flowID
	})
	if !ok {
		t.Fatal("elicitation.request was not sent to the user worker")
	}
	if promptReq.Payload["mode"] != elicitation.ModeForm || promptReq.Payload["purpose"] != elicitation.PurposeCredentialToken || promptReq.Payload["ephemeral"] != true {
		t.Fatalf("token elicitation payload = %#v", promptReq.Payload)
	}
	ctxMap, _ := promptReq.Payload["context"].(map[string]any)
	if ctxMap["name"] != "token/notion" || ctxMap["label"] != "Notion" {
		t.Fatalf("token elicitation context = %#v", ctxMap)
	}
	schema, _ := promptReq.Payload["requested_schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	field, _ := props["token"].(map[string]any)
	if field[elicitation.SchemaWidget] != elicitation.WidgetSecret || field[elicitation.SchemaSecretStore] != "token/notion" {
		t.Fatalf("token schema field = %#v", field)
	}
	rawPrompt, _ := json.Marshal(promptReq.Payload)
	for _, forbidden := range []string{"ntn_secret", "device_code", "client_secret", "access_token"} {
		if strings.Contains(string(rawPrompt), forbidden) {
			t.Fatalf("token elicitation leaked %q: %s", forbidden, rawPrompt)
		}
	}

	// The WebUI/API writes the token to the store directly, then responds with
	// only the reference over the bus.
	if err := store.PutEntry("token/notion", &secret.Secret{
		Kind: secret.KindToken, Data: map[string]any{"value": "ntn_secret"},
	}); err != nil {
		t.Fatal(err)
	}
	respondPrompt(w, flowID, elicitation.Response{
		Action:  elicitation.ActionAccept,
		Content: map[string]any{"secret_ref": "vault://token/notion"},
	})
	if _, ok := ch.findSent(func(e event.Event) bool {
		return e.Type == event.TypeElicitationDismiss && e.Payload["elicitation_id"] == flowID && e.Payload["status"] == flowCompleted
	}); !ok {
		t.Fatal("elicitation.dismiss was not sent after completion")
	}
	if f := w.getFlow(flowID); f == nil || f.Status != flowCompleted || f.SecretRef != "vault://token/notion" {
		t.Fatalf("flow after response = %+v", f)
	}
	ready = ensure(t, w, ch, "ready", map[string]any{"kind": "token", "name": "token/notion"})
	if ready["status"] != "ready" || ready["secret_ref"] != "vault://token/notion" {
		t.Fatalf("ensure after prompt = %#v", ready)
	}
	entry, err := store.GetEntry("token/notion")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := secret.TokenValue(entry); !ok || v != "ntn_secret" {
		t.Fatalf("stored token = %#v", entry)
	}

	// force_refresh produces a new prompt; cancel resolves it as cancelled.
	force := ensure(t, w, ch, "force", map[string]any{"kind": "token", "name": "token/notion", "force_refresh": true})
	if force["status"] != "pending" || force["flow_id"] == flowID {
		t.Fatalf("force ensure = %#v", force)
	}
	forceID := force["flow_id"].(string)
	respondPrompt(w, forceID, elicitation.Response{Action: elicitation.ActionCancel})
	if f := w.getFlow(forceID); f == nil || f.Status != flowCancelled {
		t.Fatalf("flow after cancel = %+v", f)
	}
	// Cancelled prompt doesn't remove the existing valid token.
	ready = ensure(t, w, ch, "after-cancel", map[string]any{"kind": "token", "name": "token/notion"})
	if ready["status"] != "ready" {
		t.Fatalf("after cancel = %#v", ready)
	}
}

func TestElicitationResponseRequiresTokenSecret(t *testing.T) {
	w, ch, store := newTestWorker(t, nil)
	p := ensure(t, w, ch, "p1", map[string]any{"kind": "token", "name": "token/x"})
	flowID := p["flow_id"].(string)
	respondPrompt(w, flowID, elicitation.Response{
		Action:  elicitation.ActionAccept,
		Content: map[string]any{"secret_ref": "vault://token/x"},
	})
	if f := w.getFlow(flowID); f == nil || f.Status != flowPending {
		t.Fatalf("missing secret completed flow: %+v", f)
	}
	if _, ok := ch.findSent(func(e event.Event) bool {
		return e.Type == event.TypeElicitationDismiss && e.Payload["elicitation_id"] == flowID
	}); ok {
		t.Fatal("missing secret sent a dismiss")
	}
	// Wrong kind is rejected too.
	if err := store.PutEntry("token/x", &secret.Secret{
		Kind: secret.KindOAuth, Data: map[string]any{"tokens": map[string]any{"access_token": "x"}},
	}); err != nil {
		t.Fatal(err)
	}
	respondPrompt(w, flowID, elicitation.Response{
		Action:  elicitation.ActionAccept,
		Content: map[string]any{"secret_ref": "vault://token/x"},
	})
	if f := w.getFlow(flowID); f == nil || f.Status != flowPending {
		t.Fatalf("wrong kind completed flow: %+v", f)
	}
}

func TestOAuthDeviceFlowStoreRefreshAndPrompts(t *testing.T) {
	var mu sync.Mutex
	var forms []map[string]string
	release := make(chan struct{})
	// Close the hold on any exit: a failed assertion before the explicit
	// release would otherwise leave the first poll's handler blocked on the
	// channel and `defer srv.Close()` waiting for it until the test times out.
	var releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseNow()
	tokenCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		if r.URL.Path == "/device" {
			mu.Lock()
			forms = append(forms, form)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "device-secret-XYZ",
				"user_code":                 "ABCD-1234",
				"verification_uri":          "https://verify.example/device",
				"verification_uri_complete": "https://verify.example/device?code=ABCD-1234",
				"expires_in":                600,
				"interval":                  1,
			})
			return
		}
		mu.Lock()
		forms = append(forms, form)
		tokenCalls++
		call := tokenCalls
		mu.Unlock()
		if form["grant_type"] == "urn:ietf:params:oauth:grant-type:device_code" {
			if call == 1 {
				<-release // hold the first poll so the pending prompt is observable
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access-1", "token_type": "Bearer",
				"refresh_token": "refresh-1", "expires_in": 1, "scope": "read write",
			})
			return
		}
		if form["grant_type"] == "refresh_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access-2", "token_type": "Bearer",
				"refresh_token": "refresh-2", "expires_in": 3600, "scope": "read write",
			})
			return
		}
		http.Error(w, "bad grant", http.StatusBadRequest)
	}))
	defer srv.Close()

	var resolveCalls []string
	w, ch, store := newTestWorker(t, func(v string) string {
		resolveCalls = append(resolveCalls, v)
		if v == "vault://oauth/client-secret" {
			return "client-shh"
		}
		return v
	})

	pending := ensure(t, w, ch, "oauth", map[string]any{
		"kind": "oauth", "name": "oauth/demo", "provider": "demo", "label": "Demo",
		"resource": srv.URL + "/mcp", "issuer": srv.URL,
		"device_authorization_endpoint": srv.URL + "/device",
		"token_endpoint":                srv.URL + "/token",
		"client_id":                     "client-1",
		"client_secret_ref":             "vault://oauth/client-secret",
		"scopes":                        []any{"read", "write"},
	})
	if pending["status"] != "pending" || pending["kind"] != "oauth" || pending["user_code"] != "ABCD-1234" || pending["verification_uri"] != "https://verify.example/device" {
		t.Fatalf("pending oauth = %#v", pending)
	}
	flowID := pending["flow_id"].(string)

	// OAuth device prompt is a URL-mode elicitation with safe presentation only.
	promptReq, ok := ch.findSent(func(e event.Event) bool {
		return e.Type == event.TypeElicitationRequest && e.RequestId == flowID
	})
	if !ok {
		t.Fatal("oauth elicitation.request not sent")
	}
	if promptReq.Payload["mode"] != elicitation.ModeURL || promptReq.Payload["purpose"] != elicitation.PurposeCredentialOAuthDevice || promptReq.Payload["ephemeral"] != true {
		t.Fatalf("oauth elicitation payload = %#v", promptReq.Payload)
	}
	pres, _ := promptReq.Payload["presentation"].(map[string]any)
	if pres["kind"] != elicitation.WidgetOAuthDevice || pres["user_code"] != "ABCD-1234" || pres["flow_id"] != flowID {
		t.Fatalf("oauth presentation = %#v", pres)
	}
	raw, _ := json.Marshal(promptReq.Payload)
	for _, forbidden := range []string{"device-secret-XYZ", "client-shh", "access-1", "refresh-1"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("oauth elicitation leaked %q: %s", forbidden, raw)
		}
	}

	// Same pending flow returned for a duplicate ensure.
	again := ensure(t, w, ch, "oauth-again", map[string]any{
		"kind": "oauth", "name": "oauth/demo", "token_endpoint": srv.URL + "/token", "client_id": "client-1",
	})
	if again["flow_id"] != flowID || again["status"] != "pending" {
		t.Fatalf("duplicate ensure = %#v", again)
	}

	mu.Lock()
	// Polls may already have reached the token endpoint by the time the
	// prompt is observed (pollDevice's first exchange is immediate); assert on
	// the device-authorization request(s) only — they carry no grant_type.
	var deviceForms []map[string]string
	for _, f := range forms {
		if f["grant_type"] == "" {
			deviceForms = append(deviceForms, f)
		}
	}
	if len(deviceForms) != 1 {
		mu.Unlock()
		t.Fatalf("device authorization calls = %d", len(deviceForms))
	}
	df := deviceForms[0]
	mu.Unlock()
	if df["client_id"] != "client-1" || df["scope"] != "read write" || df["resource"] != srv.URL+"/mcp" || df["client_secret"] != "client-shh" {
		t.Fatalf("device form = %#v", df)
	}
	if len(resolveCalls) == 0 || resolveCalls[0] != "vault://oauth/client-secret" {
		t.Fatalf("resolve calls = %v", resolveCalls)
	}

	releaseNow()
	// Wait for the token exchange to land in the store.
	deadline := time.Now().Add(3 * time.Second)
	var entry *secret.Secret
	for time.Now().Before(deadline) {
		if e, err := store.GetEntry("oauth/demo"); err == nil {
			entry = e
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if entry == nil || entry.Kind != secret.KindOAuth {
		t.Fatalf("oauth secret not stored: %#v", entry)
	}
	tokens, _ := secret.OAuthTokens(entry)
	if tokens["access_token"] != "access-1" || tokens["refresh_token"] != "refresh-1" {
		t.Fatalf("tokens = %#v", tokens)
	}
	if tokens["expires_at"] == nil {
		t.Fatalf("expires_at missing: %#v", tokens)
	}
	client, _ := entry.Data["client"].(map[string]any)
	if client["client_id"] != "client-1" || client["client_secret"] != "client-shh" {
		t.Fatalf("stored client = %#v", client)
	}
	if entry.Data["resource"] != srv.URL+"/mcp" || entry.Data["issuer"] != srv.URL {
		t.Fatalf("stored oauth metadata = %#v", entry.Data)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := ch.findSent(func(e event.Event) bool {
			return e.Type == event.TypeElicitationDismiss && e.Payload["elicitation_id"] == flowID
		}); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := ch.findSent(func(e event.Event) bool {
		return e.Type == event.TypeElicitationDismiss && e.Payload["elicitation_id"] == flowID
	}); !ok {
		t.Fatal("oauth elicitation.dismiss was not sent after device completion")
	}

	// expires_in=1 is inside the 30s refresh skew, so the next ensure refreshes
	// in place and returns ready without a new device flow.
	ready := ensure(t, w, ch, "refresh", map[string]any{
		"kind": "oauth", "name": "oauth/demo",
		"resource": srv.URL + "/mcp", "issuer": srv.URL,
		"device_authorization_endpoint": srv.URL + "/device",
		"token_endpoint":                srv.URL + "/token",
		"client_id":                     "client-1", "client_secret_ref": "vault://oauth/client-secret",
	})
	if ready["status"] != "ready" || ready["secret_ref"] != "vault://oauth/demo" {
		t.Fatalf("ensure after expiry = %#v", ready)
	}
	entry, _ = store.GetEntry("oauth/demo")
	tokens, _ = secret.OAuthTokens(entry)
	if tokens["access_token"] != "access-2" || tokens["refresh_token"] != "refresh-2" {
		t.Fatalf("refreshed tokens = %#v", tokens)
	}
	mu.Lock()
	if len(forms) < 3 || forms[0]["grant_type"] != "" || forms[1]["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code" ||
		forms[2]["grant_type"] != "refresh_token" || forms[2]["refresh_token"] != "refresh-1" || forms[2]["client_secret"] != "client-shh" {
		t.Fatalf("token forms = %#v", forms)
	}
	mu.Unlock()

	// ensure now returns ready directly.
	ready2 := ensure(t, w, ch, "ready2", map[string]any{"kind": "oauth", "name": "oauth/demo"})
	if ready2["status"] != "ready" {
		t.Fatalf("ready ensure = %#v", ready2)
	}
}

func TestOAuthClientCredentialsFlow(t *testing.T) {
	var gotForm map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = map[string]string{
			"grant_type": r.PostForm.Get("grant_type"), "client_id": r.PostForm.Get("client_id"),
			"client_secret": r.PostForm.Get("client_secret"), "scope": r.PostForm.Get("scope"),
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "cc-token", "token_type": "Bearer", "expires_in": 3600})
	}))
	defer srv.Close()
	w, ch, store := newTestWorker(t, func(v string) string {
		if v == "vault://cc/secret" {
			return "cc-secret"
		}
		return v
	})
	res := ensure(t, w, ch, "cc", map[string]any{
		"kind": "oauth", "name": "oauth/cc", "provider": "svc",
		"grant": "client_credentials", "token_endpoint": srv.URL + "/token",
		"client_id": "cc-client", "client_secret_ref": "vault://cc/secret", "scopes": []any{"api.read"},
	})
	if res["status"] != "ready" || res["secret_ref"] != "vault://oauth/cc" {
		t.Fatalf("client credentials ensure = %#v", res)
	}
	if gotForm["grant_type"] != "client_credentials" || gotForm["client_id"] != "cc-client" || gotForm["client_secret"] != "cc-secret" || gotForm["scope"] != "api.read" {
		t.Fatalf("token form = %#v", gotForm)
	}
	entry, err := store.GetEntry("oauth/cc")
	if err != nil {
		t.Fatal(err)
	}
	tokens, _ := secret.OAuthTokens(entry)
	if tokens["access_token"] != "cc-token" {
		t.Fatalf("stored tokens = %#v", tokens)
	}
}

func TestEnsureRejectsLiteralClientSecretRef(t *testing.T) {
	w, ch, store := newTestWorker(t, nil)
	_ = store
	evt := event.New(EvtEnsure, "mcp", map[string]any{
		"kind": "oauth", "name": "oauth/x", "token_endpoint": "https://as.example/token",
		"client_id": "c", "client_secret_ref": "literal-secret",
	})
	evt.RequestId = "literal"
	w.handleEnsure(context.Background(), evt)
	if msg := ch.replyFailed(t, "literal"); !strings.Contains(msg, "credential reference") {
		t.Fatalf("literal secret error = %q", msg)
	}
}

func TestOAuthRefreshHandler(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "r-old" {
			http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a-new", "refresh_token": "r-new", "expires_in": 3600})
	}))
	defer srv.Close()
	store := credentials.New(t.TempDir())
	_ = store.PutEntry("oauth/r", &secret.Secret{
		Kind: secret.KindOAuth,
		Data: map[string]any{
			"token_endpoint": srv.URL + "/token",
			"client":         map[string]any{"client_id": "c"},
			"tokens":         map[string]any{"access_token": "a-old", "refresh_token": "r-old", "expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
		},
	})
	ch := &captureChannel{}
	w := New(Config{ID: "credential", Events: ch, Secrets: store})
	evt := event.New(EvtRefresh, "mcp", map[string]any{"secret_ref": "vault://oauth/r"})
	evt.RequestId = "refresh-handler"
	w.handleRefresh(context.Background(), evt)
	res := ch.reply(t, "refresh-handler")
	if res["status"] != "ready" || res["secret_ref"] != "vault://oauth/r" {
		t.Fatalf("refresh reply = %#v", res)
	}
	entry, _ := store.GetEntry("oauth/r")
	tokens, _ := secret.OAuthTokens(entry)
	if tokens["access_token"] != "a-new" || tokens["refresh_token"] != "r-new" {
		t.Fatalf("tokens after refresh = %#v", tokens)
	}
}
