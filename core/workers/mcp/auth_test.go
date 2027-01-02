package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/core/kit/secret"
)

func closeWorkerClients(w *Worker) {
	w.mu.Lock()
	clients := make([]*serverClient, 0, len(w.clients))
	for _, c := range w.clients {
		clients = append(clients, c)
	}
	w.mu.Unlock()
	for _, c := range clients {
		c.Close()
	}
}

func newAuthTestServer(t *testing.T, accept func(auth string) bool) *httptest.Server {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "auth-test", Version: "1.0"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "echo",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !accept(r.Header.Get("Authorization")) {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://auth.example/.well-known/oauth-protected-resource"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
}

func TestParseAuthConfigAndPersist(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{
		"servers": []any{map[string]any{
			"name": "gh", "url": "https://api.example/mcp",
			"auth": map[string]any{
				"type": "oauth", "name": "oauth/gh", "provider": "github",
				"resource": "https://api.example/mcp", "issuer": "https://as.example",
				"grant": "device", "device_authorization_endpoint": "https://as.example/device",
				"token_endpoint": "https://as.example/token", "client_id": "cid",
				"client_secret_ref": "vault://oauth/client", "scopes": []any{"read", "write"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	a := cfg.Servers[0].Auth
	if a == nil || a.Type != "oauth" || a.ClientID != "cid" || len(a.Scopes) != 2 || a.ClientSecretRef != "vault://oauth/client" {
		t.Fatalf("auth = %#v", a)
	}
	arg := authArg(a)
	if arg["type"] != "oauth" || arg["client_id"] != "cid" || arg["token_endpoint"] != "https://as.example/token" {
		t.Fatalf("authArg = %#v", arg)
	}
	if _, ok := arg["scopes"].([]any); !ok {
		t.Fatalf("authArg scopes = %#v", arg["scopes"])
	}

	for _, bad := range []map[string]any{
		{"type": "bogus"},
		{"type": "oauth", "token_endpoint": "https://as/token", "client_id": "c", "client_secret_ref": "literal-secret"},
		{"type": "oauth", "client_id": "c"},
		{"type": "oauth", "token_endpoint": "https://as/token", "client_secret_ref": "vault://c", "grant": "password"},
	} {
		params := map[string]any{"servers": []any{map[string]any{"name": "x", "url": "https://x", "auth": bad}}}
		if _, err := ParseConfig(params); err == nil {
			t.Fatalf("ParseConfig accepted invalid auth %#v", bad)
		}
	}
}

func TestAuthTokenExistingAndPendingPrompt(t *testing.T) {
	ts := newAuthTestServer(t, func(auth string) bool { return auth == "Bearer manual-token" })
	defer ts.Close()
	store := credentials.New(t.TempDir())
	if err := store.PutEntry("token/test", &secret.Secret{
		Kind: secret.KindToken, Data: map[string]any{"value": "manual-token"},
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	ensureCalls := 0
	w := New(WorkerConfig{
		ID: "mcp", Events: &captureChannel{},
		Servers: []ServerConfig{{
			Name: "test", URL: ts.URL,
			Auth: &AuthConfig{Type: "token", Name: "token/test", Label: "Test", Scenario: "server auth"},
		}},
		Secrets: store,
		EnsureCredential: func(_ context.Context, payload map[string]any) (map[string]any, error) {
			mu.Lock()
			ensureCalls++
			mu.Unlock()
			return map[string]any{"status": "ready", "secret_ref": "vault://token/test"}, nil
		},
	})
	defer closeWorkerClients(w)
	tools, err := w.toolsFor(context.Background(), "test")
	if err != nil || len(tools) != 1 {
		t.Fatalf("toolsFor with manual token = %v, %v", tools, err)
	}
	mu.Lock()
	calls := ensureCalls
	mu.Unlock()
	if calls != 0 {
		t.Fatalf("credential worker called %d times for existing manual token, want 0", calls)
	}

	// Missing token: ensure gets kind=token/name metadata (no secret), pending
	// produces an actionable error pointing at the WebUI prompt.
	deleteStore := credentials.New(t.TempDir())
	var gotPayload map[string]any
	w.cfg.Secrets = deleteStore
	w.cfg.EnsureCredential = func(_ context.Context, payload map[string]any) (map[string]any, error) {
		mu.Lock()
		gotPayload = payload
		mu.Unlock()
		return map[string]any{"status": "pending", "kind": "token", "flow_id": "flow_123"}, nil
	}
	_, err = w.toolsForRefresh(context.Background(), "test", true)
	if err == nil || !strings.Contains(err.Error(), "WebUI credential prompt") || !strings.Contains(err.Error(), "flow_123") {
		t.Fatalf("pending token error = %v", err)
	}
	if gotPayload["kind"] != "token" || gotPayload["name"] != "token/test" || gotPayload["label"] != "Test" || gotPayload["reason"] != "server auth" {
		t.Fatalf("ensure payload = %#v", gotPayload)
	}
	if _, leaked := gotPayload["value"]; leaked {
		t.Fatalf("ensure payload leaked value: %#v", gotPayload)
	}
	if _, has := gotPayload["force_refresh"]; !has || gotPayload["force_refresh"] != false {
		t.Fatalf("ensure payload force_refresh = %#v", gotPayload["force_refresh"])
	}

	// Hook saves the token then returns ready -> next call succeeds.
	w.cfg.EnsureCredential = func(_ context.Context, _ map[string]any) (map[string]any, error) {
		if err := deleteStore.PutEntry("token/test", &secret.Secret{Kind: secret.KindToken, Data: map[string]any{"value": "manual-token"}}); err != nil {
			t.Errorf("save prompted token: %v", err)
		}
		return map[string]any{"status": "ready", "secret_ref": "vault://token/test"}, nil
	}
	if tools, err := w.toolsFor(context.Background(), "test"); err != nil || len(tools) != 1 {
		t.Fatalf("toolsFor after prompt saved = %v, %v", tools, err)
	}
}

func TestAuthOAuthRefreshRetryOn401(t *testing.T) {
	ts := newAuthTestServer(t, func(auth string) bool { return auth == "Bearer new-token" })
	defer ts.Close()
	store := credentials.New(t.TempDir())
	// Old token has a future expiry so the first attempt uses it; the server
	// rejects it with 401 and forces a refresh through the credential worker.
	if err := store.PutEntry("oauth/test", &secret.Secret{
		Kind: secret.KindOAuth,
		Data: map[string]any{
			"provider": "test", "resource": ts.URL,
			"tokens": map[string]any{
				"access_token": "old-token", "token_type": "Bearer",
				"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var mu2 sync.Mutex
	w := New(WorkerConfig{
		ID: "mcp", Events: &captureChannel{},
		Servers: []ServerConfig{{
			Name: "test", URL: ts.URL,
			Auth: &AuthConfig{Type: "oauth", Name: "oauth/test"},
		}},
		Secrets: store,
		EnsureCredential: func(_ context.Context, payload map[string]any) (map[string]any, error) {
			mu2.Lock()
			calls++
			mu2.Unlock()
			if payload["force_refresh"] != true {
				t.Errorf("force_refresh = %#v, want true on 401", payload["force_refresh"])
			}
			if err := store.PutEntry("oauth/test", &secret.Secret{
				Kind: secret.KindOAuth,
				Data: map[string]any{
					"provider": "test", "resource": ts.URL,
					"tokens": map[string]any{
						"access_token": "new-token", "token_type": "Bearer",
						"refresh_token": "refresh-1",
						"expires_at":    time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
					},
				},
			}); err != nil {
				t.Errorf("write refreshed secret: %v", err)
			}
			return map[string]any{"status": "ready", "secret_ref": "vault://oauth/test"}, nil
		},
	})
	defer closeWorkerClients(w)
	tools, err := w.toolsFor(context.Background(), "test")
	if err != nil || len(tools) != 1 {
		t.Fatalf("toolsFor after refresh retry = %v, %v", tools, err)
	}
	mu2.Lock()
	if calls != 1 {
		t.Fatalf("ensure calls = %d, want 1", calls)
	}
	mu2.Unlock()
	// Second list uses the refreshed token directly (no ensure).
	if _, err := w.toolsForRefresh(context.Background(), "test", true); err != nil {
		t.Fatalf("second list: %v", err)
	}
	mu2.Lock()
	if calls != 1 {
		t.Fatalf("ensure calls after second list = %d, want 1", calls)
	}
	mu2.Unlock()
}

func TestAuthOAuthPendingErrorCarriesDeviceInstructions(t *testing.T) {
	ts := newAuthTestServer(t, func(string) bool { return false })
	defer ts.Close()
	store := credentials.New(t.TempDir())
	w := New(WorkerConfig{
		ID: "mcp", Events: &captureChannel{},
		Servers: []ServerConfig{{
			Name: "test", URL: ts.URL,
			Auth: &AuthConfig{
				Type: "oauth", Name: "oauth/test", Provider: "demo",
				Resource: ts.URL, Issuer: "https://as.example",
				DeviceAuthorizationEndpoint: "https://as.example/device",
				TokenEndpoint:               "https://as.example/token", ClientID: "cid",
			},
		}},
		Secrets: store,
		EnsureCredential: func(_ context.Context, payload map[string]any) (map[string]any, error) {
			if payload["resource"] != ts.URL || payload["issuer"] != "https://as.example" ||
				payload["device_authorization_endpoint"] != "https://as.example/device" ||
				payload["token_endpoint"] != "https://as.example/token" || payload["client_id"] != "cid" {
				t.Errorf("oauth ensure payload = %#v", payload)
			}
			if _, leaked := payload["client_secret"]; leaked {
				t.Errorf("oauth ensure payload leaked client_secret: %#v", payload)
			}
			return map[string]any{
				"status": "pending", "kind": "oauth", "flow_id": "flow_o1",
				"verification_uri": "https://verify.example/device",
				"user_code":        "WXYZ-9999",
			}, nil
		},
	})
	defer closeWorkerClients(w)
	_, err := w.toolsFor(context.Background(), "test")
	if err == nil || !strings.Contains(err.Error(), "authorization pending") || !strings.Contains(err.Error(), "WXYZ-9999") ||
		!strings.Contains(err.Error(), "verify.example/device") || !strings.Contains(err.Error(), "flow_o1") {
		t.Fatalf("pending oauth error = %v", err)
	}
}

func TestAuthDefaultSecretNames(t *testing.T) {
	if got := authName("my server", &AuthConfig{Type: "oauth"}); got != "oauth/my_server" {
		t.Fatalf("oauth default name = %q", got)
	}
	if got := authName("my server", &AuthConfig{Type: "token"}); got != "token/my_server" {
		t.Fatalf("token default name = %q", got)
	}
	if got := authName("srv", &AuthConfig{Type: "token", Name: "custom/ref"}); got != "custom/ref" {
		t.Fatalf("explicit name = %q", got)
	}
}
