import { createContext, useContext, useState, useCallback, useEffect, useMemo, type ReactNode, useRef } from 'react'
import { readWebUIStorage, writeWebUIStorage, writeWebUIStorageBlob, webUIStorageURL } from './services/webuiStorage'
import { currentProjectScope, useProjectScope } from './services/projectStorage'
import { isMacOS } from './shortcuts'

// ── Font size scale (min 12px for readability) ──
// VIEW_HEADER_HEIGHT is the shared height of every main-area view header AND
// the sidebar's logo band: the two bottom borders must stay on one line.
// The corner radius of every dialog, menu, dropdown panel and popover: one
// value for the whole set of floating surfaces, so a popover opened from a
// dialog never has a different corner from the dialog itself. Controls
// (fields, buttons, switches) share --niq-control-radius (5px).
export const POPUP_RADIUS = 8

// One timing/easing for the sidebar slide, its synced fade, the persistent
// toggle and the header title reflow so all of them start and finish on the
// same frame. 320ms gives the panel time to glide and fade without feeling
// slow; the emphasized ease-out starts moving on the click and settles gently.
export const SIDEBAR_SLIDE_MS = 320
export const SIDEBAR_SLIDE_EASE = 'cubic-bezier(0.2, 0, 0, 1)'

export const VIEW_HEADER_HEIGHT = 56
// macOS desktop uses a compact header (half height) so it can sit under the
// native traffic-light titlebar area; every other platform keeps 56px.
export const MAC_VIEW_HEADER_HEIGHT = 45
export function viewHeaderHeight(): number {
  return isMacOS() ? MAC_VIEW_HEADER_HEIGHT : VIEW_HEADER_HEIGHT
}
export function sidebarHeaderHeight(): number {
  return viewHeaderHeight()
}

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

