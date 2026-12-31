// Gateway-plane HTTP service: the fixed-port (default 127.0.0.1:9527) control
// plane a user opens when no project is attached. It serves the same SPA in
// "control" mode — project management only — and can start a project, which
// runs as its own process on its own dynamically-assigned bus/WebUI ports. The
// SPA then navigates to the project's UI at /p/{id}/: there is no redirect, the
// bundle it already has does the routing.
//
// Project instances are not children of this process in any way that matters:
// an instance is identified by the ports persisted in its project.json, so one
// the plane launched, one started by hand and one that outlived a previous
// plane are the same thing. Every lifecycle action goes through those ports.
//
// File layout: the service shell + routing live here; project lifecycle
// handlers are in projects.go and template CRUD is in templates.go.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	stdhttp "net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/gateway/auth"
	"github.com/niq-run/niq/app/standalone/store"
	"github.com/niq-run/niq/app/standalone/store/migrate"
	"github.com/niq-run/niq/app/standalone/template"
)

// Options configures the control-plane service.
type Options struct {
	Addr string // default "127.0.0.1:9527"; pass an explicit addr to accept remote connections
	Auth string // optional user:pass basic-auth spec (protects non-localhost access; empty disables auth)
	// UI lists the static interfaces this gateway serves, most specific prefix
	// first is not required. The gateway knows nothing about them beyond the
	// filesystem; the composition root decides what the product ships.
	UI []UIMount
	// OnReady, when set, runs once the listen socket is bound and before
	// serving starts. It receives the resolved address (e.g. "[::]:9527") so a
	// launcher can record where the daemon actually landed instead of guessing
	// the port from the requested address.
	OnReady func(resolved string)
}

// Run runs the control-plane service until ctx is cancelled (e.g. Ctrl+C).
func Run(opts Options) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// Move legacy home-level files (common/auth.json, shell.json, ...) into the
	// gateway/ layout before reading credentials or runtime state.
	if err := store.EnsureHomeLayout(); err != nil {
		log.Printf("[gateway] migrate home layout: %v", err)
	}
	// Make sure the built-in project templates are on disk so the new-project
	// dropdown has something to offer on first run.
	if err := template.Seed(template.TemplatesDir()); err != nil {
		log.Printf("[gateway] seed templates: %v", err)
	}
	// Compatibility migration happens once, here at startup. Project and
	// template reads below assume the current layout and never migrate again.
	// A failure is logged and skipped so one bad directory does not keep the
	// control plane from starting.
	if err := migrate.EnsureTemplates(template.TemplatesDir()); err != nil {
		log.Printf("[gateway] migrate templates: %v", err)
	}
	if err := migrate.EnsureProjects(store.ProjectsRoot()); err != nil {
		log.Printf("[gateway] migrate projects: %v", err)
	}
	if err := migrate.EnsureSecrets(store.SecretsDir()); err != nil {
		log.Printf("[gateway] migrate secrets: %v", err)
	}
	c := New(opts.Addr)
	for _, m := range opts.UI {
		c.Mount(m)
	}
	// Credential module: client.json (basic + token) and worker.json (external
	// worker credentials) share one store. It is loaded before the auth
	// decision so a token-only deployment counts as authenticated.
	authStore, err := auth.Open(store.ClientCredentialsPath(), store.WorkerCredentialsPath())
	if err != nil {
		log.Printf("[gateway] open credential store: %v", err)
	} else {
		c.SetAuthStore(authStore)
		c.SetTokenStore(NewTokenStore(authStore))
	}

	if user, pass, enabled, warning := StartupAuth(opts.Addr, opts.Auth, store.ClientCredentialsPath()); enabled {
		c.SetBasicAuth(user, pass)
		log.Printf("[gateway] WebUI remote access protected with basic auth (localhost stays open)")
	} else if warning != "" {
		if c.tokens != nil && c.tokens.Len() > 0 {
			// Bearer tokens protect remote callers; the warning below only
			// knows about basic auth.
			log.Printf("[gateway] WebUI remote access protected with API tokens (localhost stays open)")
		} else {
			// Auth is opt-in. Say clearly that an exposed bind is unauthenticated, and
			// also put it in the service log: a background start has no stderr to show.
			log.Printf("[gateway] %s", warning)
			fmt.Fprintln(os.Stderr, warning)
		}
	}
	// Bind here rather than inside Start so OnReady can report the resolved
	// address; Start reuses the already-bound listener.
	if _, err := c.Bind(); err != nil {
		return err
	}
	if opts.OnReady != nil {
		opts.OnReady(c.ResolvedAddr())
	}
	return c.Start(ctx)
}

