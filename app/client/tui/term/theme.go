package term

import (
	"fmt"
	"strconv"
)

// ── Themes ──
//
// The default theme is the original adaptive styling: ANSI/256/truecolor
// values that follow the terminal's own light/dark background. A named theme
// replaces every semantic colour and the band surfaces with its own palette —
// an opaque screen colour included — so the whole view reads as one scheme.
//
// Themes are selected at runtime through SetTheme (the TUI's /theme command)
// and read by every style helper in this package.

// ThemeInfo describes one selectable theme for a picker.
type ThemeInfo struct {
	ID          string
	Label       string
	Description string
}

// themeColor is one theme colour: a truecolor RGB value, its nearest xterm-256
// index, and the ANSI-16 SGR parameters used when the terminal has neither.
type themeColor struct {
	shade
	ansi string
}

// newThemeColor parses a #rrggbb colour. ansi is the fallback SGR parameter
// (foreground for fg tokens, background for bg tokens).
func newThemeColor(hex, ansi string) themeColor {
	s, _ := parseHexShade(hex)
	return themeColor{shade: s, ansi: ansi}
}

func parseHexShade(hex string) (shade, bool) {
	if len(hex) != 7 || hex[0] != '#' {
		return shade{}, false
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.ParseUint(hex[1+i*2:3+i*2], 16, 8)
		if err != nil {
			return shade{}, false
		}
		v[i] = int(n)
	}
	return shade{v[0], v[1], v[2], nearest256(v[0], v[1], v[2])}, true
}

// nearest256 maps an RGB colour to the closest xterm-256 palette index (the
// 6×6×6 colour cube plus its 24-step grey ramp).
func nearest256(r, g, b int) int {
	levels := [6]int{0, 95, 135, 175, 215, 255}
	best, bestD := 16, 1<<30
	dist := func(r2, g2, b2 int) int {
		dr, dg, db := r-r2, g-g2, b-b2
		return dr*dr + dg*dg + db*db
	}
	for ri := 0; ri < 6; ri++ {
		for gi := 0; gi < 6; gi++ {
			for bi := 0; bi < 6; bi++ {
				d := dist(levels[ri], levels[gi], levels[bi])
				if d < bestD {
					bestD, best = d, 16+36*ri+6*gi+bi
				}
			}
		}
	}
	for i := 0; i < 24; i++ {
		v := 8 + i*10
		d := dist(v, v, v)
		if d < bestD {
			bestD, best = d, 232+i
		}
	}
	return best
}

