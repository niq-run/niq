package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/client/tui/term"
)

// tuiPrefs is the chat view's persisted preferences. It lives next to the other
// per-user files under <NIQ_HOME|~/.niq>/common/. Only the theme is stored for
// now; unknown/missing ids fall back to the default theme.
type tuiPrefs struct {
	Theme string `json:"theme,omitempty"`
}

// tuiPrefsPath mirrors store.Root() without importing the standalone layer:
// NIQ_HOME wins, then ~/.niq.
func tuiPrefsPath() string {
	root := strings.TrimSpace(os.Getenv("NIQ_HOME"))
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		root = filepath.Join(home, ".niq")
	} else if root == "~" || strings.HasPrefix(root, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			root = filepath.Join(home, strings.TrimPrefix(root, "~"))
		}
	}
	return filepath.Join(root, "common", "tui.json")
}

// loadThemePreference applies the saved theme, if any. A missing or unreadable
// file (or an unknown theme id) leaves the default theme active.
func loadThemePreference() {
	path := tuiPrefsPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var p tuiPrefs
	if json.Unmarshal(raw, &p) != nil || p.Theme == "" {
		return
	}
	term.SetTheme(p.Theme)
}

// applyThemeChoice switches the active theme and persists the choice
// best-effort. It reports whether the id named a known theme.
func applyThemeChoice(id string) bool {
	if !term.SetTheme(id) {
		return false
	}
	saveThemePreference(id)
	return true
}

func saveThemePreference(id string) {
	path := tuiPrefsPath()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(tuiPrefs{Theme: id})
	if err != nil {
		return
	}
	_ = os.WriteFile(path, append(raw, '\n'), 0o644)
}
