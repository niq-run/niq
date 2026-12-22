package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/secret"
)

func nowPlusSkew() time.Time { return time.Now().Add(30 * time.Second) }

// Credential worker event types used by the mcp worker. Defined locally to
// keep workers decoupled (they meet over the bus, not via Go imports).
const (
	credEventEnsure = event.EventType("credential.ensure")
)

const defaultCredentialWorkerID = "credential"

// authTransport adds a dynamically resolved Authorization header and retries
// once after a 401/403 by asking the credential layer to refresh/re-authorize.
// Request bodies are replayed through GetBody; if a body is not replayable the
// original auth failure is returned.
type authTransport struct {
	base      http.RoundTripper
	authorize func(ctx context.Context, force bool) (string, error)
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	header, err := t.authorize(req.Context(), false)
	if err != nil {
		return nil, err
	}
	resp, err := t.roundTrip(req, header, false)
	if err != nil || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden) {
		return resp, err
	}
	if req.Body != nil && req.GetBody == nil {
		return resp, nil
	}
	header2, aerr := t.authorize(req.Context(), true)
	if aerr != nil {
		// Surface the actionable auth status (pending prompt / device flow /
		// refresh error) instead of a bare 401.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		return nil, aerr
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	return t.roundTrip(req, header2, true)
}

func (t *authTransport) roundTrip(req *http.Request, header string, freshBody bool) (*http.Response, error) {
	r := req.Clone(req.Context())
	if freshBody && req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, fmt.Errorf("mcp: replay request body for auth retry: %w", err)
		}
		r.Body = body
	}
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	return t.base.RoundTrip(r)
}

// authName resolves the secret name for a server's auth config.
func authName(server string, a *AuthConfig) string {
	if a != nil && strings.TrimSpace(a.Name) != "" {
		return strings.TrimSpace(a.Name)
	}
	slug := strings.Trim(authSlugRE.ReplaceAllString(server, "_"), "_")
	if slug == "" {
		slug = "default"
	}
	if a != nil && a.Type == string(secret.KindOAuth) {
		return "oauth/" + slug
	}
	return "token/" + slug
}

var authSlugRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func authEnsurePayload(server, serverURL string, a *AuthConfig, force bool) map[string]any {
	if a == nil {
		return nil
	}
	p := map[string]any{
		"kind":          a.Type,
		"name":          authName(server, a),
		"force_refresh": force,
	}
	set := func(k, v string) {
		if v != "" {
			p[k] = v
		}
	}
	set("label", a.Label)
	set("provider", a.Provider)
	set("reason", a.Scenario)
	set("issuer", a.Issuer)
	set("grant", a.Grant)
	set("device_authorization_endpoint", a.DeviceAuthorizationEndpoint)
	set("token_endpoint", a.TokenEndpoint)
	set("client_id", a.ClientID)
	set("client_secret_ref", a.ClientSecretRef)
	set("token_endpoint_auth_method", a.TokenEndpointAuthMethod)
	resource := a.Resource
	if resource == "" && a.Type == string(secret.KindOAuth) {
		resource = serverURL
	}
	set("resource", resource)
	if len(a.Scopes) > 0 {
		scopes := make([]any, 0, len(a.Scopes))
		for _, s := range a.Scopes {
			scopes = append(scopes, s)
		}
		p["scopes"] = scopes
	}
	return p
}

