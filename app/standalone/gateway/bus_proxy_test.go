package gateway

import (
	"io"
	"net/http"
	"time"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
	"github.com/niq-run/niq/app/standalone/store"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/project"
)

// setProjectBusPort gives an existing project the given bus port, as the
// project process would persist it on start.
func setProjectBusPort(t *testing.T, id, port string) {
	t.Helper()
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("port %q: %v", port, err)
	}
	p, err := project.LoadProject(id)
	if err != nil {
		t.Fatalf("load project: %v", err)
	}
	p.Ports.Bus = n
	if err := project.SaveProject(p); err != nil {
		t.Fatalf("save project: %v", err)
	}
}

type busHit struct {
	method, path, query, body, workerHeader string
}

// fakeBus starts an upstream that records what the gateway forwards.
func fakeBus(t *testing.T) (*httptest.Server, <-chan busHit) {
	t.Helper()
	hits := make(chan busHit, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hits <- busHit{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(body), workerHeader: r.Header.Get("X-Niq-Worker-ID")}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func portOf(t *testing.T, rawurl string) string {
	t.Helper()
	u, err := url.Parse(rawurl)
	if err != nil {
		t.Fatalf("parse %q: %v", rawurl, err)
	}
	return u.Port()
}

// TestBusProxyForwardsEndpoints asserts the two transport endpoints are
// forwarded under the /p/<id>/bus mount with the prefix stripped and the
// credential query left untouched.
func TestBusProxyForwardsEndpoints(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("alpha", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	srv, hits := fakeBus(t)
	setProjectBusPort(t, "alpha", portOf(t, srv.URL))
	base := newControl(t)
	secret := issueTestWorkerCredential(t, "alpha", "w")

	req, _ := http.NewRequest(http.MethodGet, base+"/p/alpha/bus/events?worker_id=w", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("events request: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events status=%d (%s), want 200", resp.StatusCode, bodyBytes)
	}
	got := <-hits
	if got.method != http.MethodGet || got.path != "/events" {
		t.Fatalf("forwarded %s %s, want GET /events", got.method, got.path)
	}
	if strings.Contains(got.query, "credential=") {
		t.Fatalf("credential query leaked upstream: %q", got.query)
	}
	if got.workerHeader != "w" {
		t.Fatalf("upstream worker header = %q, want w", got.workerHeader)
	}

	req, _ = http.NewRequest(http.MethodPost, base+"/p/alpha/bus/publish", strings.NewReader(`{"x":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish status=%d, want 200", resp.StatusCode)
	}
	got = <-hits
	if got.method != http.MethodPost || got.path != "/publish" {
		t.Fatalf("forwarded %s %s, want POST /publish", got.method, got.path)
	}
	if got.body != `{"x":1}` {
		t.Fatalf("publish body not forwarded: %q", got.body)
	}
}

// TestBusProxyScopesPaths asserts the mount is not a general bus proxy: only
// the transport's endpoints are reachable.
func TestBusProxyScopesPaths(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("alpha", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	srv, _ := fakeBus(t)
	setProjectBusPort(t, "alpha", portOf(t, srv.URL))
	base := newControl(t)

	for _, path := range []string{"/p/alpha/bus/foo", "/p/alpha/bus/", "/p/alpha/bus/events/extra"} {
		if code, body := doGet(t, base+path); code != http.StatusNotFound {
			t.Fatalf("%s status=%d (%s), want 404", path, code, body)
		}
	}
}

// TestBusProxyNotRunning asserts a project without a bus port answers 502 with
// an explanatory message, like the WebUI proxy does for its own port.
func TestBusProxyNotRunning(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("stopped", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	base := newControl(t)

	code, body := doGet(t, base+"/p/stopped/bus/events")
	if code != http.StatusBadGateway {
		t.Fatalf("status=%d (%s), want 502", code, body)
	}
	if !strings.Contains(body, "not running") {
		t.Fatalf("body should explain the project is not running: %s", body)
	}
}

// TestBusRequestScope asserts the auth exemption is exact: only /p/<id>/bus/…
// is a bus request, not a deeper path that merely contains "bus".
func TestBusRequestScope(t *testing.T) {
	cases := map[string]bool{
		"/p/alpha/bus/events":     true,
		"/p/alpha/bus/publish":    true,
		"/p/alpha/bus":            true,
		"/p/alpha/api/bus/events": false,
		"/p/alpha/bus/foo/bar":    true, // scope is checked by the handler, not here
		"/api/projects":           false,
	}
	for path, want := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if got := isBusRequest(req); got != want {
			t.Fatalf("isBusRequest(%q)=%v, want %v", path, got, want)
		}
	}
}

// TestBasicAuthExempt asserts a bus request from a non-loopback peer skips the
// gateway gate, while the normal API surface still demands credentials.
func TestBasicAuthExempt(t *testing.T) {
	hit := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true })
	h := BasicAuthExempt("alice", "s3cret", nil, func(r *http.Request) bool {
		return isBusRequest(r)
	}, next)

	call := func(path string, creds bool) *httptest.ResponseRecorder {
		hit = false
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "203.0.113.7:5555"
		if creds {
			req.SetBasicAuth("alice", "s3cret")
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	if rr := call("/p/alpha/bus/events?credential=tok", false); !hit || rr.Code != http.StatusOK {
		t.Fatalf("bus path: hit=%v code=%d, want pass-through 200", hit, rr.Code)
	}
	if rr := call("/p/alpha/api/workers", false); hit || rr.Code != http.StatusUnauthorized {
		t.Fatalf("api path: hit=%v code=%d, want 401", hit, rr.Code)
	}
	if rr := call("/p/alpha/api/workers", true); !hit || rr.Code != http.StatusOK {
		t.Fatalf("api path with creds: hit=%v code=%d, want 200", hit, rr.Code)
	}
}

// TestRedactURI asserts the bus token is removed before a URI is logged.
func TestRedactURI(t *testing.T) {
	u, err := url.Parse("http://gw/p/alpha/bus/events?worker_id=w&credential=secret")
	if err != nil {
		t.Fatal(err)
	}
	got := redactURI(u)
	if strings.Contains(got, "secret") {
		t.Fatalf("redacted URI still contains the token: %s", got)
	}
	if !strings.Contains(got, "credential=REDACTED") {
		t.Fatalf("redacted URI should carry credential=REDACTED: %s", got)
	}
}

// issueTestWorkerCredential mints one credential through the gateway auth module
// for a bus proxy test.
func issueTestWorkerCredential(t *testing.T, projectID, workerID string) string {
	t.Helper()
	st, err := auth.Open(store.ClientCredentialsPath(), store.WorkerCredentialsPath())
	if err != nil {
		t.Fatalf("open auth store: %v", err)
	}
	issued, err := st.IssueWorker(projectID, workerID, time.Hour, "test", false)
	if err != nil {
		t.Fatalf("issue worker credential: %v", err)
	}
	return issued.Secret
}
