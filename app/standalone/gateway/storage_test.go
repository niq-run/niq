package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newStorageTestGateway(t *testing.T) *Gateway {
	t.Helper()
	t.Setenv("NIQ_HOME", t.TempDir())
	return New("127.0.0.1:0")
}

func TestWebUIStoragePutGetListDelete(t *testing.T) {
	c := newStorageTestGateway(t)
	put := func(rel, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/storage/"+rel, strings.NewReader(body))
		req.SetPathValue("path", rel)
		rec := httptest.NewRecorder()
		c.handlePutStorage(rec, req)
		return rec
	}
	get := func(rel string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/storage/"+rel, nil)
		req.SetPathValue("path", rel)
		rec := httptest.NewRecorder()
		c.handleGetStorage(rec, req)
		return rec
	}

	if rec := put("views/worker-selector.json", `[{"name":"专项"}]`); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := put("theme/config.json", `{"mode":"dark"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT theme status=%d", rec.Code)
	}
	rec := get("views/worker-selector.json")
	if rec.Code != http.StatusOK || rec.Body.String() != `[{"name":"专项"}]` {
		t.Fatalf("GET = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Cache-Control"); ct != "no-store" {
		t.Fatalf("GET Cache-Control=%q, want no-store", ct)
	}
	if rec := get("views/missing.json"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing GET status=%d", rec.Code)
	}

	// Listing returns sorted files, optionally narrowed by a prefix.
	listReq := httptest.NewRequest(http.MethodGet, "/api/storage?prefix=views/", nil)
	listRec := httptest.NewRecorder()
	c.handleListStorage(listRec, listReq)
	var listed struct {
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Paths) != 1 || listed.Paths[0] != "views/worker-selector.json" {
		t.Fatalf("listed paths=%v", listed.Paths)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/storage/views/worker-selector.json", nil)
	delReq.SetPathValue("path", "views/worker-selector.json")
	delRec := httptest.NewRecorder()
	c.handleDeleteStorage(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status=%d", delRec.Code)
	}
	if rec := get("views/worker-selector.json"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET after delete status=%d", rec.Code)
	}
}

func TestWebUIStorageRejectsUnsafePathsAndOversize(t *testing.T) {
	c := newStorageTestGateway(t)
	for _, rel := range []string{"../escape", "a/../../b", "/absolute", ".hidden", "a//b", `a\b`} {
		req := httptest.NewRequest(http.MethodPut, "/api/storage/"+rel, strings.NewReader("x"))
		req.SetPathValue("path", rel)
		rec := httptest.NewRecorder()
		c.handlePutStorage(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("path %q status=%d, want 400", rel, rec.Code)
		}
	}
	big := bytes.Repeat([]byte("x"), maxWebUIStorageBytes+1)
	req := httptest.NewRequest(http.MethodPut, "/api/storage/big.bin", bytes.NewReader(big))
	req.SetPathValue("path", "big.bin")
	rec := httptest.NewRecorder()
	c.handlePutStorage(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status=%d, want 413", rec.Code)
	}
}