// Standard conversation reading size at 100% (the font-size control scales this
// base, so the "standard" preset is 16px while the rest of the UI keeps its
// compact chrome sizes).
export const READING_FONT_SIZE = 16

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
  // Sidebar/chrome highlight. Matches accent in every shipped scheme except
  // Monokai, whose rail uses the classic hot pink while content stays cyan.
  sidebarAccent: string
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
  // reason workers, and one shared by every external (third-party) worker. The
  // tag text names the type; colour only separates these groups.
  typeTag: {
    builtin: string
    reason: string
    external: string
    mcp: string
    niq: string
    other: string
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
  sidebarAccent: 'rgb(60,120,180)',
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
    external: '#c4a26e',
    mcp: '#7ec8a0',
    niq: '#e08b78',
    other: '#62b6c4',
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
  bg: '#f4f4f4',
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
  sidebarAccent: 'rgb(60,120,180)',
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
    external: '#73562b',
    mcp: '#2f7a55',
    niq: '#a34836',
    other: '#1f7280',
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

// ── Theme variables ──
// A scheme may expose a small schema of adjustable variables in addition to
// its palette. They are rendered as controls in the theme flyout and exposed
// to the scheme's own CSS as `--niq-var-<key>` custom properties (booleans as
// 1/0, numbers as unitless numbers, enums as their value string).
export type ThemeVarDef =
  | {
      key: string
      type: 'boolean'
      labelKey: string
      hintKey?: string
      default: boolean
    }
  | {
      key: string
      type: 'number'
      labelKey: string
      hintKey?: string
      default: number
      min: number
      max: number
      step?: number
      unit?: string
    }
  | {
      key: string
      type: 'enum'
      labelKey: string
      hintKey?: string
      default: string
      options: { value: string; labelKey: string; hintKey?: string }[]
    }
export type ThemeVarSchema = ThemeVarDef[]
export type ThemeVarValue = boolean | number | string
export type ThemeVarValues = Record<string, ThemeVarValue>

function normalizeThemeVar(def: ThemeVarDef, raw: unknown): ThemeVarValue | undefined {
  if (def.type === 'boolean') return typeof raw === 'boolean' ? raw : undefined
  if (def.type === 'number') {
    if (typeof raw !== 'number' || !Number.isFinite(raw)) return undefined
    const step = def.step && def.step > 0 ? def.step : 0
    const snapped = step ? Math.round((raw - def.min) / step) * step + def.min : raw
    return Math.min(def.max, Math.max(def.min, snapped))
  }
  if (typeof raw === 'string' && def.options.some((o) => o.value === raw)) return raw
  return undefined
}

// resolveThemeVars returns every schema key, falling back to its default for
// missing or malformed stored values.
export function resolveThemeVars(schema: ThemeVarSchema | undefined, raw?: ThemeVarValues): ThemeVarValues {
  const out: ThemeVarValues = {}
  if (!schema) return out
  for (const def of schema) {
    const value = normalizeThemeVar(def, raw?.[def.key])
    out[def.key] = value === undefined ? def.default : value
  }
  return out
}

function parseStoredThemeVars(schema: ThemeVarSchema | undefined, raw: unknown): ThemeVarValues {
  const out: ThemeVarValues = {}
  if (!schema || !raw || typeof raw !== 'object' || Array.isArray(raw)) return out
  for (const def of schema) {
    const value = normalizeThemeVar(def, (raw as Record<string, unknown>)[def.key])
    if (value !== undefined) out[def.key] = value
  }
  return out
}

function themeVarCss(schema: ThemeVarSchema | undefined, values: ThemeVarValues): string {
  if (!schema || schema.length === 0) return ''
  const lines = schema.map((def) => {
    const value = values[def.key] ?? def.default
    const cssValue = typeof value === 'boolean' ? (value ? '1' : '0') : String(value)
    const safeKey = def.key.replace(/[^a-zA-Z0-9_-]/g, '-')
    return `  --niq-var-${safeKey}: ${cssValue};`
  })
  return `:root {\n${lines.join('\n')}\n}`
}

// ── Color schemes ──
// A color scheme is one complete palette (dark or light). Several built-in
// accents ship in each group; hover previews a scheme globally and clicking
// confirms it. Users can also create custom schemes from the palette's core
// colors in the drawer — persisted locally alongside the selected ids.
export interface ColorScheme {
  id: string
  // Custom schemes carry a user-visible name; built-ins resolve through
  // labelKey in the i18n dictionary so their names switch with the language.
  name: string
  labelKey?: string
  dark: boolean
  colors: Palette
  custom?: boolean
  // Extra CSS injected only while this scheme is active. It is the scheme's
  // own presentation layer beyond colours (the terminal scheme's CRT
  // scanlines, for instance), so a distinctive scheme does not have to add a
  // selector keyed by its id to the global stylesheet. Edited per scheme and
  // stored in theme.json (custom schemes carry it, overrides in scheme_css).
  css?: string
  // Optional switchable surface texture (e.g. Hextech's blueprint grid). It is
  // injected alongside `css` only while the global texture option is on.
  textureCss?: string
  // Schema of user-adjustable variables. Values are stored per scheme and are
  // exposed to `css` as --niq-var-<key> custom properties.
  varsSchema?: ThemeVarSchema
}

// Palette fields the scheme editor exposes. The first few are surfaced as the
// "main colors" before the rest fold away under more details.
export const SCHEME_EDIT_KEYS = [
  'accent', 'sidebarAccent', 'bg', 'bgLight', 'bgLighter', 'bgChip', 'inputBg', 'panelBg', 'overlayBg',
  'trackBg', 'selectedBg', 'border', 'borderLight', 'text', 'textMuted', 'replyText',
  'textDim', 'textDimmed', 'onAccent', 'detailBg', 'toolRequested', 'toolCompleted', 'toolFailed',
] as const
export type SchemeEditKey = typeof SCHEME_EDIT_KEYS[number]
type SchemeEdit = Partial<Record<SchemeEditKey, string>>
type SchemeEdits = Record<string, SchemeEdit>

type SurfaceTint = Pick<Palette,
  'bg' | 'bgLight' | 'bgLighter' | 'bgChip' | 'inputBg' | 'panelBg' | 'trackBg' |
  'selectedBg' | 'overlayBg' | 'border' | 'borderLight' | 'eventRowBorder' | 'detailBg' | 'detailBorder'>

// Palette fields a scheme may override on top of its base palette. The
// structured ones (eventType / typeTag / usage) replace the whole object, so a
// scheme that sets one must supply every key.
type SchemeExtraKey =
  | 'text' | 'textMuted' | 'replyText' | 'textDim' | 'textDimmed' | 'onAccent'
  | 'toolRequested' | 'toolCompleted' | 'toolFailed' | 'warn'
  | 'detailLabel' | 'detailValue'
  | 'eventType' | 'typeTag' | 'usage'

type SchemeVariant = {
  key: 'blue' | 'classic' | 'carbon' | 'solarized' | 'desert' | 'github' | 'monokai' | 'cobalt2' | 'ayu' | 'one' | 'gruvbox' | 'dracula' | 'nord' | 'tokyoNight' | 'catppuccin' | 'terminal' | 'niqcrt' | 'niqcrtLight' | 'vscode2026' | 'hextech' | 'hextechLight' | 'zaun' | 'piltover'
  // Optional distinct labels for the dark / light members (e.g. One Dark and
  // One Light share a family key but read as their own names).
  darkLabelKey?: string
  lightLabelKey?: string
  // Single-mode official themes (Monokai Dimmed has no official light variant;
  // do not invent one). Light-only schemes skip the dark build entirely.
  darkOnly?: boolean
  lightOnly?: boolean
  darkAccent?: [number, number, number]
  lightAccent?: [number, number, number]
  // Optional separate sidebar highlight; defaults to the content accent.
  darkSidebarAccent?: [number, number, number]
  lightSidebarAccent?: [number, number, number]
  darkSurface?: SurfaceTint
  lightSurface?: SurfaceTint
  darkExtra?: Partial<Pick<Palette, SchemeExtraKey>>
  lightExtra?: Partial<Pick<Palette, SchemeExtraKey>>
  // Extra CSS injected while this scheme is active (see ColorScheme.css).
  css?: string
  // Switchable texture layer (see ColorScheme.textureCss).
  textureCss?: string
  // Optional separate dark/light textures for paired schemes.
  darkTextureCss?: string
  lightTextureCss?: string
  // Adjustable variable schema (see ColorScheme.varsSchema).
  varsSchema?: ThemeVarSchema
}

const DARK_BASE_SURFACE: SurfaceTint = {
  bg: darkPalette.bg, bgLight: darkPalette.bgLight, bgLighter: darkPalette.bgLighter,
  bgChip: darkPalette.bgChip, inputBg: darkPalette.inputBg, panelBg: darkPalette.panelBg,
  trackBg: darkPalette.trackBg, selectedBg: darkPalette.selectedBg, overlayBg: darkPalette.overlayBg,
  border: darkPalette.border, borderLight: darkPalette.borderLight,
  eventRowBorder: darkPalette.eventRowBorder, detailBg: darkPalette.detailBg, detailBorder: darkPalette.detailBorder,
}
const LIGHT_BASE_SURFACE: SurfaceTint = {
  bg: lightPalette.bg, bgLight: lightPalette.bgLight, bgLighter: lightPalette.bgLighter,
  bgChip: lightPalette.bgChip, inputBg: lightPalette.inputBg, panelBg: lightPalette.panelBg,
  trackBg: lightPalette.trackBg, selectedBg: lightPalette.selectedBg, overlayBg: lightPalette.overlayBg,
  border: lightPalette.border, borderLight: lightPalette.borderLight,
  eventRowBorder: lightPalette.eventRowBorder, detailBg: lightPalette.detailBg, detailBorder: lightPalette.detailBorder,
}

// Classic presets. Each scheme tunes both the accent and the neutral surfaces
// (sidebar/inputBg, content canvas/bg, panels, borders, detail cards), with
// light and dark members of the same family under their groups.
// crtCss is the shared CRT treatment (Terminal, niq CRT and niq CRT Light):
// a phosphor glow on the characters, scanlines plus a four-corner falloff and
// edge vignette over the whole app, an in-reply bloom and the power-on entry
// animation. Only the glow takes the scheme's own accent, so the same tube can
// wear green phosphor or the niq blue. The light variant uses an ink-blue
// shadow so the darkened corners read as glass falloff rather than dirt.
function crtCss(r: number, g: number, b: number, light = false): string {
  const glow = (a: number) => `rgba(${r}, ${g}, ${b}, ${a})`
  const ink = light ? '24, 44, 72' : '0, 0, 0'
  // Alphas below are tuned for the default intensity of 100% (see
  // CRT_VAR_SCHEMA); the scanline alpha is raised so both 100% and the 150%
  // top stop read stronger. The opacity factor stays below 1 at 150% so the
  // whole slider range keeps scaling instead of saturating around 143%.
  const scan = light ? 0.16 : 0.24
  const corner = light ? 0.28 : 0.58
  const edge = light ? 0.155 : 0.43
  const edgeStart = light ? 62 : 60
  const scanStrength = 'var(--niq-var-scanlines, 100)'
  const shadowStrength = 'var(--niq-var-vignette, 100)'
  return `
.app-shell { text-shadow: 0 0 ${light ? 6 : 8}px ${glow(light ? 0.10 : 0.22)}; }
/* The tube itself: half-pixel scanlines and a vignette that darkens the
   corners. They hang on body rather than .app-shell: .app-shell is a stacking
   context (position: relative; z-index: 1), while menus/modals/pickers portal
   to document.body -- pseudo-elements inside .app-shell would paint underneath
   them. The two layers are separate so the theme variables can scale each
   intensity independently. */
body::before {
  content: '';
  position: fixed;
  inset: 0;
  pointer-events: none;
  z-index: 9999;
  background: repeating-linear-gradient(
    to bottom,
    rgba(${ink}, ${scan}) 0px,
    rgba(${ink}, ${scan}) 0.5px,
    transparent 0.5px,
    transparent 3px
  );
  opacity: calc(${scanStrength} * 0.0065);
}
body::after {
  content: '';
  position: fixed;
  inset: 0;
  pointer-events: none;
  z-index: 9999;
  background:
    /* Four corner falloffs give the tube its darkened corners; the edge
       vignette below is softer so the corners, not the sides, dominate. */
    radial-gradient(ellipse 42% 46% at 0% 0%, rgba(${ink}, ${corner}), transparent 78%),
    radial-gradient(ellipse 42% 46% at 100% 0%, rgba(${ink}, ${corner}), transparent 78%),
    radial-gradient(ellipse 42% 46% at 0% 100%, rgba(${ink}, ${corner}), transparent 78%),
    radial-gradient(ellipse 42% 46% at 100% 100%, rgba(${ink}, ${corner}), transparent 78%),
    radial-gradient(ellipse at 50% 45%, transparent ${edgeStart}%, rgba(${ink}, ${edge}) 100%);
  opacity: calc(${shadowStrength} * 0.007);
}
/* Switching conversations: instead of the default fade, the picture comes
   back like a CRT warming up -- a bright line in the middle that opens into
   the full frame. Quick, and bright from the first frame. */
.talk-scope-enter { animation: crt-power-on 260ms cubic-bezier(0.2, 0.8, 0.2, 1); }
@keyframes crt-power-on {
  0% {
    clip-path: inset(49.8% 0 49.8% 0);
    opacity: 0.5;
    filter: brightness(${light ? 1.8 : 3});
  }
  30% {
    clip-path: inset(48% 0 48% 0);
    opacity: 1;
    filter: brightness(${light ? 1.45 : 2.4});
  }
  65% {
    clip-path: inset(12% 0 12% 0);
    filter: brightness(${light ? 1.15 : 1.5});
  }
  100% {
    clip-path: inset(0 0 0 0);
    filter: brightness(1);
  }
}
/* The bloom stays inside each reply, on the reply's own surface: the light is
   the block's, not the page's, so it does not spill into the conversation
   around it. Purely CSS on the existing card container. */
[data-response-card] { position: relative; }
[data-response-card]::after {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  background: radial-gradient(
    ellipse at 50% 50%,
    ${glow(light ? 0.05 : 0.08)} 0%,
    ${glow(light ? 0.03 : 0.05)} 40%,
    ${glow(light ? 0.015 : 0.025)} 65%,
    transparent 95%
  );
}
`
}

// Shared by the CRT schemes: scanline and corner-shadow intensity (percent of
// the shipped strength; 100 reproduces the original look, up to 150%).
const CRT_VAR_SCHEMA: ThemeVarSchema = [
  {
    key: 'scanlines',
    type: 'number',
    labelKey: 'theme.var.crt.scanlines',
    hintKey: 'theme.var.crt.scanlines.hint',
    default: 100,
    min: 0,
    max: 150,
    step: 5,
    unit: '%',
  },
  {
    key: 'vignette',
    type: 'number',
    labelKey: 'theme.var.crt.vignette',
    hintKey: 'theme.var.crt.vignette.hint',
    default: 100,
    min: 0,
    max: 150,
    step: 5,
    unit: '%',
  },
]

// Hextech texture: a faint gold blueprint grid with node ticks and arcane
// teal corner washes. It lives on .app-shell::before at negative z-index so
// it paints over the shell background but underneath every app surface and
// control (never over headers/text/cards like CRT's scanline overlay).
function hextechTextureCss(): string {
  return `
/* Hextech blueprint texture: gold grid, node ticks and teal arcane haze. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  background:
    radial-gradient(ellipse 90% 55% at 50% -12%, rgba(10, 200, 185, 0.10), transparent 62%),
    radial-gradient(ellipse 75% 55% at 50% 112%, rgba(200, 170, 110, 0.09), transparent 64%),
    linear-gradient(rgba(200, 170, 110, 0.05) 1px, transparent 1px),
    linear-gradient(90deg, rgba(200, 170, 110, 0.045) 1px, transparent 1px),
    radial-gradient(circle at 0 0, rgba(200, 170, 110, 0.18) 0 1.5px, transparent 2px),
    repeating-linear-gradient(135deg, rgba(10, 200, 185, 0.018) 0 1px, transparent 1px 26px);
  background-size: auto, auto, 48px 48px, 48px 48px, 48px 48px, auto;
}
`
}

// Light Hextech texture: the same blueprint grid re-inked for a porcelain
// canvas — pale Hextech-blue washes, soft gold construction lines and gold
// node ticks.
function hextechLightTextureCss(): string {
  return `
/* Light Hextech blueprint texture: cool blue haze, gold grid and node ticks. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  background:
    radial-gradient(ellipse 90% 55% at 50% -12%, rgba(31, 111, 178, 0.08), transparent 62%),
    radial-gradient(ellipse 75% 55% at 50% 112%, rgba(200, 170, 110, 0.13), transparent 64%),
    linear-gradient(rgba(138, 104, 37, 0.06) 1px, transparent 1px),
    linear-gradient(90deg, rgba(138, 104, 37, 0.055) 1px, transparent 1px),
    radial-gradient(circle at 0 0, rgba(138, 104, 37, 0.22) 0 1.5px, transparent 2px),
    repeating-linear-gradient(135deg, rgba(31, 111, 178, 0.022) 0 1px, transparent 1px 26px);
  background-size: auto, auto, 48px 48px, 48px 48px, 48px 48px, auto;
}
`
}

// Zaun texture: a chem-green pipe grid and amber rivet ticks under the
// undercity stone, with violet chem-mist washes in the corners and a faint
// toxic hazard hatch. Kept as restrained as Hextech's layer so text stays
// crisp on every surface.
function zaunTextureCss(): string {
  return `
/* Zaun texture: green pipe grid, amber rivets and violet chem haze. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  background:
    radial-gradient(ellipse 85% 55% at 88% -10%, rgba(196, 102, 255, 0.085), transparent 62%),
    radial-gradient(ellipse 80% 55% at 8% 112%, rgba(95, 224, 138, 0.075), transparent 64%),
    linear-gradient(rgba(216, 177, 58, 0.03) 1px, transparent 1px),
    linear-gradient(90deg, rgba(95, 224, 138, 0.03) 1px, transparent 1px),
    radial-gradient(circle at 0 0, rgba(216, 177, 58, 0.14) 0 1.5px, transparent 2px),
    repeating-linear-gradient(135deg, rgba(196, 102, 255, 0.02) 0 1px, transparent 1px 24px);
  background-size: auto, auto, 56px 56px, 56px 56px, 56px 56px, auto;
}
`
}

// Piltover texture: the same blueprint grid shape as Hextech Light, recolored
// for the City of Progress — brass grid lines, royal-blue node ticks and a
// faint brass diagonal hatch over the even ivory stone.
function piltoverTextureCss(): string {
  return `
/* Piltover texture: gold grid, royal-blue node ticks and brass hatch. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  background:
    linear-gradient(rgba(138, 104, 37, 0.06) 1px, transparent 1px),
    linear-gradient(90deg, rgba(138, 104, 37, 0.055) 1px, transparent 1px),
    radial-gradient(circle at 0 0, rgba(31, 95, 168, 0.20) 0 1.5px, transparent 2px),
    repeating-linear-gradient(135deg, rgba(127, 86, 20, 0.022) 0 1px, transparent 1px 26px);
  background-size: 48px 48px, 48px 48px, 48px 48px, auto;
}
`
}

// Heart Tundra texture (default niq theme): two broad niq-blue washes, a
// single set of low-curvature wave lines and a quiet dot matrix. Deliberately
// few, low-complexity layers keep the gradient smooth on 8-bit displays and
// avoid visible banding; all tones stay in the niq-blue family.
function heartTundraTextureCss(): string {
  return `
/* Heart Tundra texture: soft niq-blue wash, gentle waves and fine dots. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  opacity: var(--niq-bg-layer-opacity, 1);
  background:
    radial-gradient(ellipse 72% 58% at 24% 16%, rgba(60, 120, 180, 0.15), transparent 74%),
    radial-gradient(ellipse 86% 68% at 78% 90%, rgba(30, 70, 120, 0.17), transparent 76%),
    repeating-radial-gradient(ellipse 155% 115% at 50% 136%, transparent 0 59px, rgba(112, 164, 224, 0.06) 59px 60px, transparent 60px 120px),
    radial-gradient(circle at 0 0, rgba(148, 190, 236, 0.16) 0 1px, transparent 1.4px);
  background-size: auto, auto, auto, 30px 34px;
  background-position: 0 0, 0 0, 0 0, 15px 17px;
}
`
}

function heartTundraLightTextureCss(): string {
  return `
/* Heart Tundra Light texture: pale niq-blue wash, gentle waves and fine dots. */
.app-shell::before {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
  opacity: var(--niq-bg-layer-opacity, 1);
  background:
    radial-gradient(ellipse 72% 58% at 24% 16%, rgba(60, 120, 180, 0.10), transparent 74%),
    radial-gradient(ellipse 86% 68% at 78% 90%, rgba(60, 120, 180, 0.08), transparent 76%),
    repeating-radial-gradient(ellipse 155% 115% at 50% 136%, transparent 0 59px, rgba(60, 120, 180, 0.06) 59px 60px, transparent 60px 120px),
    radial-gradient(circle at 0 0, rgba(60, 120, 180, 0.14) 0 1px, transparent 1.4px);
  background-size: auto, auto, auto, 30px 34px;
  background-position: 0 0, 0 0, 0 0, 15px 17px;
}
`
}

const SCHEME_VARIANTS: SchemeVariant[] = [
  {
    // The default niq pair carries the Heart Tundra texture: a cold arctic
    // night with aurora haze and frozen moss, subtle enough to sit under every
    // surface without competing with text.
    key: 'blue',
    darkAccent: [60, 120, 180],
    lightAccent: [60, 120, 180],
    darkSurface: DARK_BASE_SURFACE,
    lightSurface: LIGHT_BASE_SURFACE,
    darkTextureCss: heartTundraTextureCss(),
    lightTextureCss: heartTundraLightTextureCss(),
  },
  {
    // Classic — the high-contrast pair (dark + light): near-black canvas with
    // pure white text / white accent in dark mode, pure white canvas with black
    // text / black accent in light mode (the VS Code high-contrast feel, with
    // monochrome highlights). Stronger borders and text tiers keep every
    // surface sharply legible.
    key: 'classic',
    darkAccent: [255, 255, 255], // #ffffff
    lightAccent: [0, 0, 0], // #000000
    darkSurface: {
      bg: '#0a0a0a', bgLight: '#1a1a1a', bgLighter: '#282828', bgChip: '#1c1c1c',
      inputBg: '#121212', panelBg: '#121212', trackBg: '#161616', selectedBg: '#0a0a0a', overlayBg: '#141414',
      border: '#3a3a3a', borderLight: '#2a2a2a', eventRowBorder: '#202020', detailBg: '#121212', detailBorder: '#333333',
    },
    lightSurface: {
      bg: '#ffffff', bgLight: '#eeeeee', bgLighter: '#e0e0e0', bgChip: '#f2f2f2',
      inputBg: '#f3f3f3', panelBg: '#f3f3f3', trackBg: '#e9e9e9', selectedBg: '#ffffff', overlayBg: '#ffffff',
      border: '#b3b3b3', borderLight: '#d4d4d4', eventRowBorder: '#e5e5e5', detailBg: '#f7f7f7', detailBorder: '#d0d0d0',
    },
    darkExtra: {
      text: '#ffffff', textMuted: '#e6e6e6', replyText: '#f2f2f2', textDim: '#b3b3b3', textDimmed: '#8a8a8a',
      onAccent: '#000000', toolRequested: '#e2b85a', toolCompleted: '#4ec9b0', toolFailed: '#f14c4c', warn: '#e2b85a',
      detailLabel: '#b3b3b3', detailValue: '#ffffff',
    },
    lightExtra: {
      text: '#000000', textMuted: '#111111', replyText: '#000000', textDim: '#3d3d3d', textDimmed: '#5c5c5c',
      onAccent: '#ffffff', toolRequested: '#8a5a00', toolCompleted: '#147a3d', toolFailed: '#c62828', warn: '#8a5a00',
      detailLabel: '#3d3d3d', detailValue: '#111111',
    },
  },
  {
    // Carbon — IBM's Carbon Design System pair: Gray 100 dark theme (#161616
    // canvas, Gray 90 #262626 panels, Gray 80 #393939 elevation, Gray 10
    // #f4f4f4 text, Blue 40 #78a9ff interactive accent) and White light theme
    // (#ffffff canvas, Gray 10 #f4f4f4 panels, Gray 100 #161616 text, IBM
    // Blue 60 #0f62fe accent), with Carbon's official status colours.
    key: 'carbon',
    darkAccent: [120, 169, 255], // #78a9ff (Blue 40)
    darkSidebarAccent: [8, 189, 186], // #08bdba Carbon Teal 40 (sidebar)
    lightAccent: [15, 98, 254], // #0f62fe (Blue 60)
    lightSidebarAccent: [0, 93, 93], // #005d5d Carbon Teal 60 (sidebar)
    darkSurface: {
      bg: '#161616', bgLight: '#262626', bgLighter: '#393939', bgChip: '#262626',
      inputBg: '#262626', panelBg: '#262626', trackBg: '#262626', selectedBg: '#161616', overlayBg: '#262626',
      border: '#525252', borderLight: '#393939', eventRowBorder: '#262626', detailBg: '#262626', detailBorder: '#393939',
    },
    lightSurface: {
      bg: '#ffffff', bgLight: '#f4f4f4', bgLighter: '#e0e0e0', bgChip: '#f4f4f4',
      inputBg: '#f4f4f4', panelBg: '#f4f4f4', trackBg: '#f4f4f4', selectedBg: '#ffffff', overlayBg: '#ffffff',
      border: '#8d8d8d', borderLight: '#c6c6c6', eventRowBorder: '#e0e0e0', detailBg: '#f4f4f4', detailBorder: '#c6c6c6',
    },
    darkExtra: {
      text: '#f4f4f4', textMuted: '#c6c6c6', replyText: '#e0e0e0', textDim: '#a8a8a8', textDimmed: '#8d8d8d',
      onAccent: '#161616', toolRequested: '#f1c21b', toolCompleted: '#42be65', toolFailed: '#fa4d56', warn: '#f1c21b',
      detailLabel: '#78a9ff', detailValue: '#f4f4f4',
    },
    lightExtra: {
      text: '#161616', textMuted: '#262626', replyText: '#161616', textDim: '#525252', textDimmed: '#6f6f6f',
      onAccent: '#ffffff', toolRequested: '#8e6a00', toolCompleted: '#198038', toolFailed: '#da1e28', warn: '#8e6a00',
      detailLabel: '#0043ce', detailValue: '#262626',
    },
  },
  {
    // Solarized Dark / Light — Ethan Schoonover's classic base03..base3 ramp.
    key: 'solarized',
    darkAccent: [38, 139, 210],
    darkSidebarAccent: [181, 137, 0], // #b58900 Solarized yellow (sidebar)
    lightAccent: [38, 139, 210],
    lightSidebarAccent: [203, 75, 22], // #cb4b16 Solarized orange (sidebar)
    darkSurface: {
      bg: '#002b36', bgLight: '#0a3d49', bgLighter: '#104854', bgChip: '#073642',
      inputBg: '#073642', panelBg: '#073642', trackBg: '#042f3a', selectedBg: '#002b36', overlayBg: '#073642',
      border: '#3a5c66', borderLight: '#2a4a54', eventRowBorder: '#0a3d49', detailBg: '#073642', detailBorder: '#2a4a54',
    },
    lightSurface: {
      bg: '#fdf6e3', bgLight: '#eee8d5', bgLighter: '#e3dcc8', bgChip: '#e9e2cf',
      inputBg: '#eee8d5', panelBg: '#eee8d5', trackBg: '#f5efdd', selectedBg: '#fdf6e3', overlayBg: '#eee8d5',
      border: '#c9c1a9', borderLight: '#d8d0b9', eventRowBorder: '#e3dcc8', detailBg: '#eee8d5', detailBorder: '#cdc5ae',
    },
    // Official Solarized semantics: Dark uses base0 (#839496) for body text
    // with base1 (#93a1a1) as emphasis; Light uses base00 (#657b83) on base3
    // with base01 (#586e75) as emphasis. Dimmer tiers step through the same
    // base00/base01/base0/base1 ramp.
    darkExtra: {
      text: '#93a1a1', textMuted: '#839496', replyText: '#839496', textDim: '#657b83', textDimmed: '#586e75',
      onAccent: '#fdf6e3', toolRequested: '#b58900', toolCompleted: '#859900', toolFailed: '#dc322f', warn: '#b58900',
      detailLabel: '#586e75', detailValue: '#93a1a1',
    },
    lightExtra: {
      text: '#586e75', textMuted: '#657b83', replyText: '#657b83', textDim: '#839496', textDimmed: '#93a1a1',
      onAccent: '#fdf6e3', toolRequested: '#b58900', toolCompleted: '#859900', toolFailed: '#dc322f', warn: '#b58900',
      detailLabel: '#93a1a1', detailValue: '#586e75',
    },
  },
  {
    // Monokai — Wimer Hazenberg's original classic palette: #272822 canvas,
    // #f8f8f2 foreground and the official syntax colors. Content highlights
    // use the classic blue/cyan (#66d9ef) while the sidebar takes the
    // signature hot pink (#f92672), so both official accents are in play.
    // Dark only.
    key: 'monokai',
    darkOnly: true,
    darkAccent: [102, 217, 239], // #66d9ef
    darkSidebarAccent: [249, 38, 114], // #f92672
    darkSurface: {
      bg: '#272822', bgLight: '#3e3d32', bgLighter: '#49483e', bgChip: '#3e3d32',
      inputBg: '#3e3d32', panelBg: '#3e3d32', trackBg: '#272822', selectedBg: '#272822', overlayBg: '#3e3d32',
      border: '#49483e', borderLight: '#3e3d32', eventRowBorder: '#3e3d32', detailBg: '#3e3d32', detailBorder: '#49483e',
    },
    darkExtra: {
      text: '#f8f8f2', textMuted: '#f8f8f2', replyText: '#f8f8f2', textDim: 'rgba(248,248,242,0.62)', textDimmed: '#75715e',
      onAccent: '#272822', toolRequested: '#fd971f', toolCompleted: '#a6e22e', toolFailed: '#f92672', warn: '#e6db74',
      detailLabel: '#75715e', detailValue: '#f8f8f2',
    },
  },
  {
    // Cobalt2 — Wes Bos's official Cobalt2 theme (dark only): deep cobalt
    // editor #193549, darker sidebar #15232d, white text, signature yellow
    // #ffc600 accent (black text on it), plus its official orange #ff9d00,
    // green #3ad900, blush #ff628c, aqua #9effff and #0088ff. Borders use the
    // official scrollbar colors (#437da3 hover / #406179) instead of the
    // near-invisible #0d3a58, so tool cards keep a visible frame on #193549.
    key: 'cobalt2',
    darkOnly: true,
    darkAccent: [255, 198, 0], // #ffc600
    darkSurface: {
      bg: '#193549', bgLight: '#1f4662', bgLighter: '#234e6d', bgChip: '#15232d',
      inputBg: '#15232d', panelBg: '#15232d', trackBg: '#122738', selectedBg: '#193549', overlayBg: '#122738',
      border: '#437da3', borderLight: '#406179', eventRowBorder: '#1f4662', detailBg: '#15232d', detailBorder: '#406179',
    },
    darkExtra: {
      text: '#ffffff', textMuted: '#ffffff', replyText: '#ffffff', textDim: '#aaaaaa', textDimmed: '#808080',
      onAccent: '#000000', toolRequested: '#ff9d00', toolCompleted: '#3ad900', toolFailed: '#ff628c', warn: '#ffc600',
      detailLabel: '#9effff', detailValue: '#ffffff',
    },
  },
  {
    // Ayu — deep blue-black dark and airy light, signature orange accent.
    key: 'ayu',
    darkAccent: [255, 153, 64],
    darkSidebarAccent: [89, 194, 255], // #59c2ff Ayu blue (sidebar)
    lightAccent: [250, 141, 62],
    lightSidebarAccent: [30, 111, 173], // #1e6fad deep Ayu blue (sidebar)
    darkSurface: {
      bg: '#0b0e14', bgLight: '#131721', bgLighter: '#1b202b', bgChip: '#151a23',
      inputBg: '#131721', panelBg: '#131721', trackBg: '#0d1118', selectedBg: '#0b0e14', overlayBg: '#131721',
      border: '#2a3140', borderLight: '#1e2532', eventRowBorder: '#131721', detailBg: '#131721', detailBorder: '#1e2532',
    },
    lightSurface: {
      bg: '#fafafa', bgLight: '#f0f0f0', bgLighter: '#e5e6e7', bgChip: '#eaeaea',
      inputBg: '#f3f4f5', panelBg: '#f3f4f5', trackBg: '#f2f3f4', selectedBg: '#fafafa', overlayBg: '#f3f4f5',
      border: '#c8cccf', borderLight: '#d8dcde', eventRowBorder: '#eceeef', detailBg: '#f0f1f2', detailBorder: '#d8dcde',
    },
    darkExtra: {
      text: '#bfbdb6', textMuted: '#a8a69f', replyText: '#bfbdb6', textDim: '#7a7e87', textDimmed: '#565b66',
      onAccent: '#0b0e14', toolRequested: '#e6b450', toolCompleted: '#aad94c', toolFailed: '#f07178', warn: '#e6b450',
      detailLabel: '#7a7e87', detailValue: '#bfbdb6',
    },
    lightExtra: {
      text: '#5c6166', textMuted: '#6c737a', replyText: '#5c6166', textDim: '#8a9099', textDimmed: '#a6acb3',
      onAccent: '#ffffff', toolRequested: '#f2ae49', toolCompleted: '#6f9500', toolFailed: '#e05a61', warn: '#b5811e',
      detailLabel: '#8a9099', detailValue: '#6c737a',
    },
  },
  {
    // One Dark / One Light — Atom's iconic blue-gray pair.
    key: 'one',
    darkLabelKey: 'theme.scheme.oneDark',
    lightLabelKey: 'theme.scheme.oneLight',
    darkAccent: [97, 175, 239],
    darkSidebarAccent: [152, 195, 121], // #98c379 One Dark green (sidebar)
    lightAccent: [64, 120, 242],
    lightSidebarAccent: [166, 38, 164], // #a626a4 One Light purple (sidebar)
    darkSurface: {
      bg: '#282c34', bgLight: '#353b45', bgLighter: '#3e4451', bgChip: '#30353f',
      inputBg: '#21252b', panelBg: '#21252b', trackBg: '#1e2227', selectedBg: '#282c34', overlayBg: '#21252b',
      border: '#4b5263', borderLight: '#3e4451', eventRowBorder: '#353b45', detailBg: '#353b45', detailBorder: '#3e4451',
    },
    lightSurface: {
      bg: '#fafafa', bgLight: '#eaeaeb', bgLighter: '#dbdbdc', bgChip: '#ededee',
      inputBg: '#f0f0f1', panelBg: '#f0f0f1', trackBg: '#f5f5f5', selectedBg: '#fafafa', overlayBg: '#f0f0f1',
      border: '#c9c9ca', borderLight: '#dcdcdd', eventRowBorder: '#e8e8e9', detailBg: '#f0f0f1', detailBorder: '#dcdcdd',
    },
    darkExtra: {
      text: '#abb2bf', textMuted: '#9da5b4', replyText: '#abb2bf', textDim: '#828997', textDimmed: '#5c6370',
      onAccent: '#ffffff', toolRequested: '#d19a66', toolCompleted: '#98c379', toolFailed: '#e06c75', warn: '#e5c07b',
      detailLabel: '#828997', detailValue: '#9da5b4',
    },
    lightExtra: {
      text: '#383a42', textMuted: '#4b4d57', replyText: '#383a42', textDim: '#696c77', textDimmed: '#a0a1a7',
      onAccent: '#ffffff', toolRequested: '#c18401', toolCompleted: '#50a14f', toolFailed: '#e45649', warn: '#c18401',
      detailLabel: '#696c77', detailValue: '#4b4d57',
    },
  },
  {
    // Gruvbox — retro warm earth tones, dark and light.
    key: 'gruvbox',
    darkAccent: [254, 128, 25],
    darkSidebarAccent: [131, 165, 152], // #83a598 Gruvbox muted blue (sidebar)
    lightAccent: [214, 93, 14],
    lightSidebarAccent: [7, 102, 120], // #076678 Gruvbox deep blue (sidebar)
    darkSurface: {
      bg: '#282828', bgLight: '#3c3836', bgLighter: '#504945', bgChip: '#3c3836',
      inputBg: '#32302f', panelBg: '#32302f', trackBg: '#1d2021', selectedBg: '#282828', overlayBg: '#3c3836',
      border: '#665c54', borderLight: '#504945', eventRowBorder: '#3c3836', detailBg: '#3c3836', detailBorder: '#504945',
    },
    lightSurface: {
      bg: '#fbf1c7', bgLight: '#ebdbb2', bgLighter: '#d5c4a1', bgChip: '#ebdbb2',
      inputBg: '#f2e5bc', panelBg: '#f2e5bc', trackBg: '#f6ecc8', selectedBg: '#fbf1c7', overlayBg: '#ebdbb2',
      border: '#bdae93', borderLight: '#d5c4a1', eventRowBorder: '#ebdbb2', detailBg: '#f2e5bc', detailBorder: '#d5c4a1',
    },
    darkExtra: {
      text: '#ebdbb2', textMuted: '#d5c4a1', replyText: '#ebdbb2', textDim: '#a89984', textDimmed: '#928374',
      onAccent: '#282828', toolRequested: '#fabd2f', toolCompleted: '#b8bb26', toolFailed: '#fb4934', warn: '#fabd2f',
      detailLabel: '#a89984', detailValue: '#d5c4a1',
    },
    lightExtra: {
      text: '#3c3836', textMuted: '#504945', replyText: '#3c3836', textDim: '#7c6f64', textDimmed: '#928374',
      onAccent: '#fbf1c7', toolRequested: '#b57614', toolCompleted: '#79740e', toolFailed: '#9d0006', warn: '#b57614',
      detailLabel: '#7c6f64', detailValue: '#504945',
    },
  },
  {
    // DesertEx — mbbill's enhanced Vim desert scheme (dark only): gray17
    // #2b2b2b canvas, gray foreground #bebebe, palegreen3 comments #7ccd7c,
    // skyblue functions #87ceeb, #ff7878 constants, warm yellow statements
    // #fcd38d, lightsalmon types #ffa07a, palevioletred2 preprocessor #ee799f.
    // Accent uses the authentic Statement yellow #fcd38d (dark text on it).
    key: 'desert',
    darkOnly: true,
    darkAccent: [252, 211, 141], // #fcd38d (desertEx Statement yellow)
    darkSidebarAccent: [135, 206, 235], // #87ceeb desertEx sky blue (sidebar)
    darkSurface: {
      bg: '#2b2b2b', bgLight: '#333333', bgLighter: '#4d4d4d', bgChip: '#333333',
      inputBg: '#333333', panelBg: '#333333', trackBg: '#262626', selectedBg: '#2b2b2b', overlayBg: '#333333',
      border: '#4d4d4d', borderLight: '#333333', eventRowBorder: '#333333', detailBg: '#333333', detailBorder: '#4d4d4d',
    },
    darkExtra: {
      text: '#bebebe', textMuted: '#bebebe', replyText: '#bebebe', textDim: '#999999', textDimmed: '#666666',
      onAccent: '#000000', toolRequested: '#fcd38d', toolCompleted: '#7ccd7c', toolFailed: '#ff7878', warn: '#fcd38d',
      detailLabel: '#999999', detailValue: '#bebebe',
    },
  },
  {
    // GitHub Primer Dark / Light — neutral gray canvas with its primary blue.
    key: 'github',
    darkAccent: [88, 166, 255],
    lightAccent: [9, 105, 218],
    darkSurface: {
      bg: '#0d1117', bgLight: '#161b22', bgLighter: '#21262d', bgChip: '#21262d',
      inputBg: '#161b22', panelBg: '#161b22', trackBg: '#0d1117', selectedBg: '#0d1117', overlayBg: '#161b22',
      border: '#30363d', borderLight: '#21262d', eventRowBorder: '#21262d', detailBg: '#161b22', detailBorder: '#30363d',
    },
    lightSurface: {
      bg: '#ffffff', bgLight: '#f6f8fa', bgLighter: '#eaeef2', bgChip: '#eff1f3',
      inputBg: '#f6f8fa', panelBg: '#ffffff', trackBg: '#f6f8fa', selectedBg: '#ffffff', overlayBg: '#ffffff',
      border: '#d0d7de', borderLight: '#d8dee4', eventRowBorder: '#eaeef2', detailBg: '#f6f8fa', detailBorder: '#d0d7de',
    },
    darkExtra: {
      text: '#e6edf3', textMuted: '#c9d1d9', replyText: '#c9d1d9', textDim: '#8b949e', textDimmed: '#6e7681',
      onAccent: '#0d1117', toolRequested: '#d29922', toolCompleted: '#3fb950', toolFailed: '#f85149', warn: '#d29922',
      detailLabel: '#8b949e', detailValue: '#c9d1d9',
    },
    lightExtra: {
      text: '#1f2328', textMuted: '#24292f', replyText: '#1f2328', textDim: '#57606a', textDimmed: '#6e7781',
      onAccent: '#ffffff', toolRequested: '#9a6700', toolCompleted: '#1a7f37', toolFailed: '#cf222e', warn: '#9a6700',
      detailLabel: '#57606a', detailValue: '#24292f',
    },
  },
  {
    // Dracula — Zeno Rocha's classic dark palette (dark only): #282a36 canvas,
    // #44475a selection/current line, #21222c darker chrome, #6272a4 comment,
    // purple #bd93f9 accent, with its official pink/cyan/green/orange/yellow/red.
    key: 'dracula',
    darkOnly: true,
    darkAccent: [189, 147, 249], // #bd93f9
    darkSidebarAccent: [255, 121, 198], // #ff79c6 Dracula pink (sidebar)
    darkSurface: {
      bg: '#282a36', bgLight: '#44475a', bgLighter: '#44475a', bgChip: '#44475a',
      inputBg: '#21222c', panelBg: '#21222c', trackBg: '#21222c', selectedBg: '#282a36', overlayBg: '#21222c',
      border: '#6272a4', borderLight: '#44475a', eventRowBorder: '#44475a', detailBg: '#21222c', detailBorder: '#44475a',
    },
    darkExtra: {
      text: '#f8f8f2', textMuted: '#f8f8f2', replyText: '#f8f8f2', textDim: '#f8f8f2', textDimmed: '#6272a4',
      onAccent: '#282a36', toolRequested: '#ffb86c', toolCompleted: '#50fa7b', toolFailed: '#ff5555', warn: '#f1fa8c',
      detailLabel: '#8be9fd', detailValue: '#f8f8f2',
    },
  },
  {
    // Nord — Arctic Ice Studio's Nord palette (dark only): nord0 #2e3440,
    // nord1 #3b4252, nord2 #434c5e, nord3 #4c566a, nord4-6 #d8dee9/#e5e9f0/
    // #eceff4, nord8 frost accent #88c0d0, and the official aurora accents.
    key: 'nord',
    darkOnly: true,
    darkAccent: [136, 192, 208], // #88c0d0 (nord8)
    darkSidebarAccent: [163, 190, 140], // #a3be8c Nord aurora green (sidebar)
    darkSurface: {
      bg: '#2e3440', bgLight: '#3b4252', bgLighter: '#434c5e', bgChip: '#3b4252',
      inputBg: '#3b4252', panelBg: '#3b4252', trackBg: '#3b4252', selectedBg: '#2e3440', overlayBg: '#3b4252',
      border: '#4c566a', borderLight: '#434c5e', eventRowBorder: '#3b4252', detailBg: '#3b4252', detailBorder: '#4c566a',
    },
    darkExtra: {
      text: '#eceff4', textMuted: '#e5e9f0', replyText: '#d8dee9', textDim: '#d8dee9', textDimmed: '#81a1c1',
      onAccent: '#2e3440', toolRequested: '#ebcb8b', toolCompleted: '#a3be8c', toolFailed: '#bf616a', warn: '#ebcb8b',
      detailLabel: '#88c0d0', detailValue: '#e5e9f0',
    },
  },
  {
    // Tokyo Night — Enkia/folke's Night variant (dark only): #1a1b26 canvas,
    // #16161e sidebar/panels, #292e42 highlight, #414868 terminal black,
    // #c0caf5 text, #7aa2f7 blue accent, and its official neon syntax colors.
    key: 'tokyoNight',
    darkOnly: true,
    darkAccent: [122, 162, 247], // #7aa2f7
    darkSidebarAccent: [187, 154, 247], // #bb9af7 Tokyo Night purple (sidebar)
    darkSurface: {
      bg: '#1a1b26', bgLight: '#292e42', bgLighter: '#414868', bgChip: '#24283b',
      inputBg: '#16161e', panelBg: '#16161e', trackBg: '#16161e', selectedBg: '#1a1b26', overlayBg: '#16161e',
      border: '#3b4261', borderLight: '#292e42', eventRowBorder: '#292e42', detailBg: '#16161e', detailBorder: '#3b4261',
    },
    darkExtra: {
      text: '#c0caf5', textMuted: '#a9b1d6', replyText: '#c0caf5', textDim: '#9aa5ce', textDimmed: '#565f89',
      onAccent: '#1a1b26', toolRequested: '#ff9e64', toolCompleted: '#9ece6a', toolFailed: '#f7768e', warn: '#e0af68',
      detailLabel: '#7dcfff', detailValue: '#c0caf5',
    },
  },
  {
    // Catppuccin — official Mocha (dark) and Latte (light) flavors, using
    // their exact base/mantle/crust/surface ramp, text tiers and mauve accent.
    key: 'catppuccin',
    darkLabelKey: 'theme.scheme.catppuccinDark',
    lightLabelKey: 'theme.scheme.catppuccinLight',
    darkAccent: [203, 166, 247], // #cba6f7 (Mocha mauve)
    darkSidebarAccent: [148, 226, 213], // #94e2d5 Mocha teal (sidebar)
    lightAccent: [136, 57, 239], // #8839ef (Latte mauve)
    lightSidebarAccent: [23, 146, 153], // #179299 Latte teal (sidebar)
    darkSurface: {
      bg: '#1e1e2e', bgLight: '#313244', bgLighter: '#45475a', bgChip: '#313244',
      inputBg: '#181825', panelBg: '#181825', trackBg: '#11111b', selectedBg: '#1e1e2e', overlayBg: '#181825',
      border: '#585b70', borderLight: '#45475a', eventRowBorder: '#313244', detailBg: '#181825', detailBorder: '#45475a',
    },
    lightSurface: {
      bg: '#eff1f5', bgLight: '#ccd0da', bgLighter: '#bcc0cc', bgChip: '#e6e9ef',
      inputBg: '#e6e9ef', panelBg: '#e6e9ef', trackBg: '#dce0e8', selectedBg: '#eff1f5', overlayBg: '#e6e9ef',
      border: '#bcc0cc', borderLight: '#ccd0da', eventRowBorder: '#ccd0da', detailBg: '#e6e9ef', detailBorder: '#bcc0cc',
    },
    darkExtra: {
      text: '#cdd6f4', textMuted: '#bac2de', replyText: '#cdd6f4', textDim: '#a6adc8', textDimmed: '#7f849c',
      onAccent: '#1e1e2e', toolRequested: '#fab387', toolCompleted: '#a6e3a1', toolFailed: '#f38ba8', warn: '#f9e2af',
      detailLabel: '#94e2d5', detailValue: '#cdd6f4',
    },
    lightExtra: {
      text: '#4c4f69', textMuted: '#5c5f77', replyText: '#4c4f69', textDim: '#6c6f85', textDimmed: '#8c8fa1',
      onAccent: '#ffffff', toolRequested: '#fe640b', toolCompleted: '#40a02b', toolFailed: '#d20f39', warn: '#df8e1d',
      detailLabel: '#179299', detailValue: '#5c5f77',
    },
  },
  {
    // Terminal - the green-on-black screen of an old CRT workstation, tuned
    // for reading: the surfaces are neutral grey-black (a green-tinted page
    // reads as "everything is green" and glares), the text is a soft phosphor
    // green rather than a saturated neon, and the accent is one calmer green.
    // The tags and the usage hues stay in the same green family, brighter for
    // the things that matter more, with red kept only for failures. Dark only;
    // the WebUI paints faint scanlines over it (see this scheme's css below).
    key: 'terminal',
    darkOnly: true,
    darkAccent: [51, 255, 51], // #33ff33
    darkSidebarAccent: [212, 194, 90], // #d4c25a amber phosphor (sidebar)
    darkSurface: {
      bg: '#0a0a0a', bgLight: '#141414', bgLighter: '#1e1e1e', bgChip: '#161616',
      inputBg: '#101010', panelBg: '#101010', trackBg: '#080808', selectedBg: '#0a0a0a', overlayBg: '#141414',
      border: '#2a2a2a', borderLight: '#1c1c1c', eventRowBorder: '#181818', detailBg: '#101010', detailBorder: '#2a2a2a',
    },
    darkExtra: {
      text: '#4dff66', textMuted: '#3ee05a', replyText: '#46f763', textDim: '#2fae4a', textDimmed: '#237d36',
      onAccent: '#04140a',
      toolRequested: '#d4c25a', toolCompleted: '#33ff33', toolFailed: '#ff6b5e', warn: '#e0b34c',
      detailLabel: '#35c452', detailValue: '#4dff66',
      eventType: {
        completed: '#33ff33', failed: '#ff6b5e', reason: '#a6ff66', request: '#c9d96a', other: '#5f9f5f',
      },
      typeTag: { builtin: '#66ff80', reason: '#b4ff66', external: '#8fffb0', mcp: '#7fffa0', niq: '#d7ff9e', other: '#66d9c9' },
      usage: {
        system: '#5f9f6f', program: '#7fb85a', tools: '#a9cf6f',
        messages: '#4f8f5f', toolCalls: '#6fae7f', thinking: '#8fbf9f', output: '#9a9a9a',
      },
    },
    // The CRT layer: a phosphor glow on the characters and one fixed overlay
    // carrying scanlines, a soft green bloom and a vignette. Injected only
    // while this scheme is active (see ColorScheme.css), so it is scoped
    // without a scheme-id selector.
    css: crtCss(51, 255, 51),
    varsSchema: CRT_VAR_SCHEMA,
  },
  {
    // niq CRT - the brand palette (the "niq" blue scheme) wearing the Terminal
    // scheme's tube: the same colours as niq, plus scanlines, the vignette, the
    // in-reply bloom and the power-on entry, all glowing in the niq blue.
    key: 'niqcrt',
    darkOnly: true,
    darkAccent: [60, 120, 180],
    darkSurface: DARK_BASE_SURFACE,
    css: crtCss(60, 120, 180),
    varsSchema: CRT_VAR_SCHEMA,
  },
  {
    // niq CRT Light - the same niq palette in daylight wearing the tube: pale
    // scanlines, ink-blue corner falloff and a faint blue phosphor halo.
    key: 'niqcrtLight',
    lightOnly: true,
    lightAccent: [60, 120, 180],
    lightSurface: LIGHT_BASE_SURFACE,
    css: crtCss(60, 120, 180, true),
    varsSchema: CRT_VAR_SCHEMA,
  },
  {
    // VS Code 2026 Dark / Light — the current default workbench themes from
    // microsoft/vscode (theme-defaults/themes/2026-dark.json and
    // 2026-light.json). Dark: #121314 editor canvas, #191A1B sidebar/panel
    // chrome, #202122 menus and widgets, #242526 line highlight/code blocks,
    // #297AA0 primary button and #48A0C7 link/focus blues. Light: #FFFFFF
    // editor, #FAFAFD chrome, #F0F0F3 hover/tabs, #0069CC primary blue and
    // #202020 foreground.
    key: 'vscode2026',
    darkLabelKey: 'theme.scheme.vscode2026Dark',
    lightLabelKey: 'theme.scheme.vscode2026Light',
    darkAccent: [41, 122, 160], // #297AA0
    lightAccent: [0, 105, 204], // #0069CC
    darkSurface: {
      bg: '#121314', bgLight: '#242526', bgLighter: '#2c2d2e', bgChip: '#202122',
      inputBg: '#191a1b', panelBg: '#191a1b', trackBg: '#191a1b', selectedBg: '#121314', overlayBg: '#202122',
      border: '#333536', borderLight: '#2a2b2c', eventRowBorder: '#242526', detailBg: '#191a1b', detailBorder: '#2a2b2c',
    },
    lightSurface: {
      bg: '#ffffff', bgLight: '#f7f7fa', bgLighter: '#f0f0f3', bgChip: '#eaeaea',
      inputBg: '#fafafd', panelBg: '#fafafd', trackBg: '#f0f0f3', selectedBg: '#ffffff', overlayBg: '#fafafd',
      border: '#d8d8d8', borderLight: '#e4e5e6', eventRowBorder: '#f0f1f2', detailBg: '#fafafd', detailBorder: '#e4e5e6',
    },
    darkExtra: {
      text: '#bfbfbf', textMuted: '#a9abad', replyText: '#bbbebf', textDim: '#8c8c8c', textDimmed: '#6e7071',
      onAccent: '#ffffff', toolRequested: '#e5ba7d', toolCompleted: '#73c991', toolFailed: '#f48771', warn: '#e5ba7d',
      detailLabel: '#8c8c8c', detailValue: '#bfbfbf',
    },
    lightExtra: {
      text: '#202020', textMuted: '#383838', replyText: '#202020', textDim: '#606060', textDimmed: '#8a8a8a',
      onAccent: '#ffffff', toolRequested: '#895503', toolCompleted: '#388a34', toolFailed: '#ad0707', warn: '#895503',
      detailLabel: '#606060', detailValue: '#202020',
    },
  },  {
    // Hextech — League of Legends' blue-and-gold Hextech palette: #0A1428 /
    // #091428 deep hex-blue canvas, #0E1D35 chrome, #C8AA6E aged gold accent
    // with #785A28 / #463714 metal shadows, #0AC8B9 arcane teal for completed
    // work, #E2BA3D bright gold for requests/warnings, and #F0E6D2 parchment
    // text. Dark only (Hextech is a night-forged light-on-blue scheme).
    key: 'hextech',
    darkOnly: true,
    darkLabelKey: 'theme.scheme.hextech',
    darkAccent: [200, 170, 110], // #c8aa6e Hextech gold
    darkSidebarAccent: [10, 200, 185], // #0ac8b9 arcane teal (sidebar)
    darkSurface: {
      bg: '#0a1428', bgLight: '#142742', bgLighter: '#1b3354', bgChip: '#13243e',
      inputBg: '#0e1d35', panelBg: '#0e1d35', trackBg: '#07101f', selectedBg: '#0a1428', overlayBg: '#10203a',
      border: '#2b4a6d', borderLight: '#1d3859', eventRowBorder: '#152b47', detailBg: '#11213b', detailBorder: '#24425f',
    },
    darkExtra: {
      text: '#f0e6d2', textMuted: '#cbbf9f', replyText: '#d9d0bd', textDim: '#8a9ab3', textDimmed: '#5e708a',
      onAccent: '#081120',
      toolRequested: '#e2ba3d', toolCompleted: '#0ac8b9', toolFailed: '#e66b6b', warn: '#e2ba3d',
      detailLabel: '#8a9ab3', detailValue: '#f0e6d2',
      eventType: {
        completed: '#0ac8b9', failed: '#e66b6b', reason: '#9aa7ff', request: '#c8aa6e', other: '#8da2bd',
      },
      typeTag: {
        builtin: '#6fb5ff', reason: '#b6a4ff', external: '#c8aa6e', mcp: '#0ac8b9', niq: '#e6a86e', other: '#5fa8c9',
      },
      usage: {
        system: '#5b8fc7', program: '#978ddb', tools: '#c8aa6e', messages: '#2fb8a8',
        toolCalls: '#3f7fbf', thinking: '#b18cff', output: '#9fb1c9',
      },
    },
    textureCss: hextechTextureCss(),
  },
  {
    // Hextech Light — the same blue-white-gold Hextech world in daylight:
    // porcelain/silver-blue canvas, Hextech-blue content accent for links and
    // focus, and aged gold on the sidebar chrome. Dark text keeps contrast on
    // the bright surfaces; cyan-teal and brass handle completed/request states.
    key: 'hextechLight',
    lightOnly: true,
    lightLabelKey: 'theme.scheme.hextechLight',
    lightAccent: [18, 107, 140], // #126b8c Hextech blue (content)
    lightSidebarAccent: [133, 90, 22], // #855a16 aged gold (sidebar)
    lightSurface: {
      bg: '#f2f6fa', bgLight: '#e2ebf3', bgLighter: '#d3e0ec', bgChip: '#e8eff6',
      inputBg: '#eaf1f8', panelBg: '#eaf1f8', trackBg: '#f7fafc', selectedBg: '#ffffff', overlayBg: '#eef4fa',
      border: '#b9c9d8', borderLight: '#cfdbe6', eventRowBorder: '#dde6ee', detailBg: '#eaf1f8', detailBorder: '#c7d5e2',
    },
    lightExtra: {
      text: '#12263a', textMuted: '#31465c', replyText: '#1b3047', textDim: '#5a6f84', textDimmed: '#8193a6',
      onAccent: '#ffffff', toolRequested: '#855a16', toolCompleted: '#0b7f75', toolFailed: '#b83a32', warn: '#7c5412',
      detailLabel: '#5a6f84', detailValue: '#12263a',
      eventType: {
        completed: '#0b7f75', failed: '#b23a32', reason: '#5b48ba', request: '#855a16', other: '#536579',
      },
      typeTag: {
        builtin: '#22689c', reason: '#6448b0', external: '#855a16', mcp: '#0b7f75', niq: '#a35a2c', other: '#2d7280',
      },
      usage: {
        system: '#4a76a0', program: '#7561a8', tools: '#9a7a32', messages: '#3a8275',
        toolCalls: '#2f6fa8', thinking: '#6d54a6', output: '#6b7683',
      },
    },
    textureCss: hextechLightTextureCss(),
  },
  {
    // Zaun — the undercity beneath Piltover: wet black-green stone and pipe
    // metal surfaces, sickly chemtech green for content highlights and
    // shimmer violet-magenta on the sidebar chrome. Amber gas lamps and rust
    // cover requests, warnings and failures. Dark only.
    key: 'zaun',
    darkOnly: true,
    darkLabelKey: 'theme.scheme.zaun',
    darkAccent: [95, 224, 138], // #5fe08a chemtech green (content)
    darkSidebarAccent: [196, 102, 255], // #c466ff shimmer violet (sidebar)
    darkSurface: {
      bg: '#0b120e', bgLight: '#17251d', bgLighter: '#203328', bgChip: '#16241c',
      inputBg: '#111c16', panelBg: '#111c16', trackBg: '#080e0b', selectedBg: '#0b120e', overlayBg: '#141f19',
      border: '#2b4335', borderLight: '#1d3025', eventRowBorder: '#16251c', detailBg: '#101b15', detailBorder: '#273d30',
    },
    darkExtra: {
      text: '#d8e6d5', textMuted: '#b6cab3', replyText: '#c7d8c4', textDim: '#81967f', textDimmed: '#566b5a',
      onAccent: '#08110c',
      toolRequested: '#d8b13a', toolCompleted: '#5fe08a', toolFailed: '#e66b5a', warn: '#d8b13a',
      detailLabel: '#81967f', detailValue: '#d8e6d5',
      eventType: {
        completed: '#5fe08a', failed: '#e66b5a', reason: '#c88cff', request: '#d8b13a', other: '#7c9184',
      },
      typeTag: {
        builtin: '#66c7a0', reason: '#c88cff', external: '#d99a4e', mcp: '#5fe08a', niq: '#e38a6b', other: '#62a8b8',
      },
      usage: {
        system: '#4d7f78', program: '#8a72b8', tools: '#b08b3e', messages: '#4f9a62',
        toolCalls: '#3f8f7b', thinking: '#9b6bd0', output: '#808f86',
      },
    },
    textureCss: zaunTextureCss(),
  },
  {
    // Piltover — the City of Progress above ground: sun-warmed ivory stone
    // surfaces, royal Hextech blue for content highlights, and brass/gold on
    // the sidebar chrome. Green, violet and amber carry statuses cleanly on
    // the light stone background. Light only.
    key: 'piltover',
    lightOnly: true,
    lightLabelKey: 'theme.scheme.piltover',
    lightAccent: [31, 95, 168], // #1f5fa8 Piltover blue (content)
    lightSidebarAccent: [127, 86, 20], // #7f5614 brass/gold (sidebar)
    lightSurface: {
      bg: '#f7f2e8', bgLight: '#ebe1cf', bgLighter: '#dfd1b8', bgChip: '#f0e8d8',
      inputBg: '#efe6d5', panelBg: '#efe6d5', trackBg: '#faf6ee', selectedBg: '#fffdf8', overlayBg: '#f3ebdc',
      border: '#cdbb9a', borderLight: '#dfd2bb', eventRowBorder: '#e6dcc8', detailBg: '#f0e8d8', detailBorder: '#d7c8ad',
    },
    lightExtra: {
      text: '#1c2a3a', textMuted: '#34455a', replyText: '#203044', textDim: '#667588', textDimmed: '#8e99a6',
      onAccent: '#fffdf8', toolRequested: '#7f5614', toolCompleted: '#1f7a5a', toolFailed: '#b33a32', warn: '#7f5614',
      detailLabel: '#667588', detailValue: '#1c2a3a',
      eventType: {
        completed: '#1f7a5a', failed: '#b33a32', reason: '#5c4aa8', request: '#7f5614', other: '#5d6b7d',
      },
      typeTag: {
        builtin: '#1f5fa8', reason: '#6b4bb0', external: '#7f5614', mcp: '#1f7a5a', niq: '#a8552a', other: '#2c6f80',
      },
      usage: {
        system: '#4c6f98', program: '#765fa6', tools: '#987629', messages: '#3c7d61',
        toolCalls: '#2d62a0', thinking: '#6d55a4', output: '#6d737d',
      },
    },
    textureCss: piltoverTextureCss(),
  },
]

function accentPalette(base: Palette, rgb: [number, number, number], dark: boolean, sidebarRgb: [number, number, number] = rgb): Palette {
  const [r, g, b] = rgb
  const [sr, sg, sb] = sidebarRgb
  const accent = `rgb(${r},${g},${b})`
  return {
    ...base,
    accent,
    sidebarAccent: `rgb(${sr},${sg},${sb})`,
    accentDim: `rgba(${r},${g},${b},0.6)`,
    accentBg: `rgba(${r},${g},${b},${dark ? '0.15' : '0.10'})`,
    accentBorder: `rgba(${r},${g},${b},${dark ? '0.25' : '0.20'})`,
  }
}

function builtinScheme(variant: SchemeVariant, dark: boolean): ColorScheme {
  const base = dark ? darkPalette : lightPalette
  const surface = (dark ? variant.darkSurface : variant.lightSurface)!
  const extra = dark ? variant.darkExtra : variant.lightExtra
  const rgb = (dark ? variant.darkAccent : variant.lightAccent)!
  const sidebarRgb = (dark ? variant.darkSidebarAccent : variant.lightSidebarAccent) ?? rgb
  const labelKey = dark
    ? (variant.darkLabelKey ?? 'theme.scheme.' + variant.key)
    : (variant.lightLabelKey ?? 'theme.scheme.' + variant.key)
  const textureCss = dark
    ? (variant.darkTextureCss ?? variant.textureCss)
    : (variant.lightTextureCss ?? variant.textureCss)
  return {
    id: `${dark ? 'dark' : 'light'}-${variant.key}`,
    name: labelKey,
    labelKey,
    dark,
    colors: accentPalette({ ...base, ...surface, ...extra }, rgb, dark, sidebarRgb),
    ...(variant.css ? { css: variant.css } : null),
    ...(textureCss ? { textureCss } : null),
    ...(variant.varsSchema ? { varsSchema: variant.varsSchema } : null),
  }
}

export const BUILTIN_SCHEMES: ColorScheme[] = [
  ...SCHEME_VARIANTS.filter((v) => !v.lightOnly).map((v) => builtinScheme(v, true)),
  ...SCHEME_VARIANTS.filter((v) => !v.darkOnly).map((v) => builtinScheme(v, false)),
]

export const DEFAULT_DARK_SCHEME_ID = 'dark-blue'
export const DEFAULT_LIGHT_SCHEME_ID = 'light-blue'

interface StoredSchemes {
  selectedDark: string
  selectedLight: string
  custom: ColorScheme[]
  // Scheme ids hidden from the first-level picker. New built-ins default to
  // visible, so the list stays forward-compatible without a migration.
  hidden: string[]
  // Per-scheme palette edits layered over the shipped/custom base palette.
  // Removing an entry restores that scheme's original colors.
  overrides: SchemeEdits
  // Per-scheme CSS edits layered over the scheme's own css (a built-in's CRT
  // layer, a custom scheme's text). An empty string deliberately removes it.
  cssOverrides: Record<string, string>
  // Per-scheme values for the optional theme variable schema (see varsSchema).
  // Missing keys fall back to the schema default when resolved.
  varsValues: Record<string, ThemeVarValues>
  // Whether a scheme's optional surface texture (Hextech's blueprint grid) is
  // drawn. Global preference, kept with the theme config.
  textureEnabled: boolean
  // The user's display order for schemes (ids, flat but only meaningful inside
  // each dark/light group). Ids missing from it keep their shipped order.
  order: string[]
}

export type BackgroundScope = 'app' | 'talk'
export type BackgroundKind = 'image' | 'texture'

export interface ThemeBackground {
  // Master switch: temporarily disable this scheme's background while keeping
  // its image/scope/opacity settings for later re-enabling.
  enabled: boolean
  // Storage URL for an uploaded background image (or an external image URL).
  image: string
  // Which background source is active for this scheme. Absent on older saved
  // configs: inferred at runtime (an uploaded image wins, otherwise a scheme
  // texture if textures are enabled).
  kind?: BackgroundKind
  // 'app' paints the whole viewport behind the UI; 'talk' paints only the
  // conversation area.
  scope: BackgroundScope
  // Opacity of the background image itself (0.05..1). Message blocks stay
  // opaque; lowering this fades the picture, not the text or surfaces.
  imageOpacity: number
  // Opacity of the sidebar's background fill (0.05..1), separate from the
  // background image opacity so the sidebar can let an app-wide image show
  // through on its own.
  sidebarOpacity: number
  // Opacity of the conversation content blocks (0.05..1): response cards,
  // thinking/tool cards and message bubbles let the background image show
  // through as this goes down. Text stays fully opaque.
  contentOpacity: number
  // Opacity of the message composer / input box background (0.05..1), so an
  // app-wide or talk-area image can show through the bottom input panel too.
  inputOpacity: number
  // Opacity of the full-screen reply reader's canvas (0.05..1): lower values
  // let the scheme's background image show behind the full-screen message.
  fullscreenOpacity: number
}

export const DEFAULT_THEME_BACKGROUND: ThemeBackground = {
  enabled: true,
  image: '',
  scope: 'app',
  imageOpacity: 0.85,
  sidebarOpacity: 1,
  contentOpacity: 1,
  inputOpacity: 1,
  fullscreenOpacity: 1,
}

const clampOpacity = (n: unknown, fallback = 0.85): number => {
  const v = typeof n === 'number' && Number.isFinite(n) ? n : fallback
  return Math.min(1, Math.max(0.05, v))
}

// Theme config and uploaded backgrounds are stored in the gateway's common
// WebUI storage; include the project id so projects do not share a theme.
function themeConfigStoragePath(project?: string): string {
  const scope = project !== undefined ? project : currentProjectScope()
  return scope ? `theme/${scope}/config.json` : 'theme/config.json'
}
function themeBackgroundsPrefix(project?: string): string {
  const scope = project !== undefined ? project : currentProjectScope()
  return scope ? `theme/${scope}/backgrounds/` : 'theme/backgrounds/'
}

function normalizeBackgroundImageUrl(url: string): string {
  const legacy = '/api/themes/background/'
  if (url.startsWith(legacy)) {
    const name = url.slice(legacy.length)
    if (name && !name.includes('/')) return webUIStorageURL(themeBackgroundsPrefix() + name)
  }
  return url
}

function normalizeBackground(bg: ThemeBackground): ThemeBackground {
  const next = { ...DEFAULT_THEME_BACKGROUND, ...bg }
  if (next.scope !== 'talk') next.scope = 'app'
  next.enabled = next.enabled !== false
  next.image = typeof next.image === 'string' ? normalizeBackgroundImageUrl(next.image) : ''
  next.imageOpacity = clampOpacity(next.imageOpacity, DEFAULT_THEME_BACKGROUND.imageOpacity)
  next.sidebarOpacity = clampOpacity(next.sidebarOpacity, DEFAULT_THEME_BACKGROUND.sidebarOpacity)
  next.contentOpacity = clampOpacity(next.contentOpacity, DEFAULT_THEME_BACKGROUND.contentOpacity)
  next.inputOpacity = clampOpacity(next.inputOpacity, DEFAULT_THEME_BACKGROUND.inputOpacity)
  next.fullscreenOpacity = clampOpacity(next.fullscreenOpacity, DEFAULT_THEME_BACKGROUND.fullscreenOpacity)
  return next
}

// Upload one background image into the generic WebUI storage (theme/backgrounds/);
// returns the storage URL to store in the background config.
const THEME_BG_EXTS = new Set(['.png', '.jpg', '.jpeg', '.webp', '.gif', '.avif', '.svg'])
const MIME_TO_EXT: Record<string, string> = {
  'image/png': '.png', 'image/jpeg': '.jpg', 'image/webp': '.webp',
  'image/gif': '.gif', 'image/avif': '.avif', 'image/svg+xml': '.svg',
}

export async function uploadThemeBackground(file: File): Promise<string> {
  const dot = file.name.lastIndexOf('.')
  let ext = dot >= 0 ? file.name.slice(dot).toLowerCase() : ''
  if (ext === '.jpe') ext = '.jpg'
  if (!THEME_BG_EXTS.has(ext)) ext = MIME_TO_EXT[file.type.toLowerCase()] || ''
  if (!THEME_BG_EXTS.has(ext)) throw new Error('unsupported image type')
  const bytes = new Uint8Array(8)
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes)
  else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  const name = 'bg-' + [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('') + ext
  const path = themeBackgroundsPrefix() + name
  await writeWebUIStorageBlob(path, file)
  return webUIStorageURL(path)
}

export function parseColorRgb(color: string): [number, number, number] | null {
  const s = (color || '').trim()
  if (s.startsWith('#')) {
    let hex = s.slice(1)
    if (hex.length === 3) hex = hex.split('').map((ch) => ch + ch).join('')
    if (hex.length !== 6 || !/^[0-9a-fA-F]{6}$/.test(hex)) return null
    return [parseInt(hex.slice(0, 2), 16), parseInt(hex.slice(2, 4), 16), parseInt(hex.slice(4, 6), 16)]
  }
  const m = s.match(/^rgba?\(([^)]+)\)$/i)
  if (!m) return null
  const parts = m[1].split(',').map((v) => parseFloat(v.trim()))
  if (parts.length < 3 || parts.slice(0, 3).some((n) => !Number.isFinite(n))) return null
  return [Math.max(0, Math.min(255, Math.round(parts[0]))), Math.max(0, Math.min(255, Math.round(parts[1]))), Math.max(0, Math.min(255, Math.round(parts[2])))]
}

