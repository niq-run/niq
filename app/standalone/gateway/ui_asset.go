package gateway

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	stdhttp "net/http"
	pathpkg "path"
	"strconv"
	"strings"
	"time"
)

// uiFile is one immutable bundle file, prepared once and reused: the raw
// bytes, a gzipped copy when the type compresses well, and an ETag for each
// representation.
type uiFile struct {
	raw   []byte
	gz    []byte
	etag  string
	gzTag string
}

// compressible reports whether a bundle path is worth gzipping. The SPA bundle
// is mostly JavaScript/CSS/HTML; fonts and images are already compressed.
func compressible(rel string) bool {
	switch strings.ToLower(pathpkg.Ext(rel)) {
	case ".js", ".mjs", ".css", ".html", ".htm", ".svg", ".json", ".webmanifest", ".map", ".txt", ".xml", ".wasm":
		return true
	}
	return false
}

func (g *Gateway) loadUIFile(fsys fs.FS, rel string) (*uiFile, error) {
	if v, ok := g.uiCache.Load(rel); ok {
		return v.(*uiFile), nil
	}
	raw, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	f := &uiFile{raw: raw, etag: tag}
	if compressible(rel) && len(raw) > 256 {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		// Keep the compressed body only when it actually saves bytes.
		if buf.Len() < len(raw) {
			f.gz = buf.Bytes()
			f.gzTag = `"` + hex.EncodeToString(sum[:12]) + `-gz"`
		}
	}
	actual, _ := g.uiCache.LoadOrStore(rel, f)
	return actual.(*uiFile), nil
}

// acceptsGzip reports whether the client's Accept-Encoding admits gzip (an
// explicit q=0 declines it).
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			k, v, ok := strings.Cut(strings.TrimSpace(f), "=")
			if ok && strings.EqualFold(k, "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		return q > 0
	}
	return false
}

// serveUIFile answers one bundle file: a long-lived immutable cache for the
// hashed assets/ directory, no-store for index.html and other entry files (a
// rebuilt shell must never reuse a cached index pointing at stale asset
// names), gzip when the client allows it, and an ETag so a revalidation is a
// 304 instead of the whole 2MB bundle.
func (g *Gateway) serveUIFile(w stdhttp.ResponseWriter, r *stdhttp.Request, fsys fs.FS, rel string) {
	f, err := g.loadUIFile(fsys, rel)
	if err != nil {
		stdhttp.NotFound(w, r)
		return
	}
	body, tag := f.raw, f.etag
	if f.gz != nil && acceptsGzip(r.Header.Get("Accept-Encoding")) {
		body, tag = f.gz, f.gzTag
		w.Header().Set("Content-Encoding", "gzip")
		// ServeContent would otherwise try to honour byte ranges over the
		// compressed representation.
		r.Header.Del("Range")
	}
	if f.gz != nil {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	if strings.HasPrefix(rel, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// WKWebView can reuse a merely "no-cache" index after a desktop
		// rebuild; entry files are tiny, so forbid storing them at all.
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("ETag", tag)
	// Go's mime table has no entry for the PWA manifest extension, and a
	// sniffed text/plain answer makes browsers reject the manifest.
	ext := pathpkg.Ext(rel)
	ct := mime.TypeByExtension(ext)
	if strings.EqualFold(ext, ".webmanifest") {
		ct = "application/manifest+json"
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	stdhttp.ServeContent(w, r, rel, time.Time{}, bytes.NewReader(body))
}