// authorizationHeader returns "Bearer <token>" for a server's auth config,
// reading the structured secret locally and calling the credential worker only
// when a credential is missing/expired or a forced refresh is needed.
func (w *Worker) authorizationHeader(ctx context.Context, server, serverURL string, a *AuthConfig, force bool) (string, error) {
	if a == nil {
		return "", fmt.Errorf("mcp: %s has no auth config", server)
	}
	if w.cfg.Secrets == nil {
		return "", fmt.Errorf("mcp: %s auth requires a secret store; none is configured", server)
	}
	name := authName(server, a)
	if !force {
		if entry, err := w.cfg.Secrets.GetEntry(name); err == nil && entry != nil {
			if usableAuthEntry(entry) {
				if header, ok := authHeaderFromSecret(entry); ok {
					return header, nil
				}
			}
		}
	}
	resp, err := w.ensureCredential(ctx, authEnsurePayload(server, serverURL, a, force))
	if err != nil {
		return "", fmt.Errorf("mcp: %s credential ensure: %w", server, err)
	}
	status := stringField(resp, "status")
	switch status {
	case "ready":
		ref := stringField(resp, "secret_ref")
		refName := secret.NameFromRef(ref)
		if refName == "" {
			refName = name
		}
		entry, gerr := w.cfg.Secrets.GetEntry(refName)
		if gerr != nil {
			return "", fmt.Errorf("mcp: %s read secret %q: %w", server, refName, gerr)
		}
		if header, ok := authHeaderFromSecret(entry); ok {
			return header, nil
		}
		return "", fmt.Errorf("mcp: %s secret %q carries no usable token", server, refName)
	case "pending":
		return "", credentialPendingError(server, a, resp)
	case "":
		return "", fmt.Errorf("mcp: %s credential ensure returned no status", server)
	default:
		msg := stringField(resp, "error")
		if msg == "" {
			msg = "status " + status
		}
		return "", fmt.Errorf("mcp: %s credential ensure failed: %s", server, msg)
	}
}

func usableAuthEntry(entry *secret.Secret) bool {
	if entry == nil {
		return false
	}
	switch entry.Kind {
	case secret.KindToken:
		_, ok := secret.TokenValue(entry)
		return ok
	case secret.KindOAuth:
		if _, _, ok := secret.OAuthAccessToken(entry); !ok {
			return false
		}
		tokens, ok := secret.OAuthTokens(entry)
		if !ok {
			return false
		}
		exp, has := secret.ExpiresAt(tokens)
		if !has {
			return true
		}
		return exp.After(nowPlusSkew())
	}
	return false
}

func authHeaderFromSecret(entry *secret.Secret) (string, bool) {
	if entry == nil {
		return "", false
	}
	switch entry.Kind {
	case secret.KindToken:
		v, ok := secret.TokenValue(entry)
		if !ok {
			return "", false
		}
		return "Bearer " + v, true
	case secret.KindOAuth:
		tok, typ, ok := secret.OAuthAccessToken(entry)
		if !ok {
			return "", false
		}
		if typ == "" {
			typ = "Bearer"
		}
		return typ + " " + tok, true
	}
	return "", false
}

func credentialPendingError(server string, a *AuthConfig, resp map[string]any) error {
	id := stringField(resp, "flow_id")
	if a != nil && a.Type == string(secret.KindToken) {
		return fmt.Errorf("mcp: %s needs a token; enter it in the WebUI credential prompt (flow %s)", server, id)
	}
	uri := firstNonEmpty(stringField(resp, "verification_uri_complete"), stringField(resp, "verification_uri"))
	code := stringField(resp, "user_code")
	if uri != "" {
		if code != "" {
			return fmt.Errorf("mcp: %s authorization pending (flow %s): open %s and enter code %s", server, id, uri, code)
		}
		return fmt.Errorf("mcp: %s authorization pending (flow %s): open %s", server, id, uri)
	}
	return fmt.Errorf("mcp: %s authorization pending (flow %s)", server, id)
}

func (w *Worker) ensureCredential(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if w.cfg.EnsureCredential != nil {
		out, err := w.cfg.EnsureCredential(ctx, payload)
		if err != nil {
			return nil, err
		}
		if out == nil {
			return map[string]any{}, nil
		}
		return out, nil
	}
	target := w.cfg.CredentialWorker
	if target == "" {
		target = defaultCredentialWorkerID
	}
	evt := event.New(credEventEnsure, w.ID(), payload)
	reply, err := w.Request(ctx, target, evt)
	if err != nil {
		return nil, err
	}
	if out, ok := reply.Payload["result"].(map[string]any); ok {
		return out, nil
	}
	if reply.Payload != nil {
		return reply.Payload, nil
	}
	return nil, errors.New("empty credential response")
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}