export function colorToHex(color: string): string {
  const rgb = parseColorRgb(color)
  if (!rgb) return '#000000'
  return '#' + rgb.map((n) => n.toString(16).padStart(2, '0')).join('')
}

// withAccentDerived keeps the translucent accent surfaces in step with a
// custom accent edit, so changing the accent color updates borders/background
// highlights everywhere rather than leaving them on the previous hue.
// withAlphaColor returns one color at the given alpha; used for the sidebar's
// independent background transparency. Message/card surfaces stay opaque.
export function withAlphaColor(color: string, opacity: number): string {
  const a = clampOpacity(opacity, 1)
  if (a >= 0.999) return color
  const rgb = parseColorRgb(color)
  if (!rgb) return color
  return `rgba(${rgb[0]},${rgb[1]},${rgb[2]},${a})`
}

export function withAccentDerived(colors: Palette, dark: boolean): Palette {
  const rgb = parseColorRgb(colors.accent)
  if (!rgb) return colors
  const [r, g, b] = rgb
  const sidebarAccent = typeof colors.sidebarAccent === 'string' && colors.sidebarAccent.trim()
    ? colors.sidebarAccent
    : colors.accent
  return {
    ...colors,
    sidebarAccent,
    accentDim: `rgba(${r},${g},${b},0.6)`,
    accentBg: `rgba(${r},${g},${b},${dark ? '0.15' : '0.10'})`,
    accentBorder: `rgba(${r},${g},${b},${dark ? '0.25' : '0.20'})`,
  }
}

