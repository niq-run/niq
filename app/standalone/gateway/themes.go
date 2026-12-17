package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	stdhttp "net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/standalone/store"
)

// Theme configuration lives on disk in the local theme directory
// (<root>/common/theme by default):
//
//	theme.json              all theme settings (mode, selected schemes, custom
//	                        palettes, background image config)
//	backgrounds/<name>      uploaded background images referenced by theme.json
//
// The SPA owns the JSON schema; the gateway only validates that it is a JSON
// object, writes it atomically and serves uploaded background files.

const maxThemeConfigBytes = 4 << 20
const maxThemeBackgroundBytes = 16 << 20

func themeConfigPath() string     { return filepath.Join(store.ThemeDir(), "theme.json") }
func themeBackgroundsDir() string { return filepath.Join(store.ThemeDir(), "backgrounds") }

func (c *Gateway) handleGetThemeConfig(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	raw, err := os.ReadFile(themeConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
			return
		}
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if !json.Valid(raw) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (c *Gateway) handlePutThemeConfig(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxThemeConfigBytes+1))
	if err != nil {
		stdhttp.Error(w, err.Error(), 400)
		return
	}
	if len(body) > maxThemeConfigBytes {
		stdhttp.Error(w, "theme config too large", stdhttp.StatusRequestEntityTooLarge)
		return
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		stdhttp.Error(w, "theme config must be a JSON object", 400)
		return
	}
	dir := store.ThemeDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	tmp, err := os.CreateTemp(dir, ".theme-*.tmp")
	if err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if err := os.Rename(tmpName, themeConfigPath()); err != nil {
		os.Remove(tmpName)
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(stdhttp.StatusNoContent)
}

var themeBackgroundExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".avif": true, ".svg": true,
}

func (c *Gateway) handleUploadThemeBackground(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxThemeBackgroundBytes+1<<20)
	if err := r.ParseMultipartForm(maxThemeBackgroundBytes); err != nil {
		stdhttp.Error(w, "invalid multipart upload: "+err.Error(), 400)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		stdhttp.Error(w, "file field is required", 400)
		return
	}
	defer file.Close()
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if ext == "" {
		if ct := header.Header.Get("Content-Type"); ct != "" {
			if exts, _ := mime.ExtensionsByType(ct); len(exts) > 0 {
				ext = strings.ToLower(exts[0])
			}
		}
	}
	if ext == ".jpe" {
		ext = ".jpg"
	}
	if !themeBackgroundExts[ext] {
		stdhttp.Error(w, "unsupported image type", 400)
		return
	}
	dir := themeBackgroundsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	var nb [8]byte
	_, _ = rand.Read(nb[:])
	name := "bg-" + hex.EncodeToString(nb[:]) + ext
	dest := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".bg-*.tmp")
	if err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	tmpName := tmp.Name()
	written, copyErr := io.Copy(tmp, io.LimitReader(file, maxThemeBackgroundBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || written > maxThemeBackgroundBytes {
		os.Remove(tmpName)
		if written > maxThemeBackgroundBytes {
			stdhttp.Error(w, "background image too large", stdhttp.StatusRequestEntityTooLarge)
		} else {
			stdhttp.Error(w, "failed to save background image", 500)
		}
		return
	}
	if err := os.Rename(tmpName, dest); err != nil {
		os.Remove(tmpName)
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": "/api/themes/background/" + name})
}

func (c *Gateway) handleGetThemeBackground(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	name := r.PathValue("name")
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		stdhttp.NotFound(w, r)
		return
	}
	path := filepath.Join(themeBackgroundsDir(), name)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		stdhttp.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	stdhttp.ServeFile(w, r, path)
}
