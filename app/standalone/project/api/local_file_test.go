package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestHandleLocalFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.md")
	if err := os.WriteFile(path, []byte("# hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{}

	get := func(rawPath string) *httptest.ResponseRecorder {
		target := "/api/local-file?path=" + url.QueryEscape(rawPath)
		rec := httptest.NewRecorder()
		s.handleLocalFile(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	rec := get(path)
	if rec.Code != http.StatusOK || rec.Body.String() != "# hello\n" {
		t.Fatalf("read = status %d body %q", rec.Code, rec.Body.String())
	}
	if rec := get(filepath.Join(dir, "missing.md")); rec.Code != http.StatusNotFound {
		t.Fatalf("missing file status = %d, want 404", rec.Code)
	}
	if rec := get("relative.md"); rec.Code != http.StatusBadRequest {
		t.Fatalf("relative path status = %d, want 400", rec.Code)
	}
	if rec := get(dir); rec.Code != http.StatusBadRequest {
		t.Fatalf("directory status = %d, want 400", rec.Code)
	}
}