function mergeStoredPalette(raw: unknown, dark: boolean): Palette {
  const base = dark ? darkPalette : lightPalette
  if (!raw || typeof raw !== 'object') return base
  const src = raw as Record<string, unknown>
  const out: any = { ...base }
  for (const key of Object.keys(base)) {
    const defaultValue = (base as any)[key]
    const value = src[key]
    if (typeof defaultValue === 'string') {
      if (typeof value === 'string' && value.trim()) out[key] = value
    } else if (defaultValue && typeof defaultValue === 'object' && value && typeof value === 'object') {
      const merged = { ...defaultValue }
      for (const sub of Object.keys(defaultValue)) {
        const subValue = (value as any)[sub]
        if (typeof subValue === 'string') merged[sub] = subValue
      }
      out[key] = merged
    }
  }
  // Older saved palettes predate the separate sidebar accent: keep their
  // sidebar on the same colour as their content accent instead of the base blue.
  if (typeof src.sidebarAccent !== 'string' || !src.sidebarAccent.trim()) out.sidebarAccent = out.accent
  return withAccentDerived(out as Palette, dark)
}

const defaultStoredSchemes = (): StoredSchemes => ({
  selectedDark: DEFAULT_DARK_SCHEME_ID,
  selectedLight: DEFAULT_LIGHT_SCHEME_ID,
  custom: [],
  hidden: [],
  overrides: {},
  cssOverrides: {},
  varsValues: {},
  textureEnabled: true,
  order: [],
})