// Gateway is the control-plane HTTP service.
type Gateway struct {
	addr     string
	server   *stdhttp.Server
	listener net.Listener
	bound    string

	// proxy serves /p/<id>/* from each project's own loopback WebUI.
	proxy *httputil.ReverseProxy
	// busProxy serves /p/<id>/bus/* from the project's own loopback bus port.
	// It authenticates the external worker credential at the gateway and injects
	// the verified worker id into the trusted upstream request.
	busProxy *httputil.ReverseProxy

	// ui is the mount table filled by the composition root (see Mount).
	ui []UIMount
	// uiCache holds each served bundle file (identity + gzipped bytes, ETag),
	// keyed by its path relative to the mount. Embedded files carry no modtime
	// for ServeContent to validate against, so the ETag and the pre-compressed
	// body are kept here instead of recomputed on every request.
	uiCache sync.Map

	authMu   sync.RWMutex // guards authUser/authPass for live credential updates
	authUser string       // basic-auth user for non-loopback access ("" = disabled)
	authPass string

	// credAuth is the single credential module (client.json + worker.json).
	// tokens is a compatibility view over its token kind.
	credAuth *auth.Store
	tokens   *TokenStore

	workerSessionsMu sync.Mutex
	workerSessions   map[*workerSession]struct{}

	// creds is the shared credential store this plane manages. It lives at the
	// standalone layer because credentials are a user resource, not a project
	// one: every project references the same entries.
	creds *credentials.Store
}

// New creates a control-plane service bound to addr ("127.0.0.1:9527"
// when empty). The default is loopback so a credential-less server stays on this
// machine; passing an explicit addr is what exposes it.
func New(addr string) *Gateway {
	if addr == "" {
		addr = "127.0.0.1:9527"
	}
	c := &Gateway{addr: addr, creds: credentials.New(store.SecretsDir()), workerSessions: map[*workerSession]struct{}{}}
	c.proxy = c.newProjectProxy()
	c.busProxy = c.newBusProxy()
	return c
}

// isBusRequest reports whether a request targets a project's bus proxy
// (/p/{id}/bus/...). Those requests authenticate with the worker credential in
// handleBusProxy, so the client gate must not demand a second credential. The
// check is exact about the segment position: /p/<id>/api/bus/... is NOT a bus
// request.
func isBusRequest(r *stdhttp.Request) bool {
	rest := strings.TrimPrefix(r.URL.Path, projectPrefix)
	parts := strings.SplitN(rest, "/", 3)
	return len(parts) >= 2 && parts[1] == "bus"
}

// SetBasicAuth enables HTTP basic auth for requests from non-loopback peers
// (local machine access stays password-free). Cleared when either user or pass
// is empty.
func (c *Gateway) SetBasicAuth(user, pass string) {
	c.authMu.Lock()
	c.authUser, c.authPass = user, pass
	c.authMu.Unlock()
}

func (c *Gateway) currentBasicAuth() (user, pass string) {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	return c.authUser, c.authPass
}

// SetTokenStore installs the API-token credentials a remote caller may present
// as `Authorization: Bearer <token>`. It complements, not replaces, basic
// auth: humans keep the browser-native pair, programs hold a named, revocable
// token instead of the shared password.
func (c *Gateway) SetTokenStore(tokens *TokenStore) {
	c.tokens = tokens
	if tokens != nil && c.credAuth == nil {
		c.credAuth = tokens.Store()
	}
}

// SetAuthStore installs the shared credential module.
func (c *Gateway) SetAuthStore(st *auth.Store) {
	c.credAuth = st
}

// credentials returns the credential module, opening the default files lazily
// when a test constructs Gateway directly without Run.
func (c *Gateway) credentials() (*auth.Store, error) {
	if c.credAuth != nil {
		return c.credAuth, nil
	}
	st, err := auth.Open(store.ClientCredentialsPath(), store.WorkerCredentialsPath())
	if err != nil {
		return nil, err
	}
	c.credAuth = st
	if c.tokens == nil {
		c.tokens = NewTokenStore(st)
	}
	return st, nil
}

