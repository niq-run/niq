package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
)

const defaultWorkerCredentialTTL = 180 * 24 * time.Hour

type workerCredentialIssueRequest struct {
	WorkerID   string `json:"worker_id"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
	Ephemeral  bool   `json:"ephemeral,omitempty"`
	IssuedBy   string `json:"issued_by,omitempty"`
}

type workerCredentialView struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"project_id"`
	WorkerID  string     `json:"worker_id"`
	Status    string     `json:"status"`
	IssuedBy  string     `json:"issued_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
}

func workerView(c auth.WorkerCredential) workerCredentialView {
	return workerCredentialView{
		ID: c.ID, ProjectID: c.ProjectID, WorkerID: c.WorkerID,
		Status: c.Status, IssuedBy: c.IssuedBy, CreatedAt: c.CreatedAt,
		ExpiresAt: c.ExpiresAt, RevokedAt: c.RevokedAt, LastUsed: c.LastUsed,
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (c *Gateway) issueWorkerCredential(projectID string, req workerCredentialIssueRequest, defaultIssuer string) (auth.IssuedWorkerCredential, int, error) {
	st, err := c.credentials()
	if err != nil {
		return auth.IssuedWorkerCredential{}, http.StatusInternalServerError, err
	}
	req.WorkerID = strings.TrimSpace(req.WorkerID)
	if req.WorkerID == "" {
		return auth.IssuedWorkerCredential{}, http.StatusBadRequest, errText("worker_id is required")
	}
	if strings.TrimSpace(projectID) == "" {
		return auth.IssuedWorkerCredential{}, http.StatusBadRequest, errText("project id is required")
	}
	ttl := defaultWorkerCredentialTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	if req.Ephemeral {
		ttl = 0 // memory-only, lifetime is the connection
	}
	issuedBy := strings.TrimSpace(req.IssuedBy)
	if issuedBy == "" {
		issuedBy = defaultIssuer
	}
	issued, err := st.IssueWorker(projectID, req.WorkerID, ttl, issuedBy, req.Ephemeral)
	if err != nil {
		return auth.IssuedWorkerCredential{}, http.StatusInternalServerError, err
	}
	return issued, http.StatusOK, nil
}

type errText string

func (e errText) Error() string { return string(e) }

// handleInternalIssueWorkerCredential is the loopback-only control call a local
// project process uses to mint a worker credential.
func (c *Gateway) handleInternalIssueWorkerCredential(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "internal endpoint is loopback-only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req workerCredentialIssueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	projectID := r.PathValue("id")
	issued, status, err := c.issueWorkerCredential(projectID, req, "project:"+projectID)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, issued)
}

// handleIssueWorkerCredential is the client-authenticated control endpoint.
func (c *Gateway) handleIssueWorkerCredential(w http.ResponseWriter, r *http.Request) {
	var req workerCredentialIssueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	issued, status, err := c.issueWorkerCredential(r.PathValue("id"), req, "client")
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, issued)
}

// handleInternalRevokeWorkerCredential revokes by worker id (all credentials) or
// by credential id, closing matching active streams.
func (c *Gateway) handleInternalRevokeWorkerCredential(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "internal endpoint is loopback-only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		WorkerID     string `json:"worker_id"`
		CredentialID string `json:"credential_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	projectID := r.PathValue("id")
	revoked, err := c.revokeWorkerCredential(projectID, req.CredentialID, req.WorkerID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"revoked": revoked})
}

func (c *Gateway) revokeWorkerCredential(projectID, credentialID, workerID string) ([]string, error) {
	st, err := c.credentials()
	if err != nil {
		return nil, err
	}
	var revoked []string
	switch {
	case strings.TrimSpace(credentialID) != "":
		ok, err := st.RevokeWorkerCredential(projectID, credentialID)
		if err != nil {
			return nil, err
		}
		if ok {
			revoked = []string{credentialID}
		}
	case strings.TrimSpace(workerID) != "":
		revoked, err = st.RevokeWorker(projectID, workerID)
		if err != nil {
			return nil, err
		}
	default:
		return nil, errText("worker_id or credential_id is required")
	}
	for _, id := range revoked {
		c.closeWorkerSessions(projectID, id, workerID)
	}
	return revoked, nil
}

func (c *Gateway) handleRevokeWorkerCredential(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	credentialID := r.PathValue("credentialID")
	workerID := r.URL.Query().Get("worker_id")
	if credentialID == "" && workerID == "" {
		http.Error(w, "worker_id or credential_id is required", http.StatusBadRequest)
		return
	}
	revoked, err := c.revokeWorkerCredential(projectID, credentialID, workerID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"revoked": revoked})
}

func (c *Gateway) handleListWorkerCredentials(w http.ResponseWriter, r *http.Request) {
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	records := st.ListWorkers(r.PathValue("id"))
	sort.SliceStable(records, func(i, j int) bool { return records[i].CreatedAt.After(records[j].CreatedAt) })
	views := make([]workerCredentialView, 0, len(records))
	for _, rec := range records {
		views = append(views, workerView(rec))
	}
	writeJSON(w, map[string]any{"credentials": views})
}

// workerSession is one live external-worker SSE stream. Revocation cancels its
// context, which tears down the proxied upstream stream so a revoked worker
// cannot keep receiving events.
type workerSession struct {
	projectID    string
	credentialID string
	workerID     string
	cancel       context.CancelFunc
}

func (c *Gateway) trackWorkerSession(projectID, credentialID, workerID string, cancel context.CancelFunc) *workerSession {
	s := &workerSession{projectID: projectID, credentialID: credentialID, workerID: workerID, cancel: cancel}
	c.workerSessionsMu.Lock()
	if c.workerSessions == nil {
		c.workerSessions = map[*workerSession]struct{}{}
	}
	c.workerSessions[s] = struct{}{}
	c.workerSessionsMu.Unlock()
	return s
}

func (c *Gateway) untrackWorkerSession(s *workerSession) {
	c.workerSessionsMu.Lock()
	delete(c.workerSessions, s)
	c.workerSessionsMu.Unlock()
}

func (c *Gateway) closeWorkerSessions(projectID, credentialID, workerID string) {
	c.workerSessionsMu.Lock()
	defer c.workerSessionsMu.Unlock()
	for s := range c.workerSessions {
		if s.projectID != projectID {
			continue
		}
		if (credentialID != "" && s.credentialID == credentialID) || (workerID != "" && s.workerID == workerID) {
			s.cancel()
			delete(c.workerSessions, s)
		}
	}
}
