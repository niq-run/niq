import { createContext, useContext, useState, useCallback, useEffect, type ReactNode } from 'react'

// ── Font size scale (min 12px for readability) ──
// VIEW_HEADER_HEIGHT is the shared height of every main-area view header AND
// the sidebar's logo band: the two bottom borders must stay on one line.
// The corner radius of every dialog, menu, dropdown panel and popover: one
// value for the whole set of floating surfaces, so a popover opened from a
// dialog never has a different corner from the dialog itself. Controls
// (fields, buttons, switches) stay at 4.
export const POPUP_RADIUS = 8

export const VIEW_HEADER_HEIGHT = 56

export const fontSizes = {
  xs: 12,   // timestamps, metadata, secondary labels
  sm: 13,   // tool call summaries, detail panels
  base: 14, // thinking content, body text
  md: 14,   // inputs, buttons
  lg: 16,   // section headers
  xl: 18,   // sub-headers
  xxl: 20,  // larger headings
  h2: 28,   // logo / main heading
} as const

export type FontSizeKey = keyof typeof fontSizes

// ── Palette ──
export interface Palette {
  bg: string
  bgLight: string
  bgLighter: string
  bgChip: string
  // The calm counterpart to the main content: sidebar, composer and the
  // right-side (user input) messages. Currently the neutral surface while the
  // main content carries the stronger one — the two are deliberately swappable.
  inputBg: string
  // Every dialog and panel surface. Deliberately the sidebar's own tone
  // (inputBg) in both themes: a modal then reads as the same material as the
  // rail it covers, and the page behind stays the one brighter/darker slab.
  panelBg: string
  // The track of a segmented switch (and the unselected mode cards beside it):
  // halfway between the panel and the conversation canvas.
  trackBg: string
  // The fill of the chosen item: the conversation canvas itself, so a selection
  // reads as a cut-out back to the surface the panel floats over — one step
  // deeper than the panel in dark mode, one step lighter in light.
  selectedBg: string
  // Menus, dropdown panels and popovers: the same material as the sidebar and
  // every dialog (one surface for the whole chrome). A floating layer is told
  // apart by its own border and shadow, never by a second shade of grey.
  overlayBg: string
  border: string
  borderLight: string
  text: string
  textMuted: string
  // Conversation reply body: one step below muted text so the largest block on
  // screen reads softly against the bubble surface.
  replyText: string
  textDim: string
  textDimmed: string
  accent: string
  // Text drawn ON an accent fill (selected tabs, solid segments).
  onAccent: string
  accentDim: string
  accentBg: string
  accentBorder: string
  // Tool status
  toolRequested: string
  toolCompleted: string
  toolFailed: string
  // Warning / "needs your attention" tone (inline hints). Deliberately a muted
  // amber rather than a bright yellow: the palette is desaturated throughout, so
  // this reads as a quiet nudge instead of an alarm. Tuned per theme to stay
  // legible (≈5:1) on each background.
  warn: string
  // Event-type tag colours encode *outcome*, not family, so the stream can be
  // scanned for what finished and what broke. Same recipe as the worker-type
  // tags below — same saturation, lightness tuned per hue so every tag lands
  // at a common contrast against the row background — and the tag itself is
  // the colour at 12% (background) / 33% (border) over the row background.
  //
  //   completed → green    request.completed, *.done, *.succeeded
  //   failed    → red      *.failed, *.rejected, *.error
  //   reason    → purple   reason.* (always purple, even when it fails)
  //   request   → yellow   request.*, tool.*, *.request, *.call
  //   other     → grey     lifecycle / infrastructure / everything else
  eventType: {
    completed: string
    failed: string
    reason: string
    request: string
    other: string
  }
  // Worker-type tag colours: one shared by every built-in worker, one for
  // reason workers, one for coding workers, and one shared by every external
  // (third-party) worker. The tag text names the type; colour only separates
  // these groups.
  typeTag: {
    builtin: string
    reason: string
    coding: string
    external: string
  }
  // Event table
  eventRowBorder: string
  // Detail panel
  detailBg: string
  detailLabel: string
  detailValue: string
  detailBorder: string
  // Context-usage breakdown: one hue per prompt part, so the stacked bar and
  // the legend below it read as the same object. Deliberately DESATURATED to the
  // same register as the event-type / worker-type tags above rather than a bright
  // chart palette: the breakdown is a quiet read-out, not a dashboard. Hues stay
  // spread for adjacent-segment contrast (adjacent segments never share a hue),
  // and are tuned per theme for legibility on each background.
  usage: {
    system: string
    program: string
    tools: string
    messages: string
    toolCalls: string
    thinking: string
    output: string
  }
}