// PortInUseError reports that the listen address is already taken. The
// gateway only detects it; choosing what to do (stop the holder, start on
// another port) belongs to the layer that owns the daemon lifecycle, so this
// type keeps the fact separable from the policy.
type PortInUseError struct {
	Addr string
	Err  error
}

func (e *PortInUseError) Error() string {
	return fmt.Sprintf("gateway: %s is already in use", e.Addr)
}

func (e *PortInUseError) Unwrap() error { return e.Err }

// IsPortInUse reports whether err means "this address is already taken":
// either the typed error Bind returns, or a raw EADDRINUSE from elsewhere.
func IsPortInUse(err error) bool {
	var inUse *PortInUseError
	return errors.As(err, &inUse) || errors.Is(err, syscall.EADDRINUSE)
}

// Bind binds the listen socket and returns the resolved host:port.
func (c *Gateway) Bind() (string, error) {
	if c.listener != nil {
		return c.bound, nil
	}
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return "", &PortInUseError{Addr: c.addr, Err: err}
		}
		return "", fmt.Errorf("gateway: bind %s: %w", c.addr, err)
	}
	c.listener = ln
	c.bound = ln.Addr().String()
	return c.bound, nil
}

// ResolvedAddr returns the bound address (empty until Bind).
func (c *Gateway) ResolvedAddr() string { return c.bound }

