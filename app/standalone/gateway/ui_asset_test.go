package gateway

import (
	"compress/gzip"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeUIFileCompressesCachesAndRevalidates(t *testing.T) {
	js := strings.Repeat("console.log('niq');\n", 200)
	c := New("127.0.0.1:0")
	c.Mount(UIMount{Prefix: "/", FS: fstest.MapFS{
		"index.html":    {Data: []byte(`<div id="root"></div>`)},
		"assets/app.js": {Data: []byte(js)},
	}})
	srv := httptest.NewServer(stdhttp.HandlerFunc(c.handleUI))
	defer srv.Close()

	// A gzip-capable client gets the compressed body and the immutable cache
	// for a hashed asset.
	client := &stdhttp.Client{Transport: &stdhttp.Transport{DisableCompression: true}}
	req, _ := stdhttp.NewRequest("GET", srv.URL+"/assets/app.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding=%q, want gzip", resp.Header.Get("Content-Encoding"))
	}
	if !strings.Contains(resp.Header.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("Vary=%q, want Accept-Encoding", resp.Header.Get("Vary"))
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("Cache-Control=%q, want immutable", cc)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != js {
		t.Fatalf("decompressed body mismatch: %d bytes", len(got))
	}

	// Revalidation answers 304 without a body.
	req2, _ := stdhttp.NewRequest("GET", srv.URL+"/assets/app.js", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", etag)
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != stdhttp.StatusNotModified {
		t.Fatalf("revalidate status=%d, want 304", resp2.StatusCode)
	}

	// A client that declines gzip gets the identity body.
	req3, _ := stdhttp.NewRequest("GET", srv.URL+"/assets/app.js", nil)
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	if enc := resp3.Header.Get("Content-Encoding"); enc != "" {
		t.Fatalf("identity Content-Encoding=%q", enc)
	}
	raw, _ := io.ReadAll(resp3.Body)
	if string(raw) != js {
		t.Fatalf("identity body mismatch: %d bytes", len(raw))
	}

	// index.html revalidates on every load and is compressed too.
	req4, _ := stdhttp.NewRequest("GET", srv.URL+"/", nil)
	req4.Header.Set("Accept-Encoding", "gzip")
	resp4, err := client.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	defer resp4.Body.Close()
	if cc := resp4.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index Cache-Control=%q, want no-cache", cc)
	}
}
