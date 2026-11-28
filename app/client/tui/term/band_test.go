package term

import (
	"strings"
	"testing"
)

// TestSelectedIsNiqBlueWithWhiteInk pins the menu selection chip: the niq blue
// as its fill, white ink, and the same chip in both themes.
func TestSelectedIsNiqBlueWithWhiteInk(t *testing.T) {
	oldAnsi, oldTrue, oldLight := Ansi, Truecolor, lightTheme
	defer func() { Ansi, Truecolor, lightTheme = oldAnsi, oldTrue, oldLight }()

	Ansi, Truecolor = true, true
	lightTheme = false
	dark := Selected("[Chat]")
	want := "\x1b[48;2;" + brandRGB + ";38;2;255;255;255m[Chat]\x1b[0m"
	if dark != want {
		t.Fatalf("dark selection chip = %q, want %q", dark, want)
	}

	lightTheme = true
	if light := Selected("[Chat]"); light != want {
		t.Fatalf("light selection chip = %q, want %q", light, want)
	}

	Ansi = false
	if got := Selected("[Chat]"); got != "[Chat]" {
		t.Fatalf("no-colour selection = %q, want the plain text", got)
	}
}

// TestBrandUsesOneBlue pins that every truecolor brand surface — ink, bold ink,
// panel background and the selection chip — is built from the same niq blue.
func TestBrandUsesOneBlue(t *testing.T) {
	oldAnsi, oldTrue := Ansi, Truecolor
	defer func() { Ansi, Truecolor = oldAnsi, oldTrue }()
	Ansi, Truecolor = true, true

	for _, got := range []string{
		Brand("niq"), BrandBold("niq"), BrandBg(), Selected("niq"),
	} {
		if !strings.Contains(got, brandRGB) {
			t.Fatalf("brand surface %q does not use the niq blue %q", got, brandRGB)
		}
	}
	if brandRGB != "60;120;180" {
		t.Fatalf("niq blue = %q, want 60;120;180 (rgb(60, 120, 180))", brandRGB)
	}
}

// TestParseOSCRGB pins the reply forms a terminal uses: 1-4 hex digits per
// channel, and the #rrggbb spelling some report.
func TestParseOSCRGB(t *testing.T) {
	cases := []struct {
		in   string
		want shade
		ok   bool
	}{
		{"rgb:0000/0000/0000", shade{0, 0, 0, 0}, true},
		{"rgb:ffff/ffff/ffff", shade{255, 255, 255, 0}, true},
		{"rgb:1e1e/1e1e/1e1e", shade{30, 30, 30, 0}, true},
		{"rgb:ff/80/00", shade{255, 128, 0, 0}, true},
		{"rgb:0/0/0", shade{0, 0, 0, 0}, true},
		{"#282c34", shade{0x28, 0x2c, 0x34, 0}, true},
		{"rgb:zz/00/00", shade{}, false},
		{"rgb:0/0", shade{}, false},
		{"nonsense", shade{}, false},
	}
	for _, c := range cases {
		got, ok := ParseOSCRGB(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseOSCRGB(%q) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestTerminalReportAdaptsPalette pins the adaptation: a light background or a
// light colour-scheme report switches to the light palette, a dark one switches
// back, and an unrelated report changes nothing.
func TestTerminalReportAdaptsPalette(t *testing.T) {
	oldPalette, oldLight := themePalette, lightTheme
	defer func() { themePalette, lightTheme = oldPalette, oldLight }()

	themePalette, lightTheme = darkPalette, false
	if changed := TerminalReport("11;rgb:ffff/ffff/ffff"); !changed || !lightTheme {
		t.Fatalf("white background: changed=%v light=%v", changed, lightTheme)
	}
	if themePalette.tool != lightPalette.tool {
		t.Fatalf("palette not switched to light: %+v", themePalette)
	}
	if changed := TerminalReport("11;rgb:ffff/ffff/ffff"); changed {
		t.Fatal("same theme reported as a change")
	}

	if changed := TerminalReport("11;rgb:1010/1010/1010"); !changed || lightTheme {
		t.Fatalf("dark background: changed=%v light=%v", changed, lightTheme)
	}
	if themePalette.tool != darkPalette.tool {
		t.Fatalf("palette not switched to dark: %+v", themePalette)
	}

	// A colour-scheme notice from mode 2031 carries the same decision.
	if changed := TerminalReport("997;2"); !changed || !lightTheme {
		t.Fatalf("997;2: changed=%v light=%v", changed, lightTheme)
	}
	if changed := TerminalReport("997;1"); !changed || lightTheme {
		t.Fatalf("997;1: changed=%v light=%v", changed, lightTheme)
	}
	for _, junk := range []string{"", "4;0", "11;rgb:zz/z/z", "997;9"} {
		if TerminalReport(junk) {
			t.Fatalf("junk report %q changed the palette", junk)
		}
	}
}