// orderSchemes puts the ids named in `order` first, in that order, and keeps
// everything else in its shipped order after them. Unknown ids in the saved
// order are ignored, so a removed custom scheme cannot leave a hole.
function orderSchemes<T extends { id: string }>(items: T[], order: string[]): T[] {
  if (order.length === 0) return items
  const byId = new Map(items.map((it) => [it.id, it]))
  const out: T[] = []
  const seen = new Set<string>()
  for (const id of order) {
    const it = byId.get(id)
    if (!it || seen.has(id)) continue
    seen.add(id)
    out.push(it)
  }
  for (const it of items) if (!seen.has(it.id)) out.push(it)
  return out
}

// parseThemeConfig reads the JSON stored at theme/config.json through the
// generic WebUI storage API (snake_case; older copies may use camelCase) into
// the runtime state. Unknown or malformed pieces fall back to defaults.
function parseBackground(raw: any): ThemeBackground {
  const src = raw && typeof raw === 'object' ? raw : {}
  const kind: BackgroundKind | undefined = src.kind === 'texture' ? 'texture' : src.kind === 'image' ? 'image' : undefined
  return {
    enabled: src.enabled !== false,
    image: typeof src.image === 'string' ? normalizeBackgroundImageUrl(src.image) : '',
    ...(kind ? { kind } : null),
    scope: src.scope === 'talk' ? 'talk' : 'app',
    // Legacy content_opacity is read as image opacity for old saved configs.
    imageOpacity: clampOpacity(src.image_opacity ?? src.imageOpacity ?? src.content_opacity ?? src.contentOpacity, DEFAULT_THEME_BACKGROUND.imageOpacity),
    sidebarOpacity: clampOpacity(src.sidebar_opacity ?? src.sidebarOpacity, DEFAULT_THEME_BACKGROUND.sidebarOpacity),
    contentOpacity: clampOpacity(src.content_opacity ?? src.contentOpacity, DEFAULT_THEME_BACKGROUND.contentOpacity),
    inputOpacity: clampOpacity(src.input_opacity ?? src.inputOpacity, DEFAULT_THEME_BACKGROUND.inputOpacity),
    fullscreenOpacity: clampOpacity(src.fullscreen_opacity ?? src.fullscreenOpacity, DEFAULT_THEME_BACKGROUND.fullscreenOpacity),
  }
}

