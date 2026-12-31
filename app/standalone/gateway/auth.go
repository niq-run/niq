package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
	"github.com/niq-run/niq/app/standalone/helper"
)

// AuthConfig is the operator basic-auth credential used to protect both the
// control plane and project WebUIs from non-loopback (remote) access. It is a
// kind="basic" record in <niq root>/gateway/inbound/auth/client.json (owner-only).
type AuthConfig struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// LoadAuth reads the operator basic-auth record from the client credential
// store at path. A missing file yields zero values; other errors surface.
func LoadAuth(path string) (AuthConfig, error) {
	st, err := auth.Open(path, path+".worker")
	if err != nil {
		return AuthConfig{}, err
	}
	user, pass, ok, err := st.Basic()
	if err != nil || !ok {
		return AuthConfig{}, err
	}
	return AuthConfig{User: user, Pass: pass}, nil
}

// SaveAuth replaces the operator basic-auth record in the client credential
// store at path.
func SaveAuth(path string, cfg AuthConfig) error {
	st, err := auth.Open(path, path+".worker")
	if err != nil {
		return err
	}
	return st.SetBasic(cfg.User, cfg.Pass)
}

// StartupAuth resolves the basic-auth credentials for the gateway's listen
// address. A non-empty spec ("user:pass", or a bare password defaulting
// the user to "niq") is persisted to the auth file and used immediately;
// otherwise credentials are loaded from the file when present.
//
// It never blocks startup. enabled is false when no credentials are configured,
// which means the operator opted out of authentication. warning, when non-empty,
// is a user-facing note: it says the server binds a remote-reachable address but
// enforces no auth, so any caller that can reach it is served.
func StartupAuth(addr, spec, path string) (user, pass string, enabled bool, warning string) {
	if strings.TrimSpace(spec) != "" {
		if u, p, ok := ParseAuthSpec(spec); ok {
			if err := SaveAuth(path, AuthConfig{User: u, Pass: p}); err != nil {
				log.Printf("[webui] persist auth to %s: %v", path, err)
			}
			user, pass, enabled = u, p, true
		}
	} else if cfg, err := LoadAuth(path); err == nil && cfg.User != "" && cfg.Pass != "" {
		user, pass, enabled = cfg.User, cfg.Pass, true
	}

	// Loopback-only binding needs no auth and no warning: remote can't reach us.
	// Non-loopback binding with auth configured is fine too.
	if helper.IsLoopbackBind(addr) || enabled {
		return user, pass, enabled, ""
	}

	warning = fmt.Sprintf(
		"no basic auth configured: %s is served without authentication, so any caller that can reach it is allowed.\n\n"+
			"To require credentials, create %s with your credentials and restart, e.g.:\n\n"+
			"  { \"user\": \"alice\", \"pass\": \"s3cret\" }\n\n"+
			"or start once with --auth to generate it for you.",
		addr, path,
	)
	return user, pass, enabled, warning
}

// ParseAuthSpec parses a "user:password" spec into separate parts. A value
// without a colon is treated as the password with a default user of "niq".
// Returns ok=false for an empty/blank spec or when parts would be empty (auth
// stays disabled).
func ParseAuthSpec(spec string) (user, pass string, ok bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", "", false
	}
	user = "niq"
	pass = spec
	if i := strings.Index(spec, ":"); i >= 0 {
		user, pass = spec[:i], spec[i+1:]
	}
	if user == "" || pass == "" {
		return "", "", false
	}
	return user, pass, true
}

// BasicAuth wraps a handler with HTTP basic auth that applies only to
// non-loopback clients: same-machine (loopback) access stays open, while
// remote peers must present valid credentials. Auth is opt-in: with no
// user/pass configured the handler is a straight pass-through. Works for both
// the project WebUI and the control-plane SPA.
func BasicAuth(user, pass string, next http.Handler) http.Handler {
	return BasicAuthExempt(user, pass, nil, nil, next)
}

