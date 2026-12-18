package term

import (
	"strings"
	"testing"
)

func TestThemeRegistry(t *testing.T) {
	old := activeTheme
	defer func() { activeTheme = old }()
	activeTheme = defaultTheme

	ids := map[string]bool{}
	for _, th := range Themes() {
		ids[th.ID] = true
	}
	for _, want := range []string{"default", "terminal"} {
		if !ids[want] {
			t.Fatalf("theme %q missing from registry: %v", want, ids)
		}
	}
	if ActiveTheme() != "default" {
		t.Fatalf("active theme = %q, want default", ActiveTheme())
	}
	if !SetTheme("terminal") || ActiveTheme() != "terminal" {
		t.Fatal("SetTheme(terminal) did not switch")
	}
	if SetTheme("no-such-theme") || ActiveTheme() != "terminal" {
		t.Fatal("unknown theme id must be rejected without changing the active theme")
	}
	if !SetTheme("default") || ActiveTheme() != "default" {
		t.Fatal("SetTheme(default) did not switch back")
	}
}

func TestTerminalThemeColours(t *testing.T) {
	oldAnsi, oldTrue, old256, oldTheme := Ansi, Truecolor, color256, activeTheme
	defer func() { Ansi, Truecolor, color256, activeTheme = oldAnsi, oldTrue, old256, oldTheme }()
	Ansi, Truecolor, color256 = true, true, true
	if !SetTheme("terminal") {
		t.Fatal("terminal theme not registered")
	}

	if got, want := Green("x"), "\x1b[38;2;51;255;51mx\x1b[0m"; got != want {
		t.Fatalf("Green = %q, want %q", got, want)
	}
	if got, want := Selected("x"), "\x1b[48;2;51;255;51;38;2;4;20;10mx\x1b[0m"; got != want {
		t.Fatalf("Selected = %q, want %q", got, want)
	}
	if got, want := BrandBg(), "\x1b[48;2;51;255;51m"; got != want {
		t.Fatalf("BrandBg = %q, want %q", got, want)
	}
	if got := BandTool.Bg(); got != "\x1b[48;2;16;32;22m" {
		t.Fatalf("BandTool.Bg = %q, want the terminal tool surface", got)
	}
	if got := BlockSurface(BandTool); !strings.Contains(got, "38;2;77;255;102") || !strings.Contains(got, "48;2;16;32;22") {
		t.Fatalf("BlockSurface(BandTool) = %q, want terminal ink and surface", got)
	}
	if got := ScreenStyle(); got != "\x1b[38;2;77;255;102;48;2;10;10;10m" {
		t.Fatalf("ScreenStyle = %q", got)
	}

	// 256-colour fallback: colour still carries the nearest cube index.
	Truecolor, color256 = false, true
	if got := Green("x"); !strings.HasPrefix(got, "\x1b[38;5;") {
		t.Fatalf("256-colour Green = %q, want a 38;5 code", got)
	}
	// 16-colour fallback: the ANSI code, still themed green.
	Truecolor, color256 = false, false
	if got := Green("x"); got != "\x1b[92mx\x1b[0m" {
		t.Fatalf("16-colour Green = %q, want bright green fallback", got)
	}

	// The default theme leaves the terminal's own background alone.
	SetTheme("default")
	if got := ScreenStyle(); got != "" {
		t.Fatalf("default ScreenStyle = %q, want empty", got)
	}
}

func TestPaintRow(t *testing.T) {
	base := "\x1b[38;2;1;2;3;48;2;4;5;6m"
	line := "\x1b[1mab\x1b[0mc"
	got := PaintRow(line, 6, base)
	if VisibleWidth(got) != 6 {
		t.Fatalf("painted width = %d, want 6 (%q)", VisibleWidth(got), got)
	}
	if !strings.HasPrefix(got, base) || !strings.HasSuffix(got, "\x1b[0m") {
		t.Fatalf("painted row = %q, want base prefix and reset suffix", got)
	}
	if n := strings.Count(got, base); n != 2 {
		t.Fatalf("base appears %d times, want prefix + after the inner reset (%q)", n, got)
	}
	if PaintRow("abc", 4, "") != "abc" {
		t.Fatal("empty base must leave the line untouched")
	}
}

func TestTerminalThemeIgnoresBackgroundReport(t *testing.T) {
	oldAnsi, oldTrue, old256, oldTheme, oldPal, oldLight := Ansi, Truecolor, color256, activeTheme, themePalette, lightTheme
	defer func() {
		Ansi, Truecolor, color256, activeTheme, themePalette, lightTheme = oldAnsi, oldTrue, old256, oldTheme, oldPal, oldLight
	}()
	Ansi, Truecolor, color256 = true, true, true
	SetTheme("terminal")
	themePalette, lightTheme = darkPalette, false

	if TerminalReport("11;rgb:ffff/ffff/ffff") {
		t.Fatal("terminal theme should not repaint on a terminal background report")
	}
	// The default palette state still tracks the report, so switching back to
	// default picks the right light/dark palette.
	if !lightTheme || themePalette.tool != lightPalette.tool {
		t.Fatalf("default palette state not updated while terminal theme active: light=%v", lightTheme)
	}
}