// pickSchemeDiff compares the edited palette with the original and keeps only
// fields whose colour actually changed (formats like rgb() and #rrggbb are
// normalised before comparing). No real changes means no override at all.
function pickSchemeDiff(base: Palette, next: Palette): SchemeEdit | null {
  const out: SchemeEdit = {}
  for (const key of SCHEME_EDIT_KEYS) {
    const from = (base as any)[key]
    const to = (next as any)[key]
    if (typeof to !== 'string' || !to.trim()) continue
    if (colorToHex(from) !== colorToHex(to)) out[key] = to
  }
  return Object.keys(out).length ? out : null
}

function parseSchemeEdit(raw: unknown): SchemeEdit | null {
  if (!raw || typeof raw !== 'object') return null
  const out: SchemeEdit = {}
  for (const key of SCHEME_EDIT_KEYS) {
    const value = (raw as any)[key]
    if (typeof value === 'string' && value.trim()) out[key] = value.trim()
  }
  return Object.keys(out).length ? out : null
}

function applySchemeEdit(colors: Palette, edit: SchemeEdit, dark: boolean): Palette {
  const merged: any = { ...colors }
  for (const key of SCHEME_EDIT_KEYS) {
    const value = edit[key]
    if (typeof value === 'string' && value.trim()) merged[key] = value
  }
  // Old overrides only stored `accent`; on the themes whose pair matched, let
  // them drive the sidebar highlight too. Monokai's two accents are distinct,
  // so its sidebar keeps its own colour when only `accent` was edited.
  if (edit.accent && !edit.sidebarAccent && colors.sidebarAccent === colors.accent) merged.sidebarAccent = edit.accent
  return withAccentDerived(merged as Palette, dark)
}