// fg paints s in this colour. extra is a leading SGR attribute sequence such
// as "1" or "1;3" (empty for none).
func (c themeColor) fg(extra, s string) string {
	if !Ansi {
		return s
	}
	var code string
	switch {
	case Truecolor:
		code = fmt.Sprintf("38;2;%d;%d;%d", c.r, c.g, c.b)
	case color256:
		code = fmt.Sprintf("38;5;%d", c.idx)
	default:
		if c.ansi == "" {
			return s
		}
		code = c.ansi
	}
	if extra != "" {
		code = extra + ";" + code
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (c themeColor) plain(s string) string { return c.fg("", s) }
func (c themeColor) bold(s string) string  { return c.fg("1", s) }

// ansiBg turns a basic foreground SGR code ("32", "92", "30") into its
// background counterpart ("42", "102", "40"). Other forms have no 16-colour
// background fallback and return "".
func ansiBg(code string) string {
	n, err := strconv.Atoi(code)
	if err != nil {
		return ""
	}
	switch {
	case n >= 30 && n <= 37:
		return strconv.Itoa(n + 10)
	case n >= 90 && n <= 97:
		return strconv.Itoa(n + 10)
	}
	return ""
}

// bg is the SGR prefix that fills cells with this colour (no reset).
func (c themeColor) bg() string {
	if !Ansi {
		return ""
	}
	switch {
	case Truecolor:
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c.r, c.g, c.b)
	case color256:
		return fmt.Sprintf("\x1b[48;5;%dm", c.idx)
	default:
		bg := ansiBg(c.ansi)
		if bg == "" {
			return ""
		}
		return "\x1b[" + bg + "m"
	}
}

// themeColors is the token table of a non-default theme.
type themeColors struct {
	green, red     themeColor
	codeText       themeColor
	warnText       themeColor
	gray, grayBold themeColor
	codeKeyword    themeColor
	codeString     themeColor
	codeNumber     themeColor
	codeComment    themeColor
	greenBold      themeColor
	magentaBold    themeColor
	cyanBold       themeColor
	yellowBright   themeColor
	redBold        themeColor
	brand          themeColor
	selectedBg     themeColor
	selectedFg     themeColor
	toolCall       themeColor
	toolOut        themeColor
	toolReply      themeColor
	toolHead       themeColor
	toolFail       themeColor
	screenBg       themeColor
	screenFg       themeColor
	ink            shade
}

// themeDef is one entry in the theme registry. A nil colors means the default
// adaptive theme, whose colours live in the legacy helpers below in term.go.
type themeDef struct {
	ThemeInfo
	colors *themeColors
	bands  palette
}

var defaultTheme = themeDef{
	ThemeInfo: ThemeInfo{
		ID:          "default",
		Label:       "default",
		Description: "follows the terminal's light/dark background",
	},
}

// terminalTheme is the WebUI's Terminal scheme as a TUI palette: a dark
// near-black screen with phosphor-green ink, muted green surfaces and the same
// amber/red accents kept for warnings and failures.
var terminalTheme = themeDef{
	ThemeInfo: ThemeInfo{
		ID:          "terminal",
		Label:       "terminal",
		Description: "green phosphor on black (CRT)",
	},
	colors: &themeColors{
		green:        newThemeColor("#33ff33", "92"),
		red:          newThemeColor("#ff6b5e", "91"),
		codeText:     newThemeColor("#33ff33", "92"),
		warnText:     newThemeColor("#e0b34c", "93"),
		gray:         newThemeColor("#2fae4a", "32"),
		grayBold:     newThemeColor("#3ee05a", "32"),
		codeKeyword:  newThemeColor("#33ff33", "92"),
		codeString:   newThemeColor("#a6ff66", "92"),
		codeNumber:   newThemeColor("#c9d96a", "93"),
		codeComment:  newThemeColor("#237d36", "2;32"),
		greenBold:    newThemeColor("#b4ff66", "92"),
		magentaBold:  newThemeColor("#a6ff66", "92"),
		cyanBold:     newThemeColor("#4dff66", "92"),
		yellowBright: newThemeColor("#e0b34c", "93"),
		redBold:      newThemeColor("#ff6b5e", "91"),
		brand:        newThemeColor("#33ff33", "92"),
		selectedBg:   newThemeColor("#33ff33", "32"),
		selectedFg:   newThemeColor("#04140a", "30"),
		toolCall:     newThemeColor("#ccffd5", "97"),
		toolOut:      newThemeColor("#4dff66", "92"),
		toolReply:    newThemeColor("#2fae4a", "32"),
		toolHead:     newThemeColor("#ccffd5", "97"),
		toolFail:     newThemeColor("#ff8a80", "91"),
		screenBg:     newThemeColor("#0a0a0a", "30"),
		screenFg:     newThemeColor("#4dff66", "92"),
		ink:          shade{0x4d, 0xff, 0x66, 0},
	},
	bands: palette{
		user:   mustHexShade("#141c16"),
		tool:   mustHexShade("#102016"),
		code:   mustHexShade("#0c0c0c"),
		err:    mustHexShade("#2a1414"),
		warn:   mustHexShade("#2a2410"),
		script: mustHexShade("#282610"),
	},
}

func mustHexShade(hex string) shade {
	s, ok := parseHexShade(hex)
	if !ok {
		panic("term: bad theme colour " + hex)
	}
	return s
}

var themeRegistry = func() []themeDef {
	list := make([]themeDef, 0, 2+len(builtinThemes))
	list = append(list, defaultTheme, terminalTheme)
	return append(list, builtinThemes...)
}()

var activeTheme = defaultTheme

// Themes returns every selectable theme in display order.
func Themes() []ThemeInfo {
	out := make([]ThemeInfo, 0, len(themeRegistry))
	for _, t := range themeRegistry {
		out = append(out, t.ThemeInfo)
	}
	return out
}

// ActiveTheme returns the id of the active theme.
func ActiveTheme() string { return activeTheme.ID }

// SetTheme selects a theme by id. It reports whether the id is known.
func SetTheme(id string) bool {
	for _, t := range themeRegistry {
		if t.ID == id {
			activeTheme = t
			return true
		}
	}
	return false
}

// activeColors returns the active theme's token table, or nil for the default
// adaptive theme.
func activeColors() *themeColors { return activeTheme.colors }

// bandPalette returns the palette the band surfaces draw from: the active
// theme's own palette, or the terminal-adaptive default.
func bandPalette() palette {
	if c := activeColors(); c != nil {
		return activeTheme.bands
	}
	return themePalette
}

// forBand resolves a band kind to its surface shade.
func (p palette) forBand(b BandKind) (shade, bool) {
	switch b {
	case BandUser:
		return p.user, true
	case BandTool:
		return p.tool, true
	case BandCode:
		return p.code, true
	case BandError:
		return p.err, true
	case BandWarn:
		return p.warn, true
	case BandScript:
		return p.script, true
	}
	return shade{}, false
}

// ScreenStyle is the base SGR for an opaque theme: it paints the whole screen
// with the theme's background and default ink. It is empty for the default
// theme (which leaves the terminal's own background alone) and when colour is
// disabled.
func ScreenStyle() string {
	if !Ansi {
		return ""
	}
	c := activeColors()
	if c == nil {
		return ""
	}
	switch {
	case Truecolor:
		return fmt.Sprintf("\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm",
			c.screenFg.r, c.screenFg.g, c.screenFg.b,
			c.screenBg.r, c.screenBg.g, c.screenBg.b)
	case color256:
		return fmt.Sprintf("\x1b[38;5;%d;48;5;%dm", c.screenFg.idx, c.screenBg.idx)
	default:
		bg := ansiBg(c.screenBg.ansi)
		if c.screenFg.ansi == "" || bg == "" {
			return ""
		}
		return "\x1b[" + c.screenFg.ansi + ";" + bg + "m"
	}
}

// selected paints a selected row using the active theme's selection colours;
// it returns "" when the default theme should keep its own legacy recipe.
func (c *themeColors) selected(s string) string {
	if !Ansi {
		return s
	}
	switch {
	case Truecolor:
		return fmt.Sprintf("\x1b[48;2;%d;%d;%d;38;2;%d;%d;%dm%s\x1b[0m",
			c.selectedBg.r, c.selectedBg.g, c.selectedBg.b,
			c.selectedFg.r, c.selectedFg.g, c.selectedFg.b, s)
	case color256:
		return fmt.Sprintf("\x1b[48;5;%d;38;5;%dm%s\x1b[0m", c.selectedBg.idx, c.selectedFg.idx, s)
	default:
		bg := ansiBg(c.selectedBg.ansi)
		if bg == "" || c.selectedFg.ansi == "" {
			return s
		}
		return "\x1b[" + bg + ";" + c.selectedFg.ansi + "m" + s + "\x1b[0m"
	}
}