const darkPalette: Palette = {
  bg: '#1f1f1f',
  bgLight: '#383838',
  bgLighter: '#404040',
  bgChip: '#303030',
  inputBg: '#2a2a2a',
  panelBg: '#2a2a2a',
  trackBg: '#242424',
  selectedBg: '#1f1f1f',
  overlayBg: '#2a2a2a',
  border: '#525252',
  borderLight: '#434343',
  text: '#e0e0e0',
  textMuted: '#ccc',
  replyText: 'rgb(191, 189, 182)',
  textDim: '#888',
  textDimmed: '#707070',
  accent: 'rgb(60,120,180)',
  onAccent: '#f5f5f5',
  accentDim: 'rgba(60,120,180,0.6)',
  accentBg: 'rgba(60,120,180,0.15)',
  accentBorder: 'rgba(60,120,180,0.25)',
  toolRequested: '#c88a3a',
  toolCompleted: '#5a8a5a',
  toolFailed: '#f44336',
  warn: '#a08a52',
  eventType: {
    completed: '#4bbb70',  // green      (hue 140)
    failed: '#ea8c89',     // salmon red (hue   2)
    reason: '#a99fd8',     // periwinkle (hue 250)
    request: '#c5a239',    // gold       (hue  45)
    other: '#9da2ab',      // slate      (hue 220)
  },
  typeTag: {
    builtin: '#8fa9d1',
    reason: '#c896d4',
    coding: '#67b953',
    external: '#c4a26e',
  },
  eventRowBorder: '#383838',
  detailBg: '#383838',
  detailLabel: '#777',
  detailValue: '#ccc',
  detailBorder: '#434343',
  usage: {
    system: '#8ba0bd',    // soft blue-grey  (kept quiet against the big slices)
    program: '#ab9ecb',   // muted lilac
    tools: '#c0a26d',     // muted tan
    messages: '#7ea88e',  // sage green
    toolCalls: '#6f8fb8', // steel blue      (the largest slice: calm, never red)
    thinking: '#9c78cc',  // violet          (distinct from program lilac)
    output: '#9d9d9d',     // neutral grey
  },
}

const lightPalette: Palette = {
  bg: '#f2f2f2',
  bgLight: '#dbdbdb',
  bgLighter: '#d1d1d1',
  bgChip: '#e0e0e0',
  inputBg: '#ebebeb',
  panelBg: '#ebebeb',
  trackBg: '#eeeeee',
  selectedBg: '#f2f2f2',
  overlayBg: '#ebebeb',
  border: '#c3c3c3',
  borderLight: '#cdcdcd',
  text: '#1a1a1a',
  textMuted: '#333',
  replyText: '#333',
  textDim: '#666',
  textDimmed: '#7c7c7c',
  accent: 'rgb(60,120,180)',
  onAccent: '#f5f5f5',
  accentDim: 'rgba(60,120,180,0.6)',
  accentBg: 'rgba(60,120,180,0.1)',
  accentBorder: 'rgba(60,120,180,0.2)',
  toolRequested: '#c88a3a',
  toolCompleted: '#5a8a5a',
  toolFailed: '#f44336',
  warn: '#7f6c36',
  eventType: {
    completed: '#27673c',  // green      (hue 140)
    failed: '#af241f',     // red        (hue   2)
    reason: '#5b48ba',     // periwinkle (hue 250)
    request: '#6c591f',    // gold       (hue  45)
    other: '#575c66',      // slate      (hue 220)
  },
  typeTag: {
    builtin: '#375c92',
    reason: '#863a99',
    coding: '#336627',
    external: '#73562b',
  },
  eventRowBorder: '#d0d0d0',
  detailBg: '#e3e3e3',
  detailLabel: '#888',
  detailValue: '#444',
  detailBorder: '#c3c3c3',
  usage: {
    system: '#4a6f9c',    // soft steel blue
    program: '#6a5b9b',   // muted purple
    tools: '#856a30',     // muted bronze
    messages: '#3a7052',  // muted green
    toolCalls: '#2f5f8f', // navy blue       (calm, never red)
    thinking: '#5c3f96',  // violet          (distinct from program purple)
    output: '#666666',    // neutral grey
  },
}

// ── Conversation font scale ──
//
// The talk view's text-size setting. Components that hard-code a body size read
// the multiplier here and scale their own number, so the control does not have
// to be threaded through every prop. Meta labels (timestamps, badges, the
// trailing usage line) deliberately do not scale: only the text being read
// grows, and the layout around it keeps its rhythm.
const FontScaleContext = createContext(1)

export function FontScaleProvider({ scale, children }: { scale: number; children: ReactNode }) {
  return <FontScaleContext.Provider value={scale}>{children}</FontScaleContext.Provider>
}

// useFontScale returns the active conversation text multiplier (1 = default).
// Components multiply their own base size with it; the rounded result keeps
// text crisp at small sizes.
export function useFontScale(): number {
  return useContext(FontScaleContext)
}

