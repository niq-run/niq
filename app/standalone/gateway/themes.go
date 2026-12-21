package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	stdhttp "net/http"
	"os"
	"path/filepath"
	"strings"
)

// Theme data lives in the generic WebUI storage under theme/config.json and
// theme/backgrounds/<name>. The old /api/themes* handlers remain as
// compatibility shims over those same storage files.

const maxThemeConfigBytes = 4 << 20
const maxThemeBackgroundBytes = 16 << 20
const (
	themeStorageConfigPath     = "theme/config.json"
	themeStorageBackgroundsDir = "theme/backgrounds"
)

func (c *Gateway) handleGetThemeConfig(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body, err := readWebUIStorage(themeStorageConfigPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
			return
		}
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if !json.Valid(body) {
		body = []byte("{}")
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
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
	if err := writeWebUIStorage(themeStorageConfigPath, body); err != nil {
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
	data, err := io.ReadAll(io.LimitReader(file, maxThemeBackgroundBytes+1))
	if err != nil {
		stdhttp.Error(w, "failed to read background image", 500)
		return
	}
	if len(data) > maxThemeBackgroundBytes {
		stdhttp.Error(w, "background image too large", stdhttp.StatusRequestEntityTooLarge)
		return
	}
	var nb [8]byte
	_, _ = rand.Read(nb[:])
	name := "bg-" + hex.EncodeToString(nb[:]) + ext
	rel := themeStorageBackgroundsDir + "/" + name
	if err := writeWebUIStorage(rel, data); err != nil {
		stdhttp.Error(w, "failed to save background image", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": storagePublicURL(rel)})
}

func (c *Gateway) handleGetThemeBackground(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	name := r.PathValue("name")
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		stdhttp.NotFound(w, r)
		return
	}
	rel := themeStorageBackgroundsDir + "/" + name
	body, err := readWebUIStorage(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			stdhttp.NotFound(w, r)
			return
		}
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(body)
}
