// Project WebUI proxying: the gateway is the only port exposed to the
// outside world, so a project's WebUI is reached through it at /p/<id>/ rather
// than on the project's own (loopback-only) port. One origin for the whole
// product also means one basic-auth prompt; CORS is answered once, by the
// wrapper in gateway.go, instead of per route.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	stdhttp "net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	authpkg "github.com/niq-run/niq/app/standalone/gateway/auth"
	"github.com/niq-run/niq/app/standalone/project"
)

// projectPrefix is where a project's WebUI is mounted on the control plane:
// /p/<project-id>/... The SPA derives its own API base from this same path.
const projectPrefix = "/p/"

// proxyTarget is resolved per request and carries the project's loopback WebUI
// address plus the path prefix to strip, from the handler to the proxy Rewrite.
type proxyTarget struct {
	id       string // project id (for diagnostics)
	addr     string // 127.0.0.1:<webui port>
	prefix   string // /p/<id>
	WorkerID string // bus only: authenticated worker id injected upstream
}

type proxyTargetKey struct{}

// newProjectProxy builds the reverse proxy serving /p/{id}/* from the project's
// own WebUI. The upstream is taken from the request (see handleProjectProxy)
// instead of being baked in, so a project that restarted on another port is
// picked up immediately and a stopped one never hits a stale address.
func (c *Gateway) newProjectProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		// The project's /api/stream is SSE: flush every write so events reach
		// the browser as they happen instead of sitting in a copy buffer.
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			t, _ := pr.In.Context().Value(proxyTargetKey{}).(proxyTarget)
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = t.addr
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, t.prefix)
			pr.Out.URL.RawPath = "" // RawPath would still carry the prefix
			pr.SetXForwarded()
		},
		ErrorHandler: func(w stdhttp.ResponseWriter, r *stdhttp.Request, err error) {
			t, _ := r.Context().Value(proxyTargetKey{}).(proxyTarget)
			// Only /api/* reaches the proxy — handleProjectProxy serves the
			// bundle for every other path — so a browser navigation here is a
			// corner case; answer it with the shell rather than a bare 502. The
			// SPA's own API calls have no file to fall back to (wantsHTML is
			// false) and keep the 502 they know how to report.
			if c.serveSPA(w, r, t.prefix) {
				return
			}
			log.Printf("[gateway] proxy %s p=%s %s: %v", t.addr, t.id, r.URL.RequestURI(), err)
			stdhttp.Error(w, fmt.Sprintf("project WebUI at %s is unreachable: %v", t.addr, err), stdhttp.StatusBadGateway)
		},
	}
}

// wantsHTML reports whether the request is a browser navigation, as opposed to
// the SPA's own fetch/EventSource calls, which want the plain error.
func wantsHTML(r *stdhttp.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// serveSPA answers a request from the control plane's embedded SPA bundle,
// stitched under the project's /p/<id>/ prefix. It lets a stopped project's
// address still serve its page: the shell and every static file load from here
// while the project's API calls keep failing, so the UI can say the project is
// stopped and offer to start it. Returns false when the path is not a bundle
// file (any API call), leaving the caller to answer with its own error.
func (c *Gateway) serveSPA(w stdhttp.ResponseWriter, r *stdhttp.Request, prefix string) bool {
	assets, ok := c.rootUI()
	if !ok {
		return false
	}
	rel := strings.TrimPrefix(r.URL.Path, prefix)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = "index.html"
	}
	if _, err := fs.Stat(assets, rel); err != nil {
		// SPA client routes (/p/{id}/chat, ...) have no file of their own;
		// a browser navigation gets index.html. Anything else (a missing
		// asset, an API call) is not the SPA's to answer.
		if !wantsHTML(r) {
			return false
		}
		rel = "index.html"
	}
	c.serveUIFile(w, r, assets, rel)
	return true
}

// handleProjectProxy serves /p/{id}/* from the project's own WebUI. The target
// port comes from the project's persisted ports, so it works for a project
// started by this control plane and for one started by hand.
func (c *Gateway) handleProjectProxy(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	id := r.PathValue("id")
	p, err := project.LoadProject(id)
	if err != nil {
		stdhttp.Error(w, "project not found: "+id, stdhttp.StatusNotFound)
		return
	}
	prefix := projectPrefix + id
	// The shell is the only SPA host: every non-API path under /p/{id}/ is
	// served from the embedded bundle, whether the project is running or not.
	// Only its JSON/SSE API is proxied.
	if rel := strings.TrimPrefix(r.URL.Path, prefix); !strings.HasPrefix(rel, "/api/") {
		if c.serveSPA(w, r, prefix) {
			return
		}
		stdhttp.NotFound(w, r)
		return
	}
	if p.Ports.WebUI == 0 {
		stdhttp.Error(w, "project "+id+" is not running: no WebUI port assigned yet", stdhttp.StatusBadGateway)
		return
	}
	t := proxyTarget{
		id:     id,
		addr:   "127.0.0.1:" + strconv.Itoa(p.Ports.WebUI),
		prefix: prefix,
	}
	c.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyTargetKey{}, t)))
}

// busPathPrefix is the mount for a project's bus: /p/<id>/bus. The transport's
// two endpoints live under it (/events, /publish).
func busPathPrefix(id string) string { return projectPrefix + id + "/bus" }

