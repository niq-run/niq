package credential

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/niq-run/niq/core/kit/secret"
)

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        any    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	Scope            string `json:"scope"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type deviceAuthResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURL         string `json:"verification_url"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               any    `json:"expires_in"`
	Interval                any    `json:"interval"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

func (w *Worker) ensureOAuth(ctx context.Context, name string, args map[string]any, force bool) (map[string]any, error) {
	if w.cfg.Secrets == nil {
		return nil, fmt.Errorf("credential.ensure: no secret store configured")
	}
	entry, getErr := w.cfg.Secrets.GetEntry(name)
	if getErr == nil && entry != nil {
		if entry.Kind != secret.KindOAuth {
			return nil, fmt.Errorf("credential.ensure: secret %q already exists with kind=%s", name, entry.Kind)
		}
		if !force && !oauthExpired(entry) {
			return readyResult(string(secret.KindOAuth), name), nil
		}
		if _, rerr := w.refreshOAuth(ctx, name, true); rerr == nil {
			return readyResult(string(secret.KindOAuth), name), nil
		} else if force || oauthExpired(entry) {
			// Refresh failed (revoked/expired refresh token, no refresh token,
			// network error): fall through to a fresh authorization when the
			// caller supplied enough config; otherwise surface the refresh error.
			cfg, cfgErr := oauthConfigFromArgs(w, name, args)
			if cfgErr != nil || (cfg.Grant != "device" && cfg.Grant != "client_credentials") {
				return nil, fmt.Errorf("credential.ensure: oauth refresh for %q failed: %v", name, rerr)
			}
			res, serr := w.startOAuth(ctx, name, cfg)
			if serr != nil {
				return nil, fmt.Errorf("credential.ensure: oauth refresh for %q failed: %v; reauthorize failed: %v", name, rerr, serr)
			}
			return res, nil
		}
	} else if getErr != nil && !isNotFound(getErr) {
		return nil, getErr
	}

	if f := w.pendingFlow(string(secret.KindOAuth), name); f != nil {
		return pendingFlowResult(f), nil
	}
	cfg, err := oauthConfigFromArgs(w, name, args)
	if err != nil {
		return nil, err
	}
	return w.startOAuth(ctx, name, cfg)
}

func (w *Worker) startOAuth(ctx context.Context, name string, cfg *oauthConfig) (map[string]any, error) {
	switch cfg.Grant {
	case "client_credentials":
		tok, err := w.fetchClientCredentials(ctx, cfg)
		if err != nil {
			return nil, fmt.Errorf("credential.ensure: client_credentials for %q: %w", name, err)
		}
		if err := w.writeOAuthSecret(name, cfg, tok); err != nil {
			return nil, err
		}
		return readyResult(string(secret.KindOAuth), name), nil
	case "device":
		return w.startDeviceFlow(ctx, name, cfg)
	default:
		return nil, fmt.Errorf("credential.ensure: unsupported oauth grant %q (supported: device, client_credentials)", cfg.Grant)
	}
}

func (w *Worker) startDeviceFlow(ctx context.Context, name string, cfg *oauthConfig) (map[string]any, error) {
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	if cfg.Scope != "" {
		form.Set("scope", cfg.Scope)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	if cfg.ClientSecret != "" && cfg.TokenEndpointAuthMethod != "client_secret_basic" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.DeviceAuthorizationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("credential.ensure: device authorization request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyBasicClientAuth(req, cfg)
	var out deviceAuthResponse
	status, err := w.doJSON(req, &out)
	if err != nil {
		return nil, fmt.Errorf("credential.ensure: device authorization: %w", err)
	}
	if status < 200 || status >= 300 || out.Error != "" {
		msg := out.ErrorDescription
		if msg == "" {
			msg = out.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		return nil, fmt.Errorf("credential.ensure: device authorization rejected: %s", msg)
	}
	if out.VerificationURI == "" {
		out.VerificationURI = out.VerificationURL
	}
	if out.DeviceCode == "" || out.UserCode == "" || out.VerificationURI == "" {
		return nil, fmt.Errorf("credential.ensure: device authorization response missing device_code/user_code/verification_uri")
	}
	expires := secondsOrDefault(out.ExpiresIn, 900)
	interval := secondsOrDefault(out.Interval, 5)
	if expires <= 0 {
		expires = 900
	}
	if interval <= 0 {
		interval = 5
	}
	now := time.Now()
	f := &flow{
		ID:                      newFlowID(),
		Kind:                    string(secret.KindOAuth),
		Name:                    name,
		Label:                   firstNonEmpty(cfg.Label, cfg.Provider, name),
		Provider:                cfg.Provider,
		Resource:                cfg.Resource,
		Issuer:                  cfg.Issuer,
		Message:                 "Open the verification URL and enter the user code to authorize.",
		Status:                  flowPending,
		CreatedAt:               now,
		VerificationURI:         out.VerificationURI,
		VerificationURIComplete: out.VerificationURIComplete,
		UserCode:                out.UserCode,
		ExpiresAt:               now.Add(time.Duration(expires) * time.Second),
		Interval:                time.Duration(interval) * time.Second,
		DeviceCode:              out.DeviceCode,
		OAuth:                   cfg,
	}
	flowCtx, cancel := context.WithCancel(w.ctx())
	f.cancel = cancel
	w.addFlow(f)
	if err := w.requestPrompt(ctx, f); err != nil {
		w.cancelFlow(f.ID)
		return nil, fmt.Errorf("credential.ensure: deliver device prompt to user worker %s: %w", w.cfg.UserWorkerID, err)
	}
	go w.pollDevice(flowCtx, f.ID, name, cfg, out.DeviceCode, time.Duration(interval)*time.Second, f.ExpiresAt)
	return pendingFlowResult(f), nil
}

func (w *Worker) pollDevice(ctx context.Context, flowID, name string, cfg *oauthConfig, deviceCode string, interval time.Duration, expiresAt time.Time) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		if ctx.Err() != nil {
			return
		}
		if time.Now().After(expiresAt) {
			w.markFlowDone(flowID, flowFailed, "", "device authorization expired")
			return
		}
		tok, status, err := w.exchangeDeviceCode(ctx, cfg, deviceCode)
		if err == nil && tok != nil && tok.AccessToken != "" {
			if werr := w.writeOAuthSecret(name, cfg, tok); werr != nil {
				w.markFlowDone(flowID, flowFailed, "", werr.Error())
				return
			}
			w.markFlowDone(flowID, flowCompleted, secret.Ref(name), "")
			return
		}
		if tok != nil && tok.Error != "" {
			switch tok.Error {
			case "authorization_pending":
				// keep polling
			case "slow_down":
				interval += 5 * time.Second
			default:
				msg := tok.ErrorDescription
				if msg == "" {
					msg = tok.Error
				}
				w.markFlowDone(flowID, flowFailed, "", "device authorization failed: "+msg)
				return
			}
		} else if err != nil && status >= 400 && status < 500 && status != 429 {
			// A hard client error from the token endpoint.
			w.markFlowDone(flowID, flowFailed, "", err.Error())
			return
		} else if err != nil {
			log.Printf("[credential %s] device token poll for %s: %v", w.ID(), name, err)
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (w *Worker) exchangeDeviceCode(ctx context.Context, cfg *oauthConfig, deviceCode string) (*tokenResponse, int, error) {
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	form.Set("device_code", deviceCode)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" && cfg.TokenEndpointAuthMethod != "client_secret_basic" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyBasicClientAuth(req, cfg)
	var out tokenResponse
	status, derr := w.doJSON(req, &out)
	if derr != nil {
		return nil, status, derr
	}
	if status < 200 || status >= 300 {
		if out.Error == "" {
			out.Error = fmt.Sprintf("token endpoint HTTP %d", status)
		}
	}
	return &out, status, nil
}

func (w *Worker) fetchClientCredentials(ctx context.Context, cfg *oauthConfig) (*tokenResponse, error) {
	if cfg.ClientSecret == "" {
		return nil, fmt.Errorf("client_secret_ref is required for client_credentials")
	}
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", cfg.ClientID)
	if cfg.TokenEndpointAuthMethod != "client_secret_basic" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if cfg.Scope != "" {
		form.Set("scope", cfg.Scope)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyBasicClientAuth(req, cfg)
	var out tokenResponse
	status, derr := w.doJSON(req, &out)
	if derr != nil {
		return nil, derr
	}
	if status < 200 || status >= 300 || out.Error != "" {
		msg := out.ErrorDescription
		if msg == "" {
			msg = out.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("token endpoint HTTP %d", status)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	if out.AccessToken == "" {
		return nil, fmt.Errorf("token endpoint returned no access_token")
	}
	return &out, nil
}

func (w *Worker) refreshOAuth(ctx context.Context, name string, force bool) (*secret.Secret, error) {
	if w.cfg.Secrets == nil {
		return nil, fmt.Errorf("credential.ensure: no secret store configured")
	}
	lock := w.refreshLock(name)
	lock.Lock()
	defer lock.Unlock()

	entry, err := w.cfg.Secrets.GetEntry(name)
	if err != nil {
		return nil, err
	}
	if entry.Kind != secret.KindOAuth {
		return nil, fmt.Errorf("credential.refresh: secret %q is kind=%s, not oauth", name, entry.Kind)
	}
	if !force && !oauthExpired(entry) {
		return entry, nil
	}
	tokens, ok := secret.OAuthTokens(entry)
	if !ok {
		return nil, fmt.Errorf("credential.refresh: secret %q has no tokens", name)
	}
	refreshToken, _ := tokens["refresh_token"].(string)
	if refreshToken == "" {
		return nil, fmt.Errorf("credential.refresh: secret %q has no refresh_token", name)
	}
	cfg, err := oauthConfigFromEntry(name, entry)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" && cfg.TokenEndpointAuthMethod != "client_secret_basic" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyBasicClientAuth(req, cfg)
	var out tokenResponse
	status, derr := w.doJSON(req, &out)
	if derr != nil {
		return nil, derr
	}
	if status < 200 || status >= 300 || out.Error != "" || out.AccessToken == "" {
		msg := out.ErrorDescription
		if msg == "" {
			msg = out.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("token endpoint HTTP %d", status)
		}
		return nil, fmt.Errorf("refresh failed: %s", msg)
	}
	tokens["access_token"] = out.AccessToken
	if out.TokenType != "" {
		tokens["token_type"] = out.TokenType
	} else if _, ok := tokens["token_type"]; !ok {
		tokens["token_type"] = "Bearer"
	}
	if out.RefreshToken != "" {
		tokens["refresh_token"] = out.RefreshToken
	}
	if out.Scope != "" {
		tokens["scope"] = out.Scope
		entry.Data["scope"] = out.Scope
	}
	if sec := secondsOrDefault(out.ExpiresIn, 0); sec > 0 {
		tokens["expires_at"] = time.Now().Add(time.Duration(sec) * time.Second).UTC().Format(time.RFC3339)
	} else {
		delete(tokens, "expires_at")
	}
	entry.UpdatedAt = time.Now().UTC()
	if err := w.cfg.Secrets.PutEntry(name, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

func (w *Worker) refreshLock(name string) *sync.Mutex {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.refreshLocks == nil {
		w.refreshLocks = map[string]*sync.Mutex{}
	}
	l := w.refreshLocks[name]
	if l == nil {
		l = &sync.Mutex{}
		w.refreshLocks[name] = l
	}
	return l
}

func (w *Worker) writeOAuthSecret(name string, cfg *oauthConfig, tok *tokenResponse) error {
	if w.cfg.Secrets == nil {
		return fmt.Errorf("credential: no secret store configured")
	}
	tokens := map[string]any{
		"access_token": tok.AccessToken,
		"token_type":   firstNonEmpty(tok.TokenType, "Bearer"),
	}
	if tok.RefreshToken != "" {
		tokens["refresh_token"] = tok.RefreshToken
	}
	if tok.Scope != "" {
		tokens["scope"] = tok.Scope
	}
	if sec := secondsOrDefault(tok.ExpiresIn, 0); sec > 0 {
		tokens["expires_at"] = time.Now().Add(time.Duration(sec) * time.Second).UTC().Format(time.RFC3339)
	}
	client := map[string]any{
		"client_id":                  cfg.ClientID,
		"token_endpoint_auth_method": firstNonEmpty(cfg.TokenEndpointAuthMethod, "none"),
		"registration":               "configured",
	}
	if cfg.ClientSecret != "" {
		client["client_secret"] = cfg.ClientSecret
	}
	data := map[string]any{
		"provider":       cfg.Provider,
		"resource":       cfg.Resource,
		"issuer":         cfg.Issuer,
		"grant":          cfg.Grant,
		"scope":          firstNonEmpty(tok.Scope, cfg.Scope),
		"token_endpoint": cfg.TokenEndpoint,
		"client":         client,
		"tokens":         tokens,
	}
	if cfg.DeviceAuthorizationEndpoint != "" {
		data["device_authorization_endpoint"] = cfg.DeviceAuthorizationEndpoint
	}
	if cfg.Label != "" {
		data["label"] = cfg.Label
	}
	entry := &secret.Secret{
		Schema: secret.SchemaV1,
		Kind:   secret.KindOAuth,
		Data:   data,
	}
	return w.cfg.Secrets.PutEntry(name, entry)
}

func oauthConfigFromArgs(w *Worker, name string, args map[string]any) (*oauthConfig, error) {
	cfg := &oauthConfig{
		Name:                        name,
		Provider:                    str(args["provider"]),
		Label:                       str(args["label"]),
		Resource:                    str(args["resource"]),
		Issuer:                      str(args["issuer"]),
		DeviceAuthorizationEndpoint: str(args["device_authorization_endpoint"]),
		TokenEndpoint:               str(args["token_endpoint"]),
		ClientID:                    str(args["client_id"]),
		TokenEndpointAuthMethod:     str(args["token_endpoint_auth_method"]),
		Grant:                       str(args["grant"]),
		Scope:                       str(args["scope"]),
	}
	if cfg.Provider == "" {
		cfg.Provider = firstNonEmpty(str(args["provider"]), name)
	}
	if cfg.TokenEndpoint == "" {
		return nil, fmt.Errorf("credential.ensure: token_endpoint is required for oauth")
	}
	if cfg.ClientID == "" {
		return nil, fmt.Errorf("credential.ensure: client_id is required for oauth")
	}
	if cfg.Provider == "" {
		cfg.Provider = name
	}
	if scopes := stringSlice(args["scopes"]); len(scopes) > 0 {
		cfg.Scope = strings.Join(scopes, " ")
	}
	if ref := str(args["client_secret_ref"]); ref != "" {
		if !hasCredentialScheme(ref) {
			return nil, fmt.Errorf("credential.ensure: client_secret_ref must be a credential reference (vault://, env://, file://)")
		}
		cfg.ClientSecret = w.cfg.Resolve(ref)
	}
	if cfg.TokenEndpointAuthMethod == "" {
		if cfg.ClientSecret != "" {
			cfg.TokenEndpointAuthMethod = "client_secret_post"
		} else {
			cfg.TokenEndpointAuthMethod = "none"
		}
	}
	if cfg.Grant == "" {
		if cfg.DeviceAuthorizationEndpoint != "" {
			cfg.Grant = "device"
		} else if cfg.ClientSecret != "" {
			cfg.Grant = "client_credentials"
		} else {
			cfg.Grant = "device"
		}
	}
	switch cfg.Grant {
	case "device":
		if cfg.DeviceAuthorizationEndpoint == "" {
			return nil, fmt.Errorf("credential.ensure: device_authorization_endpoint is required for no-callback device authorization")
		}
	case "client_credentials":
		if cfg.ClientSecret == "" {
			return nil, fmt.Errorf("credential.ensure: client_secret_ref is required for client_credentials")
		}
	default:
		return nil, fmt.Errorf("credential.ensure: unsupported grant %q", cfg.Grant)
	}
	return cfg, nil
}

func oauthConfigFromEntry(name string, entry *secret.Secret) (*oauthConfig, error) {
	if entry == nil || entry.Data == nil {
		return nil, fmt.Errorf("credential.refresh: secret %q is empty", name)
	}
	data := entry.Data
	cfg := &oauthConfig{
		Name:                        name,
		Provider:                    str(data["provider"]),
		Label:                       str(data["label"]),
		Resource:                    str(data["resource"]),
		Issuer:                      str(data["issuer"]),
		DeviceAuthorizationEndpoint: str(data["device_authorization_endpoint"]),
		TokenEndpoint:               str(data["token_endpoint"]),
		Grant:                       str(data["grant"]),
		Scope:                       str(data["scope"]),
	}
	if client, ok := data["client"].(map[string]any); ok {
		cfg.ClientID = str(client["client_id"])
		cfg.ClientSecret = str(client["client_secret"])
		cfg.TokenEndpointAuthMethod = str(client["token_endpoint_auth_method"])
	}
	if cfg.TokenEndpoint == "" || cfg.ClientID == "" {
		return nil, fmt.Errorf("credential.refresh: secret %q lacks token_endpoint/client_id", name)
	}
	return cfg, nil
}

func (w *Worker) doJSON(req *http.Request, out any) (int, error) {
	resp, err := w.cfg.HTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		return resp.StatusCode, rerr
	}
	if len(raw) > 0 {
		if jerr := json.Unmarshal(raw, out); jerr != nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return resp.StatusCode, fmt.Errorf("decode response: %w", jerr)
			}
			return resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
	}
	return resp.StatusCode, nil
}

func applyBasicClientAuth(req *http.Request, cfg *oauthConfig) {
	if cfg.TokenEndpointAuthMethod == "client_secret_basic" && cfg.ClientSecret != "" {
		req.SetBasicAuth(cfg.ClientID, cfg.ClientSecret)
	}
}

func oauthExpired(entry *secret.Secret) bool {
	tokens, ok := secret.OAuthTokens(entry)
	if !ok {
		return true
	}
	exp, ok := secret.ExpiresAt(tokens)
	if !ok {
		return false
	}
	return time.Now().Add(30 * time.Second).After(exp)
}

func secondsOrDefault(v any, def int) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(x), "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func stringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func hasCredentialScheme(v string) bool {
	for _, p := range []string{"vault://", "env://", "file://"} {
		if strings.HasPrefix(v, p) && len(v) > len(p) {
			return true
		}
	}
	return false
}

func isNotFound(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "not found") || err == secret.ErrNotFound)
}