// BasicAuthExempt is BasicAuth with an escape hatch and a token store: requests
// for which exempt returns true skip the client gate entirely, and a request
// carrying `Authorization: Bearer <token>` is checked against client tokens
// instead of the basic-auth pair. The exempt hatch exists for routes that carry
// their own credential — /p/{id}/bus/* authenticates a worker credential in the
// gateway worker-auth layer, so the client gate must not demand a second,
// unrelated credential. The bearer path is for programmatic clients (CI, TUI,
// niq-acp): a named, individually revocable token instead of the operator's
// shared password.
func BasicAuthExempt(user, pass string, tokens *TokenStore, exempt func(*http.Request) bool, next http.Handler) http.Handler {
	return BasicAuthFunc(func() (string, string) { return user, pass }, tokens, exempt, next)
}

// BasicAuthFunc is BasicAuthExempt with credentials read per request, so a
// live credential update (for example from the client-credentials API) applies
// without restarting the gateway.
func BasicAuthFunc(creds func() (user, pass string), tokens *TokenStore, exempt func(*http.Request) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if exempt != nil && exempt(r) {
			next.ServeHTTP(w, r)
			return
		}
		user, pass := creds()
		if !authGate(w, r, user, pass, tokens) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authGate reports whether the request may proceed; when it may not it has
// already answered 401 with a challenge. Auth is opt-in: with no credentials
// configured (neither a basic-auth pair nor any API token) the handler is a
// pass-through (the operator chose not to authenticate), and loopback peers
// are always let through. A request
// presenting a Bearer credential is judged by the token store alone — a
// programmatic caller holding a token has no reason to also carry the
// basic-auth pair, and a bad token must not silently fall back to it.
//
// A valid session cookie (see session.go) also passes: it is what a browser
// obtains from the login page when the platform cannot show the native Basic
// dialog. Unauthenticated page navigations are answered with a redirect to
// /login rather than a bare 401, so the user always has an interface to type
// credentials into.
func authGate(w http.ResponseWriter, r *http.Request, user, pass string, tokens *TokenStore) bool {
	if isLoopbackRemote(r.RemoteAddr) {
		return true
	}
	if !authEnabled(user, pass) && (tokens == nil || tokens.Len() == 0) {
		return true
	}
	if tok, ok := bearerToken(r); ok {
		if tokens != nil {
			if _, valid := tokens.Verify(tok); valid {
				return true
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	// A cookie is how a token travels when the caller is a webview: page
	// navigations and EventSource cannot attach an Authorization header.
	// Revoking or rotating the token invalidates it here like the bearer path.
	if tokens != nil {
		if _, valid := tokens.Verify(cookieValue(r, tokenCookieName)); valid {
			return true
		}
	}
	if authEnabled(user, pass) &&
		validSessionValue(user, pass, cookieValue(r, sessionCookieName), time.Now()) {
		return true
	}
	gotUser, gotPass, ok := r.BasicAuth()
	if !ok || !secureEqual(gotUser, user) || !secureEqual(gotPass, pass) {
		// A browser navigation gets our own page instead of the native prompt: some
		// embedded WebViews (WeChat) never show the Basic-auth dialog at all. A
		// token-only gateway still has a form (it asks for the token), so it
		// redirects there too.
		hasTokens := tokens != nil && tokens.Len() > 0
		if (authEnabled(user, pass) || hasTokens) && browserNavigation(r) {
			w.Header().Set("Location", "/login?next="+url.QueryEscape(r.URL.RequestURI()))
			w.WriteHeader(http.StatusSeeOther)
			return false
		}
		if authEnabled(user, pass) {
			w.Header().Set("WWW-Authenticate", `Basic realm="niq"`)
		}
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	return true
}

// bearerToken extracts the credential from `Authorization: Bearer <token>`.
// ok is false when the header is absent or names another scheme, in which case
// the caller falls through to basic auth.
func bearerToken(r *http.Request) (tok string, ok bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
		return "", false
	}
	tok = strings.TrimSpace(h[7:])
	return tok, tok != ""
}

// isLoopbackRemote reports whether the peer address is a loopback IP
// (127.0.0.0/8 or ::1), i.e. the request originated on this machine.
func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// authEnabled reports whether basic auth has been configured (both a user and a
// password must be present). Unconfigured means auth is disabled by choice.
func authEnabled(user, pass string) bool {
	return user != "" && pass != ""
}

// secureEqual compares two strings in constant time (via their SHA-256 digests)
// so a password guess cannot be accelerated by measuring comparison time.
func secureEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}