// newBusProxy builds the reverse proxy serving /p/{id}/bus/* from the project's
// own bus port. Unlike the WebUI proxy it never falls back to the SPA: the bus
// speaks JSON/SSE only. FlushInterval -1 keeps the SSE stream live.
func (c *Gateway) newBusProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			t, _ := pr.In.Context().Value(proxyTargetKey{}).(proxyTarget)
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = t.addr
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, t.prefix)
			pr.Out.URL.RawPath = ""
			// The external worker credential stops at the gateway. Never let a
			// caller supply the trusted upstream identity header, and strip the
			// legacy query credential before forwarding.
			pr.Out.Header.Del("X-Niq-Worker-ID")
			if t.WorkerID != "" {
				pr.Out.Header.Set("X-Niq-Worker-ID", t.WorkerID)
			}
			q := pr.Out.URL.Query()
			if q.Get("credential") != "" {
				q.Del("credential")
				pr.Out.URL.RawQuery = q.Encode()
			}
			pr.SetXForwarded()
			// SetXForwarded only touches X-Forwarded-*; re-assert our principal
			// after it in case a future helper also copies headers.
			pr.Out.Header.Del("X-Niq-Worker-ID")
			if t.WorkerID != "" {
				pr.Out.Header.Set("X-Niq-Worker-ID", t.WorkerID)
			}
		},
		ErrorHandler: func(w stdhttp.ResponseWriter, r *stdhttp.Request, err error) {
			t, _ := r.Context().Value(proxyTargetKey{}).(proxyTarget)
			log.Printf("[gateway] bus proxy %s p=%s %s: %v", t.addr, t.id, redactURI(r.URL), err)
			stdhttp.Error(w, fmt.Sprintf("project bus at %s is unreachable: %v", t.addr, err), stdhttp.StatusBadGateway)
		},
	}
}

// handleBusProxy serves /p/{id}/bus/{events,publish} from the project's own
// loopback bus port. Only those two endpoints are exposed: the gateway is not a
// general proxy for the bus. It authenticates the external worker credential
// (Bearer header, or the legacy query/body credential), binds it to the project
// in the path, and forwards the verified worker id as a trusted upstream header.
func (c *Gateway) handleBusProxy(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	id := r.PathValue("id")
	p, err := project.LoadProject(id)
	if err != nil {
		stdhttp.Error(w, "project not found: "+id, stdhttp.StatusNotFound)
		return
	}
	if p.Ports.Bus == 0 {
		stdhttp.Error(w, "project "+id+" is not running: no bus port assigned yet", stdhttp.StatusBadGateway)
		return
	}
	prefix := busPathPrefix(id)
	rel := strings.TrimPrefix(r.URL.Path, prefix)
	if rel != "/events" && rel != "/publish" {
		stdhttp.NotFound(w, r)
		return
	}
	// External worker authentication belongs to the gateway. Even a loopback
	// peer connecting to this bus-mounted route is authenticated: local managed
	// workers attach to their project's loopback bus directly and never come
	// through this proxy.
	cred, ok := c.authenticateWorkerRequest(w, r, id)
	if !ok {
		return
	}
	t := proxyTarget{
		id:       id,
		addr:     "127.0.0.1:" + strconv.Itoa(p.Ports.Bus),
		prefix:   prefix,
		WorkerID: cred.WorkerID,
	}
	if rel == "/events" {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		sess := c.trackWorkerSession(id, cred.ID, cred.WorkerID, cancel)
		defer c.untrackWorkerSession(sess)
		r = r.WithContext(ctx)
	}
	c.busProxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyTargetKey{}, t)))
}

// authenticateWorkerRequest verifies the external worker credential against the
// project in the route. It accepts Authorization: Bearer, plus the legacy
// query credential (/events) and JSON body credential (/publish) so existing
// SDK/transport clients can migrate without a flag day.
func (c *Gateway) authenticateWorkerRequest(w stdhttp.ResponseWriter, r *stdhttp.Request, projectID string) (authpkg.WorkerCredential, bool) {
	secret := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
		secret = strings.TrimSpace(h[len("Bearer "):])
	}
	if secret == "" {
		if q := r.URL.Query().Get("credential"); q != "" {
			secret = q
		} else if r.Method == stdhttp.MethodPost {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				r.Body = io.NopCloser(bytes.NewReader(body))
				var probe struct {
					Credential string `json:"credential"`
					WorkerID   string `json:"worker_id"`
				}
				_ = json.Unmarshal(body, &probe)
				secret = probe.Credential
			}
		}
	}
	st, err := c.credentials()
	if err != nil {
		stdhttp.Error(w, "credential store unavailable", stdhttp.StatusInternalServerError)
		return authpkg.WorkerCredential{}, false
	}
	rec, ok := st.VerifyWorker(projectID, secret)
	if !ok {
		w.Header().Set("X-Niq-Auth-Error", "invalid")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(stdhttp.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid", "message": "invalid worker credential"})
		return authpkg.WorkerCredential{}, false
	}
	return rec, true
}

// redactURI removes a credential query value before a URI is logged. The bus
// carries its token as ?credential=..., so logging the raw URI would leak it.
func redactURI(u *url.URL) string {
	if u == nil {
		return ""
	}
	q := u.Query()
	if q.Get("credential") == "" {
		return u.RequestURI()
	}
	q.Set("credential", "REDACTED")
	return u.Path + "?" + q.Encode()
}