// The full-screen reader keeps its own multiplier: it is a separate reading
// surface (long-form, one column), so its size is edited — Cmd+wheel included —
// without touching the conversation behind it. Defaults to the conversation's
// scale so an untouched reader still opens at the size the list was read at.
const FullscreenFontScaleContext = createContext<number | null>(null)

// The setter travels beside the scale: the reader draws its own size control,
// but the value is owned by the view settings (persisted next to the
// conversation's multiplier), so the control only asks the owner to change it.
const FullscreenFontScaleSetContext = createContext<((n: number) => void) | null>(null)

export function FullscreenFontScaleProvider({ scale, onChange, children }: { scale: number; onChange?: (n: number) => void; children: ReactNode }) {
  return (
    <FullscreenFontScaleSetContext.Provider value={onChange ?? null}>
      <FullscreenFontScaleContext.Provider value={scale}>{children}</FullscreenFontScaleContext.Provider>
    </FullscreenFontScaleSetContext.Provider>
  )
}

export function useFullscreenFontScale(): number {
  return useContext(FullscreenFontScaleContext) ?? useContext(FontScaleContext)
}

// useSetFullscreenFontScale returns the reader's size setter, or null when the
// host offers none (a reader outside the talk view) — callers then simply do
// not draw the control.
export function useSetFullscreenFontScale(): ((n: number) => void) | null {
  return useContext(FullscreenFontScaleSetContext)
}

// The reader's column width travels the same way as its text size: a context
// for the value (so the markdown subtree reflows without threading a prop
// through every row) and one for the owner's setter (the view settings persist
// it beside the size). The value is a percentage of the reading area; the
// default is the measure the reader shipped with.
export const FULLSCREEN_WIDTH_DEFAULT = 65
const FullscreenWidthContext = createContext<number>(FULLSCREEN_WIDTH_DEFAULT)
const FullscreenWidthSetContext = createContext<((n: number) => void) | null>(null)

export function FullscreenWidthProvider({ width, onChange, children }: { width: number; onChange?: (n: number) => void; children: ReactNode }) {
  return (
    <FullscreenWidthSetContext.Provider value={onChange ?? null}>
      <FullscreenWidthContext.Provider value={width}>{children}</FullscreenWidthContext.Provider>
    </FullscreenWidthSetContext.Provider>
  )
}

export function useFullscreenWidth(): number {
  return useContext(FullscreenWidthContext)
}

export function useSetFullscreenWidth(): ((n: number) => void) | null {
  return useContext(FullscreenWidthSetContext)
}

// What the user asked for: follow the OS ('auto'), or pin one of the two
// palettes. 'auto' is the absence of a choice, not a third palette.
export type ThemeMode = 'auto' | 'dark' | 'light'

interface ThemeCtx {
  // The palette actually in force (auto resolved against the OS).
  dark: boolean
  mode: ThemeMode
  setMode: (m: ThemeMode) => void
  colors: Palette
}

const ThemeContext = createContext<ThemeCtx>({ dark: true, mode: 'auto', setMode: () => {}, colors: darkPalette })

function systemIsDark(): boolean {
  return !!globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches
}

// A stored value is only trusted for the two pinned modes; anything else
// (including an old key we no longer understand) means "follow the OS".
function getInitialMode(): ThemeMode {
  let stored: string | null = null
  try { stored = globalThis.localStorage?.getItem('niq-theme') ?? null } catch { /* ignore */ }
  return stored === 'dark' || stored === 'light' ? stored : 'auto'
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(getInitialMode)
  // The OS preference is tracked separately from the choice: in 'auto' the
  // palette follows this, and the two pinned modes simply ignore it.
  const [osDark, setOsDark] = useState(systemIsDark)

  useEffect(() => {
    if (!globalThis.matchMedia) return
    const mq = globalThis.matchMedia('(prefers-color-scheme: dark)')
    const onChange = (e: MediaQueryListEvent) => setOsDark(e.matches)
    setOsDark(mq.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  // Every mode is persisted, 'auto' included: an explicit "follow the OS" is
  // still a choice, and keeping it in storage means a later OS switch is
  // followed without the app having to guess whether the user opted in.
  const setMode = useCallback((next: ThemeMode) => {
    try { globalThis.localStorage?.setItem('niq-theme', next) } catch { /* ignore */ }
    setModeState(next)
  }, [])

  const dark = mode === 'auto' ? osDark : mode === 'dark'
  const colors = dark ? darkPalette : lightPalette
  return (
    <ThemeContext.Provider value={{ dark, mode, setMode, colors }}>
      {children}
    </ThemeContext.Provider>
  )
}

export function useTheme(): ThemeCtx {
  return useContext(ThemeContext)
}
