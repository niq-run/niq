package gateway

import (
	"strings"
	"testing"
)

// TestControlProvidersValidateSecretRefs: a provider's api_key/headers are
// references, and saving one that points at a missing vault entry is rejected
// instead of silently producing a client that fails on its first request.
func TestControlProvidersValidateSecretRefs(t *testing.T) {
	base := newControlWithHome(t)

	if code, body := doJSON(t, "PUT", base+"/api/vault/present", `{"value":"k"}`); code != 200 {
		t.Fatalf("seed vault status=%d (%s)", code, body)
	}

	ok := `{"providers":[{"name":"p","type":"deepseek","api_key":"vault://present"}]}`
	if code, body := doJSON(t, "PUT", base+"/api/providers", ok); code != 204 {
		t.Fatalf("present ref status=%d (%s), want 204", code, body)
	}

	missing := `{"providers":[{"name":"p","type":"deepseek","api_key":"vault://missing"}]}`
	code, body := doJSON(t, "PUT", base+"/api/providers", missing)
	if code != 400 || !strings.Contains(body, "api_key") {
		t.Fatalf("missing ref status=%d (%s), want 400 naming api_key", code, body)
	}
}
