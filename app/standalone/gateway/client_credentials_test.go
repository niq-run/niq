package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestClientCredentialControlAPI(t *testing.T) {
	setupProjectsRoot(t)
	base := newControl(t)

	code, body := doGet(t, base+"/api/client-credentials")
	if code != http.StatusOK {
		t.Fatalf("list status=%d body=%s, want 200", code, body)
	}
	if !strings.Contains(body, `"credentials":[]`) {
		t.Fatalf("empty list = %s", body)
	}

	code, body = postJSON(t, base+"/api/client-credentials", `{"name":"ci"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("issue status=%d body=%s, want 200", code, body)
	}
	var issued struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		Credential string `json:"credential"`
		CreatedAt  string `json:"created_at"`
	}
	if err := json.Unmarshal([]byte(body), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.ID != "token:ci" || issued.Kind != "token" || issued.Name != "ci" ||
		!strings.HasPrefix(issued.Credential, "niq_") || issued.CreatedAt == "" {
		t.Fatalf("issued = %+v", issued)
	}

	code, body = doGet(t, base+"/api/client-credentials")
	if code != http.StatusOK {
		t.Fatalf("list after issue status=%d body=%s", code, body)
	}
	if !strings.Contains(body, `"name":"ci"`) {
		t.Fatalf("list missing ci: %s", body)
	}
	if strings.Contains(body, issued.Credential) || strings.Contains(body, "hash") {
		t.Fatalf("list leaked token secret/hash: %s", body)
	}

	// Re-issuing the same name rotates it.
	code, body = postJSON(t, base+"/api/client-credentials", `{"name":"ci"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", code, body)
	}
	var rotated struct {
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal([]byte(body), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Credential == "" || rotated.Credential == issued.Credential {
		t.Fatalf("rotation did not mint a fresh secret: %q", rotated.Credential)
	}

	// Empty names are rejected.
	code, body = postJSON(t, base+"/api/client-credentials", `{"name":"  "}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("empty name status=%d body=%s, want 400", code, body)
	}

	req, _ := http.NewRequest(http.MethodDelete, base+"/api/client-credentials/ci", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	delBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(delBody), `"revoked":["ci"]`) {
		t.Fatalf("revoke status=%d body=%s", resp.StatusCode, delBody)
	}

	code, body = doGet(t, base+"/api/client-credentials")
	if code != http.StatusOK || !strings.Contains(body, `"credentials":[]`) {
		t.Fatalf("list after revoke status=%d body=%s", code, body)
	}
}

func TestBasicCredentialControlAPI(t *testing.T) {
	setupProjectsRoot(t)
	base := newControl(t)

	req, _ := http.NewRequest(http.MethodPut, base+"/api/client-credentials/basic", strings.NewReader(`{"user":"alice","pass":"s3cret"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("put basic: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("put basic status=%d, want 204", resp.StatusCode)
	}

	code, body := doGet(t, base+"/api/client-credentials")
	if code != http.StatusOK || !strings.Contains(body, `"kind":"basic"`) || !strings.Contains(body, `"user":"alice"`) {
		t.Fatalf("list basic status=%d body=%s", code, body)
	}
	if strings.Contains(body, "s3cret") {
		t.Fatalf("list leaked basic password: %s", body)
	}

	req, _ = http.NewRequest(http.MethodDelete, base+"/api/client-credentials/basic", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete basic: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete basic status=%d, want 204", resp.StatusCode)
	}

	code, body = doGet(t, base+"/api/client-credentials")
	if code != http.StatusOK || !strings.Contains(body, `"credentials":[]`) {
		t.Fatalf("list after basic delete status=%d body=%s", code, body)
	}
}