function parseThemeConfig(parsed: any): { mode?: ThemeMode; schemes: StoredSchemes; backgrounds: Record<string, ThemeBackground> } {
  const custom: ColorScheme[] = []
  const rawCustom = parsed?.custom ?? parsed?.schemes?.custom
  if (Array.isArray(rawCustom)) {
    for (const raw of rawCustom) {
      if (!raw || typeof raw !== 'object' || typeof raw.id !== 'string' || typeof raw.dark !== 'boolean') continue
      if (BUILTIN_SCHEMES.some((s) => s.id === raw.id)) continue
      const name = typeof raw.name === 'string' && raw.name.trim() ? raw.name.trim() : 'Custom'
      custom.push({
        id: raw.id,
        name,
        dark: raw.dark,
        colors: mergeStoredPalette(raw.colors, raw.dark),
        custom: true,
        ...(typeof raw.css === 'string' && raw.css.trim() ? { css: raw.css } : null),
      })
    }
  }
  const all = [...BUILTIN_SCHEMES, ...custom]
  const knownIds = new Set(all.map((s) => s.id))
  const rawHidden = parsed?.hidden_schemes ?? parsed?.hiddenSchemes
  const hidden = Array.isArray(rawHidden)
    ? Array.from(new Set(rawHidden.filter((id: unknown): id is string => typeof id === 'string' && knownIds.has(id))))
    : []
  const cssOverrides: Record<string, string> = {}
  const rawCss = parsed?.scheme_css ?? parsed?.schemeCss
  if (rawCss && typeof rawCss === 'object' && !Array.isArray(rawCss)) {
    for (const [id, value] of Object.entries(rawCss)) {
      if (!knownIds.has(id) || typeof value !== 'string') continue
      cssOverrides[id] = value
    }
  }
  const varsValues: Record<string, ThemeVarValues> = {}
  const rawVars = parsed?.scheme_vars ?? parsed?.schemeVars
  if (rawVars && typeof rawVars === 'object' && !Array.isArray(rawVars)) {
    for (const [id, rawValue] of Object.entries(rawVars)) {
      const scheme = all.find((sc) => sc.id === id)
      if (!scheme?.varsSchema) continue
      const parsedVars = parseStoredThemeVars(scheme.varsSchema, rawValue)
      if (Object.keys(parsedVars).length) varsValues[id] = parsedVars
    }
  }
  const overrides: SchemeEdits = {}
  const rawOverrides = parsed?.scheme_overrides ?? parsed?.schemeOverrides
  if (rawOverrides && typeof rawOverrides === 'object' && !Array.isArray(rawOverrides)) {
    for (const [id, rawEdit] of Object.entries(rawOverrides)) {
      if (!knownIds.has(id)) continue
      const edit = parseSchemeEdit(rawEdit)
      if (edit) overrides[id] = edit
    }
  }
  const selDark = parsed?.selected_dark ?? parsed?.selectedDark
  const selLight = parsed?.selected_light ?? parsed?.selectedLight
  const selectedDark = typeof selDark === 'string' && all.some((s) => s.id === selDark && s.dark)
    ? selDark : DEFAULT_DARK_SCHEME_ID
  const selectedLight = typeof selLight === 'string' && all.some((s) => s.id === selLight && !s.dark)
    ? selLight : DEFAULT_LIGHT_SCHEME_ID
  const rawMode = parsed?.mode
  const mode = rawMode === 'auto' || rawMode === 'dark' || rawMode === 'light' ? rawMode as ThemeMode : undefined
  // Per-scheme background config: each color scheme carries its own image,
  // scope, opacity and on/off switch. Older builds stored one global
  // `background`; adopt that for the two selected schemes so the current look
  // survives the upgrade.
  const backgrounds: Record<string, ThemeBackground> = {}
  const rawBackgrounds = parsed?.scheme_backgrounds ?? parsed?.schemeBackgrounds
  if (rawBackgrounds && typeof rawBackgrounds === 'object' && !Array.isArray(rawBackgrounds)) {
    for (const [id, value] of Object.entries(rawBackgrounds)) {
      if (!knownIds.has(id) || !value || typeof value !== 'object') continue
      backgrounds[id] = parseBackground(value)
    }
  }
  if (Object.keys(backgrounds).length === 0 && parsed?.background && typeof parsed.background === 'object') {
    const legacy = parseBackground(parsed.background)
    if (legacy.image) {
      backgrounds[selectedDark] = legacy
      backgrounds[selectedLight] = legacy
    }
  }
  const rawOrder = parsed?.scheme_order ?? parsed?.schemeOrder
  const order = Array.isArray(rawOrder)
    ? rawOrder.filter((id: unknown): id is string => typeof id === 'string' && knownIds.has(id))
    : []
  const textureEnabled = parsed?.texture_enabled !== false && parsed?.textureEnabled !== false
  return { mode, schemes: { selectedDark, selectedLight, custom, hidden, overrides, cssOverrides, varsValues, textureEnabled, order }, backgrounds }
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

// What the user asked for: follow the OS ('auto'), or pin one of the two
// palettes. 'auto' is the absence of a choice, not a third palette.
export type ThemeMode = 'auto' | 'dark' | 'light'

interface ThemeCtx {
  // The palette actually in force (auto resolved against the OS; a hover
  // preview overrides it until the pointer leaves or a scheme is confirmed).
  dark: boolean
  mode: ThemeMode
  setMode: (m: ThemeMode) => void
  colors: Palette
  // All available color schemes (built-ins + saved customs).
  schemes: ColorScheme[]
  // Scheme ids unchecked in the theme manager and therefore hidden from the
  // footer's first-level scheme picker. They stay available in the manager.
  hiddenSchemes: string[]
  setSchemeHidden: (id: string, hidden: boolean) => void
  // Scheme ids with saved edits layered over their original palette.
  editedSchemes: string[]
  // Save/reset palette edits for an existing scheme (built-in or custom).
  saveSchemeEdit: (id: string, colors: Palette) => void
  resetSchemeEdit: (id: string) => void
  // Save the scheme's extra CSS (see ColorScheme.css). An empty string removes
  // it; saving the scheme's own css again clears the override.
  saveSchemeCss: (id: string, css: string) => void
  // Resolved values of the active scheme's variable schema (defaults included).
  themeVars: ThemeVarValues
  // Update one variable of the active scheme (validated against its schema).
  setThemeVar: (key: string, value: ThemeVarValue) => void
  // Whether a scheme's optional surface texture (e.g. Hextech) is shown.
  textureEnabled: boolean
  setTextureEnabled: (on: boolean) => void
  // Move a scheme next to another one inside its dark/light group (the order
  // the picker and the manager list it in). before places it above targetId.
  moveSchemeTo: (id: string, targetId: string, before: boolean) => void
  // Replace the whole displayed scheme order (ids missing from it keep their
  // shipped order after the named ones).
  setSchemeOrder: (order: string[]) => void
  // The confirmed scheme per group, so dark and light each keep one active.
  selectedByGroup: { dark: string; light: string }
  activeScheme: ColorScheme
  // Hover/drag preview: applied globally while non-null, without persisting.
  previewScheme: ColorScheme | null
  setPreviewScheme: (scheme: ColorScheme | null) => void
  // Confirm a built-in/custom scheme: selects it for its group and pins the
  // current theme to that group's mode.
  confirmScheme: (id: string) => void
  // Save a custom scheme and immediately select/apply it. Returns the scheme.
  saveCustomScheme: (input: { name?: string; dark: boolean; colors: Palette; css?: string }) => ColorScheme
  // Background configuration of the active color scheme (each scheme carries
  // its own image/texture choice, image, scope, opacity and enabled switch).
  background: ThemeBackground
  backgroundKind: BackgroundKind
  setBackground: (patch: Partial<ThemeBackground>) => void
  uploadBackground: (file: File) => Promise<string>
  // Content-block surfaces after the per-scheme content opacity is applied
  // (same as colors.bg / colors.inputBg when no image is showing).
  contentBg: string
  contentInputBg: string
  // Background for the composer / input panel, with the background image's
  // input transparency applied.
  inputBg: string
}

// Optional nested override: App wraps the content area (or the whole shell for
// app-wide backgrounds) so surface colors can be translucent there while the
// sidebar / rest keeps its opaque palette.
const PaletteOverrideContext = createContext<Palette | null>(null)

export function ThemePaletteProvider({ colors, children }: { colors: Palette; children: ReactNode }) {
  return <PaletteOverrideContext.Provider value={colors}>{children}</PaletteOverrideContext.Provider>
}

const fallbackScheme = BUILTIN_SCHEMES[0]
const ThemeContext = createContext<ThemeCtx>({
  dark: true, mode: 'auto', setMode: () => {}, colors: darkPalette,
  schemes: BUILTIN_SCHEMES,
  hiddenSchemes: [],
  setSchemeHidden: () => {},
  editedSchemes: [],
  saveSchemeEdit: () => {},
  resetSchemeEdit: () => {},
  saveSchemeCss: () => {},
  themeVars: {},
  setThemeVar: () => {},
  textureEnabled: true,
  setTextureEnabled: () => {},
  moveSchemeTo: () => {},
  setSchemeOrder: () => {},
  selectedByGroup: { dark: DEFAULT_DARK_SCHEME_ID, light: DEFAULT_LIGHT_SCHEME_ID },
  activeScheme: fallbackScheme,
  previewScheme: null,
  setPreviewScheme: () => {},
  confirmScheme: () => {},
  saveCustomScheme: () => fallbackScheme,
  background: DEFAULT_THEME_BACKGROUND,
  backgroundKind: 'image',
  setBackground: () => {},
  uploadBackground: async () => '',
  contentBg: darkPalette.bg,
  contentInputBg: darkPalette.inputBg,
  inputBg: darkPalette.inputBg,
})

function systemIsDark(): boolean {
  return !!globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const projectScope = useProjectScope()
  const [mode, setModeState] = useState<ThemeMode>('auto')
  const [schemeState, setSchemeState] = useState<StoredSchemes>(defaultStoredSchemes)
  // One background configuration per color scheme, so each theme carries its
  // own image and on/off switch.
  const [backgrounds, setBackgrounds] = useState<Record<string, ThemeBackground>>({})
  const [previewScheme, setPreviewSchemeState] = useState<ColorScheme | null>(null)
  const [configLoaded, setConfigLoaded] = useState(false)
  const [loadedThemeScope, setLoadedThemeScope] = useState<string | null>(null)
  // The last payload known to be on disk. The persist effect only writes a
  // CHANGE, so a tab that merely loaded the config can never overwrite another
  // tab's or the user's saved theme with what it happens to hold.
  const savedThemeRef = useRef<string | null>(null)
  const firstSaveRef = useRef(true)
  // The OS preference is tracked separately from the choice: in 'auto' the
  // palette follows this, and the two pinned modes simply ignore it.
  const [osDark, setOsDark] = useState(systemIsDark)

  // Theme configuration is stored through the gateway's generic WebUI storage
  // at theme/<project>/config.json (theme/config.json on the control surface).
  //
  // A failed read is retried, never treated as "no theme": falling back to the
  // defaults and then persisting them is what made a remembered theme revert
  // when the page loaded while the gateway was restarting.
  useEffect(() => {
    let cancelled = false
    let timer = 0
    const storagePath = themeConfigStoragePath(projectScope)
    // Reload everything for the target project; never keep showing (or later
    // persisting) the previous project's palette while its config is fetched.
    setConfigLoaded(false)
    setLoadedThemeScope(null)
    firstSaveRef.current = true
    savedThemeRef.current = null
    setModeState('auto')
    setSchemeState(defaultStoredSchemes())
    setBackgrounds({})
    const load = async () => {
      try {
        const text = await readWebUIStorage(storagePath)
        if (cancelled) return
        let raw: any = {}
        if (text) {
          try { raw = JSON.parse(text) } catch { raw = {} }
        }
        const parsed = parseThemeConfig(raw && typeof raw === 'object' ? raw : {})
        if (parsed.mode) setModeState(parsed.mode)
        setSchemeState(parsed.schemes)
        setBackgrounds(parsed.backgrounds)
        setLoadedThemeScope(projectScope)
        setConfigLoaded(true)
      } catch {
        if (!cancelled) timer = window.setTimeout(load, 1500)
      }
    }
    load()
    return () => { cancelled = true; window.clearTimeout(timer) }
  }, [projectScope])

  useEffect(() => {
    if (!globalThis.matchMedia) return
    const mq = globalThis.matchMedia('(prefers-color-scheme: dark)')
    const onChange = (e: MediaQueryListEvent) => setOsDark(e.matches)
    setOsDark(mq.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  // The mode lives only in the theme config (theme/<project>/config.json),
  // like every other theme setting; 'auto' included so a later OS switch is
  // followed without the app having to guess whether the user opted in.
  const setMode = useCallback((next: ThemeMode) => {
    setModeState(next)
  }, [])

  // Persist the whole theme configuration (mode, selected schemes, custom
  // palettes, background settings) through generic WebUI storage. Debounced so
  // dragging the opacity slider or typing a hex value does not flood the API.
  //
  // Only a change is written: the first run after loading adopts the loaded
  // payload as the on-disk one, and a failed PUT leaves the last known payload
  // in place so the next change retries instead of silently claiming success.
  useEffect(() => {
    if (!configLoaded || loadedThemeScope !== projectScope) return
    const payload = JSON.stringify({
      schema_version: 1,
      mode,
      selected_dark: schemeState.selectedDark,
      selected_light: schemeState.selectedLight,
      custom: schemeState.custom.map((s) => ({
        id: s.id, name: s.name, dark: s.dark, colors: s.colors,
        ...(s.css ? { css: s.css } : null),
      })),
      hidden_schemes: schemeState.hidden,
      scheme_overrides: schemeState.overrides,
      scheme_css: schemeState.cssOverrides,
      scheme_vars: schemeState.varsValues,
      texture_enabled: schemeState.textureEnabled,
      scheme_order: schemeState.order,
      scheme_backgrounds: Object.fromEntries(
        Object.entries(backgrounds)
          .filter(([, bg]) => bg.image || !!bg.kind || bg.enabled === false || bg.scope !== 'app'
            || bg.imageOpacity !== DEFAULT_THEME_BACKGROUND.imageOpacity
            || bg.sidebarOpacity !== DEFAULT_THEME_BACKGROUND.sidebarOpacity
            || bg.contentOpacity !== DEFAULT_THEME_BACKGROUND.contentOpacity
            || bg.inputOpacity !== DEFAULT_THEME_BACKGROUND.inputOpacity
            || bg.fullscreenOpacity !== DEFAULT_THEME_BACKGROUND.fullscreenOpacity)
          .map(([id, bg]) => [id, {
            enabled: bg.enabled !== false,
            image: bg.image,
            ...(bg.kind ? { kind: bg.kind } : null),
            scope: bg.scope,
            image_opacity: bg.imageOpacity,
            sidebar_opacity: bg.sidebarOpacity,
            content_opacity: bg.contentOpacity,
            input_opacity: bg.inputOpacity,
            fullscreen_opacity: bg.fullscreenOpacity,
          }]),
      ),
    })
    if (firstSaveRef.current) {
      firstSaveRef.current = false
      savedThemeRef.current = payload
      return
    }
    if (payload === savedThemeRef.current) return
    const timer = window.setTimeout(() => {
      writeWebUIStorage(themeConfigStoragePath(projectScope), payload)
        .then(() => { savedThemeRef.current = payload })
        .catch(() => { /* storage unavailable: keep in-memory config */ })
    }, 200)
    return () => window.clearTimeout(timer)
  }, [configLoaded, loadedThemeScope, projectScope, mode, schemeState, backgrounds])

  const schemes = useMemo(() => {
    const all = orderSchemes([...BUILTIN_SCHEMES, ...schemeState.custom], schemeState.order)
    return all.map((sc) => {
      let out = sc
      const edit = schemeState.overrides[sc.id]
      if (edit) out = { ...out, colors: applySchemeEdit(out.colors, edit, sc.dark) }
      if (sc.id in schemeState.cssOverrides) {
        const css = schemeState.cssOverrides[sc.id]
        out = css ? { ...out, css } : { ...out, css: undefined }
      }
      return out
    })
  }, [schemeState.custom, schemeState.overrides, schemeState.cssOverrides, schemeState.order])
  const editedSchemes = useMemo(() => Object.keys(schemeState.overrides), [schemeState.overrides])
  const selectedByGroup = useMemo(
    () => ({ dark: schemeState.selectedDark, light: schemeState.selectedLight }),
    [schemeState.selectedDark, schemeState.selectedLight],
  )
  const selectedDarkScheme = schemes.find((sc) => sc.id === schemeState.selectedDark && sc.dark)
    ?? BUILTIN_SCHEMES.find((sc) => sc.id === DEFAULT_DARK_SCHEME_ID)!
  const selectedLightScheme = schemes.find((sc) => sc.id === schemeState.selectedLight && !sc.dark)
    ?? BUILTIN_SCHEMES.find((sc) => sc.id === DEFAULT_LIGHT_SCHEME_ID)!
  const modeDark = mode === 'auto' ? osDark : mode === 'dark'
  const selectedScheme = modeDark ? selectedDarkScheme : selectedLightScheme
  const activeScheme = previewScheme ?? selectedScheme
  // A preview can belong to either group: its own dark/light bit decides the
  // data-theme surface, so hovering a light scheme from a dark UI previews it
  // globally instead of only swapping colors inside the dark CSS layer.
  const dark = previewScheme ? previewScheme.dark : modeDark
  const colors = activeScheme.colors
  // The drawer's unsaved preview borrows the edited scheme's variable schema
  // and saved values, so editing colors keeps the active CRT settings alive.
  const varsOwner = previewScheme?.id === '__theme-drawer-preview__' ? selectedScheme : activeScheme
  const varsSchema = activeScheme.varsSchema ?? varsOwner.varsSchema
  const activeVars = resolveThemeVars(varsSchema, schemeState.varsValues[varsOwner.id])
  // Hover previews wear the hovered scheme's own background; an unsaved
  // palette-drawer preview (no stored id) keeps the selected scheme's
  // background so editing colors does not flash the image away.
  const background = backgrounds[activeScheme.id]
    ?? (previewScheme?.id === '__theme-drawer-preview__' ? backgrounds[selectedScheme.id] : undefined)
    ?? DEFAULT_THEME_BACKGROUND
  const schemeHasTexture = !!activeScheme.textureCss
  const backgroundKind: BackgroundKind = background.kind === 'texture'
    ? (schemeHasTexture ? 'texture' : 'image')
    : background.kind === 'image'
      ? 'image'
      : background.image
        ? 'image'
        : (schemeHasTexture && schemeState.textureEnabled ? 'texture' : 'image')
  // Surface transparency follows the background settings even when no image
  // is set: the scheme's colour + optional texture still sit behind the app
  // surfaces and should show through message blocks, the composer and the
  // sidebar/fullscreen layers at the configured opacity.
  const backgroundOn = background.enabled !== false
  const contentBg = backgroundOn ? withAlphaColor(colors.bg, background.contentOpacity) : colors.bg
  const contentInputBg = backgroundOn ? withAlphaColor(colors.inputBg, background.contentOpacity) : colors.inputBg
  const inputBg = backgroundOn ? withAlphaColor(colors.inputBg, background.inputOpacity) : colors.inputBg


  const setPreviewScheme = useCallback((scheme: ColorScheme | null) => {
    setPreviewSchemeState(scheme)
  }, [])

  const setSchemeHidden = useCallback((id: string, hidden: boolean) => {
    setSchemeState((prev) => {
      const has = prev.hidden.includes(id)
      if (hidden === has) return prev
      return {
        ...prev,
        hidden: hidden ? [...prev.hidden, id] : prev.hidden.filter((x) => x !== id),
      }
    })
  }, [])

  const saveSchemeEdit = useCallback((id: string, colors: Palette) => {
    setSchemeState((prev) => {
      const base = BUILTIN_SCHEMES.find((s) => s.id === id) ?? prev.custom.find((s) => s.id === id)
      if (!base) return prev
      const diff = pickSchemeDiff(base.colors, colors)
      const overrides = { ...prev.overrides }
      if (diff) overrides[id] = diff
      else delete overrides[id]
      return { ...prev, overrides }
    })
  }, [])

  const resetSchemeEdit = useCallback((id: string) => {
    setSchemeState((prev) => {
      if (!(id in prev.overrides)) return prev
      const overrides = { ...prev.overrides }
      delete overrides[id]
      return { ...prev, overrides }
    })
  }, [])

  const saveSchemeCss = useCallback((id: string, css: string) => {
    setSchemeState((prev) => {
      const base = BUILTIN_SCHEMES.find((s) => s.id === id) ?? prev.custom.find((s) => s.id === id)
      const next = { ...prev.cssOverrides }
      if ((base?.css ?? '') === css) delete next[id]
      else next[id] = css
      return { ...prev, cssOverrides: next }
    })
  }, [])

  const setThemeVar = useCallback((key: string, value: ThemeVarValue) => {
    const def = varsSchema?.find((d) => d.key === key)
    if (!def) return
    const normalized = normalizeThemeVar(def, value)
    if (normalized === undefined) return
    const targetId = varsOwner.id
    setSchemeState((prev) => {
      const prevValues = prev.varsValues[targetId] ?? {}
      if (prevValues[key] === normalized) return prev
      return {
        ...prev,
        varsValues: {
          ...prev.varsValues,
          [targetId]: { ...prevValues, [key]: normalized },
        },
      }
    })
  }, [varsOwner, varsSchema])

  const setTextureEnabled = useCallback((on: boolean) => {
    setSchemeState((prev) => (prev.textureEnabled === on ? prev : { ...prev, textureEnabled: on }))
  }, [])

  const moveSchemeTo = useCallback((id: string, targetId: string, before: boolean) => {
    setSchemeState((prev) => {
      const all = [...BUILTIN_SCHEMES, ...prev.custom]
      const scheme = all.find((s) => s.id === id)
      if (!scheme || id === targetId) return prev
      const ordered = orderSchemes(all, prev.order)
      const group = ordered.filter((s) => s.dark === scheme.dark)
      if (!group.some((s) => s.id === targetId)) return prev
      const rest = group.filter((s) => s.id !== id)
      const ti = rest.findIndex((s) => s.id === targetId)
      rest.splice(before ? ti : ti + 1, 0, scheme)
      // Replace only this group's slots, so the other group's order is kept.
      const next: string[] = []
      let k = 0
      for (const s of ordered) next.push(s.dark === scheme.dark ? rest[k++].id : s.id)
      if (next.every((x, i) => x === ordered[i].id)) return prev
      return { ...prev, order: next }
    })
  }, [])

  const setSchemeOrder = useCallback((order: string[]) => {
    setSchemeState((prev) => {
      const ids = order.filter((id, i) => typeof id === 'string' && order.indexOf(id) === i)
      if (ids.length > 0 && ids.every((id, i) => prev.order[i] === id) && prev.order.length === ids.length) return prev
      return { ...prev, order: ids }
    })
  }, [])

  const confirmScheme = useCallback((id: string) => {
    const scheme = schemes.find((sc) => sc.id === id)
    if (!scheme) return
    setPreviewSchemeState(null)
    setSchemeState((prev) => (
      scheme.dark
        ? { ...prev, selectedDark: id }
        : { ...prev, selectedLight: id }
    ))
    setMode(scheme.dark ? 'dark' : 'light')
  }, [schemes, setMode])

  const saveCustomScheme = useCallback((input: { name?: string; dark: boolean; colors: Palette; css?: string }): ColorScheme => {
    const base = input.dark ? darkPalette : lightPalette
    const colors = withAccentDerived({ ...base, ...input.colors }, input.dark)
    const scheme: ColorScheme = {
      id: 'custom-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6),
      name: (input.name || '').trim() || 'Custom',
      dark: input.dark,
      colors,
      custom: true,
      ...(input.css && input.css.trim() ? { css: input.css } : null),
    }
    setPreviewSchemeState(null)
    setSchemeState((prev) => ({
      ...prev,
      custom: [...prev.custom, scheme],
      ...(input.dark ? { selectedDark: scheme.id } : { selectedLight: scheme.id }),
    }))
    setMode(input.dark ? 'dark' : 'light')
    return scheme
  }, [setMode])

  const setBackground = useCallback((patch: Partial<ThemeBackground>) => {
    const id = activeScheme.id
    setBackgrounds((prevMap) => {
      const prev = prevMap[id] ?? DEFAULT_THEME_BACKGROUND
      const next = { ...prev, ...patch }
      if (next.scope !== 'talk') next.scope = 'app'
      next.enabled = next.enabled !== false
      next.imageOpacity = clampOpacity(next.imageOpacity, prev.imageOpacity)
      next.sidebarOpacity = clampOpacity(next.sidebarOpacity, prev.sidebarOpacity)
      next.contentOpacity = clampOpacity(next.contentOpacity, prev.contentOpacity)
      next.inputOpacity = clampOpacity(next.inputOpacity, prev.inputOpacity)
      next.fullscreenOpacity = clampOpacity(next.fullscreenOpacity, prev.fullscreenOpacity)
      return { ...prevMap, [id]: next }
    })
  }, [activeScheme.id])

  const uploadBackground = useCallback(async (file: File): Promise<string> => {
    const id = activeScheme.id
    const url = await uploadThemeBackground(file)
    setBackgrounds((prevMap) => ({
      ...prevMap,
      [id]: { ...(prevMap[id] ?? DEFAULT_THEME_BACKGROUND), image: url },
    }))
    return url
  }, [activeScheme.id])

  // The texture layer belongs to the background of every full-app surface,
  // including the fullscreen reader (which portals to document.body, outside
  // .app-shell). Re-scope the texture selector so both hosts paint the same
  // frozen wilds behind their content.
  const textureCss = backgroundKind === 'texture' && background.enabled !== false && schemeState.textureEnabled && activeScheme.textureCss
    ? activeScheme.textureCss.replace(/\.app-shell::before/g, '.app-shell::before, [data-fullscreen-reader]::before')
    : ''
  // When there is no background image, the image-opacity slider still fades
  // the scheme texture layer (and when an image is present it fades both).
  useEffect(() => {
    document.documentElement.style.setProperty('--niq-bg-layer-opacity', String(Math.min(1, Math.max(0.05, background.imageOpacity))))
  }, [background.imageOpacity])

  const activeCss = [
    themeVarCss(varsSchema, activeVars),
    activeScheme.css,
    textureCss,
  ].filter(Boolean).join('\n')

  return (
    <ThemeContext.Provider value={{
      dark, mode, setMode, colors,
      schemes, hiddenSchemes: schemeState.hidden, setSchemeHidden,
      editedSchemes, saveSchemeEdit, resetSchemeEdit, saveSchemeCss, moveSchemeTo, setSchemeOrder,
      themeVars: activeVars, setThemeVar,
      textureEnabled: schemeState.textureEnabled, setTextureEnabled,
      selectedByGroup, activeScheme, previewScheme,
      setPreviewScheme, confirmScheme, saveCustomScheme,
      background, backgroundKind, setBackground, uploadBackground, contentBg, contentInputBg, inputBg,
    }}>
      {/* A scheme's own extra CSS and switchable texture, only while it is in
          force (a hover preview swaps it too). One style element, keyed by
          content so React replaces rather than appends. */}
      {activeCss ? <style data-scheme-css="" dangerouslySetInnerHTML={{ __html: activeCss }} /> : null}
      {children}
    </ThemeContext.Provider>
  )
}

export function useTheme(): ThemeCtx {
  const base = useContext(ThemeContext)
  const override = useContext(PaletteOverrideContext)
  return override ? { ...base, colors: override } : base
}
