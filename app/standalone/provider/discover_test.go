package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDiscoverModelsReturnsSortedUniqueList verifies the UI-facing shape: names
// deduped, sorted, with the window the API reported.
func TestDiscoverModelsReturnsSortedUniqueList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want /models", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"b","context_window":8192},{"id":"a"},{"id":"b"}]}`))
	}))
	defer srv.Close()

	got, err := DiscoverModels(Entry{Name: "acme", Type: "openai-compatible", BaseURL: srv.URL, APIKey: "sk-t"}, nil)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d models, want 2: %+v", len(got), got)
	}
	if got[0].Name != "a" || got[1].Name != "b" {
		t.Fatalf("order = %+v, want a then b", got)
	}
	if got[1].ContextWindow != 8192 {
		t.Fatalf("b window = %d, want 8192", got[1].ContextWindow)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("marshal: %v", err)
	}
}
