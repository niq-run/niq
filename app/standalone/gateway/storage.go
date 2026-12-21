package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	stdhttp "net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/niq-run/niq/app/standalone/store"
)

// Generic WebUI storage: the gateway owns only a directory and a path+content
// API. The frontend decides the schema and file layout, so new persisted UI
// state (themes, saved views, future features) does not need a dedicated
// gateway endpoint each time.
//
//	<root>/common/webui/<path>   raw content, UTF-8 text or binary
const maxWebUIStorageBytes = 32 << 20

func webUIStorageRoot() string { return store.WebUIStorageDir() }

// cleanStoragePath validates a client-supplied relative path and returns its
// slash-separated canonical form. Reject absolute paths, traversal, hidden
// entries and backslashes; callers remain inside the storage root.
func cleanStoragePath(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "/") || len(raw) > 512 || strings.ContainsAny(raw, "\\\x00") {
		return "", false
	}
	parts := strings.Split(raw, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	rel := path.Clean(strings.Join(parts, "/"))
	if rel == "." || rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func storageFilePath(rel string) string {
	return filepath.Join(webUIStorageRoot(), filepath.FromSlash(rel))
}

func storagePublicURL(rel string) string {
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/api/storage/" + strings.Join(parts, "/")
}

func readWebUIStorage(rel string) ([]byte, error) {
	return os.ReadFile(storageFilePath(rel))
}

func writeWebUIStorage(rel string, body []byte) error {
	full := storageFilePath(rel)
	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".webui-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, full); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func (c *Gateway) handleListStorage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	root := webUIStorageRoot()
	prefix := strings.Trim(strings.TrimSpace(r.URL.Query().Get("prefix")), "/")
	paths := make([]string, 0)
	err := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if prefix == "" || strings.HasPrefix(rel, prefix) {
			if _, ok := cleanStoragePath(rel); ok {
				paths = append(paths, rel)
			}
		}
		return nil
	})
	if err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	sort.Strings(paths)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"paths": paths})
}

func (c *Gateway) handleGetStorage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	rel, ok := cleanStoragePath(r.PathValue("path"))
	if !ok {
		stdhttp.Error(w, "invalid storage path", 400)
		return
	}
	body, err := readWebUIStorage(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			stdhttp.NotFound(w, r)
			return
		}
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	// Content is frontend-managed and can change independently of its path, so
	// storage responses always revalidate from the gateway.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

func (c *Gateway) handlePutStorage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	rel, ok := cleanStoragePath(r.PathValue("path"))
	if !ok {
		stdhttp.Error(w, "invalid storage path", 400)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebUIStorageBytes+1))
	if err != nil {
		stdhttp.Error(w, err.Error(), 400)
		return
	}
	if len(body) > maxWebUIStorageBytes {
		stdhttp.Error(w, "storage content too large", stdhttp.StatusRequestEntityTooLarge)
		return
	}
	if err := writeWebUIStorage(rel, body); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(stdhttp.StatusNoContent)
}

func (c *Gateway) handleDeleteStorage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	rel, ok := cleanStoragePath(r.PathValue("path"))
	if !ok {
		stdhttp.Error(w, "invalid storage path", 400)
		return
	}
	full := storageFilePath(rel)
	st, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			stdhttp.NotFound(w, r)
			return
		}
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	if st.IsDir() {
		stdhttp.Error(w, "storage path is a directory", 400)
		return
	}
	if err := os.Remove(full); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(stdhttp.StatusNoContent)
}
