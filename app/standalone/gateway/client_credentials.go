package gateway

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/gateway/auth"
)

// clientCredentialView is the metadata of one gateway caller credential. It
// never carries a password, token plaintext, or digest.
type clientCredentialView struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	User      string     `json:"user,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func clientView(rec auth.ClientCredentialInfo) clientCredentialView {
	name := rec.Subject
	if rec.Kind == auth.ClientKindBasic {
		if rec.User != "" {
			name = rec.User
		} else if name == "" {
			name = "operator"
		}
	}
	return clientCredentialView{
		ID: rec.ID, Kind: rec.Kind, Name: name, User: rec.User,
		CreatedAt: rec.CreatedAt, ExpiresAt: rec.ExpiresAt,
	}
}

func (c *Gateway) handleListClientCredentials(w http.ResponseWriter, r *http.Request) {
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	records, err := st.ListClientCredentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	views := make([]clientCredentialView, 0, len(records))
	for _, rec := range records {
		views = append(views, clientView(rec))
	}
	sort.SliceStable(views, func(i, j int) bool {
		if !views[i].CreatedAt.Equal(views[j].CreatedAt) {
			return views[i].CreatedAt.After(views[j].CreatedAt)
		}
		return views[i].ID < views[j].ID
	})
	writeJSON(w, map[string]any{"credentials": views})
}

// handleIssueClientCredential mints or rotates a named client token. The
// plaintext credential is returned once; only its digest is stored.
func (c *Gateway) handleIssueClientCredential(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	plain, err := st.IssueToken(in.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	createdAt := time.Now().UTC()
	if records, lerr := st.ListClientCredentials(); lerr == nil {
		for _, rec := range records {
			if rec.Kind == auth.ClientKindToken && rec.Subject == in.Name {
				createdAt = rec.CreatedAt
				break
			}
		}
	}
	writeJSON(w, map[string]any{
		"id":         "token:" + in.Name,
		"kind":       auth.ClientKindToken,
		"name":       in.Name,
		"credential": plain,
		"created_at": createdAt,
	})
}

// handleRevokeClientCredential removes the named client token.
func (c *Gateway) handleRevokeClientCredential(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		http.Error(w, "token name is required", http.StatusBadRequest)
		return
	}
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ok, err := st.RevokeToken(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	revoked := make([]string, 0, 1)
	if ok {
		revoked = append(revoked, name)
	}
	writeJSON(w, map[string]any{"revoked": revoked})
}

// handlePutBasicCredential replaces the operator Basic Auth pair and applies
// it to the live gate immediately.
func (c *Gateway) handlePutBasicCredential(w http.ResponseWriter, r *http.Request) {
	var in struct {
		User string `json:"user"`
		Pass string `json:"pass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	in.User = strings.TrimSpace(in.User)
	if in.User == "" || in.Pass == "" {
		http.Error(w, "user and pass are required", http.StatusBadRequest)
		return
	}
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := st.SetBasic(in.User, in.Pass); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.SetBasicAuth(in.User, in.Pass)
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteBasicCredential removes the operator Basic Auth record.
func (c *Gateway) handleDeleteBasicCredential(w http.ResponseWriter, r *http.Request) {
	st, err := c.credentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := st.ClearBasic(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.SetBasicAuth("", "")
	w.WriteHeader(http.StatusNoContent)
}
