import { createContext, useContext, useState, useCallback, useEffect, useMemo, type ReactNode } from 'react'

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
  // Transient preview background (used while creating a custom scheme in the
  // drawer); persisted schemes keep their background in schemeBackgrounds.
  background?: ThemeBackground
}

type SurfaceTint = Pick<Palette,
  'bg' | 'bgLight' | 'bgLighter' | 'bgChip' | 'inputBg' | 'panelBg' | 'trackBg' |
  'selectedBg' | 'overlayBg' | 'border' | 'borderLight' | 'eventRowBorder' | 'detailBg' | 'detailBorder'>

type SchemeVariant = {
  key: 'blue' | 'solarized' | 'desert' | 'github'
  darkAccent: [number, number, number]
  lightAccent: [number, number, number]
  darkSurface: SurfaceTint
  lightSurface: SurfaceTint
  darkExtra?: Partial<Pick<Palette, 'text' | 'textMuted' | 'replyText' | 'textDim' | 'textDimmed' | 'onAccent' | 'toolRequested' | 'toolCompleted' | 'toolFailed' | 'warn' | 'detailLabel' | 'detailValue'>>
  lightExtra?: Partial<Pick<Palette, 'text' | 'textMuted' | 'replyText' | 'textDim' | 'textDimmed' | 'onAccent' | 'toolRequested' | 'toolCompleted' | 'toolFailed' | 'warn' | 'detailLabel' | 'detailValue'>>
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
const SCHEME_VARIANTS: SchemeVariant[] = [
  {
    key: 'blue',
    darkAccent: [60, 120, 180],
    lightAccent: [60, 120, 180],
    darkSurface: DARK_BASE_SURFACE,
    lightSurface: LIGHT_BASE_SURFACE,
  },
  {
    // Solarized Dark / Light — Ethan Schoonover's classic base03..base3 ramp.
    key: 'solarized',
    darkAccent: [38, 139, 210],
    lightAccent: [38, 139, 210],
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
    // Desert — warm sand/ochre surfaces with the classic orange accent.
    key: 'desert',
    darkAccent: [230, 147, 60],
    lightAccent: [168, 98, 28],
    darkSurface: {
      bg: '#2d2a24', bgLight: '#423d33', bgLighter: '#4c463a', bgChip: '#3d382e',
      inputBg: '#38342b', panelBg: '#38342b', trackBg: '#302c25', selectedBg: '#2d2a24', overlayBg: '#38342b',
      border: '#5c5444', borderLight: '#4a4438', eventRowBorder: '#423d33', detailBg: '#38342b', detailBorder: '#4a4438',
    },
    lightSurface: {
      bg: '#f5ecd8', bgLight: '#e2d3b6', bgLighter: '#d8c8a8', bgChip: '#eadfc8',
      inputBg: '#e9dcc3', panelBg: '#e9dcc3', trackBg: '#f0e6d0', selectedBg: '#fbf4e5', overlayBg: '#efe3cc',
      border: '#c9b28b', borderLight: '#d9c7a6', eventRowBorder: '#e2d3b6', detailBg: '#e9dcc3', detailBorder: '#d9c7a6',
    },
    darkExtra: {
      text: '#f2e8d5', textMuted: '#e0d2b8', replyText: '#ddd0b6', textDim: '#b9a98c', textDimmed: '#93856d',
      onAccent: '#1e1a14', toolRequested: '#e0b050', toolCompleted: '#9bb35a', toolFailed: '#c45a4a', warn: '#d6a64f',
      detailLabel: '#b9a98c', detailValue: '#e0d2b8',
    },
    lightExtra: {
      text: '#3a2f20', textMuted: '#4a3c29', replyText: '#403423', textDim: '#7d6a4e', textDimmed: '#9c8868',
      onAccent: '#fbf5e8', toolRequested: '#9a6b1f', toolCompleted: '#5f7a34', toolFailed: '#b0422e', warn: '#9a6b1f',
      detailLabel: '#7d6a4e', detailValue: '#4a3c29',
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
]

function accentPalette(base: Palette, rgb: [number, number, number], dark: boolean): Palette {
  const [r, g, b] = rgb
  const accent = `rgb(${r},${g},${b})`
  return {
    ...base,
    accent,
    accentDim: `rgba(${r},${g},${b},0.6)`,
    accentBg: `rgba(${r},${g},${b},${dark ? '0.15' : '0.10'})`,
    accentBorder: `rgba(${r},${g},${b},${dark ? '0.25' : '0.20'})`,
  }
}

function builtinScheme(variant: SchemeVariant, dark: boolean): ColorScheme {
  const base = dark ? darkPalette : lightPalette
  const surface = dark ? variant.darkSurface : variant.lightSurface
  const extra = dark ? variant.darkExtra : variant.lightExtra
  const rgb = dark ? variant.darkAccent : variant.lightAccent
  return {
    id: `${dark ? 'dark' : 'light'}-${variant.key}`,
    name: 'theme.scheme.' + variant.key,
    labelKey: 'theme.scheme.' + variant.key,
    dark,
    colors: accentPalette({ ...base, ...surface, ...extra }, rgb, dark),
  }
}

export const BUILTIN_SCHEMES: ColorScheme[] = [
  ...SCHEME_VARIANTS.map((v) => builtinScheme(v, true)),
  ...SCHEME_VARIANTS.map((v) => builtinScheme(v, false)),
]

export const DEFAULT_DARK_SCHEME_ID = 'dark-blue'
export const DEFAULT_LIGHT_SCHEME_ID = 'light-blue'

interface StoredSchemes {
  selectedDark: string
  selectedLight: string
  custom: ColorScheme[]
}

export type BackgroundScope = 'app' | 'talk'

export interface ThemeBackground {
  // Master switch: temporarily disable this scheme's background while keeping
  // its image/scope/opacity settings for later re-enabling.
  enabled: boolean
  // URL returned by POST /api/themes/background (or an external image URL).
  image: string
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
}

export const DEFAULT_THEME_BACKGROUND: ThemeBackground = {
  enabled: true,
  image: '',
  scope: 'app',
  imageOpacity: 0.85,
  sidebarOpacity: 1,
}

const clampOpacity = (n: unknown, fallback = 0.85): number => {
  const v = typeof n === 'number' && Number.isFinite(n) ? n : fallback
  return Math.min(1, Math.max(0.05, v))
}

function normalizeBackground(bg: ThemeBackground): ThemeBackground {
  const next = { ...DEFAULT_THEME_BACKGROUND, ...bg }
  if (next.scope !== 'talk') next.scope = 'app'
  next.enabled = next.enabled !== false
  next.image = typeof next.image === 'string' ? next.image : ''
  next.imageOpacity = clampOpacity(next.imageOpacity, DEFAULT_THEME_BACKGROUND.imageOpacity)
  next.sidebarOpacity = clampOpacity(next.sidebarOpacity, DEFAULT_THEME_BACKGROUND.sidebarOpacity)
  return next
}

// Upload one background image into the local theme directory; returns the URL
// to store in a scheme's background config. Shared by the per-scheme drawer and
// the new-custom-scheme drawer's live preview.
export async function uploadThemeBackground(file: File): Promise<string> {
  const fd = new FormData()
  fd.append('file', file)
  const res = await fetch('/api/themes/background', { method: 'POST', body: fd })
  if (!res.ok) throw new Error((await res.text()).trim() || `background upload failed: ${res.status}`)
  const data = await res.json().catch(() => null)
  const url = typeof data?.url === 'string' ? data.url : ''
  if (!url) throw new Error('background upload failed')
  return url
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
  return {
    ...colors,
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
  return withAccentDerived(out as Palette, dark)
}

const defaultStoredSchemes = (): StoredSchemes => ({
  selectedDark: DEFAULT_DARK_SCHEME_ID,
  selectedLight: DEFAULT_LIGHT_SCHEME_ID,
  custom: [],
})

// parseThemeConfig reads the JSON written by PUT /api/themes (server disk
// shape uses snake_case; older copies may use camelCase) into the runtime
// state. Unknown or malformed pieces fall back to defaults.
function parseBackground(raw: any): ThemeBackground {
  const src = raw && typeof raw === 'object' ? raw : {}
  return {
    enabled: src.enabled !== false,
    image: typeof src.image === 'string' ? src.image : '',
    scope: src.scope === 'talk' ? 'talk' : 'app',
    // Legacy content_opacity is read as image opacity for old saved configs.
    imageOpacity: clampOpacity(src.image_opacity ?? src.imageOpacity ?? src.content_opacity ?? src.contentOpacity, DEFAULT_THEME_BACKGROUND.imageOpacity),
    sidebarOpacity: clampOpacity(src.sidebar_opacity ?? src.sidebarOpacity, DEFAULT_THEME_BACKGROUND.sidebarOpacity),
  }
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
      })
    }
  }
  const all = [...BUILTIN_SCHEMES, ...custom]
  const selDark = parsed?.selected_dark ?? parsed?.selectedDark
  const selLight = parsed?.selected_light ?? parsed?.selectedLight
  const selectedDark = typeof selDark === 'string' && all.some((s) => s.id === selDark && s.dark)
    ? selDark : DEFAULT_DARK_SCHEME_ID
  const selectedLight = typeof selLight === 'string' && all.some((s) => s.id === selLight && !s.dark)
    ? selLight : DEFAULT_LIGHT_SCHEME_ID
  const rawMode = parsed?.mode
  const mode = rawMode === 'auto' || rawMode === 'dark' || rawMode === 'light' ? rawMode as ThemeMode : undefined
  const rawBackgrounds = parsed?.scheme_backgrounds ?? parsed?.schemeBackgrounds
  const backgrounds: Record<string, ThemeBackground> = {}
  if (rawBackgrounds && typeof rawBackgrounds === 'object') {
    for (const [id, raw] of Object.entries(rawBackgrounds)) {
      if (typeof id !== 'string' || !id) continue
      backgrounds[id] = parseBackground(raw)
    }
  }
  return { mode, schemes: { selectedDark, selectedLight, custom }, backgrounds }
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
  // The palette actually in force (auto resolved against the OS; a hover
  // preview overrides it until the pointer leaves or a scheme is confirmed).
  dark: boolean
  mode: ThemeMode
  setMode: (m: ThemeMode) => void
  colors: Palette
  // All available color schemes (built-ins + saved customs).
  schemes: ColorScheme[]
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
  saveCustomScheme: (input: { name?: string; dark: boolean; colors: Palette; background?: ThemeBackground }) => ColorScheme
  // Active scheme's background image + scope + content opacity (persisted in
  // theme.json); every scheme owns its own entry.
  background: ThemeBackground
  backgroundFor: (schemeId: string) => ThemeBackground
  setBackgroundFor: (schemeId: string, patch: Partial<ThemeBackground>) => void
  uploadBackgroundFor: (schemeId: string, file: File) => Promise<string>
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
  selectedByGroup: { dark: DEFAULT_DARK_SCHEME_ID, light: DEFAULT_LIGHT_SCHEME_ID },
  activeScheme: fallbackScheme,
  previewScheme: null,
  setPreviewScheme: () => {},
  confirmScheme: () => {},
  saveCustomScheme: () => fallbackScheme,
  background: DEFAULT_THEME_BACKGROUND,
  backgroundFor: () => DEFAULT_THEME_BACKGROUND,
  setBackgroundFor: () => {},
  uploadBackgroundFor: async () => '',
})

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
  const [schemeState, setSchemeState] = useState<StoredSchemes>(defaultStoredSchemes)
  // Each color scheme owns its background (image / scope / content opacity):
  // switching to another scheme swaps the background with it.
  const [schemeBackgrounds, setSchemeBackgrounds] = useState<Record<string, ThemeBackground>>({})
  const [previewScheme, setPreviewSchemeState] = useState<ColorScheme | null>(null)
  const [configLoaded, setConfigLoaded] = useState(false)
  // The OS preference is tracked separately from the choice: in 'auto' the
  // palette follows this, and the two pinned modes simply ignore it.
  const [osDark, setOsDark] = useState(systemIsDark)

  // Theme configuration is stored in the local theme directory on the host
  // (<niq root>/common/theme/theme.json) behind GET/PUT /api/themes.
  useEffect(() => {
    let cancelled = false
    fetch('/api/themes')
      .then((res) => (res.ok ? res.json() : null))
      .then((raw) => {
        if (cancelled) return
        if (raw && typeof raw === 'object') {
          const parsed = parseThemeConfig(raw)
          if (parsed.mode) setModeState(parsed.mode)
          setSchemeState(parsed.schemes)
          setSchemeBackgrounds(parsed.backgrounds)
        }
        setConfigLoaded(true)
      })
      .catch(() => { if (!cancelled) setConfigLoaded(true) })
    return () => { cancelled = true }
  }, [])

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

  // Persist the whole theme configuration (mode, selected schemes, custom
  // palettes, background settings) to the local theme directory. Debounced so
  // dragging the opacity slider or typing a hex value does not flood the API.
  useEffect(() => {
    if (!configLoaded) return
    const payload = JSON.stringify({
      schema_version: 1,
      mode,
      selected_dark: schemeState.selectedDark,
      selected_light: schemeState.selectedLight,
      custom: schemeState.custom.map((s) => ({ id: s.id, name: s.name, dark: s.dark, colors: s.colors })),
      scheme_backgrounds: Object.fromEntries(Object.entries(schemeBackgrounds).map(([id, bg]) => [id, {
        enabled: bg.enabled !== false,
        image: bg.image,
        scope: bg.scope,
        image_opacity: bg.imageOpacity,
        sidebar_opacity: bg.sidebarOpacity,
      }])),
    })
    const timer = window.setTimeout(() => {
      fetch('/api/themes', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: payload,
      }).catch(() => { /* theme directory unavailable: keep in-memory config */ })
    }, 200)
    return () => window.clearTimeout(timer)
  }, [configLoaded, mode, schemeState, schemeBackgrounds])

  const schemes = useMemo(() => [...BUILTIN_SCHEMES, ...schemeState.custom], [schemeState.custom])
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
  // The active scheme's own background rides with preview/selection; an
  // unsaved drawer preview has no stored entry and falls back to empty.
  const background: ThemeBackground = previewScheme?.background ?? schemeBackgrounds[activeScheme.id] ?? DEFAULT_THEME_BACKGROUND

  const setPreviewScheme = useCallback((scheme: ColorScheme | null) => {
    setPreviewSchemeState(scheme)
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

  const saveCustomScheme = useCallback((input: { name?: string; dark: boolean; colors: Palette; background?: ThemeBackground }): ColorScheme => {
    const base = input.dark ? darkPalette : lightPalette
    const colors = withAccentDerived({ ...base, ...input.colors }, input.dark)
    const scheme: ColorScheme = {
      id: 'custom-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6),
      name: (input.name || '').trim() || 'Custom',
      dark: input.dark,
      colors,
      custom: true,
    }
    if (input.background) {
      const bg = normalizeBackground(input.background)
      setSchemeBackgrounds((prev) => ({ ...prev, [scheme.id]: bg }))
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

  const backgroundFor = useCallback((schemeId: string): ThemeBackground => (
    schemeBackgrounds[schemeId] ?? DEFAULT_THEME_BACKGROUND
  ), [schemeBackgrounds])

  const setBackgroundFor = useCallback((schemeId: string, patch: Partial<ThemeBackground>) => {
    if (!schemeId) return
    setSchemeBackgrounds((prev) => {
      const current = prev[schemeId] ?? DEFAULT_THEME_BACKGROUND
      const next = { ...current, ...patch }
      if (next.scope !== 'talk') next.scope = 'app'
      next.enabled = next.enabled !== false
      next.imageOpacity = clampOpacity(next.imageOpacity, current.imageOpacity)
      next.sidebarOpacity = clampOpacity(next.sidebarOpacity, current.sidebarOpacity)
      return { ...prev, [schemeId]: next }
    })
  }, [])

  const uploadBackgroundFor = useCallback(async (schemeId: string, file: File): Promise<string> => {
    const url = await uploadThemeBackground(file)
    if (schemeId) setSchemeBackgrounds((prev) => ({ ...prev, [schemeId]: { ...(prev[schemeId] ?? DEFAULT_THEME_BACKGROUND), image: url } }))
    return url
  }, [])

  return (
    <ThemeContext.Provider value={{
      dark, mode, setMode, colors,
      schemes, selectedByGroup, activeScheme, previewScheme,
      setPreviewScheme, confirmScheme, saveCustomScheme,
      background, backgroundFor, setBackgroundFor, uploadBackgroundFor,
    }}>
      {children}
    </ThemeContext.Provider>
  )
}

export function useTheme(): ThemeCtx {
  const base = useContext(ThemeContext)
  const override = useContext(PaletteOverrideContext)
  return override ? { ...base, colors: override } : base
}
