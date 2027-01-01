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
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("text content type = %q", ct)
	}
	imgPath := filepath.Join(dir, "shot.png")
	imgBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	imgRec := get(imgPath)
	if imgRec.Code != http.StatusOK || imgRec.Header().Get("Content-Type") != "image/png" || string(imgRec.Body.Bytes()) != string(imgBytes) {
		t.Fatalf("image read = status %d type %q body %v", imgRec.Code, imgRec.Header().Get("Content-Type"), imgRec.Body.Bytes())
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
