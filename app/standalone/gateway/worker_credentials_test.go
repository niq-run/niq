package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/standalone/project"
	"github.com/niq-run/niq/app/standalone/store"
)

func postJSON(t *testing.T, url, body string, header map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestInternalWorkerCredentialIssueIsLoopbackOnly(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("alpha", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	base := newControl(t)

	code, body := postJSON(t, base+"/internal/projects/alpha/worker-credentials", `{"worker_id":"w1","ttl_seconds":60}`, nil)
	if code != http.StatusOK {
		t.Fatalf("issue status=%d body=%s, want 200", code, body)
	}
	var issued struct {
		ID         string `json:"id"`
		Credential string `json:"credential"`
		ProjectID  string `json:"project_id"`
		WorkerID   string `json:"worker_id"`
	}
	if err := json.Unmarshal([]byte(body), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Credential == "" || issued.ProjectID != "alpha" || issued.WorkerID != "w1" {
		t.Fatalf("issued = %+v", issued)
	}

	// Non-loopback peers cannot call the internal issuance endpoint.
	h := &Gateway{workerSessions: map[*workerSession]struct{}{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/projects/alpha/worker-credentials", strings.NewReader(`{"worker_id":"w2"}`))
	req.RemoteAddr = "203.0.113.9:9999"
	req.SetPathValue("id", "alpha")
	rr := httptest.NewRecorder()
	h.handleInternalIssueWorkerCredential(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-loopback internal issue status=%d, want 403", rr.Code)
	}

	// The same internal issue is unavailable when the gateway runs without a
	// loopback peer; store path still resolves on loopback in the test above.
	_ = store.ClientCredentialsPath()
}

func TestBusProxyRequiresWorkerCredentialEvenOnLoopback(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("alpha", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	srv, hits := fakeBus(t)
	setProjectBusPort(t, "alpha", portOf(t, srv.URL))
	base := newControl(t)

	// Missing credential: rejected even though the client is on loopback.
	code, body := doGet(t, base+"/p/alpha/bus/events?worker_id=w")
	if code != http.StatusUnauthorized {
		t.Fatalf("no-credential status=%d (%s), want 401", code, body)
	}

	secret := issueTestWorkerCredential(t, "alpha", "w")
	// Wrong project: a valid credential for alpha must not connect to beta.
	if _, err := project.CreateProject("beta", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	setProjectBusPort(t, "beta", portOf(t, srv.URL))
	code, _ = doGet(t, base+"/p/beta/bus/events?worker_id=w&credential="+secret)
	if code != http.StatusUnauthorized {
		t.Fatalf("cross-project status=%d, want 401", code)
	}

	// Correct credential through Authorization header: forwarded with the
	// gateway-derived worker header.
	req, _ := http.NewRequest(http.MethodGet, base+"/p/alpha/bus/events?worker_id=w", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("X-Niq-Worker-ID", "impostor")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET with credential: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("good credential status=%d (%s), want 200", resp.StatusCode, bodyBytes)
	}
	got := <-hits
	if got.workerHeader != "w" {
		t.Fatalf("upstream worker header = %q, want gateway-derived w (not impostor)", got.workerHeader)
	}
}

func TestRevokeWorkerCredentialClosesActiveStream(t *testing.T) {
	setupProjectsRoot(t)
	if _, err := project.CreateProject("alpha", "", fakeTemplate()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	upstreamDone := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Niq-Worker-ID") != "w" {
			http.Error(w, "missing worker header", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fw, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		if fw != nil {
			fw.Flush()
		}
		close(started)
		<-r.Context().Done()
		close(upstreamDone)
	}))
	defer up.Close()
	setProjectBusPort(t, "alpha", portOf(t, up.URL))
	base := newControl(t)
	secret := issueTestWorkerCredential(t, "alpha", "w")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/p/alpha/bus/events?worker_id=w", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	done := make(chan struct{})
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream SSE never started")
	}

	code, body := postJSON(t, base+"/internal/projects/alpha/worker-credentials/revoke", `{"worker_id":"w"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", code, body)
	}
	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked worker stream did not close at upstream")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked worker client stream did not finish")
	}
}
