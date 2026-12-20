package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/client/tui/term"
)

func restoreTheme(t *testing.T) {
	t.Helper()
	old := term.ActiveTheme()
	t.Cleanup(func() { term.SetTheme(old) })
	term.SetTheme("default")
}

// TestThemeSlashCommandOpensPaletteAndApplies pins /theme: it opens the theme
// palette, applying a row switches the active theme, marks the transcript for
// rebuild, flashes the choice, and persists it.
func TestThemeSlashCommandOpensPaletteAndApplies(t *testing.T) {
	restoreTheme(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	c, _ := newTestChat(t)
	c.exMode = true
	c.exText = "theme"

	c.handleKey(context.Background(), press{Kind: pressEnter}, nil)
	if c.palette != menuTheme {
		t.Fatalf(":theme opened palette %v, want menuTheme", c.palette)
	}

	idx := -1
	for i, it := range c.itemsFor(menuTheme) {
		if it.value == "terminal" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("terminal theme missing from the picker")
	}
	c.paletteCur = idx
	c.applyPalette(context.Background())

	if term.ActiveTheme() != "terminal" {
		t.Fatalf("active theme = %q, want terminal", term.ActiveTheme())
	}
	if !c.linesDirty {
		t.Fatal("switching theme must mark the transcript for rebuild")
	}
	if !strings.Contains(c.status, "terminal") {
		t.Fatalf("status = %q, want theme confirmation", c.status)
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("NIQ_HOME"), "common", "tui.json"))
	if err != nil {
		t.Fatalf("theme preference not written: %v", err)
	}
	if !strings.Contains(string(raw), `"terminal"`) {
		t.Fatalf("saved prefs = %q, want terminal", raw)
	}
}

// TestThemeItemsMarkCurrent pins that the picker highlights the active theme.
func TestThemeItemsMarkCurrent(t *testing.T) {
	restoreTheme(t)
	term.SetTheme("terminal")
	for _, it := range themeItems() {
		isCurrent := strings.Contains(it.note, "current")
		if it.value == "terminal" && !isCurrent {
			t.Fatalf("terminal row not marked current: %+v", it)
		}
		if it.value == "default" && isCurrent {
			t.Fatalf("default row marked current while terminal is active: %+v", it)
		}
	}
}

// TestLoadThemePreference pins the startup read: a saved known theme is applied,
// an unknown one leaves the default active.
func TestLoadThemePreference(t *testing.T) {
	restoreTheme(t)
	dir := t.TempDir()
	t.Setenv("NIQ_HOME", dir)
	path := filepath.Join(dir, "common", "tui.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"theme":"terminal"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loadThemePreference()
	if term.ActiveTheme() != "terminal" {
		t.Fatalf("active theme = %q, want terminal", term.ActiveTheme())
	}

	if err := os.WriteFile(path, []byte(`{"theme":"bogus"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	term.SetTheme("default")
	loadThemePreference()
	if term.ActiveTheme() != "default" {
		t.Fatalf("unknown saved theme changed active theme to %q", term.ActiveTheme())
	}
}
