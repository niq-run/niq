package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientIssuesAndRevokesWorkerCredential(t *testing.T) {
	type call struct {
		path string
		body map[string]any
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %q", r.Header.Get("Content-Type"))
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("request body not JSON: %v", err)
		}
		calls = append(calls, call{path: r.URL.Path, body: body})
		switch {
		case strings.HasSuffix(r.URL.Path, "/revoke"):
			w.WriteHeader(http.StatusOK)
		default:
			_ = json.NewEncoder(w).Encode(IssuedWorkerCredential{
				ID: "cred-1", ProjectID: "alpha", WorkerID: "w1",
				Secret: "niqw_secret", CreatedAt: time.Unix(1, 0).UTC(),
			})
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	issued, err := c.IssueWorker(context.Background(), "alpha", "w1", 90*time.Second, true, "project:alpha")
	if err != nil {
		t.Fatalf("IssueWorker: %v", err)
	}
	if issued.ID != "cred-1" || issued.Secret != "niqw_secret" {
		t.Fatalf("issued = %+v", issued)
	}
	if err := c.RevokeWorker(context.Background(), "alpha", "w1"); err != nil {
		t.Fatalf("RevokeWorker: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].path != "/internal/projects/alpha/worker-credentials" {
		t.Fatalf("issue path = %q", calls[0].path)
	}
	if calls[0].body["worker_id"] != "w1" || calls[0].body["ttl_seconds"] != float64(90) ||
		calls[0].body["ephemeral"] != true || calls[0].body["issued_by"] != "project:alpha" {
		t.Fatalf("issue body = %+v", calls[0].body)
	}
	if calls[1].path != "/internal/projects/alpha/worker-credentials/revoke" || calls[1].body["worker_id"] != "w1" {
		t.Fatalf("revoke call = %+v", calls[1])
	}
}

func TestClientRejectsEmptyOrFailedIssueAndRevoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/projects/bad/worker-credentials" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/internal/projects/empty/worker-credentials" {
			_, _ = w.Write([]byte(`{"id":"c1"}`))
			return
		}
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}

	if _, err := c.IssueWorker(context.Background(), "bad", "w1", time.Minute, false, "test"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("IssueWorker on 500 = %v, want status error", err)
	}
	if _, err := c.IssueWorker(context.Background(), "empty", "w1", time.Minute, false, "test"); err == nil {
		t.Fatal("IssueWorker with empty secret must fail")
	}
	if err := c.RevokeWorker(context.Background(), "bad", "w1"); err == nil {
		t.Fatal("RevokeWorker on 403 must fail")
	}
}