// Start binds (if needed) and serves, blocking until ctx is cancelled.
func (c *Gateway) Start(ctx context.Context) error {
	if c.listener == nil {
		if _, err := c.Bind(); err != nil {
			return err
		}
	}
	mux := stdhttp.NewServeMux()
	mux.HandleFunc("GET /api/context", func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		json.NewEncoder(w).Encode(ContextInfo{Mode: "control"})
	})
	// First-run guide state. The WebUI shows the guide while neither flag is
	// set and reports back "done" or "skipped".
	mux.HandleFunc("GET /api/onboarding", c.handleGetOnboarding)
	mux.HandleFunc("PUT /api/onboarding", c.handleUpdateOnboarding)
	// Generic WebUI file storage: path + content, owned by the frontend.
	mux.HandleFunc("GET /api/storage", c.handleListStorage)
	mux.HandleFunc("GET /api/storage/{path...}", c.handleGetStorage)
	mux.HandleFunc("PUT /api/storage/{path...}", c.handlePutStorage)
	mux.HandleFunc("DELETE /api/storage/{path...}", c.handleDeleteStorage)
	// Legacy theme endpoints kept as compatibility shims over the same storage
	// paths (theme/config.json + theme/backgrounds/*), so old WebUI bundles and
	// existing bookmarks keep working during the migration.
	mux.HandleFunc("GET /api/themes", c.handleGetThemeConfig)
	mux.HandleFunc("PUT /api/themes", c.handlePutThemeConfig)
	mux.HandleFunc("POST /api/themes/background", c.handleUploadThemeBackground)
	mux.HandleFunc("GET /api/themes/background/{name}", c.handleGetThemeBackground)
	mux.HandleFunc("GET /api/templates", c.handleListTemplates)
	mux.HandleFunc("GET /api/templates/{name}", c.handleTemplateDetail)
	mux.HandleFunc("POST /api/templates", c.handleCreateTemplate)
	mux.HandleFunc("POST /api/templates/import", c.handleImportTemplate)
	mux.HandleFunc("PUT /api/templates/{name}", c.handleUpdateTemplate)
	mux.HandleFunc("DELETE /api/templates/{name}", c.handleDeleteTemplate)
	mux.HandleFunc("GET /api/projects", c.handleListProjects)
	mux.HandleFunc("GET /api/projects/dirs", c.handleListDirs)
	mux.HandleFunc("POST /api/projects/link", c.handleLinkProject)
	mux.HandleFunc("GET /api/providers", c.handleGetProviders)
	mux.HandleFunc("PUT /api/providers", c.handleUpdateProviders)
	mux.HandleFunc("POST /api/providers/models", c.handleDiscoverModels)
	mux.HandleFunc("GET /api/vault", c.handleListVault)
	mux.HandleFunc("PUT /api/vault/{name...}", c.handlePutVault)
	mux.HandleFunc("DELETE /api/vault/{name...}", c.handleDeleteVault)
	mux.HandleFunc("GET /api/projects/{id}/template-preview", c.handleTemplatePreview)
	mux.HandleFunc("POST /api/projects", c.handleCreateProject)
	mux.HandleFunc("POST /api/projects/{id}/start", c.handleStartProject)
	mux.HandleFunc("POST /api/projects/{id}/stop", c.handleStopProject)
	mux.HandleFunc("POST /api/projects/{id}/restart", c.handleRestartProject)

	// Credential control plane. Client credentials (gateway caller tokens)
	// live at the origin root; worker credentials are project-scoped. Both
	// the client API and worker API are behind the outer gate (loopback bypass
	// included); the internal worker API is loopback-only and exists for local
	// project processes to provision worker credentials.
	mux.HandleFunc("GET /api/client-credentials", c.handleListClientCredentials)
	mux.HandleFunc("POST /api/client-credentials", c.handleIssueClientCredential)
	mux.HandleFunc("DELETE /api/client-credentials/{name}", c.handleRevokeClientCredential)
	mux.HandleFunc("PUT /api/client-credentials/basic", c.handlePutBasicCredential)
	mux.HandleFunc("DELETE /api/client-credentials/basic", c.handleDeleteBasicCredential)

	mux.HandleFunc("GET /api/projects/{id}/worker-credentials", c.handleListWorkerCredentials)
	mux.HandleFunc("POST /api/projects/{id}/worker-credentials", c.handleIssueWorkerCredential)
	mux.HandleFunc("DELETE /api/projects/{id}/worker-credentials/{credentialID}", c.handleRevokeWorkerCredential)
	mux.HandleFunc("DELETE /api/projects/{id}/worker-credentials", c.handleRevokeWorkerCredential)
	mux.HandleFunc("POST /internal/projects/{id}/worker-credentials", c.handleInternalIssueWorkerCredential)
	mux.HandleFunc("POST /internal/projects/{id}/worker-credentials/revoke", c.handleInternalRevokeWorkerCredential)

	// Project WebUIs are reached through the control plane (the only exposed
	// port): /p/<id>/... is served from that project's own loopback WebUI.
	// The bus is a second origin under /p/<id>/bus/; it is more specific than
	// /p/<id>/ so the mux prefers it, and it is exempt from basic auth (the bus
	// authenticates with its own token).
	mux.HandleFunc(projectPrefix+"{id}/bus/", c.handleBusProxy)
	mux.HandleFunc(projectPrefix+"{id}/", c.handleProjectProxy)

	// The login page replaces the browser-native Basic-auth dialog, which some
	// embedded WebViews (WeChat) never show. These paths are exempt from the
	// gate itself so an unauthenticated user can reach the form.
	mux.HandleFunc("GET /login", c.handleLoginPage)
	mux.HandleFunc("POST /login", c.handleLoginSubmit)
	mux.HandleFunc("GET /logout", c.handleLogout)

	// Registered without a method so it cannot conflict with the all-methods
	// /p/{id}/ proxy above ("GET /" vs "/p/{id}/" is ambiguous: the former has a
	// narrower method but a wider path).
	mux.HandleFunc("/", c.handleUI)

	exempt := func(r *stdhttp.Request) bool { return isBusRequest(r) || isAuthPath(r) }
	c.server = &stdhttp.Server{Handler: cors(BasicAuthFunc(c.currentBasicAuth, c.tokens, exempt, mux))}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.server.Shutdown(shutdownCtx)
	}()
	log.Printf("[gateway] listening on %s", c.bound)
	fmt.Printf("niq gateway listening at %s\n", store.LocalhostURL(c.bound))
	if err := c.server.Serve(c.listener); err != nil && err != stdhttp.ErrServerClosed {
		return fmt.Errorf("gateway: %w", err)
	}
	return nil
}

// cors allows a project WebUI (cross-origin, on its own port) to call the
// control plane's projects/start APIs.
func cors(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == "OPTIONS" {
			w.WriteHeader(stdhttp.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
