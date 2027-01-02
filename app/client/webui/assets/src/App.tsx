import { useEffect, useState, useRef, useCallback, useMemo, useLayoutEffect, type ReactNode } from 'react'
import Sidebar from './views/Sidebar'
import EventRow from './views/EventRow'
import EventDetail from './views/EventDetail'
import TalkView from './views/TalkView'
import WorkersView from './views/WorkersView'
import WorkerDetail from './views/WorkerDetail'
import WorkspaceView from './views/workspace/WorkspaceView'
import FilePreviewView from './views/FilePreviewView'
import EmptyPaneView from './views/EmptyPaneView'
import Modal from './components/ui/Modal'
import ProjectsView from './views/ProjectsView'
import TemplatesView from './views/TemplatesView'
import ProvidersView from './views/ProvidersView'
import VaultView from './views/VaultView'
import ProgramsView from './views/ProgramsView'
import McpView from './views/McpView'
import ViewHeader from './components/shell/ViewHeader'
import SidebarRevealButton, { SidebarRevealContext } from './components/shell/SidebarReveal'
import PaneNavButtons from './components/shell/PaneNavButtons'
import type { PaneViewKind, PaneViewSwitch } from './components/shell/PaneViewTitle'
import ViewBackButton, { ViewBackContext } from './components/shell/ViewBack'
import ViewSettingsControl from './components/theme/ViewSettingsControl'
import { FONT_SCALE_MIN, FONT_SCALE_MAX } from './components/theme/FontSizeChoices'
import SplitLayout from './components/ui/SplitLayout'
import Onboarding from './components/shell/Onboarding'
import CommandPalette from './components/shell/CommandPalette'
import ExCommandPalette, { type ExItem } from './components/shell/ExCommandPalette'
import ShortcutHelp from './components/shell/ShortcutHelp'
import { isEditableTarget, isMacPlatform, isMacOS } from './shortcuts'
import { mentionsIn, mentionPlaceholders, mergeTargets, latestRoundUsages, TURN_USAGE_EVENT_TYPES } from './components/talk/talk-utils'
import ApprovalsView from './views/ApprovalsView'
import TalkInput, { type SlashCommand } from './components/talk/TalkInput'
import { OtherPaneFullscreenContext, PaneIndexContext, SplitShownContext } from './components/talk/fullscreen'
import { FilePreviewOpenContext, type OpenFilePreviewOptions } from './components/talk/filePreviewContext'
import { QuickSendDraftContext } from './components/talk/QuickSend'
import ResizablePanel from './components/ui/ResizablePanel'
import { useTheme, fontSizes, viewHeaderHeight, withAlphaColor, POPUP_RADIUS, SIDEBAR_SLIDE_MS, SIDEBAR_SLIDE_EASE } from './theme'
import { useI18n } from './i18n'
import { FullscreenProfilesProvider, normalizeFullscreenProfile, DEFAULT_FULLSCREEN_PROFILE, type FullscreenProfileKind, type FullscreenReaderProfile } from './fullscreenProfiles'
import { usePolling } from './hooks/usePolling'
import { useWorkspaceBranches } from './hooks/useWorkspaceBranches'
import { useApprovalNotifications } from './hooks/useApprovalNotifications'
import { useIsMobile } from './hooks/useIsMobile'
import { useVisualViewport } from './hooks/useVisualViewport'
import { FocusProvider, type FocusContextValue, type FocusOwner } from './keyboard/focus'
import { useWindowCommands } from './keyboard/useWindowCommands'
import { useGlobalKeys } from './keyboard/useGlobalKeys'
import { windowPermutation, type WindowMove } from './keyboard/windowLayout'
import { CONTROL } from './services/api'
import { captureScrollAnchor, captureScrollRestore, settleScrollAnchor, type ScrollAnchor, type ScrollRestore } from './views/talk/scrollAnchor'
import ScrollToBottomButton from './views/talk/ScrollToBottomButton'
import { nearTopPx } from './views/talk/useChatScroll'
import { talkColumnMax, normalizeTalkWidth, TALK_WIDTH_FULL, TALK_WIDTH_STANDARD } from './views/talk/column'
import { loadWorkerSelectMode, saveWorkerSelectMode, type WorkerSelectMode } from './workerSelectorPrefs'
import { isDesktopShell, isMacDesktopApp, readDesktopClipboardText } from './services/desktop'
import { openFilePreviewTab } from './filePreviewStore'
import { useTimelineStream } from './views/talk/useTimelineStream'
import { getProjectStorage, notifyProjectScopeChanged, setProjectStorage } from './services/projectStorage'
import { sendInput, abortWorker, cancelRequest, loadEventsBefore, fetchEventsByRequest, fetchContext, getApiBase, fetchArchived, setArchived as apiSetArchived, fetchElicitations, respondElicitation, submitCredentialPrompt, cancelCredentialPrompt, putVault, startProject, sendWorkerEvent, fetchProviders, fetchOnboarding, updateOnboarding, providersUsable, projectPath } from './services/api'
import CredentialPromptModal from './views/CredentialPromptModal'
import { parseWorkerJson } from './components/worker/workerJson'
import { approvalsFromElicitations } from './components/elicitation/utils'
import type { ElicitationAnswer } from './components/elicitation/ElicitationCard'
import { isReasonFamilyType, isTalkPartnerType, isWorkerWorking, TALK_PARTNER_TYPES, USER_WORKER_ID, RESPONSE_ONLY_TYPES, type ElicitationEntry, type ElicitationListResult, type ContextInfo, type EventPayload, type InputContent, type ProjectInfo, type OnboardingState, type StagedAttachment, type ViewMode, type ViewSettings, type ViewSettingKey, type WatchEntry, type WorkerDetailTab, type WorkerInfo } from './types'

// How many history events the WebUI pages back per /api/events/before call
// (both the initial watermark backfill and the load-more pagination).
const HISTORY_PAGE = 100
// The turn-usage backfill pages through only the accounting event types (see
// TURN_USAGE_EVENT_TYPES); this is its page size, not a count of raw events.
const TURN_BACKFILL_PAGE = 20
const EMPTY_ELICITATIONS: ElicitationListResult = { pending: [], decided: [] }

// Older events are merged into the timeline in small frames rather than as one
// 100-row commit. A single commit spends ~100ms mounting rows and parsing
// markdown, which is a visible hitch (especially at 120Hz); the scroll anchor
// holds across the chunks, so the reader stays put while history fills in.
const HISTORY_CHUNK = 10

// The remembered target choice for multi-select views. Targets are chosen
// explicitly (a mention never sets one); once the user has chosen, the choice
// is reused and the "no target" prompt is not shown again.
const TARGET_MEMORY_KEY = 'niq-target-memory'
interface TargetMemory { targets: string[]; dismissed: boolean }
function loadTargetMemory(): TargetMemory {
  try {
    const raw = getProjectStorage(TARGET_MEMORY_KEY)
    if (!raw) return { targets: [], dismissed: false }
    const d = JSON.parse(raw)
    return {
      targets: Array.isArray(d?.targets) ? d.targets.filter((x: unknown): x is string => typeof x === 'string') : [],
      dismissed: d?.dismissed === true,
    }
  } catch {
    return { targets: [], dismissed: false }
  }
}
function loadInputModes(): Record<string, string> {
  try {
    const raw = getProjectStorage(INPUT_MODES_KEY)
    return raw ? JSON.parse(raw) : {}
  } catch {
    return {}
  }
}

// The talk view's noise blacklist: live-only partials. A blacklist, not a
// whitelist of content, so a new capability event (worker.discover, a future
// meta tool, …) reaches the timeline by default instead of silently vanishing.
// Lifecycle presence is filtered from the rows in TalkView; worker.ready stays
// on the wire because the worker detail derives its watch contract from it.
const TALK_EXCLUDE = ['reason.thinking_delta', 'reason.text_delta']

// Thresholds for the talk/events list trim. Rather than trimming to a tiny
// window on every event (which made the pinned bottom visibly bounce as rows
// were removed/re-added), we let the live list grow up to TRIM_HIGH while the
// user follows, then trim once down to TRIM_LOW. That makes trims rare and big
// instead of constant and small. Trims only ever run while following (so a
// scrolled-up reader is never shifted), and the thresholds sit well above one
// history page so a loaded page is never cut back immediately.
//
// Trimming on input focus used to exist "so typing stays crisp"; it threw away
// the conversation the reader had paged in, and the view jumped every time the
// box was clicked. The list is bounded anyway — typing does not need it.
//
// A trim costs a scrollHeight collapse, so the window is generous: at 600 it
// takes a long quiet stretch of live events to earn one, and the 300 left
// behind still holds several page-sized chunks of context.
const TRIM_HIGH = 600
const TRIM_LOW = 300

// Per-reason-worker input mode, persisted to localStorage. The default is
// append (level 2): the gentle mode that supplements the ongoing thought
// without tearing down in-flight reasoning — friendlier for daily use than an
// interrupt. Interrupting is an explicit per-message choice. Once the user
// switches a worker's mode it sticks for that conversation partner.
const INPUT_MODES_KEY = 'niq.input-modes'
const DEFAULT_INPUT_MODE = 'append'

// Talk view settings are persisted to localStorage so toggles survive reloads.
// Keep-alive for single-mode conversation views, and how many. Off for now:
// with several views mounted the sidebar felt heavy even after hidden ones were
// frozen, so the cache waits for a perf pass. The code stays behind this flag.
const KEEP_TALK_VIEWS = false
const MAX_OPEN_TALK_VIEWS = 10

const VIEW_SETTINGS_KEY = 'niq.view-settings'
// Split and single-pane layouts are tuned for different reading situations:
// the single view has one full-width column while split panes are narrow. Keep
// their settings in separate slots so toggling split never lets one overwrite
// the other. The single slot keeps the original key.
const SPLIT_LEFT_VIEW_SETTINGS_KEY = 'niq.view-settings.split.left'
const SPLIT_RIGHT_VIEW_SETTINGS_KEY = 'niq.view-settings.split.right'
// The full-screen reader has exactly two persisted suites, chosen from how the
// reader is displayed: narrowed inside a split pane, or wide (app-level or a
// single-pane reader). No compatibility with older full-screen keys.
const FULLSCREEN_PROFILE_KEYS: Record<FullscreenProfileKind, string> = {
  narrow: 'niq.fullscreen-profile.narrow',
  wide: 'niq.fullscreen-profile.wide',
}
const DEFAULT_VIEW_SETTINGS: ViewSettings = {
  thinkingExpanded: true,
  streamingMode: false,
  responseOnly: false,
  collapseEvents: false,
  fontScale: 1,
  talkWidth: TALK_WIDTH_STANDARD,
  // New users start in the centered reading layout with the Command+wheel
  // text-size shortcut off (it is opt-in, since an accidental scroll can
  // otherwise resize the conversation).
  centered: true,
  wheelZoom: false,
}
function readViewSettings(key: string): ViewSettings | null {
  // A phone starts at the full width, which is what it always had; the width
  // control can still narrow it, and a stored choice always wins.
  const phone = typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 768px)').matches
  try {
    const raw = getProjectStorage(key)
    if (raw) {
      const saved = JSON.parse(raw) as Partial<ViewSettings>
      // An older build stored the width as a percentage; normalizeTalkWidth
      // maps it onto a fixed step (100 stays "full").
      const talkWidth = saved.talkWidth === undefined
        ? (phone ? TALK_WIDTH_FULL : undefined)
        : normalizeTalkWidth(saved.talkWidth)
      const next: ViewSettings = {
        ...DEFAULT_VIEW_SETTINGS,
        ...saved,
        ...(talkWidth !== undefined ? { talkWidth } : null),
      }
      // Full-screen reader settings moved to their own narrow/wide suites;
      // drop any leftovers from the old per-view record.
      delete (next as unknown as Record<string, unknown>).fullscreenFontScale
      delete (next as unknown as Record<string, unknown>).fullscreenWidth
      return next
    }
  } catch { /* fall through to defaults */ }
  return null
}
function saveSingleViewSettings(value: ViewSettings) {
  setProjectStorage(VIEW_SETTINGS_KEY, JSON.stringify(value))
}
function saveSplitViewSettings(left: ViewSettings, right: ViewSettings) {
  setProjectStorage(SPLIT_LEFT_VIEW_SETTINGS_KEY, JSON.stringify(left))
  setProjectStorage(SPLIT_RIGHT_VIEW_SETTINGS_KEY, JSON.stringify(right))
}
function loadSingleViewSettings(): ViewSettings {
  const phone = typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 768px)').matches
  return readViewSettings(VIEW_SETTINGS_KEY)
    ?? (phone ? { ...DEFAULT_VIEW_SETTINGS, talkWidth: TALK_WIDTH_FULL } : DEFAULT_VIEW_SETTINGS)
}
// Split view runs two conversations side by side, each read on its own terms
// (text size, column width, thinking expanded, streaming, …). Its left/right
// choices are independent from the single-pane slot. A fresh split seeds both
// panes from the single settings, with the left pane starting at the full
// column width that two panes need.
function loadSplitViewSettings(singleFallback: ViewSettings): [ViewSettings, ViewSettings] {
  const storedLeft = readViewSettings(SPLIT_LEFT_VIEW_SETTINGS_KEY)
  const storedRight = readViewSettings(SPLIT_RIGHT_VIEW_SETTINGS_KEY)
  const left = storedLeft ?? { ...singleFallback, talkWidth: TALK_WIDTH_FULL }
  const right = storedRight ?? { ...left }
  if (!storedLeft || !storedRight) saveSplitViewSettings(left, right)
  return [left, right]
}
function loadFullscreenProfile(kind: FullscreenProfileKind): FullscreenReaderProfile {
  const raw = getProjectStorage(FULLSCREEN_PROFILE_KEYS[kind])
  if (!raw) return { ...DEFAULT_FULLSCREEN_PROFILE }
  try {
    return normalizeFullscreenProfile(JSON.parse(raw) as Partial<FullscreenReaderProfile>)
  } catch {
    return { ...DEFAULT_FULLSCREEN_PROFILE }
  }
}
function loadFullscreenProfiles(): Record<FullscreenProfileKind, FullscreenReaderProfile> {
  return { narrow: loadFullscreenProfile('narrow'), wide: loadFullscreenProfile('wide') }
}

// Right-hand event detail panel: default 40% of the viewport, resizable by
// dragging its left edge, never narrower than this.
const DETAIL_MIN_WIDTH = 360
const detailDefaultWidth = () =>
  Math.max(DETAIL_MIN_WIDTH, Math.round((typeof window !== 'undefined' ? window.innerWidth : 1280) * 0.4))

// Mobile detail overlay: full screen width below the top bar, right-anchored.
// top matches the top bar's box-border height so the panel starts exactly at
// the bar's bottom border line.
const MOBILE_TOP_BAR_HEIGHT = 44
// On notched (full-bleed) iPhones the top bar must also clear the status-bar /
// notch inset (viewport-fit=cover), so both the bar height and the detail
// panel's top offset add env(safe-area-inset-top) — 0 everywhere else.
const mobileTopBarHeight = 'calc(' + MOBILE_TOP_BAR_HEIGHT + 'px + env(safe-area-inset-top, 0px))'
function MobileDetailPanel({ children }: { children: ReactNode }) {
  const { colors } = useTheme()
  return (
    <div style={{ position: 'fixed', top: mobileTopBarHeight, right: 0, bottom: 0, width: '100%', zIndex: 20, display: 'flex', background: colors.bg }}>
      {children}
    </div>
  )
}

// Merge incoming events into an existing list: dedupe by id and sort by
// timestamp (with an id tiebreak). Used for both live appends and history
// prepends so the timeline is independent of delivery order. The live-append
// window is bounded separately by the live-window trim in useTimelineStream.

// The reason worker arms a defensive round watchdog every round (a `timeout`
// timer) and cancels it once the tools resolve. Its request_id carries this
// stable prefix (see core/impl/reason/capability.go watchdogCallIDPrefix), which
// tags the arm, its reply and its cancellation alike. The events are delivered
// live but never persisted; dropping them here keeps the talk/events views from
// being flooded with bookkeeping the human never needs to see. Keep this in sync
// with the Go constant.

// ── Talk worker filter in the URL ──
// The talk view's selected worker(s) live in `?talk=id1,id2`. Reading them on
// load means a refresh re-establishes the conversation, and writing them on
// every toggle keeps the selection durable without a full navigation.
const TALK_PARAM = 'talk'
function readTalkWorkersFromUrl(): Set<string> {
  const ids = new Set<string>()
  try {
    const v = new URLSearchParams(window.location.search).get(TALK_PARAM)
    if (v) for (const id of v.split(',')) if (id) ids.add(id)
  } catch { /* ignore malformed URL */ }
  return ids
}
function writeTalkWorkersToUrl(ids: Set<string>) {
  try {
    const q = new URLSearchParams(window.location.search)
    if (ids.size) q.set(TALK_PARAM, [...ids].sort().join(','))
    else q.delete(TALK_PARAM)
    const qs = q.toString()
    window.history.replaceState(null, '', window.location.pathname + (qs ? '?' + qs : ''))
  } catch { /* replaceState can throw in odd contexts */ }
}
// ── Worker completion unread marker ──
// A worker is "working" while any of its activity facts says there is work in
// flight or queued. When a worker we previously saw working turns idle, its
// row keeps a small unread dot until the reader opens it.
function workerIsWorking(w: WorkerInfo): boolean {
  const a = w.activity
  if (!a || w.online === false) return false
  return a.reasoning || a.unhandled > 0 || a.urgent > 0 || a.pending_tools > 0 || a.compacting || a.rate_limit_pending
}
const UNREAD_WORKERS_KEY = 'niq-unread-workers'
function loadUnreadWorkers(): Set<string> {
  try {
    const raw = JSON.parse(getProjectStorage(UNREAD_WORKERS_KEY) || '[]')
    return new Set(Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : [])
  } catch { return new Set() }
}

// ── Split view, remembered ──
// Whether the talk view is split, which pane was active and what each pane was
// watching. The URL keeps mirroring the active pane (?talk=), so a link still
// re-establishes a conversation; this remembers the whole arrangement across
// reloads.
const SPLIT_KEY = 'niq-talk-split'
// The width the single talk view had before the split took the full row.
// A pane is one of peer views: a talk conversation, a worker detail, the file
// preview view, or an empty placeholder that lets the reader choose one of the
// others. Switching a pane replaces its view; talk selection/composer/draft
// live in per-pane slices and are dropped when the pane leaves talk.
interface PaneDetail { workerId: string; tab?: WorkerDetailTab }
type PaneContent =
  | { kind: 'talk'; awaiting?: boolean }
  | { kind: 'files' }
  | { kind: 'empty' }
  | ({ kind: 'detail' } & PaneDetail)
// Persisted per-pane content is the same union, with the talk selection carried
// inside the talk branch. Older payloads stored bare worker id arrays.
type SavedPane =
  | { kind: 'talk'; workers: string[]; awaiting?: boolean }
  | { kind: 'files' }
  | { kind: 'empty' }
  | ({ kind: 'detail' } & PaneDetail)
interface SavedSplit {
  split: boolean
  activePane: 0 | 1
  left: SavedPane
  right: SavedPane
  ratio: number
}
function normalizePaneDetail(v: unknown): PaneDetail | null {
  if (!v || typeof v !== 'object') return null
  const raw = v as { workerId?: unknown; tab?: unknown }
  if (typeof raw.workerId !== 'string' || !raw.workerId) return null
  return {
    workerId: raw.workerId,
    ...(typeof raw.tab === 'string' && raw.tab ? { tab: raw.tab as WorkerDetailTab } : {}),
  }
}
function normalizeSavedPane(v: unknown): SavedPane {
  if (Array.isArray(v)) {
    return { kind: 'talk', workers: v.filter((x): x is string => typeof x === 'string') }
  }
  if (v && typeof v === 'object') {
    const raw = v as { kind?: unknown; workers?: unknown; awaiting?: unknown }
    if (raw.kind === 'files') return { kind: 'files' }
    if (raw.kind === 'empty') return { kind: 'empty' }
    if (raw.kind === 'detail') {
      const detail = normalizePaneDetail(raw)
      if (detail) return { kind: 'detail', ...detail }
    }
    if (Array.isArray(raw.workers)) {
      return {
        kind: 'talk',
        workers: raw.workers.filter((x): x is string => typeof x === 'string'),
        ...(raw.awaiting === true ? { awaiting: true } : {}),
      }
    }
  }
  return { kind: 'talk', workers: [] }
}
function paneContentFromSaved(p: SavedPane): PaneContent {
  if (p.kind === 'detail') return { kind: 'detail', workerId: p.workerId, ...(p.tab ? { tab: p.tab } : {}) }
  if (p.kind === 'files' || p.kind === 'empty') return { kind: p.kind }
  return p.awaiting ? { kind: 'talk', awaiting: true } : { kind: 'talk' }
}
function talkWorkersFromSaved(p: SavedPane): string[] {
  return p.kind === 'talk' ? p.workers : []
}
function savedPaneFor(content: PaneContent, workers: Set<string>): SavedPane {
  if (content.kind === 'detail') return { kind: 'detail', workerId: content.workerId, ...(content.tab ? { tab: content.tab } : {}) }
  if (content.kind === 'files' || content.kind === 'empty') return { kind: content.kind }
  return { kind: 'talk', workers: [...workers], ...(content.awaiting ? { awaiting: true } : {}) }
}
// The share of the row the left pane takes. Clamped the same way the divider
// drag clamps it, so a stored or picked ratio can never starve a pane.
const SPLIT_RATIO_MIN = 0.2
const SPLIT_RATIO_MAX = 0.8
function clampSplitRatio(v: number | undefined): number {
  if (v === undefined || !Number.isFinite(v)) return 0.5
  return Math.min(SPLIT_RATIO_MAX, Math.max(SPLIT_RATIO_MIN, v))
}
// The split arrangement (on/off, ratio, active pane and each pane's content) is
// project-local: worker ids only exist in one project, and the localStorage
// origin is shared by every /p/<id>/ page. The unkeyed legacy key is ignored
// for the same reason as the worker filter: it carries no project.
function loadSplitState(projectBase: string): SavedSplit {
  const empty: SavedSplit = {
    split: false, activePane: 0,
    left: { kind: 'talk', workers: [] }, right: { kind: 'talk', workers: [] },
    ratio: 0.5,
  }
  if (!projectBase) return empty
  try {
    const raw = getProjectStorage(SPLIT_KEY, projectBase)
    if (!raw) return empty
    const v = JSON.parse(raw) as Partial<SavedSplit> & { left?: unknown; right?: unknown }
    return {
      split: v.split === true,
      activePane: v.activePane === 1 ? 1 : 0,
      left: normalizeSavedPane(v.left),
      right: normalizeSavedPane(v.right),
      ratio: clampSplitRatio(v.ratio),
    }
  } catch { return empty }
}
function saveSplitState(v: SavedSplit, projectBase: string) {
  if (!projectBase) return
  setProjectStorage(SPLIT_KEY, JSON.stringify(v), projectBase)
}
// Local date-time stamp for the per-send timestamp reminder, e.g.
// "2026-09-17 15:30:05". Kept locale-independent so the reason worker can
// reliably read it regardless of the UI language.
function stampNow(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

// composeInput builds the structured worker.input "content" array: the
// reminder and message text as a leading text block, then each staged
// attachment as its own image/file block. This replaces the legacy
// <attachment> text envelope this UI used to send.
//
// When several workers are addressed, the reminder carries one extra line
// saying so. Each target gets the same event, so without it a recipient would
// assume it is the only one being asked; the note tells the model that the
// others were addressed too. It rides in the same block as the timestamp (the UI
// extracts only the first) and is model-facing, so it stays in English
// regardless of the UI language.
function composeInput(text: string, attachments: StagedAttachment[], targets: string[], quickTitleTargets: string[] = []): InputContent[] {
  const content: InputContent[] = []
  const note = [stampNow()]
  if (targets.length > 1) {
    note.push(`This message was addressed to ${targets.length} workers: ${targets.map(id => '@' + id).join(', ')}.\nEach of them received this same message.`)
  }
  for (const id of quickTitleTargets) {
    note.push(
      `This worker (${id}) was just created with quick-create and currently has the default placeholder display label. ` +
      `Based on this first user message, replace its display label (备注名) with one request call: ` +
      `target "${id}", event "worker.readme.update", payload {"label": "<concise title>"}. ` +
      `Use a short title in the user's language that reflects the task in this message; keep the worker ID unchanged and do not mention this reminder to the user.`,
    )
  }
  const reminder = `<system-reminder>\n${note.join('\n')}\n</system-reminder>`
  const body = text.trim()
  content.push({ type: 'text', text: [reminder, body].filter(Boolean).join('\n\n') })
  for (const a of attachments) {
    if (a.kind === 'image') {
      content.push({ type: 'image', name: a.name, mime: a.mime, data: a.data, size: a.size })
    } else {
      content.push({ type: 'file', name: a.name, path: a.path, size: a.size })
    }
  }
  return content
}

// The two kinds of page a project URL can show: a management tab that talks to
// the control plane (?panel=projects|templates|providers), or one of the
// project's own views (?view=events|approvals|workers|mcp|programs; talk is the
// default and stays out of the URL). They are mutually exclusive.
type Panel = 'projects' | 'onboarding' | 'templates' | 'providers' | 'vault'

const VIEWS: ViewMode[] = ['talk', 'events', 'approvals', 'workers', 'mcp', 'programs']

function panelFromLocation(): Panel | null {
  const q = new URLSearchParams(window.location.search).get('panel')
  return q === 'projects' || q === 'onboarding' || q === 'templates' || q === 'providers' || q === 'vault' ? q : null
}

function viewFromLocation(): ViewMode | null {
  const q = new URLSearchParams(window.location.search).get('view')
  return VIEWS.includes(q as ViewMode) ? (q as ViewMode) : null
}

// pushLocation rewrites the address bar to match what is on screen, one history
// entry per switch, so Back/Forward walk the pages you visited (and a reload
// lands where you were). panel and view are exclusive; talk is the default view
// and is left out, which keeps a project's plain URL its plain URL.
function pushLocation(panel: Panel | null, view: ViewMode | null, backToTalk = false) {
  const url = new URL(window.location.href)
  if (panel) url.searchParams.set('panel', panel)
  else url.searchParams.delete('panel')
  if (view && view !== 'talk') url.searchParams.set('view', view)
  else url.searchParams.delete('view')

  const next = url.pathname + url.search + url.hash
  const current = window.location.pathname + window.location.search + window.location.hash
  if (next === current) {
    window.history.replaceState({ panel, view, backToTalk }, '', next)
    return
  }
  window.history.pushState({ panel, view, backToTalk }, '', next)
}

// FreezeWhenHidden keeps a cached conversation view mounted but stops it from
// re-rendering while it is not shown. Returning the exact element from the last
// render lets React bail out of the subtree, so a hidden view costs no row
// diffing, no markdown re-parsing and no follow-loop work when events arrive.
// The one render after hiding still goes through: the view must learn it is no
// longer active so it can withdraw its overlays (the full-screen reader).
function FreezeWhenHidden({ active, children }: { active: boolean; children: ReactNode }) {
  const last = useRef<ReactNode>(children)
  const wasActive = useRef(active)
  if (active) {
    last.current = children
    wasActive.current = true
    return <>{children}</>
  }
  if (wasActive.current) {
    wasActive.current = false
    last.current = children
    return <>{children}</>
  }
  return <>{last.current}</>
}

// One pane's composer: its draft, who the draft goes to, what is staged with
// it and whether a send is in flight. Split view keeps one per pane, so the
// two sides never share a draft, a recipient set or a pending send.
interface ComposerState {
  text: string
  targets: string[]
  attachments: StagedAttachment[]
  mentionTarget: string
  sending: boolean
}

const emptyComposer = (): ComposerState => ({ text: '', targets: [], attachments: [], mentionTarget: '', sending: false })

// Unsent composer text is cached per project so switching conversations/views
// or refreshing the page does not lose a half-written message. Single-worker
// conversations keep one draft per worker (mirroring the in-memory swap);
// shared/multi and split panes keep their per-pane text. Only text is stored:
// staged attachments can be large data URLs and stay session-local.
const TALK_DRAFTS_KEY = 'niq-talk-drafts'
interface SavedTalkDrafts {
  byWorker: Record<string, string>
  panes: [string, string]
}
function loadTalkDrafts(): SavedTalkDrafts {
  const empty: SavedTalkDrafts = { byWorker: {}, panes: ['', ''] }
  try {
    const raw = getProjectStorage(TALK_DRAFTS_KEY)
    if (!raw) return empty
    const v = JSON.parse(raw) as Partial<SavedTalkDrafts>
    const byWorker: Record<string, string> = {}
    if (v.byWorker && typeof v.byWorker === 'object' && !Array.isArray(v.byWorker)) {
      for (const [id, text] of Object.entries(v.byWorker)) {
        if (id && typeof text === 'string' && text) byWorker[id] = text
      }
    }
    const panes: [string, string] = Array.isArray(v.panes) && v.panes.length === 2 &&
        typeof v.panes[0] === 'string' && typeof v.panes[1] === 'string'
      ? [v.panes[0], v.panes[1]]
      : ['', '']
    return { byWorker, panes }
  } catch { return empty }
}
function saveTalkDrafts(v: SavedTalkDrafts): void {
  setProjectStorage(TALK_DRAFTS_KEY, JSON.stringify(v))
}

// Apply a pane permutation (see windowPermutation) to a two-pane state pair.
function permutePair<T>(pair: readonly [T, T], perm: readonly number[]): [T, T] {
  const next: [T, T] = [pair[0], pair[1]]
  for (let from = 0; from < pair.length; from++) next[perm[from] as 0 | 1] = pair[from]
  return next
}

// ── Per-pane view history ──
// Each split pane keeps its own back/forward trail of the views it showed.
// A talk entry carries the selected worker set (Worker A vs Worker B are
// separate stops); detail pages and the file preview are entries too. The
// empty placeholder is transient and is never recorded.
type PaneViewEntry =
  | { kind: 'talk'; workers: string[] }
  | { kind: 'files' }
  | ({ kind: 'detail' } & PaneDetail)
interface PaneHistory {
  entries: PaneViewEntry[]
  index: number
}
const MAX_PANE_HISTORY = 50
function emptyPaneHistory(): PaneHistory {
  return { entries: [], index: -1 }
}
function paneViewEntry(content: PaneContent, workers: Set<string>): PaneViewEntry | null {
  if (content.kind === 'empty') return null
  if (content.kind === 'files') return { kind: 'files' }
  if (content.kind === 'detail') {
    return { kind: 'detail', workerId: content.workerId, ...(content.tab ? { tab: content.tab } : {}) }
  }
  return { kind: 'talk', workers: [...workers] }
}
function paneEntriesEqual(a: PaneViewEntry, b: PaneViewEntry): boolean {
  if (a.kind !== b.kind) return false
  if (a.kind === 'files') return true
  if (a.kind === 'talk' && b.kind === 'talk') {
    if (a.workers.length !== b.workers.length) return false
    const x = [...a.workers].sort()
    const y = [...b.workers].sort()
    return x.every((id, i) => id === y[i])
  }
  if (a.kind === 'detail' && b.kind === 'detail') {
    return a.workerId === b.workerId && (a.tab ?? '') === (b.tab ?? '')
  }
  return false
}
function paneHistoryFor(entry: PaneViewEntry | null): PaneHistory {
  return entry ? { entries: [entry], index: 0 } : emptyPaneHistory()
}
function paneHistoryPush(history: PaneHistory, entry: PaneViewEntry): PaneHistory {
  const current = history.entries[history.index]
  if (current && paneEntriesEqual(current, entry)) return history
  const entries = history.entries.slice(0, Math.max(0, history.index + 1))
  entries.push(entry)
  if (entries.length > MAX_PANE_HISTORY) entries.splice(0, entries.length - MAX_PANE_HISTORY)
  return { entries, index: entries.length - 1 }
}

// latestRoundUsages rebuilds its map on every timeline event, but the value
// only changes when some worker completes a round. Keep the previous object
// when nothing moved so the memoized composer (roundUsages prop) is not
// re-rendered by every streamed delta or unrelated event.
function useStableRoundUsages(events: EventPayload[]): ReturnType<typeof latestRoundUsages> {
  const ref = useRef<ReturnType<typeof latestRoundUsages>>({})
  return useMemo(() => {
    const next = latestRoundUsages(events)
    const prev = ref.current
    const keys = Object.keys(next)
    let same = keys.length === Object.keys(prev).length
    if (same) {
      for (const k of keys) {
        const a = prev[k]
        const b = next[k]
        if (!a || a.at !== b.at || JSON.stringify(a.usage) !== JSON.stringify(b.usage)) { same = false; break }
      }
    }
    if (same) return prev
    ref.current = next
    return next
  }, [events])
}

// Talk rows, mentions and the composer only depend on worker identity and
// display metadata. Activity timestamps change on every heartbeat/poll during a
// turn; keeping the previous roster array until one of those fields changes
// stops a status poll from invalidating every memoized conversation row (and
// re-parsing all its markdown).
function talkRosterSig(workers: WorkerInfo[]): string {
  return JSON.stringify(workers.map((w) => [
    w.id, w.type, w.label ?? '', w.description ?? '', w.tags ?? [],
    w.online ?? null, w.state ?? '',
  ]))
}
function useStableStringSet(next: Set<string>): Set<string> {
  const prev = useRef(next)
  if (next.size !== prev.current.size || [...next].some(id => !prev.current.has(id))) prev.current = next
  return prev.current
}
function useTalkRoster(workers: WorkerInfo[]): WorkerInfo[] {
  const prev = useRef<{ sig: string; list: WorkerInfo[] }>({ sig: '', list: workers })
  return useMemo(() => {
    const sig = talkRosterSig(workers)
    if (sig === prev.current.sig) return prev.current.list
    prev.current = { sig, list: workers }
    return workers
  }, [workers])
}

export default function App() {
  const { dark, mode: themeMode, setMode: setThemeMode, colors, background, backgroundKind, activeScheme, schemes, hiddenSchemes, selectedByGroup, confirmScheme, setPreviewScheme } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  // Keep the fixed shell (and the composer at its bottom edge) above the
  // on-screen keyboard: the keyboard shrinks the visual viewport only.
  useVisualViewport()
  const [sidebarOpen, setSidebarOpen] = useState(false)
  // The current project's API base ('' on the control surface), derived from
  // the pathname at render time so an in-SPA project switch is seen at once.
  const projectBase = getApiBase()

  // ── Theme sync ──
  useEffect(() => {
    document.documentElement.style.background = colors.bg
    document.body.style.background = colors.bg
    const root = document.getElementById('root')
    if (root) root.style.background = colors.bg
    // System chrome around the page (Android status bar / installed app,
    // Safari's tab bar) follows the active palette, so the immersive bar reads
    // as part of the app instead of the static default in index.html.
    let meta = document.head.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
    if (!meta) {
      meta = document.createElement('meta')
      meta.name = 'theme-color'
      document.head.appendChild(meta)
    }
    meta.content = colors.bg
  }, [colors.bg])

  // Mirror the theme onto <html> as well: styles.css keys off [data-theme],
  // and portaled UI (context menus, pickers) mounts outside .app-shell, so the
  // attribute has to live on the root for those subtree rules to apply.
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
    // Native controls and the browser's own surfaces (scrollbars, the
    // standalone status bar text where the OS picks by scheme) follow the
    // palette's polarity, not the OS preference the scheme was derived from.
    document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
  }, [dark])

  // ── State ──
  const [workers, setWorkers] = useState<WorkerInfo[]>([])
  const talkRoster = useTalkRoster(workers)
  // True once the current project's roster has arrived at least once. Saved
  // detail panes wait for this before deciding a worker no longer exists.
  const [workersReady, setWorkersReady] = useState(false)
  // Last roster payload delivered to state, so a manual nudge and the regular
  // poll can never install the same list twice (a fresh array reference would
  // re-render the whole app even though every field is identical).
  const workersJsonRef = useRef('')
  const applyWorkers = useCallback((list: WorkerInfo[]) => {
    let sig = ''
    try { sig = JSON.stringify(list) } catch { sig = '' }
    if (sig && sig === workersJsonRef.current) {
      setWorkersReady(true)
      return
    }
    if (sig) workersJsonRef.current = sig
    setWorkers(list)
    setWorkersReady(true)
  }, [])
  // Bumped into a short fast-poll window as soon as the user sends a message:
  // the worker has not reported "working" yet, so waiting for the slow idle
  // poll would leave the sidebar status pill stale for several seconds.
  const [workersPollBoosted, setWorkersPollBoosted] = useState(false)
  const workersPollBoostTimer = useRef<number | undefined>(undefined)
  const workersPollNudges = useRef<number[]>([])
  // The human's bus identity, read from the roster instead of the constant: an
  // older project that has not been restarted since the rename still calls it
  // "webui". The UI must recognise the human either way (right-aligned input,
  // housekeeping queries), so the roster is the source of truth when it can be.
  const humanId = useMemo(() => {
    const byType = workers.find(w => w.type === 'user')
    if (byType) return byType.id
    const legacy = workers.find(w => w.id === 'webui') ?? workers.find(w => w.type === 'interface')
    return legacy?.id ?? USER_WORKER_ID
  }, [workers])
  const [view, setView] = useState<ViewMode>(() => viewFromLocation() ?? 'talk')
  // Header "Back to Talk" is only shown after a dedicated jump out of the
  // conversation (approval items, trace links, …), never after a manual view
  // switch in the sidebar. The history flag keeps that state across back/forward.
  const [backToTalk, setBackToTalk] = useState(false)
  const [focusedElicitationId, setFocusedElicitationId] = useState<string | null>(null)
  const viewRef = useRef(view)
  viewRef.current = view
  const [context, setContext] = useState<ContextInfo>({ mode: 'project' })
  // False until the first /api/context answer: the talk view is on screen
  // before the project API base is known, and it is still loading then.
  const [contextLoaded, setContextLoaded] = useState(false)
  const [panel, setPanel] = useState<Panel | null>(() => {
    // ?panel=<tab> keeps the open management tab in the address bar, so a reload
    // (or a link) lands on the tab you were looking at instead of back in the
    // project's talk view.
    return panelFromLocation()
  })
  // Markdown surfaces (code, tables, quotes) key off the active palette via
  // CSS variables so every color scheme restyles them. These stay fully opaque;
  // background transparency is applied to the image layer only.
  useEffect(() => {
    const vars: Record<string, string> = {
      '--niq-md-text': colors.text,
      '--niq-md-text-muted': colors.textMuted,
      '--niq-md-text-dim': colors.textDim,
      '--niq-md-code-bg': colors.bg,
      '--niq-md-code-fg': colors.text,
      '--niq-md-fullscreen-code-bg': colors.inputBg,
      '--niq-md-thinking-code-bg': colors.bgLight,
      // Inline code uses a modest accent tint and the normal text colour. A
      // solid grey chip plus the raw accent as foreground sits around 2:1 on
      // the default blue scheme (and other dark-accent schemes), which makes
      // code hard to read; the tint keeps the scheme's hue without dimming
      // the glyphs. Slightly stronger than accentBg so the chip stays visible
      // against the reply card while keeping contrast high.
      '--niq-md-inline-code-bg': withAlphaColor(colors.accent, dark ? 0.22 : 0.16),
      '--niq-md-inline-code-fg': colors.text,
      '--niq-md-border': colors.border,
      '--niq-md-table-head-bg': colors.bgLight,
      '--niq-md-table-even-bg': colors.detailBg,
      // Text selection highlight follows the active scheme's sidebar accent
      // (the same highlight the sidebar chrome uses); a translucent tint keeps
      // the original text colour readable on both dark and light surfaces and
      // updates live during theme preview.
      '--niq-selection-bg': withAlphaColor(colors.sidebarAccent, dark ? 0.4 : 0.32),
    }
    for (const [key, value] of Object.entries(vars)) document.documentElement.style.setProperty(key, value)
  }, [colors, dark])

  // Ask /api/context which surface the current URL is: the control plane's own
  // page answers "control", a project page (/p/<id>/) answers "project". The
  // base is read from the CURRENT pathname, so this also resolves after an
  // in-SPA mode switch done with history.pushState.
  const refreshContext = useCallback(() => {
    fetchContext().then((ci) => { setContext(ci); setContextLoaded(true) }).catch(() => {
      // A stopped project's own API is unreachable, but the control plane still
      // serves the shell — fall back to the pathname (control has no match).
      const m = window.location.pathname.match(/^\/p\/([^/]+)/)
      setContext(m
        ? { mode: 'project', project: decodeURIComponent(m[1]) }
        : { mode: 'control' })
      setContextLoaded(true)
    })
  }, [])

  useEffect(() => { refreshContext() }, [refreshContext])

  // Back/Forward walk the panel history: the URL is the source of truth, so a
  // popstate re-derives the open tab — and the surface — instead of leaving the
  // view behind.
  useEffect(() => {
    const onPop = () => {
      const nextView = viewFromLocation() ?? 'talk'
      const isProjectPath = /^\/p\/[^/]+/.test(window.location.pathname)
      const st = window.history.state as { backToTalk?: boolean } | null
      setBackToTalk(!!st?.backToTalk && isProjectPath && nextView !== 'talk')
      if (nextView !== 'approvals') setFocusedElicitationId(null)
      viewRef.current = nextView
      setPanel(panelFromLocation())
      setView(nextView)
      notifyProjectScopeChanged()
      refreshContext()
    }
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [refreshContext])
  const [archived, setArchived] = useState<Set<string>>(new Set())
  // Input mode is remembered per reason worker (the @ target the message is
  // aimed at), defaulting to append; see INPUT_MODES_KEY / DEFAULT_INPUT_MODE.
  const [inputModes, setInputModes] = useState<Record<string, string>>(loadInputModes)
  // Bumped on each send; TalkView watches it to re-pin and scroll to the bottom
  // even if the user had scrolled up before sending.
  const [sendPulse, setSendPulse] = useState(0)
  // Diagnostic: the most recent send (timestamp + text) so, if the live stream
  // drops right after a send, we can tell whether the re-fetch brought it back.
  const lastSendRef = useRef<{ t: number; text: string } | null>(null)
  // SSE connection diagnostics: when the current stream opened, how long it had
  // been up when it errored, cumulative reconnect count, and last received
  // event time — enough to tell an intentional server close (readyState CLOSED)
  // apart from a network / proxy drop (CONNECTING) and see the drop cadence.
  const sseReconnectsRef = useRef(0)
  const sseLastEvtAtRef = useRef(0)
  // A bump asks the composer of ONE pane to take focus (normal-mode 'i', or a
  // mention clicked in a pane). Addressed to a pane, not a single global
  // counter: in split view both composers are mounted and the later one would
  // always win the focus steal.
  const focusPaneRef = useRef<0 | 1>(0)
  const [composerFocus, setComposerFocus] = useState<{ pane: 0 | 1; seq: number }>({ pane: 0, seq: 0 })
  const [filterWorkers, setFilterWorkers] = useState<Set<string>>(new Set())
  const [selectedEventId, setSelectedEventId] = useState<string | null>(null)
  const [selectedWorkerId, setSelectedWorkerId] = useState<string | null>(null)
  // A worker JSON config found on the clipboard, offered as a small prompt; on
  // confirm it opens the workers view with the prefilled create dialog.
  const [clipboardWorkerPrompt, setClipboardWorkerPrompt] = useState<Record<string, unknown> | null>(null)
  const [pendingWorkerCreate, setPendingWorkerCreate] = useState<{ raw: Record<string, unknown>; seq: number } | null>(null)
  // Workers created via the sidebar's quick-create flow: their first outgoing
  // user message carries an extra model-facing reminder to set the label from
  // the user's request. Ids are removed once that first send succeeds.
  const quickCreatedWorkersRef = useRef<Set<string>>(new Set())
  const clipboardSeenRef = useRef('')
  // Worker shown in an in-place detail overlay (opened from the talk view by
  // right-clicking a badge), without navigating to the workers view.
  const [detailOverlayId, setDetailOverlayId] = useState<string | null>(null)
  // Tab the overlay should open on (null = its default). Set beside the id so a
  // deep link ("Readme") and a plain open are the same state transition.
  const [detailOverlayTab, setDetailOverlayTab] = useState<WorkerDetailTab | null>(null)
  const [detailWidth, setDetailWidth] = useState<number>(detailDefaultWidth)
  const detailDraggedRef = useRef(false)
  // Selected talk worker(s), restored from the URL (?talk=id1,id2) so a refresh
  // re-establishes the same conversation.
  //
  // Split view keeps one selection per pane: the sidebar and the composer act
  // on the ACTIVE pane (see talkWorkers below), and the stream subscribes to
  // the union so neither pane loses its events.
  const [initialSplit] = useState<SavedSplit>(() => loadSplitState(projectBase))
  const [paneContents, setPaneContents] = useState<[PaneContent, PaneContent]>(() => [
    paneContentFromSaved(initialSplit.left),
    initialSplit.split ? paneContentFromSaved(initialSplit.right) : { kind: 'talk' },
  ])
  const [leftWorkers, setLeftWorkers] = useState<Set<string>>(() => {
    const saved = initialSplit
    // A remembered split restores both panes exactly. The URL only mirrors the
    // ACTIVE pane (?talk=), so using it here would overwrite the left pane with
    // the right pane's filter after a reload. A detail pane has no talk scope.
    if (saved.left.kind !== 'talk') return new Set()
    if (saved.split) return new Set(talkWorkersFromSaved(saved.left))
    const fromUrl = readTalkWorkersFromUrl()
    return fromUrl.size > 0 ? fromUrl : new Set(talkWorkersFromSaved(saved.left))
  })
  const [rightWorkers, setRightWorkers] = useState<Set<string>>(() =>
    new Set(initialSplit.split ? talkWorkersFromSaved(initialSplit.right) : []))
  const [split, setSplit] = useState(() => initialSplit.split)
  const [activePane, setActivePane] = useState<0 | 1>(() => initialSplit.activePane)
  // The reading position the single left pane hands to the remounted left
  // pane when a split opens from the jump-to-bottom button's split action.
  const [leftScrollRestore, setLeftScrollRestore] = useState<ScrollRestore | null>(null)
  // Key of the fullscreen surface (reply, table, diagram or file preview)
  // opening temporarily in the other pane from the single view: the split
  // remounts pane 0, which claims this request by the same key.
  const [pendingOtherFullscreenKey, setPendingOtherFullscreenKeyState] = useState<string | null>(null)
  const pendingOtherFullscreenKeyRef = useRef<string | null>(null)
  const setPendingOtherFullscreenKey = useCallback((key: string | null) => {
    pendingOtherFullscreenKeyRef.current = key
    setPendingOtherFullscreenKeyState(key)
  }, [])
  // Per-pane force-pin pulses (split action when already split).
  const [pinToLatestSignals, setPinToLatestSignals] = useState<[number, number]>([0, 0])
  // The single owner of normal-mode keyboard input: the sidebar selector or
  // one pane. Ctrl+W moves it; every key handler checks it. activePane stays
  // the last focused pane while the sidebar owns keys, so sidebar o/Enter
  // opens into the window the user came from (NERDTree's previous window).
  const [focusOwner, setFocusOwner] = useState<FocusOwner>(() => ((initialSplit.split && !isMobile) ? initialSplit.activePane : 0))
  const prevFocusOwnerRef = useRef<FocusOwner | null>(null)
  const focusPane = useCallback((pi: 0 | 1) => {
    setFocusOwner(prev => {
      if (prev !== pi) prevFocusOwnerRef.current = prev
      return pi
    })
    setActivePane(pi)
  }, [])
  const focusSidebar = useCallback(() => {
    // Sidebar focus is a window-level keyboard mode, not DOM focus. Drop any
    // pane DOM focus (notably the composer's non-editable focus sink) so its
    // capture listener cannot consume Escape before the sidebar sees it.
    const active = document.activeElement as HTMLElement | null
    if (active && active !== document.body && typeof active.blur === 'function') active.blur()
    setFocusOwner(prev => {
      if (prev !== 'sidebar') prevFocusOwnerRef.current = prev
      return 'sidebar'
    })
  }, [])
  const focusContext = useMemo<FocusContextValue>(() => ({
    owner: focusOwner,
    targetPane: activePane,
    focusPane,
    focusSidebar,
  }), [focusOwner, activePane, focusPane, focusSidebar])
  // The split as it is on screen: the two-pane layout is a desktop affordance,
  // and every routing decision below follows the same condition.
  const splitShown = split && !isMobile
  // The worker detail shown in the active pane, if that pane is a detail view.
  // Details can also be promoted into the single pane after closing the other
  // split pane; only the talk view renders panes at all.
  const activePaneIndex: 0 | 1 = splitShown ? activePane : 0
  const activeContent = paneContents[activePaneIndex]
  const activeDetail = view === 'talk' && activeContent.kind === 'detail' ? activeContent : null
  // Each pane's own back/forward trail. Left and right split panes record and
  // navigate independently; a talk entry remembers which worker set it showed.
  const [paneHistories, setPaneHistories] = useState<[PaneHistory, PaneHistory]>(() => [
    paneHistoryFor(paneViewEntry(paneContents[0], leftWorkers)),
    paneHistoryFor(split ? paneViewEntry(paneContents[1], rightWorkers) : null),
  ])
  // Record every view change in the pane that changed. Back/forward update the
  // pane state and its history index in the same batch, so the resulting
  // snapshot already matches the current entry and is not recorded again.
  useEffect(() => {
    if (view !== 'talk' || context.mode !== 'project' || panel) return
    const snapshots: [PaneViewEntry | null, PaneViewEntry | null] = [
      paneViewEntry(paneContents[0], leftWorkers),
      splitShown ? paneViewEntry(paneContents[1], rightWorkers) : null,
    ]
    setPaneHistories(prev => {
      const next: [PaneHistory, PaneHistory] = [prev[0], prev[1]]
      let changed = false
      for (const pi of [0, 1] as const) {
        if (pi === 1 && !splitShown) continue
        const entry = snapshots[pi]
        if (!entry) continue
        const pushed = paneHistoryPush(prev[pi], entry)
        if (pushed !== prev[pi]) {
          next[pi] = pushed
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [view, context.mode, panel, splitShown, paneContents, leftWorkers, rightWorkers])
  // Share of the row the left pane takes. The divider drag and the divider's
  // context menu write it; remembered with the rest of the arrangement.
  const [splitRatio, setSplitRatio] = useState(() => initialSplit.ratio)
  // Write the arrangement back on every change (split on/off, active pane, the
  // panes' share and each pane's filter), so reopening the app restores both
  // conversations. The ref marks which project the in-memory state belongs to:
  // on a project switch this effect is declared before the loader below, so it
  // skips the stale arrangement and never writes it under the new project's key.
  const splitSaveProjectRef = useRef(projectBase)
  useEffect(() => {
    if (!projectBase || splitSaveProjectRef.current !== projectBase) return
    saveSplitState({
      split, activePane, ratio: splitRatio,
      left: savedPaneFor(paneContents[0], leftWorkers),
      right: savedPaneFor(paneContents[1], rightWorkers),
    }, projectBase)
  }, [split, activePane, leftWorkers, rightWorkers, splitRatio, paneContents, projectBase])
  // One composer per pane (see ComposerState). The sidebar and @-mentions act on
  // the ACTIVE pane, so the aliases below follow it; each pane's TalkInput is
  // wired to its own entry explicitly.
  const [initialDrafts] = useState<SavedTalkDrafts>(loadTalkDrafts)
  const draftsSaveProjectRef = useRef(projectBase)
  const [composers, setComposers] = useState<[ComposerState, ComposerState]>(() => [
    { ...emptyComposer(), text: initialDrafts.panes[0] },
    { ...emptyComposer(), text: initialDrafts.panes[1] },
  ])
  // The pane everything reads from: the active one while split, the only one
  // otherwise (leaving split with the right pane active falls back to the left).
  const pane: 0 | 1 = splitShown ? activePane : 0
  // The pane a focus request means: the active split pane, or the single view.
  focusPaneRef.current = pane
  const focusComposer = useCallback(() => {
    setComposerFocus(prev => ({ pane: focusPaneRef.current, seq: prev.seq + 1 }))
  }, [])
  const composer = composers[pane]
  const input = composer.text
  const targets = composer.targets
  // Multi-select remembers the last explicitly chosen targets, so the first
  // send asks once and later ones reuse the answer.
  const [targetMemory, setTargetMemory] = useState<TargetMemory>(loadTargetMemory)
  // Which pane is showing the no-target prompt (null = none).
  const [targetPromptPane, setTargetPromptPane] = useState<0 | 1 | null>(null)
  const attachments = composer.attachments
  const mentionTarget = composer.mentionTarget
  const sending = composer.sending
  // The pane the controls act on. Everything below keeps reading `talkWorkers`
  // and calling `setTalkWorkers`, so switching panes redirects the sidebar, the
  // composer, its targets and drafts without touching each call site.
  const talkWorkers = splitShown && activePane === 1 ? rightWorkers : leftWorkers
  // What the sidebar highlights while the active pane shows a worker detail:
  // the detail's worker, not the hidden conversation underneath. Clicking a
  // row then swaps the detail via selectActiveDetailWorker below.
  const sidebarTalkWorkers = useMemo(
    () => activeDetail ? new Set([activeDetail.workerId]) : talkWorkers,
    [activeDetail, talkWorkers],
  )
  // Unread completion dots: a worker seen working that becomes idle (while not
  // currently open in the visible conversation) gets marked until clicked.
  const [unreadWorkers, setUnreadWorkers] = useState<Set<string>>(loadUnreadWorkers)
  useEffect(() => {
    setProjectStorage(UNREAD_WORKERS_KEY, JSON.stringify([...unreadWorkers]))
  }, [unreadWorkers])
  const clearWorkerUnread = useCallback((id: string) => {
    setUnreadWorkers(prev => {
      if (!prev.has(id)) return prev
      const next = new Set(prev)
      next.delete(id)
      return next
    })
  }, [])
  // Workers whose conversation is open right now (both panes in a split): a
  // completion there is already visible, and selecting a worker marks it read.
  const visibleWorkers = view === 'talk'
    ? (splitShown ? new Set([...leftWorkers, ...rightWorkers]) : talkWorkers)
    : filterWorkers
  const visibleWorkersRef = useRef(visibleWorkers)
  visibleWorkersRef.current = visibleWorkers
  const prevWorkingRef = useRef<Record<string, boolean> | null>(null)
  useEffect(() => {
    const prev = prevWorkingRef.current
    const next: Record<string, boolean> = {}
    const completed: string[] = []
    for (const w of workers) {
      const working = workerIsWorking(w)
      next[w.id] = working
      if (prev && prev[w.id] === true && !working && w.online !== false && !visibleWorkersRef.current.has(w.id)) {
        completed.push(w.id)
      }
    }
    prevWorkingRef.current = next
    if (completed.length > 0) {
      setUnreadWorkers(prevSet => {
        let changed = false
        const nextSet = new Set(prevSet)
        for (const id of completed) {
          if (!nextSet.has(id)) { nextSet.add(id); changed = true }
        }
        return changed ? nextSet : prevSet
      })
    }
  }, [workers])
  useEffect(() => {
    setUnreadWorkers(prev => {
      if (prev.size === 0) return prev
      let changed = false
      const next = new Set(prev)
      for (const id of prev) {
        if (visibleWorkersRef.current.has(id)) { next.delete(id); changed = true }
      }
      return changed ? next : prev
    })
  }, [view, talkWorkers, filterWorkers, leftWorkers, rightWorkers, splitShown])
  const paneRef = useRef({ split, activePane })
  paneRef.current = { split, activePane }
  // Stable on purpose: callbacks capture it once (useCallback deps hold their
  // own lists) and it still writes to whichever pane is active when called.
  const setTalkWorkers = useCallback((next: Set<string>) => {
    const pi: 0 | 1 = paneRef.current.split && paneRef.current.activePane === 1 ? 1 : 0
    if (pi === 1) setRightWorkers(next)
    else setLeftWorkers(next)
    // Selecting a talk worker while the active pane is the empty placeholder
    // (or file preview) turns that pane into the conversation view, so the
    // sidebar selector keeps working the same way it did before empty panes.
    setPaneContents(prev => {
      const cur = prev[pi]
      if (cur.kind === 'talk') {
        // Selecting a worker (or any non-empty selection) fulfils the awaiting
        // prompt; a clear-to-empty leaves the prompt in place.
        if (!cur.awaiting || next.size === 0) return prev
        return pi === 0 ? [{ kind: 'talk' }, prev[1]] : [prev[0], { kind: 'talk' }]
      }
      if (cur.kind === 'detail') return prev
      return pi === 0 ? [{ kind: 'talk' }, prev[1]] : [prev[0], { kind: 'talk' }]
    })
  }, [])
  const setPaneContent = useCallback((pi: 0 | 1, next: PaneContent) => {
    setPaneContents(prev => {
      const cur = prev[pi]
      if (next.kind === 'talk') {
        const nextAwaiting = !!next.awaiting
        const curAwaiting = cur.kind === 'talk' && !!cur.awaiting
        if (cur.kind === 'talk' && curAwaiting === nextAwaiting) return prev
        const talk: PaneContent = nextAwaiting ? { kind: 'talk', awaiting: true } : { kind: 'talk' }
        return pi === 0 ? [talk, prev[1]] : [prev[0], talk]
      }
      if (next.kind === 'detail' && cur.kind === 'detail' && cur.workerId === next.workerId && cur.tab === next.tab) return prev
      if (next.kind === 'files' && cur.kind === 'files') return prev
      if (next.kind === 'empty' && cur.kind === 'empty') return prev
      return pi === 0 ? [next, prev[1]] : [prev[0], next]
    })
    if (next.kind !== 'talk') {
      // A non-talk view replaces the pane's conversation: drop its selection
      // and draft instead of keeping them hidden underneath.
      if (pi === 0) setLeftWorkers(new Set())
      else setRightWorkers(new Set())
      setComposers(prev => {
        const empty = emptyComposer()
        return pi === 0 ? [empty, prev[1]] : [prev[0], empty]
      })
      setTargetPromptPane(prev => (prev === pi ? null : prev))
    }
  }, [])
  const setPaneDetail = useCallback((pi: 0 | 1, detail: PaneDetail | null) => {
    setPaneContent(pi, detail
      ? { kind: 'detail', workerId: detail.workerId, ...(detail.tab ? { tab: detail.tab } : {}) }
      : { kind: 'talk' })
  }, [setPaneContent])
  const patchComposer = useCallback((pane: 0 | 1, patch: Partial<ComposerState>) => {
    setComposers((prev) => {
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], ...patch }
      return next
    })
  }, [])
  const setPaneInput = useCallback((pane: 0 | 1, v: string | ((prev: string) => string)) => {
    setComposers((prev) => {
      const text = typeof v === 'function' ? v(prev[pane].text) : v
      if (text === prev[pane].text) return prev
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], text }
      return next
    })
  }, [])
  const setPaneAttachments = useCallback((pane: 0 | 1, v: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => {
    setComposers((prev) => {
      const attachments = typeof v === 'function' ? v(prev[pane].attachments) : v
      if (attachments === prev[pane].attachments) return prev
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], attachments }
      return next
    })
  }, [])
  const quickDraft0 = useMemo(() => ({
    text: composers[0].text,
    setText: (text: string) => setPaneInput(0, text),
  }), [composers[0].text, setPaneInput])
  const quickDraft1 = useMemo(() => ({
    text: composers[1].text,
    setText: (text: string) => setPaneInput(1, text),
  }), [composers[1].text, setPaneInput])
  const setInput = useCallback((v: string | ((prev: string) => string)) => setPaneInput(paneRef.current.activePane, v), [setPaneInput])
  const setTargets = useCallback((v: string[]) => patchComposer(paneRef.current.activePane, { targets: v }), [patchComposer])
  // The no-target prompt's answer: a pick becomes the target (and is
  // remembered for the next multi view). The prompt itself is shown whenever
  // the target set is empty, so there is no dismissal to record.
  const resolveTargetPrompt = useCallback((picked: string | null) => {
    setTargetPromptPane(null)
    if (!picked) return
    const next = Array.from(new Set([...targets, picked]))
    setTargets(next)
    const mem = { targets: next, dismissed: true }
    setTargetMemory(mem)
    setProjectStorage(TARGET_MEMORY_KEY, JSON.stringify(mem))
  }, [targets, setTargets])
  const setAttachments = useCallback((v: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => setPaneAttachments(paneRef.current.activePane, v), [setPaneAttachments])
  const setMentionTarget = useCallback((v: string) => patchComposer(paneRef.current.activePane, { mentionTarget: v }), [patchComposer])
  const setSending = useCallback((v: boolean) => patchComposer(paneRef.current.activePane, { sending: v }), [patchComposer])
  // Desktop: the sidebar can be hidden (the pattern logo hides it; the header's
  // left button restores it). Persisted like the other UI prefs.
  const loadSidebarHidden = (): boolean => getProjectStorage('niq-sidebar-hidden') === '1'
  const [sidebarHidden, setSidebarHiddenState] = useState<boolean>(loadSidebarHidden)
  const [sidebarWidthPx, setSidebarWidthPx] = useState(258)
  const [sidebarResizing, setSidebarResizing] = useState(false)
  // Collapsing and revealing are pure slides: the sidebar stays mounted and is
  // pulled out of the flex row by its own width (negative margin), so there is
  // no mount/unmount cost, no enter-frame delay, and reversing mid-flight lets
  // the CSS transition run back from its current position. Its content keeps
  // its width throughout, so nothing rewraps and the composer-alignment
  // measurement stays valid.
  const setSidebarHidden = useCallback((v: boolean) => {
    setSidebarHiddenState(v)
    setProjectStorage('niq-sidebar-hidden', v ? '1' : '0')
  }, [])
  // ⌘B on macOS (Ctrl+B elsewhere) folds the sidebar away and back -- the same
  // toggle the header button and the edge chevron drive. Only in the desktop
  // shell: in a browser tab ⌘B belongs to the browser (bookmarks bar) and is
  // not reliably cancellable. A dialog owns the keyboard while it is open.
  //
  // Ctrl+B is NOT a sidebar shortcut on macOS: it is the shell's (Emacs-style)
  // "move the caret back" edit key, which the composer relies on. One modifier
  // per platform, matching the other cmd/Ctrl gestures in the UI.
  useEffect(() => {
    if (!isDesktopShell()) return
    const mac = isMacPlatform()
    const onKey = (e: KeyboardEvent) => {
      if (!(mac ? e.metaKey : e.ctrlKey) || e.altKey || e.shiftKey) return
      // On macOS a Ctrl chord must fall through even if Cmd is also held.
      if (mac && e.ctrlKey) return
      if (e.key.toLowerCase() !== 'b') return
      if (document.querySelector('[role="dialog"]')) return
      e.preventDefault()
      setSidebarHidden(!sidebarHidden)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [sidebarHidden, setSidebarHidden])
  // Talk view settings (moved from TalkView's header to the sidebar), persisted
  // to localStorage so they survive reloads / new sessions. One copy per pane:
  // the two conversations of a split do not share a font size or a column
  // width, and changing one pane's settings leaves the other alone.
  const [paneViewSettings, setPaneViewSettings] = useState<[ViewSettings, ViewSettings]>(() => {
    const single = loadSingleViewSettings()
    return splitShown ? loadSplitViewSettings(single) : [single, single]
  })
  // The settings setter is used from long-lived closures (the wheel handler),
  // so it reads the active layout through a ref rather than a stale dependency.
  const splitModeRef = useRef(splitShown)
  splitModeRef.current = splitShown
  const updatePaneViewSettings = useCallback((pi: 0 | 1, patch: Partial<ViewSettings> | ((vs: ViewSettings) => ViewSettings)) => {
    setPaneViewSettings((prev) => {
      const next: [ViewSettings, ViewSettings] = [prev[0], prev[1]]
      next[pi] = typeof patch === 'function' ? patch(prev[pi]) : { ...prev[pi], ...patch }
      if (splitModeRef.current) saveSplitViewSettings(next[0], next[1])
      else saveSingleViewSettings(next[0])
      return next
    })
  }, [])
  // The active pane's settings: what the sidebar and the shared controls read
  // and write. Rendered panes use their own copy directly (see talkPane).
  const viewSettings = paneViewSettings[pane]
  const [fullscreenProfiles, setFullscreenProfiles] = useState(loadFullscreenProfiles)
  const updateFullscreenProfile = useCallback((kind: FullscreenProfileKind, patch: Partial<FullscreenReaderProfile>) => {
    setFullscreenProfiles((prev) => {
      const next = { ...prev, [kind]: normalizeFullscreenProfile({ ...prev[kind], ...patch }) }
      setProjectStorage(FULLSCREEN_PROFILE_KEYS[kind], JSON.stringify(next[kind]))
      return next
    })
  }, [])
  const fullscreenProfilesRef = useRef(fullscreenProfiles)
  fullscreenProfilesRef.current = fullscreenProfiles
  // Shared with the sidebar (the rows) and the composer (whether a lone target
  // may be configured). Persisted like the other selector preferences.
  const [workerSelectMode, setWorkerSelectMode] = useState<WorkerSelectMode>(loadWorkerSelectMode)
  // The worker a single-selection sidebar has fixed on, if exactly one.
  const singleTalkWorker = workerSelectMode === 'single' && talkWorkers.size === 1 ? [...talkWorkers][0] : ''
  useEffect(() => { saveWorkerSelectMode(workerSelectMode) }, [workerSelectMode])
  // Single mode means one: switching from multi (or restoring a multi
  // selection while in single) keeps the first worker picked and drops the
  // rest, in both panes -- otherwise "single" is only a label on a set of
  // several.
  useEffect(() => {
    if (workerSelectMode !== 'single') return
    const trim = (set: Set<string>) => {
      if (set.size <= 1) return set
      const first = [...set][0]
      return new Set([first])
    }
    setLeftWorkers(trim)
    setRightWorkers(trim)
    const active = trim(splitShown && activePane === 1 ? rightWorkers : leftWorkers)
    writeTalkWorkersToUrl(active)
    if (active.size === 1) setMentionTarget([...active][0])
    // Only on the mode itself: later pane switches already see trimmed sets.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workerSelectMode])
  // One draft per worker in single mode: switching conversations swaps the
  // composer's text, so a half-written message follows the worker it was meant
  // for (and comes back when you return). Multi mode keeps the one shared draft.
  const talkDraftsRef = useRef<Record<string, string>>(initialDrafts.byWorker)
  const draftOwnerRef = useRef('')
  useLayoutEffect(() => {
    // Split view has a composer per pane: each keeps its own text, so there is
    // nothing to swap between panes.
    if (splitShown) return
    if (workerSelectMode !== 'single') {
      if (draftOwnerRef.current) {
        if (input) talkDraftsRef.current[draftOwnerRef.current] = input
        else delete talkDraftsRef.current[draftOwnerRef.current]
      }
      draftOwnerRef.current = ''
      return
    }
    const prev = draftOwnerRef.current
    const next = singleTalkWorker
    if (prev === next) {
      // Same owner while typing (or right after a restore): keep its saved
      // draft current before the persistence effect below runs.
      if (next) {
        if (input) talkDraftsRef.current[next] = input
        else delete talkDraftsRef.current[next]
      }
      return
    }
    if (prev) {
      if (input) talkDraftsRef.current[prev] = input
      else delete talkDraftsRef.current[prev]
    }
    draftOwnerRef.current = next
    setInput(next ? talkDraftsRef.current[next] ?? '' : '')
  }, [workerSelectMode, singleTalkWorker, input, split])
  // Persist the draft cache after every edit / conversation switch / split move.
  // The project guard keeps a project switch from writing the old project's
  // drafts under the new project's storage scope.
  useEffect(() => {
    if (!projectBase || draftsSaveProjectRef.current !== projectBase) return
    saveTalkDrafts({
      byWorker: { ...talkDraftsRef.current },
      panes: [composers[0].text, composers[1].text],
    })
  }, [composers[0].text, composers[1].text, splitShown, workerSelectMode, singleTalkWorker, input, projectBase])
  // Single mode shows one conversation at a time, but switching back should
  // land where you left. Up to MAX_OPEN_TALK_VIEWS worker views stay mounted
  // (hidden) with their own scroll position, open runs and full-screen reader,
  // most recently used first. The stream stays subscribed to all of them, so a
  // switch between cached workers does not reconnect.
  const [openTalkViews, setOpenTalkViews] = useState<string[]>([])
  useEffect(() => {
    if (!KEEP_TALK_VIEWS || !singleTalkWorker) return
    setOpenTalkViews(prev => {
      if (prev[0] === singleTalkWorker) return prev
      return [singleTalkWorker, ...prev.filter(id => id !== singleTalkWorker)].slice(0, MAX_OPEN_TALK_VIEWS)
    })
  }, [singleTalkWorker])
  // Leaving single mode drops the cache (its views are not rendered anyway) so
  // hidden conversations cannot grow without bound.
  useEffect(() => {
    if (workerSelectMode === 'single') return
    setOpenTalkViews(prev => (prev.length ? [] : prev))
  }, [workerSelectMode])
  // Which conversation views are mounted: every cached worker in single mode
  // (the active one first), or the one combined view.
  const talkViewIds = KEEP_TALK_VIEWS && workerSelectMode === 'single' && singleTalkWorker
    ? [singleTalkWorker, ...openTalkViews.filter(id => id !== singleTalkWorker)].slice(0, MAX_OPEN_TALK_VIEWS)
    : ['']
  // Per-pane writers, so a pane's own header popover edits only that pane.
  const toggleViewSettingFor = useCallback((pi: 0 | 1, k: ViewSettingKey) => {
    updatePaneViewSettings(pi, vs => ({ ...vs, [k]: !vs[k] }))
  }, [updatePaneViewSettings])
  // Font size is a choice rather than a switch, so it has its own setter (and
  // skips toggleViewSetting, whose boolean flip would corrupt the multiplier).
  const setFontScaleFor = useCallback((pi: 0 | 1, fontScale: number) => {
    updatePaneViewSettings(pi, { fontScale })
  }, [updatePaneViewSettings])
  // The conversation column's width, a choice like the text size.
  const setTalkWidthFor = useCallback((pi: 0 | 1, talkWidth: number) => {
    updatePaneViewSettings(pi, { talkWidth })
  }, [updatePaneViewSettings])
  // Stable per-pane callbacks for the memoized conversation view; otherwise a
  // composer keystroke in App would recreate these closures and re-render the
  // whole timeline.
  const paneViewSettingApi = useMemo(() => ([0, 1] as const).map(pi => ({
    onToggleViewSetting: (k: ViewSettingKey) => toggleViewSettingFor(pi, k),
    onFontScale: (n: number) => setFontScaleFor(pi, n),
    onTalkWidth: (n: number) => setTalkWidthFor(pi, n),
  })), [toggleViewSettingFor, setFontScaleFor, setTalkWidthFor])
  // The sidebar (which acts on the active pane) uses the aliases.
  const toggleViewSetting = (k: ViewSettingKey) => toggleViewSettingFor(pane, k)
  const setFontScale = (n: number) => setFontScaleFor(pane, n)
  const setTalkWidth = (n: number) => setTalkWidthFor(pane, n)
  // Cmd/Ctrl + wheel over the conversation (or the full-screen reader, which
  // portals out of the view but keeps this state) scales the reading text the
  // same way the view-settings popover does, only continuously — and each
  // surface has its own size. A trackpad emits a burst of small deltas, so they
  // are accumulated and committed once a frame, which keeps a single gesture
  // from racing through the whole range. Diagrams own their own Cmd+wheel zoom
  // and are left alone.
  // The wheel listener is registered once, so it reads the current settings and
  // the active pane through refs.
  const paneViewSettingsRef = useRef(paneViewSettings)
  paneViewSettingsRef.current = paneViewSettings
  const activeViewPaneRef = useRef<0 | 1>(0)
  activeViewPaneRef.current = pane
  useEffect(() => {
    let acc = 0
    let raf = 0
    // Which size this gesture is changing: the reader that received the wheel
    // and, for a full-screen reader, whether it is the narrow split-pane suite
    // or the wide app/single-pane suite.
    let profileKind: FullscreenProfileKind | null = null
    let targetPane: 0 | 1 = 0
    const flush = () => {
      raf = 0
      const delta = acc
      acc = 0
      if (!delta) return
      const vs = paneViewSettingsRef.current[targetPane]
      if (vs.wheelZoom === false) return
      const current = (profileKind
        ? fullscreenProfilesRef.current[profileKind].fontScale
        : vs.fontScale) ?? 1
      const next = Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, Math.round(current * Math.exp(-delta * 0.0018) * 100) / 100))
      if (Math.abs(next - current) < 0.005) return
      if (profileKind) updateFullscreenProfile(profileKind, { fontScale: next })
      else updatePaneViewSettings(targetPane, { fontScale: next })
    }
    const onWheel = (e: WheelEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return
      const target = e.target as Element | null
      if (target?.closest?.('.niq-mermaid-zone')) return
      const zone = target?.closest?.('[data-font-zoom]')
      if (!zone) return
      const full = zone.getAttribute('data-font-zoom') === 'fullscreen'
      profileKind = full
        ? (zone.getAttribute('data-fullscreen-profile') === 'narrow' ? 'narrow' : 'wide')
        : null
      // The pane the wheel is over (a pane carries its index); the full-screen
      // reader portals out of the pane tree, and the press that opened it made
      // its pane active, so that one is the fallback.
      const paneEl = zone.closest('[data-pane]')
      targetPane = paneEl ? (paneEl.getAttribute('data-pane') === '1' ? 1 : 0) : activeViewPaneRef.current
      // Also stops the browser's own page zoom, which Cmd+wheel would trigger.
      // Keep swallowing the gesture over the reading surface even when the
      // font-resize shortcut is off, so the browser zoom doesn't become the
      // accidental resize instead.
      e.preventDefault()
      if (paneViewSettingsRef.current[targetPane].wheelZoom === false) return
      acc += e.deltaY
      if (!raf) raf = requestAnimationFrame(flush)
    }
    document.addEventListener('wheel', onWheel, { passive: false, capture: true })
    return () => {
      document.removeEventListener('wheel', onWheel, true)
      if (raf) cancelAnimationFrame(raf)
    }
    // updatePaneViewSettings is a stable closure over the state setter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  	const [traceFilter, setTraceFilter] = useState('')
  // The event currently shown in the detail panel. In the normal case it is
  // the row selected in the events list (selectedEventId); a one-shot
  // request_id lookup swaps it to the paired event (e.g. a tool call → its
  // request.* answer), which may not be in the loaded list. detailStack holds
  // the back-navigation history of that swap.
  const [detailEvt, setDetailEvt] = useState<EventPayload | null>(null)
  const [detailStack, setDetailStack] = useState<EventPayload[]>([])
  // Which side of the filtered workers' traffic to show: sent (they are the
  // source) / received (they are target or recipient). Both by default, which
  // matches the unfiltered-by-role behavior.
  const [filterRoles, setFilterRoles] = useState<Set<string>>(new Set(['sent', 'received']))

  const listRef = useRef<HTMLDivElement>(null)
  // Anchors the events list across a prepend (the talk panes anchor themselves).
  const pendingAnchorRef = useRef<ScrollAnchor | null>(null)
  const autoScrollRef = useRef(true)
  const sentinelRef = useRef<HTMLDivElement>(null)
  // Last scrollTop of the events list, to detect a manual up-scroll (the one
  // thing that turns the sticky follow switch off).
  const prevEventsScrollRef = useRef(0)
  // True briefly after a user gesture on the events scroller; only such a
  // gesture may turn the follow switch OFF (see TalkView for the rationale —
  // the follow-loop's programmatic re-pins must never look like a manual
  // scroll-up).
  const eventsManualRef = useRef(false)
  const eventsManualTimerRef = useRef(0)
  const markEventsManual = useCallback(() => {
    eventsManualRef.current = true
    window.clearTimeout(eventsManualTimerRef.current)
    eventsManualTimerRef.current = window.setTimeout(() => { eventsManualRef.current = false }, 400)
  }, [])
  // Mirrors autoScrollRef for rendering: the scroll-to-bottom button shows
  // while the list isn't pinned to the bottom.
  const [eventsAtBottom, setEventsAtBottom] = useState(true)

  // ── Mode: control (no project attached) vs project. In control mode only the
  // projects surface is usable; talk/events/workers need an attached project, so
  // they are hidden and their SSE + polling are disabled. The control plane
  // serves everything on its own origin — a project WebUI is reached through it
  // at /p/<id>/ — so project management APIs live at the root (CONTROL) while a
  // project's own APIs carry the /p/<id> base (see services/api.ts).
  const mode = context.mode

  // First-run guide. The gateway owns the two flags (done / skipped); the
  // control surface is the only one that asks, and it shows the guide while
  // both are false. Finishing applies the chosen default view and reloads, so
  // the sidebar (which reads its grouping at mount) picks it up.
  const [onboarding, setOnboarding] = useState<OnboardingState | null>(null)
  useEffect(() => {
    if (mode !== 'control') return
    let alive = true
    fetchOnboarding()
      .then((st) => { if (alive) setOnboarding(st) })
      .catch(() => { /* an older gateway without the endpoint: no guide */ })
    return () => { alive = false }
  }, [mode])
  const showFirstRun = !!onboarding && !onboarding.done && !onboarding.skipped && mode === 'control' && !panel
  const finishOnboarding = async (viewMode: 'resident' | 'task', projectId?: string) => {
    try {
      const raw = getProjectStorage('niq-sidebar-worker-filter', projectId ?? '')
      const f = raw ? JSON.parse(raw) : {}
      setProjectStorage('niq-sidebar-worker-filter', JSON.stringify({ ...f, groupBy: viewMode === 'task' ? 'workspace' : 'none' }), projectId)
    } catch { /* ignore storage failure */ }
    const next: OnboardingState = { done: true, skipped: false }
    setOnboarding(next)
    try { await updateOnboarding(next) } catch { /* the guide is local until told otherwise */ }
    // Land in the project the guide just created (it is started by the create
    // call). Without one, reload back to the projects page as before.
    if (projectId) { openProject(projectId); return }
    window.location.reload()
  }

  // selectPanel opens a management tab in place — you keep the project you are
  // in while checking its providers or templates — but records the tab in the
  // URL (?panel=<tab>), so the address always says which surface is showing and
  // reload / back behave like pages. Leaving the panels drops the parameter
  // again.
  // Stable so the memoized Sidebar is not invalidated by a fresh callback on
  // every App render (App re-renders on each live timeline event).
  const selectPanel = useCallback((next: Panel) => {
    setBackToTalk(false)
    setPanel(next)
    pushLocation(next, null)
  }, [])

  const projectName = context.project
  // Where the control page came from, if any: carried in ?from= by the footer
  // jump so its own footer can offer a direct way back.
  const fromProject = new URLSearchParams(window.location.search).get('from')

  // Surface switches stay inside this SPA: pushState moves the URL between the
  // control route and a project route, then context is re-read so mode, API
  // base and all the mode-keyed polling/SSE follow the new path. No reload.
  const openResources = useCallback(() => {
    // Carry the project we came from so the control page can offer a direct
    // way back in its footer.
    const from = projectName ? '?from=' + encodeURIComponent(projectName) : ''
    setBackToTalk(false)
    setFocusedElicitationId(null)
    window.history.pushState({ spa: true }, '', CONTROL + '/' + from)
    notifyProjectScopeChanged()
    setPanel(null)
    refreshContext()
  }, [refreshContext, projectName])

  const openProject = useCallback((id: string) => {
    window.history.pushState({ spa: true }, '', projectPath(id))
    notifyProjectScopeChanged()
    setBackToTalk(false)
    setFocusedElicitationId(null)
    setPanel(null)
    viewRef.current = 'talk'
    setView('talk')
    refreshContext()
  }, [refreshContext])

  const returnToProject = useCallback(() => {
    if (fromProject) openProject(fromProject)
  }, [fromProject, openProject])
  // Page title: just the attached project name when there is one.
  useEffect(() => {
    document.title = projectName || 'niq'
  }, [projectName])

  // Is the attached project actually running? Polled from the control plane
  // (independent of this page's own backend, which is exactly what dies when
  // the project stops). undefined = unknown (first poll pending or control
  // unreachable) — the banner stays hidden so a healthy page never flashes it.
  const [projRunning, setProjRunning] = useState<boolean | undefined>(undefined)
  const [startingProj, setStartingProj] = useState(false)
  const [startProjErr, setStartProjErr] = useState('')
  usePolling<ProjectInfo[]>(CONTROL + '/api/projects', 5000, (list) => {
    if (mode !== 'project' || !projectName) return
    if (panel) return
    const p = list.find((x: ProjectInfo) => x.id === projectName)
    setProjRunning(p ? !!p.running : false)
  }, mode === 'project' && projectName !== '')

  // Start the current project from a stale page: the start call blocks until
  // the project's WebUI is listening, so a successful return only needs the
  // page reloaded — this page is already the project's own URL (/p/<id>/ when
  // it is reached through the control plane).
  const startCurrentProject = async () => {
    if (!projectName || startingProj) return
    setStartingProj(true)
    setStartProjErr('')
    try {
      await startProject(projectName)
      window.location.reload()
    } catch (e) {
      setStartProjErr((e as Error)?.message || 'start failed')
    }
    setStartingProj(false)
  }

  // Provider onboarding: a project cannot start without a usable provider and a
  // fresh install has none, so the control plane says so up front and offers the
  // jump to the providers panel instead of letting the user hit the error on
  // create/start. null = not checked yet (no banner, so a healthy install never
  // flashes one). Checked on landing and whenever the panels close — saving in
  // the providers panel is exactly how this flips to usable — but not while it
  // is open, where the user is already editing the very thing.
  const [providerReady, setProviderReady] = useState<boolean | null>(null)
  useEffect(() => {
    if (mode !== 'control' || panel === 'providers') return
    let alive = true
    fetchProviders()
      .then((cfg) => { if (alive) setProviderReady(providersUsable(cfg)) })
      // A provider.json that cannot be read or parsed fails the GET: that is
      // precisely the "config is invalid" case this banner exists for.
      .catch(() => { if (alive) setProviderReady(false) })
    return () => { alive = false }
  }, [mode, panel])

  // Archived workers: hidden from the worker selector by default; toggled from
  // the workers view. State lives in the project's stream definitions.
  useEffect(() => {
    if (mode !== 'project') { setArchived(new Set()); return }
    fetchArchived()
      .then((list) => setArchived(new Set(list)))
      .catch(() => setArchived(new Set()))
  }, [projectBase, mode])

  const toggleArchived = useCallback(async (id: string) => {
    const next = !archived.has(id)
    try {
      const list = await apiSetArchived(id, next)
      setArchived(new Set(list))
    } catch {}
  }, [archived])

  // Shared view switch. `back` is true only for dedicated jumps out of the
  // conversation; sidebar/manual switches leave it false.
  const showView = useCallback((v: ViewMode, back: boolean, focusId: string | null) => {
    setBackToTalk(v !== 'talk' && back)
    setFocusedElicitationId(v === 'approvals' ? focusId : null)
    viewRef.current = v
    setPanel(null)
    setView(v)
    pushLocation(null, v, v !== 'talk' && back)
    setSidebarOpen(false)
  }, [])

  // Manual view switching from the sidebar (or any ordinary navigation): no
  // "Back to Talk" affordance is carried to the destination.
  const selectView = useCallback((v: ViewMode) => {
    showView(v, false, null)
  }, [showView])

  // A dedicated in-conversation entry point (approval item, trace link, …):
  // preserve the back affordance only when the jump really starts in Talk.
  const jumpFromTalk = useCallback((v: ViewMode, focusId: string | null = null) => {
    showView(v, viewRef.current === 'talk', focusId)
  }, [showView])

  const openAllApprovals = useCallback(() => {
    jumpFromTalk('approvals', null)
  }, [jumpFromTalk])

  const openApprovalElicitation = useCallback((id: string) => {
    jumpFromTalk('approvals', id)
  }, [jumpFromTalk])

  // ── SSE stream key ──
  // The SSE is a *project-level* subscription to the event stream. It
  // reconnects (rebuilding the timeline) whenever the stream's filter actually
  // changes: the events view's worker/trace filter, or the talk view's selected
  // conversation worker(s). Selecting a talk worker therefore tears down and
  // re-establishes the stream scoped to that worker server-side — the events
  // array holds only that conversation, so the newest-N trim can never drop it
  // and the earlier client-side re-scope fetch is unnecessary.
  // Each pane's stream follows its own pane's switches (response-only changes
  // the subscription's types, streaming the excluded deltas). The events view
  // lives on the left instance and is a single view, so it reads the left copy.
  const leftVS = paneViewSettings[0]
  const rightVS = paneViewSettings[1]
  const leftTalkSuffix = (leftVS.responseOnly ? '-ro' : '') + (leftVS.streamingMode ? '-live' : '') + (leftVS.collapseEvents ? '-fold' : '')
  const rightTalkSuffix = (rightVS.responseOnly ? '-ro' : '') + (rightVS.streamingMode ? '-live' : '') + (rightVS.collapseEvents ? '-fold' : '')

  // The talk view's conversation scope: the workers the user picked in the
  // sidebar (worker_id OR target OR recipient — the same envelope semantics as
  // TalkView's relevantEvents and the backend's workerMatchesAny). In single
  // mode every open conversation view stays in scope, so switching between
  // them does not reconnect the stream. An empty selection is NOT "every talk
  // partner": expanding it to the whole roster made the server build one
  // `worker IN (…)` branch per worker, which overran SQLite's bind-variable
  // limit once a project had enough workers and broke the stream. No selection
  // now means no worker filter at all — TalkView's relevantEvents still drops
  // out-of-conversation rows locally.

  // The stream handler runs below the notifications hook's declaration order,
  // so it reaches it through a ref: a terminal response (a reply that asked
  // for no tool calls) announces itself when it arrives live.
  const announceResponseRef = useRef<(evt: EventPayload, onOpen: () => void) => void>(() => {})

  // The talk view's blacklist of "invisible" events. It is deliberately short
  // (a blacklist, not a whitelist): anything not named here reaches the
  // timeline, so a newly added event type shows up without touching this list.
  // Streaming deltas are hidden unless streaming is on, because the live stream
  // needs them to render in-flight thinking/text while history never does.
  // request.progressed is NOT excluded: it is durable process info fetched in
  // both modes and folded into the running tool's card.
	const leftTalkExclude: string[] = leftVS.streamingMode ? [] : TALK_EXCLUDE
  const rightTalkExclude: string[] = rightVS.streamingMode ? [] : TALK_EXCLUDE

  // ── One timeline per pane ──
  // Split view runs the talk pipeline twice: each pane has its own SSE
  // subscription, event list, paging cursor and live-window cap (see
  // useTimelineStream), so neither can page, trim or scroll the other. The
  // events view runs on the first instance; the single talk view is the first
  // instance alone.
  // The events list's stream identity: also its React key, since its rows are
  // not re-scoped in place.
  const eventsStreamKey = 'events-' + [...filterWorkers].sort().join(',') + '-' + [...filterRoles].sort().join(',') + '-' + traceFilter
  // Single mode keeps its cached conversations in the subscription, so switching
  // between them does not reconnect (see openTalkViews).
  const leftScopeSet = useMemo(() => {
    if (!KEEP_TALK_VIEWS || workerSelectMode !== 'single' || !singleTalkWorker) return leftWorkers
    const ids = new Set(leftWorkers)
    for (const id of openTalkViews) ids.add(id)
    return ids
  }, [workerSelectMode, singleTalkWorker, leftWorkers, openTalkViews])
  const leftScope = useMemo(() => [...leftScopeSet].sort(), [leftScopeSet])
  const rightScope = useMemo(() => [...rightWorkers].sort(), [rightWorkers])
  const talkHistoryOpts = useCallback((scope: string[], responseOnly: boolean, scopeTypes: string[] = []) => ({
    workers: scope,
    workerTypes: scopeTypes,
    types: responseOnly ? [...RESPONSE_ONLY_TYPES] as string[] : [],
    exclude: TALK_EXCLUDE,
  }), [])
  // Every instance subscribes to the same project; what differs is the scope.
  const streamEnabled = mode === 'project' && !!projectName && projRunning !== false && !panel
  const terminalAnnouncedRef = useRef<Set<string>>(new Set())
  // A response notification lands on the worker that answered. If a split
  // pane already shows that worker, focus that pane instead of replacing the
  // active pane; otherwise open it in the active pane (the first pane in a
  // single view). Matching walks the panes left-to-right, so more panes later
  // follow the same rule.
  const notificationOpenRef = useRef<(workerId: string) => void>(() => {})
  notificationOpenRef.current = (workerId: string) => {
    const panes: Set<string>[] = splitShown ? [leftWorkers, rightWorkers] : [talkWorkers]
    const existing = panes.findIndex((set) => set.has(workerId))
    if (existing >= 0 && splitShown) {
      focusPane(existing as 0 | 1)
    } else {
      // A detail covering the active pane would hide the conversation we are
      // about to open; close it so the reply is actually visible.
      if (activeDetail) setPaneDetail(activePaneIndex, null)
      selectOnlyWorker(workerId)
    }
    clearWorkerUnread(workerId)
    selectView('talk')
  }
  // Two panes can receive the same reply; announce a turn once.
  const onTerminalReply = useCallback((evt: EventPayload) => {
    if (terminalAnnouncedRef.current.has(evt.id)) return
    terminalAnnouncedRef.current.add(evt.id)
    announceResponseRef.current(evt, () => notificationOpenRef.current(evt.worker_id))
  }, [])
  const onTimelineRebuilt = useCallback(() => {
    setSelectedEventId(null)
    setDetailEvt(null)
    setDetailStack([])
  }, [])
  const streamDefaults = {
    base: projectBase,
    humanId,
    trimHigh: TRIM_HIGH,
    trimLow: TRIM_LOW,
    onTerminalReply,
    onRebuild: onTimelineRebuilt,
    recentSend: () => lastSendRef.current,
  }
  // With no worker picked, talk shows every conversation partner -- scoped
  // server-side by worker type rather than by sending an empty worker list
  // (which means "every event", noise from bridge/host/pi workers included).
  // The server resolves the type list to ids when the stream connects, so a
  // later change in the partner roster bumps a version to reconnect; the first
  // roster load is only the baseline and does not reconnect on open.
  const partnerRoster = useMemo(
    () => talkRoster.filter(w => isTalkPartnerType(w.type)).map(w => w.id).sort().join(','),
    [talkRoster],
  )
  const partnerRosterRef = useRef<string | null>(null)
  const [partnerRosterVersion, setPartnerRosterVersion] = useState(0)
  useEffect(() => {
    if (!partnerRoster) return
    if (partnerRosterRef.current === null) { partnerRosterRef.current = partnerRoster; return }
    if (partnerRosterRef.current !== partnerRoster) {
      partnerRosterRef.current = partnerRoster
      setPartnerRosterVersion(v => v + 1)
    }
  }, [partnerRoster])
  const leftTalkTypes = view === 'talk' && leftScope.length === 0 ? [...TALK_PARTNER_TYPES] as string[] : undefined
  const rightTalkTypes = view === 'talk' && rightScope.length === 0 ? [...TALK_PARTNER_TYPES] as string[] : undefined
  const leftRosterSuffix = leftTalkTypes ? '-r' + partnerRosterVersion : ''
  const rightRosterSuffix = rightTalkTypes ? '-r' + partnerRosterVersion : ''
  const leftStream = useTimelineStream({
    ...streamDefaults,
    enabled: streamEnabled,
    workers: view === 'events' ? [...filterWorkers] : leftScope,
    workerTypes: leftTalkTypes,
    roles: view === 'events' ? [...filterRoles] : undefined,
    trace: view === 'events' ? traceFilter : undefined,
    types: view === 'talk' && leftVS.responseOnly ? [...RESPONSE_ONLY_TYPES] : undefined,
    exclude: view === 'talk' ? leftTalkExclude : undefined,
    history: view === 'events'
      ? { workers: [...filterWorkers], roles: [...filterRoles], trace: traceFilter, types: [], exclude: [] }
      : talkHistoryOpts(leftScope, leftVS.responseOnly, leftTalkTypes),
    key: view === 'events' ? eventsStreamKey : 'talk-' + leftScope.join(',') + leftTalkSuffix + leftRosterSuffix,
    keepSuffix: leftTalkSuffix,
    keepAcrossScope: view === 'talk' && (split || KEEP_TALK_VIEWS),
  })
  const rightStream = useTimelineStream({
    ...streamDefaults,
    // Only the right pane of a split talks; otherwise this instance is idle
    // (its list is kept for the next split, filtered by that pane's view).
    enabled: streamEnabled && splitShown && view === 'talk',
    workers: rightScope,
    workerTypes: rightTalkTypes,
    types: rightVS.responseOnly ? [...RESPONSE_ONLY_TYPES] : undefined,
    exclude: rightTalkExclude,
    history: talkHistoryOpts(rightScope, rightVS.responseOnly, rightTalkTypes),
    key: 'talk-' + rightScope.join(',') + rightTalkSuffix + rightRosterSuffix,
    keepSuffix: rightTalkSuffix,
    keepAcrossScope: splitShown,
  })
  // Each pane's latest completed round per worker, from its own timeline's
  // reason.end events: the composer's context readout follows these as they
  // land (tool-call rounds included), without refetching context.status.
  const leftRoundUsages = useStableRoundUsages(leftStream.events)
  const rightRoundUsages = useStableRoundUsages(rightStream.events)
  // What the non-pane-specific code reads: the pane the reader is in.
  const activeStream = view === 'talk' && splitShown && activePane === 1 ? rightStream : leftStream
  const events = activeStream.events
  const deliveries = activeStream.deliveries
  // The conversation the controls are scoped to (the usage backfill).
  const talkScope = view === 'talk' ? (split && activePane === 1 ? rightScope : leftScope) : []


  // ── Polling (only meaningful when a project is attached). The URL carries the
  // project base so a project page reached through /p/<id>/ hits that project's
  // own API rather than the control plane's.
  const workersURL = projectBase + '/api/workers'
  // Poll only while an agent view (not a management panel) is showing. The
  // immediate first load is required so the talk mention dropdown has the
  // worker list right away. Rosters poll slowly at rest; sending a message
  // opens a short fast-poll window until the worker reports working. A long
  // turn does not need continuous fast polling: when its completion (or an
  // approval) triggers a notification, the notify callback refreshes the
  // roster once right then (see useApprovalNotifications below).
  const workersPollMs = workersPollBoosted ? 1000 : 5000
  usePolling<WorkerInfo[]>(workersURL, workersPollMs, (list) => {
    applyWorkers(list)
  }, mode === 'project' && !panel)
  const workspaceBranches = useWorkspaceBranches(workers, mode === 'project' && !panel, projectBase)
  // Drop a saved detail once the project's roster says its worker is gone;
  // waiting for workersReady keeps a reload from clearing before the first
  // roster response lands.
  useEffect(() => {
    if (!workersReady) return
    setPaneContents(prev => {
      let changed = false
      const next = prev.map(c => {
        if (c.kind !== 'detail') return c
        const w = talkRoster.find(x => x.id === c.workerId)
        // Reason workers open in the modal overlay, not as a split view.
        if (w && !isReasonFamilyType(w.type)) return c
        changed = true
        return { kind: 'talk' } as PaneContent
      }) as [PaneContent, PaneContent]
      return changed ? next : prev
    })
  }, [talkRoster, workersReady])

  // Manual refresh: re-fetch the worker list immediately, so a worker just
  // declared in project.json appears without waiting for the next poll.
  const refreshWorkers = useCallback(async () => {
    try {
      const res = await fetch(workersURL)
      if (res.ok) applyWorkers(await res.json())
    } catch { /* next poll retries */ }
  }, [workersURL, applyWorkers])
  // After a send, poll fast for 15 s and nudge twice so the first state
  // change (the worker reporting working) lands right away instead of at the
  // next slow tick.
  const boostWorkerPolling = useCallback(() => {
    setWorkersPollBoosted(true)
    window.clearTimeout(workersPollBoostTimer.current)
    workersPollBoostTimer.current = window.setTimeout(() => setWorkersPollBoosted(false), 15000)
    for (const id of workersPollNudges.current) window.clearTimeout(id)
    workersPollNudges.current = [250, 900].map(ms => window.setTimeout(() => { void refreshWorkers() }, ms))
  }, [refreshWorkers])
  useEffect(() => () => {
    window.clearTimeout(workersPollBoostTimer.current)
    for (const id of workersPollNudges.current) window.clearTimeout(id)
  }, [])

  // ── Human elicitations: the user worker owns one unified inbox for
  // decisions, schema-driven forms and URL/OAuth flows. The app polls it for
  // the inbox view, nav badge, credential auto-prompts and browser
  // notifications; legacy ApprovalEntry projections feed the talk quick-approve
  // pill and the existing notification hook.
  const [elicitations, setElicitations] = useState<ElicitationListResult>(EMPTY_ELICITATIONS)
  // The poll runs every 2 s; remember the last payload so an unchanged inbox
  // does not replace state (and re-render the whole App) on every tick.
  const elicitationsSigRef = useRef('')
  const approvals = useMemo(
    () => approvalsFromElicitations(elicitations.pending, elicitations.decided),
    [elicitations],
  )
  const pendingApprovals = useMemo(() => approvals.filter(a => !a.decision), [approvals])
  // Browser notifications for newly arrived approval requests. The scope is
  // the attached project, so switching projects does not announce the other
  // project's backlog.
  const notifyScope = mode === 'project' ? projectBase : ''
  const {
    permission: notifyPermission,
    on: notifyOn,
    toggle: toggleNotify,
    sound: notifySound,
    setSound: setNotifySound,
    tone: notifyTone,
    setTone: setNotifyTone,
    announce: announceApprovals,
    announceResponse,
  } = useApprovalNotifications(notifyScope, view, openAllApprovals, refreshWorkers)
  announceResponseRef.current = announceResponse
  const applyElicitations = useCallback((r: ElicitationListResult) => {
    const next: ElicitationListResult = { pending: r.pending ?? [], decided: r.decided ?? [] }
    const sig = JSON.stringify(next)
    if (sig === elicitationsSigRef.current) return
    elicitationsSigRef.current = sig
    setElicitations(next)
    announceApprovals(approvalsFromElicitations(next.pending, next.decided))
  }, [announceApprovals])
  useEffect(() => {
    if (mode !== 'project') { elicitationsSigRef.current = ''; setElicitations(EMPTY_ELICITATIONS); return }
    let alive = true
    const load = () => fetchElicitations()
      .then(r => { if (alive) applyElicitations(r) })
      .catch(() => { /* next poll retries */ })
    load()
    const t = setInterval(load, 2000)
    return () => { alive = false; clearInterval(t) }
  }, [mode, projectBase, applyElicitations])

  const pendingElicitationCount = elicitations.pending.length
  const refreshElicitations = useCallback(async () => {
    if (mode !== 'project') return
    await fetchElicitations().then(applyElicitations).catch(() => {})
  }, [mode, applyElicitations])

  // answerElicitation routes one human response from the inbox or auto-prompt.
  // Credential token values are written directly to the credential store, and
  // other secret-marked form fields are stored the same way; only vault://
  // references cross the bus.
  const answerElicitation = useCallback(async (entry: ElicitationEntry, answer: ElicitationAnswer) => {
    try {
      if (entry.purpose === 'credential.token') {
        if (answer.action === 'accept') {
          const value = answer.secretValues?.token ?? Object.values(answer.secretValues ?? {})[0] ?? ''
          if (!value) throw new Error(t('credentialPrompt.valueRequired'))
          await submitCredentialPrompt(entry.id, { value })
        } else {
          await cancelCredentialPrompt(entry.id)
        }
        return
      }
      if (answer.action === 'accept' && answer.secretValues && Object.keys(answer.secretValues).length > 0) {
        const content: Record<string, any> = { ...(answer.content ?? {}) }
        const props = entry.requested_schema?.properties ?? {}
        for (const [field, value] of Object.entries(answer.secretValues)) {
          const schema = props?.[field]
          const storeName = typeof schema?.['x-niq-secret-store'] === 'string' && schema['x-niq-secret-store']
            ? schema['x-niq-secret-store']
            : field
          await putVault(storeName, value)
          content[field] = 'vault://' + storeName
        }
        await respondElicitation(entry.id, { action: answer.action, content, note: answer.note })
        return
      }
      await respondElicitation(entry.id, {
        action: answer.action,
        content: answer.content,
        note: answer.note,
      })
    } finally {
      await refreshElicitations()
    }
  }, [refreshElicitations, t])

  const credentialPromptEntry = useMemo(
    () => elicitations.pending.find(e => e.purpose === 'credential.token' || e.purpose === 'credential.oauth_device') ?? null,
    [elicitations.pending],
  )

  // decide resolves one decision elicitation through the user worker and
  // refreshes immediately so the views reflect it without waiting for a poll.
  const handleCancelRequest = useCallback(async (requestId: string) => {
    try { await cancelRequest(requestId) } catch { /* the stream/state will show the outcome */ }
  }, [])

  const handleDecide = useCallback(async (id: string, approved: boolean, note = '') => {
    try {
      await respondElicitation(id, { action: approved ? 'accept' : 'decline', note })
    } catch { /* surfaced via the entry's state on next poll */ }
    await refreshElicitations()
  }, [refreshElicitations])

  // A talk partner by id — the workers a message can be addressed to.
  const isPartnerId = useCallback((id: string) => {
    const w = talkRoster.find(x => x.id === id)
    return !!w && isTalkPartnerType(w.type)
  }, [talkRoster])

  // Default recipients. Single-select is one conversation, so its worker is
  // the target. Multi-select is a VIEW over several workers, not an address
  // list: nothing is pre-filled (the user picks targets explicitly; after the
  // first choice, their remembered set is reused).
  const defaultTargets = useMemo(() => {
    if (workerSelectMode === 'single') return [...talkWorkers].filter(isPartnerId)
    return targetMemory.targets.filter(isPartnerId)
  }, [workerSelectMode, talkWorkers, isPartnerId, targetMemory])
  // Seed/reset the target set once per selection change. Keyed by the joined ids
  // so a background workers poll (which recreates the array) is not a change.
  // The key is remembered per pane: activating the other pane must not reset the
  // target set it already had.
  const selectionKey = defaultTargets.join(',')
  const lastSelectionRef = useRef<[string, string]>(['', ''])
  useEffect(() => {
    if (lastSelectionRef.current[activePane] === selectionKey) return
    lastSelectionRef.current[activePane] = selectionKey
    patchComposer(activePane, { targets: defaultTargets })
  }, [selectionKey, activePane, defaultTargets, patchComposer])

  // A fleet with exactly one addressable worker has no choice to make, so that
  // worker is selected by default: the talk scope and the input's @-prefix both
  // follow it without a click. One-shot — a deliberate de-selection afterwards
  // is respected.
  const autoSelectedRef = useRef(false)
  useEffect(() => {
    if (autoSelectedRef.current) return
    const partners = talkRoster.filter(w => isTalkPartnerType(w.type))
    if (partners.length !== 1) return
    autoSelectedRef.current = true
    if (talkWorkers.size > 0) return
    const next = new Set([partners[0].id])
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    setMentionTarget(partners[0].id)
  }, [talkRoster, talkWorkers])

  // A project switch carries no conversation with it: worker ids are
  // project-local, so a selection made in another project would scope the talk
  // stream to a worker this project's bus does not know -- the view then stays
  // empty ("listening to <old worker>") until a reload, which re-reads an empty
  // ?talk= from the URL. Drop the selection, the drafts and the cached views
  // when a different project is entered. Passing through the control page
  // (projectBase '') or returning to the same project keeps them.
  const lastProjectBaseRef = useRef(projectBase)
  useEffect(() => {
    if (!projectBase) return
    const prev = lastProjectBaseRef.current
    lastProjectBaseRef.current = projectBase
    if (prev === projectBase) return
    // Restore this project's own split arrangement instead of carrying the
    // previous project's panes/worker selection over. An empty saved state
    // naturally returns the new project to a single, unselected talk view.
    const saved = loadSplitState(projectBase)
    const nextLeft = new Set(talkWorkersFromSaved(saved.left))
    const nextRight = new Set(saved.split ? talkWorkersFromSaved(saved.right) : [])
    const nextActive: 0 | 1 = saved.activePane
    const nextSavedLeft = paneContentFromSaved(saved.left)
    const nextSavedRight = saved.split ? paneContentFromSaved(saved.right) : { kind: 'talk' } as PaneContent
    setLeftWorkers(nextLeft)
    setRightWorkers(nextRight)
    setPaneContents([nextSavedLeft, nextSavedRight])
    setPaneHistories([
      paneHistoryFor(paneViewEntry(nextSavedLeft, nextLeft)),
      paneHistoryFor(saved.split ? paneViewEntry(nextSavedRight, nextRight) : null),
    ])
    setSplit(saved.split)
    setActivePane(nextActive)
    setSplitRatio(saved.ratio)
    setFocusOwner(saved.split && !isMobile ? nextActive : 0)
    setWorkersReady(false)
    workersJsonRef.current = ''
    splitSaveProjectRef.current = projectBase
    writeTalkWorkersToUrl(saved.split && nextActive === 1 ? nextRight : nextLeft)
    // Reload every cached project-scoped preference for the target project.
    setTargetMemory(loadTargetMemory())
    setInputModes(loadInputModes())
    setUnreadWorkers(loadUnreadWorkers())
    setSidebarHiddenState(loadSidebarHidden())
    const singleVS = loadSingleViewSettings()
    setPaneViewSettings(saved.split && !isMobile ? loadSplitViewSettings(singleVS) : [singleVS, singleVS])
    setFullscreenProfiles(loadFullscreenProfiles())
    setWorkerSelectMode(loadWorkerSelectMode())
    setTargetPromptPane(null)
    quickCreatedWorkersRef.current.clear()
    prevWorkingRef.current = null
    const freshDrafts = loadTalkDrafts()
    setComposers([
      { ...emptyComposer(), text: freshDrafts.panes[0] },
      { ...emptyComposer(), text: freshDrafts.panes[1] },
    ])
    draftsSaveProjectRef.current = projectBase
    setMentionTarget('')
    setOpenTalkViews([])
    talkDraftsRef.current = freshDrafts.byWorker
    draftOwnerRef.current = ''
    autoSelectedRef.current = false
  }, [projectBase, isMobile])

  // ── Callbacks ──
  // Which reason worker the input is currently aimed at — drives the per-worker
  // input mode. The @mentions being typed win (that is who the message goes
  // to), then the last explicit choice (sidebar / last send), then the first
  // selected talk worker.
  const activeWorker = useMemo(() => {
    const reasons = talkRoster.filter(w => isTalkPartnerType(w.type))
    const isReason = (id: string) => reasons.some(r => r.id === id)
    const addressed = mentionsIn(input, reasons)
    if (addressed.length > 0) return addressed[0]
    if (mentionTarget && isReason(mentionTarget)) return mentionTarget
    const sel = [...talkWorkers].filter(isReason)
    return sel.length ? sel[0] : ''
  }, [input, mentionTarget, talkWorkers, talkRoster])
  const currentInputMode = inputModes[activeWorker] || DEFAULT_INPUT_MODE

  // Persist a per-worker mode change under the active worker.
  const handleInputModeChange = useCallback((m: string) => {
    setInputModes(prev => {
      const next = { ...prev, [activeWorker]: m }
      setProjectStorage(INPUT_MODES_KEY, JSON.stringify(next))
      return next
    })
  }, [activeWorker])

  const sendMessage = useCallback(() => {
    if (sending) return
    // Recipients: the target set plus whatever the text @-mentions — typing
    // appends (de-duplicated), it does not replace the set. A send that still
    // resolves to nobody is refused: with no addressee there is nowhere for it
    // to go (no broadcast path).
    const reasonWorkers = talkRoster.filter(w => isTalkPartnerType(w.type))
    // Single-select locks the addressee: an @ there names a worker inside the
    // message (turned into a placeholder below) but never redirects the send.
    const single = workerSelectMode === 'single'
    const msgTargets = single ? targets : mergeTargets(targets, mentionsIn(input, reasonWorkers))
    // Every @mention becomes an explicit "[worker: name (id)]" marker in the
    // text the model reads -- the same in both modes, so the model always knows
    // which worker the prose refers to.
    const msgText = mentionPlaceholders(input, talkRoster).trim()
    if (msgTargets.length === 0) {
      // Nothing to address: open the target picker with a hint instead of
      // dropping the draft silently. This happens every time the set is empty,
      // including when the view is "all" (then the picker offers every worker).
      if (reasonWorkers.length > 0) setTargetPromptPane(activePane)
      return
    }
    if (!msgText && attachments.length === 0) return
    setSending(true)
    // Enter was pressed: lift polling immediately so the worker's "working"
    // status shows up without waiting for the 5 s idle poll.
    boostWorkerPolling()
    // Returning to the live bottom: bump the signal TalkView listens for.
    setSendPulse(p => p + 1)
    // Keep the per-worker input mode (and the abort fallback) anchored on the
    // first addressee.
    if (mentionTarget !== msgTargets[0]) setMentionTarget(msgTargets[0])
    const quickTitleTargets = msgTargets.filter(id => quickCreatedWorkersRef.current.has(id))
    lastSendRef.current = { t: Date.now(), text: msgText.slice(0, 80) }
    sendInput(composeInput(msgText, attachments, msgTargets, quickTitleTargets), msgTargets, currentInputMode).then(() => {
      for (const id of quickTitleTargets) quickCreatedWorkersRef.current.delete(id)
      // Keep addressing the same set for the next message: whatever this send
      // resolved to — the target set plus any @-mentions typed into the draft —
      // becomes the target set. Clearing the draft must not clear who you are
      // talking to.
      if (msgTargets.length !== targets.length || msgTargets.some((id, i) => id !== targets[i])) setTargets(msgTargets)
      if (input !== '') setInput('')
      // The draft was sent: do not bring it back when this worker is reselected.
      if (draftOwnerRef.current) delete talkDraftsRef.current[draftOwnerRef.current]
      if (attachments.length > 0) setAttachments([])
      setSending(false)
    }).catch(() => {
      setSending(false)
    })
  }, [input, currentInputMode, sending, talkRoster, attachments, targets, workerSelectMode, activePane, boostWorkerPolling])

  // A one-off message from the full-screen reader's corner input. Same
  // recipients and wire shape as a composer send, but for the pane the reader
  // belongs to and without touching that pane's draft. The ref keeps the
  // callback identity stable for the memoized rows while it still reads the
  // current pane state.
  const quickSendRef = useRef<(pi: 0 | 1, text: string) => Promise<boolean>>(async () => false)
  quickSendRef.current = async (pi, text) => {
    const reasonWorkers = talkRoster.filter(w => isTalkPartnerType(w.type))
    const paneWorkers = pi === 1 ? rightWorkers : leftWorkers
    // The composer's target set is what a normal send would use; when it is
    // empty (nothing selected), fall back to the pane's watched workers so a
    // quick message still has an addressee.
    const base = composers[pi].targets.length
      ? composers[pi].targets
      : [...paneWorkers].filter(id => reasonWorkers.some(w => w.id === id))
    const single = workerSelectMode === 'single'
    const msgTargets = single ? base : mergeTargets(base, mentionsIn(text, reasonWorkers))
    const msgText = mentionPlaceholders(text, talkRoster).trim()
    if (msgTargets.length === 0 || !msgText) return false
    lastSendRef.current = { t: Date.now(), text: msgText.slice(0, 80) }
    const quickTitleTargets = msgTargets.filter(id => quickCreatedWorkersRef.current.has(id))
    try {
      await sendInput(composeInput(msgText, [], msgTargets, quickTitleTargets), msgTargets, inputModes[msgTargets[0]] || DEFAULT_INPUT_MODE)
      for (const id of quickTitleTargets) quickCreatedWorkersRef.current.delete(id)
      // The full-screen reader's live cue comes from the workers poll; lift
      // it now so the reader sees the worker start working promptly.
      boostWorkerPolling()
      return true
    } catch {
      return false
    }
  }
  const quickSend = useCallback((pi: 0 | 1, text: string) => quickSendRef.current(pi, text), [])
  const quickSendLeft = useCallback((text: string) => quickSend(0, text), [quickSend])
  const quickSendRight = useCallback((text: string) => quickSend(1, text), [quickSend])

  const handleAbort = useCallback(() => {
    const reasonWorkers = talkRoster.filter(w => isTalkPartnerType(w.type))
    const isReason = (id: string) => reasonWorkers.some(r => r.id === id)
    // Stop what the input is addressing: the same recipient set a send would go
    // to — the target set plus whatever the draft @-mentions. With neither,
    // fall back to the last addressee, then a selected worker, then the first
    // reason worker.
    const addressed = mergeTargets(targets, mentionsIn(input, reasonWorkers))
    let stopTargets = addressed
    if (stopTargets.length === 0) {
      const fallback = isReason(mentionTarget)
        ? mentionTarget
        : ([...talkWorkers].find(isReason) ?? reasonWorkers[0]?.id ?? '')
      stopTargets = fallback ? [fallback] : []
    }
    for (const id of stopTargets) abortWorker(id)
  }, [talkRoster, mentionTarget, talkWorkers, input, targets])

  // Slash commands in the composer are control events or canned inputs, not
  // draft text. Stop reuses the same target resolution as the Stop button;
  // compact asks the addressed reason worker(s) to compact with the manual
  // reason; continue sends a normal localized input in the default mode.
  const handleSlashCommand = useCallback((command: SlashCommand) => {
    if (command === 'stop') {
      handleAbort()
      return
    }
    if (command === 'continue') {
      const reasonWorkers = talkRoster.filter(w => isTalkPartnerType(w.type))
      const single = workerSelectMode === 'single'
      const msgTargets = single ? targets : mergeTargets(targets, mentionsIn(input, reasonWorkers))
      if (msgTargets.length === 0) {
        if (reasonWorkers.length > 0) setTargetPromptPane(activePane)
        return
      }
      const text = t('slash.continue.input')
      setMentionTarget(msgTargets[0])
      const quickTitleTargets = msgTargets.filter(id => quickCreatedWorkersRef.current.has(id))
      lastSendRef.current = { t: Date.now(), text: text.slice(0, 80) }
      boostWorkerPolling()
      setSendPulse(p => p + 1)
      void sendInput(composeInput(text, [], msgTargets, quickTitleTargets), msgTargets, DEFAULT_INPUT_MODE)
        .then(() => { for (const id of quickTitleTargets) quickCreatedWorkersRef.current.delete(id) })
        .catch(() => {})
      return
    }
    const reasonWorkers = talkRoster.filter(w => isReasonFamilyType(w.type))
    const isReason = (id: string) => reasonWorkers.some(r => r.id === id)
    let compactTargets = targets.filter(isReason)
    if (compactTargets.length === 0) {
      const fallback = isReason(mentionTarget)
        ? mentionTarget
        : ([...talkWorkers].find(isReason) ?? reasonWorkers[0]?.id ?? '')
      compactTargets = fallback ? [fallback] : []
    }
    for (const id of compactTargets) {
      void sendWorkerEvent(id, 'context.compress', { reason: 'manual' }).catch(() => {})
    }
  }, [talkRoster, mentionTarget, talkWorkers, input, targets, workerSelectMode, activePane, handleAbort, t])

  // Sidebar worker selector (talk view): multi-select toggle. This also keeps
  // `mentionTarget` — the worker the input-mode selector and the abort fallback
  // are anchored on (NOT the message's target set: that is `targets`, seeded
  // separately from this selection) — sensible across the boundary cases:
  //   * single selection -> mentionTarget = that single worker
  //   * empty selection  -> clear it (a stale value would keep steering the
  //                         input mode / abort at a worker nobody watches)
  //   * multi-selection  -> leave a manual value alone (it may point outside the
  //                         watched set by design)
  // The critical detail: when a deselect changes a pair {A,B} into the single B,
  // the toggled id is the *removed* A — so the target must be the worker actually
  // left in the set, i.e. next's sole element, not the toggled id.
  const toggleWorker = useCallback((id: string) => {
    const next = new Set(talkWorkers)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    if (next.size === 1) {
      setMentionTarget([...next][0])
    } else if (next.size === 0) {
      setMentionTarget('')
    }
  }, [talkWorkers])

  // Talk-avatar menu helpers that keep you in the talk view: "add filter"
  // ensures the worker is in the watched conversation set, "show only this
  // worker" narrows it to just that worker. Calling setTalkWorkers re-scopes the
  // talk stream server-side (streamKey), so picking them visibly changes which
  // conversation the talk timeline shows.
  const addFilterWorker = useCallback((id: string) => {
    if (talkWorkers.has(id)) return
    const next = new Set(talkWorkers)
    next.add(id)
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    if (next.size === 1) setMentionTarget(id)
  }, [talkWorkers])
  const filterOnlyWorker = useCallback((id: string) => {
    if (talkWorkers.size === 1 && talkWorkers.has(id)) return
    const next = new Set([id])
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    setMentionTarget(id)
  }, [talkWorkers])

  const selectEvent = useCallback((id: string) => {
    setSelectedEventId(prev => {
      const next = prev === id ? null : id
      return next
    })
    // Sync the detail panel to the tapped row and reset any request-pair
    // back-navigation stack.
    const evt = events.find(e => e.id === id)
    if (evt) {
      setDetailEvt(evt)
      setDetailStack([])
    }
  }, [events])

  const selectWorker = useCallback((id: string) => {
    setSelectedWorkerId(prev => prev === id ? null : id)
  }, [])

  // Open a worker's detail page as an in-place modal overlay, without
  // navigating away from the current view. An optional tab lands directly on
  // it — the badge menu's Readme entry uses that. This is always a modal: a
  // workspace detail (WorkspaceView) enters a split pane only through an
  // explicit split action (openWorkerDetailInSplit / openWorkerDetailInPane).
  const openWorkerDetail = useCallback((id: string, tab?: WorkerDetailTab) => {
    clearWorkerUnread(id)
    setDetailOverlayTab(tab ?? null)
    setDetailOverlayId(id)
  }, [clearWorkerUnread])

  // Watch the clipboard when the window regains focus: a copied worker
  // declaration (workers.json or a third-party README JSON) is offered as a
  // one-click path into the prefilled create dialog. The same clipboard text is
  // only considered once, so dismissing the prompt does not loop.
  useEffect(() => {
    let disposed = false
    const check = async () => {
      if (document.visibilityState === 'hidden') return
      let text = ''
      try {
        if (isDesktopShell()) {
          text = (await readDesktopClipboardText()) ?? ''
        } else if (typeof navigator !== 'undefined' && navigator.clipboard?.readText) {
          text = await navigator.clipboard.readText()
        }
      } catch { return }
      if (disposed) return
      const trimmed = text.trim()
      if (!trimmed || (!trimmed.startsWith('{') && !trimmed.startsWith('['))) return
      if (trimmed === clipboardSeenRef.current) return
      clipboardSeenRef.current = trimmed
      const parsed = parseWorkerJson(trimmed)
      if (parsed.error || !parsed.raw) return
      setClipboardWorkerPrompt(parsed.raw)
    }
    const onFocus = () => { void check() }
    const onVisibility = () => { if (document.visibilityState === 'visible') void check() }
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      disposed = true
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [])
  const confirmClipboardWorker = () => {
    const raw = clipboardWorkerPrompt
    if (!raw) return
    setClipboardWorkerPrompt(null)
    setPendingWorkerCreate({ raw, seq: Date.now() + Math.random() })
    selectView('workers')
  }

  // ResizablePanel reports width changes during drag; mark as dragged so the
  // 40%-of-viewport resize-follow stops applying.
  const handlePanelResize = useCallback((w: number) => {
    detailDraggedRef.current = true
    setDetailWidth(w)
  }, [])

  // Keep the panel at 40% of the viewport on window resize, until the user
  // drags the divider (then it holds the dragged width).
  useEffect(() => {
    const onResize = () => {
      if (!detailDraggedRef.current) setDetailWidth(detailDefaultWidth())
    }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  // Opens one event in the detail drawer from the conversation (a tool card's
  // detail link). The events view has its own selection state; this is the same
  // panel, reached from the talk timeline.
  const openEventDetail = useCallback((evt: EventPayload) => {
    setDetailEvt(evt)
    setDetailStack([])
  }, [])

  const handleTraceClick = useCallback((traceId: string) => {
    setTraceFilter(traceId)
    jumpFromTalk('events')
  }, [jumpFromTalk])

  // Mentioning a worker from a talk badge appends @id to the input — an explicit
  // mention, so it does show up in the text. Kept stable (useCallback) so the
  // memoized talk rows don't re-render on every event.
  // A mention is a reference in the draft, nothing more: clicking one always
  // appends the @ (never touches the target set). The target selector is the
  // only place a message's addressee is chosen.
  const handleMention = useCallback((id: string) => {
    setInput(prev => prev + '@' + id + ' ')
    setMentionTarget(id)
    focusComposer()
  }, [focusComposer])

  const clearTraceFilter = useCallback(() => {
    setTraceFilter('')
  }, [])

  // One-shot request lookup: given the event shown in the detail panel (which
  // carries a request_id), fetch every persisted event sharing that id and swap
  // the panel to its pair — from an invocation to its request.* answer, or from
  // a request.* answer back to the invocation that started it. This is a
  // standalone query, fully decoupled from the live event stream.
  const handleFindRequestPair = useCallback(async () => {
    if (!detailEvt?.request_id) return
    const rid = detailEvt.request_id
    const isReply = detailEvt.type === 'request.completed' || detailEvt.type === 'request.failed' || detailEvt.type === 'request.rejected'
    let paired: EventPayload | undefined
    try {
      const all = (await fetchEventsByRequest(rid)) as EventPayload[]
      if (isReply) {
        // We're on the answer: jump to the invocation that started it (a
        // domain-typed event, i.e. not a request.* reply).
        paired = all.find(e => !e.type.startsWith('request.'))
      } else {
        // We're on the invocation: prefer the terminal answer over the
        // intermediate request.progressed lifecycle events.
        paired = all.find(e => e.type === 'request.completed' || e.type === 'request.failed' || e.type === 'request.rejected')
      }
    } catch { /* query failed; leave the panel unchanged */ }
    if (!paired || paired.id === detailEvt.id) return
    setDetailStack(prev => [...prev, detailEvt])
    setSelectedEventId(paired.id)
    setDetailEvt(paired)
  }, [detailEvt])

  // Back out of a request-pair jump to the previously shown event.
  const handleDetailBack = useCallback(() => {
    setDetailStack(prev => {
      if (prev.length === 0) return prev
      const last = prev[prev.length - 1]
      setDetailEvt(last)
      setSelectedEventId(last.id)
      return prev.slice(0, -1)
    })
  }, [])

  // Toggle a worker in the events-view filter set (multi-select).
  const toggleFilterWorker = useCallback((id: string) => {
    setFilterWorkers(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  // Single-select mode: replace the selection with this one worker. In talk it
  // also re-anchors the mention target (the input's target) on that worker.
  const selectOnlyWorker = useCallback((id: string) => {
    const next = new Set([id])
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    setMentionTarget(id)
  }, [])

  const selectOnlyFilterWorker = useCallback((id: string) => {
    setFilterWorkers(new Set([id]))
  }, [])

  // Quick-create lands in the new worker's conversation: mark its first send
  // for the label reminder, close any detail covering the pane, select it as
  // the sole target and switch to Talk.
  const handleQuickCreateWorker = useCallback((id: string) => {
    quickCreatedWorkersRef.current.add(id)
    if (activeDetail) setPaneDetail(activePaneIndex, null)
    selectOnlyWorker(id)
    setTargets([id])
    setTargetPromptPane(null)
    focusPane(activePaneIndex)
    selectView('talk')
  }, [activeDetail, activePaneIndex, selectOnlyWorker, setTargets, focusPane, selectView, setPaneDetail])

  // Clear the whole worker selection (→ "all"). Mirrors the inline single-click-
  // again gesture and backs the expanded picker's header "clear selection".
  const clearTalkWorkers = useCallback(() => {
    const next = new Set<string>()
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    setMentionTarget('')
  }, [])
  const clearFilterWorkers = useCallback(() => {
    setFilterWorkers(new Set())
  }, [])

  // Jump from a worker list / worker ID link into that worker's event stream.
  // This stays inside the events view: a previously granted return target (e.g.
  // from a trace jump) is preserved; a manual arrival has none.
  const handleSelectWorker = useCallback((id: string) => {
    setFilterWorkers(new Set([id]))
    if (viewRef.current !== 'events') showView('events', false, null)
  }, [showView])

  // Same jump, but from the detail drawer's Info tab: clear any open panel
  // first so the events list isn't covered by the drawer that launched it.
  // When the drawer was opened over Talk, this is still a dedicated jump from
  // the conversation and keeps the "Back to Talk" affordance.
  const openWorkerEvents = useCallback((id: string) => {
    setDetailOverlayId(null)
    setSelectedWorkerId(null)
    setFilterWorkers(new Set([id]))
    if (viewRef.current === 'events') return
    if (viewRef.current === 'talk') { jumpFromTalk('events'); return }
    showView('events', false, null)
  }, [jumpFromTalk, showView])

  // Toggle one traffic role (sent/received) in the events filter. Both roles
  // checked is the default and matches the unfiltered-by-role behavior.
  const toggleFilterRole = useCallback((role: string) => {
    setFilterRoles(prev => {
      const next = new Set(prev)
      if (next.has(role)) next.delete(role)
      else next.add(role)
      return next
    })
  }, [])

  // ── Load more older events ──
  // Guards that keep the top sentinel from re-triggering in a loop: an
  // in-flight lock (the observer fires again while a fetch is pending) and an
  // exhausted flag (the store returned fewer than a full page — nothing older
  // matches the current filter, so stop asking).

  // Side-channel paging for the talk view's turn-usage backfill. The page is
  // returned to the caller and never merged into `events`, so the rendered
  // timeline, its pagination state and the scroll anchor stay untouched.
  const fetchTalkOlder = useCallback(async (beforeId: string) => {
    // Same scope as the rendered timeline's paging: once it is exhausted there
    // is no older trigger to find, so the turn-usage walk must not keep asking.
    if (!leftStream.hasOlder) return []
    // Only the accounting events (triggers, responses, ends) are needed to find
    // the trigger and compute the turn totals; a filtered page keeps this side
    // fetch small instead of re-reading a full page of conversation rows.
    const page = (await loadEventsBefore(beforeId, TURN_BACKFILL_PAGE, {
      workers: talkScope,
      workerTypes: talkScope.length === 0 ? [...TALK_PARTNER_TYPES] : undefined,
      types: TURN_USAGE_EVENT_TYPES,
    })) as EventPayload[]
    return page.filter((e) => e.type !== 'event.delivered')
  }, [talkScope, leftStream.hasOlder])

  // Targeted lookup for a reply whose trigger input is outside the loaded
  // window: query the trace directly for worker.input, anchored at the
  // response. No worker filter — a human input is addressed to its worker via
  // recipients, and a worker-scoped query would drop it for older rows.
  const fetchTalkTrigger = useCallback(async (responseId: string, traceId: string) => {
    return (await loadEventsBefore(responseId, 10, {
      trace: traceId,
      types: ['worker.input'],
    })) as EventPayload[]
  }, [])

  // ── Events list auto-scroll ──
  // Layout effect (before paint) so the initial load lands directly at the
  // bottom instead of painting the top first. When pinned to the bottom we
  // keep the bottom edge anchored with an INSTANT pin (never smooth): the
  // backend pushes live updates periodically and a smooth re-scroll on each
  // burst reads as a visible stutter. Newest rows just push older ones up.
  useLayoutEffect(() => {
    if (autoScrollRef.current && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight
    }
  }, [events])

  // Anchor the viewport across a load-more prepend: without this the content
  // grows above the viewport, the view appears to jump, and the top sentinel
  // stays visible — re-triggering the loader in a loop.
  useLayoutEffect(() => {
    const a = pendingAnchorRef.current
    if (!a) return
    if (!settleScrollAnchor(listRef.current, a)) pendingAnchorRef.current = null
  }, [events])

  // The events list holds its own row across a prepend (the talk panes anchor
  // themselves inside their scrollers).
  const loadMoreEvents = useCallback(() => {
    if (listRef.current) pendingAnchorRef.current = captureScrollAnchor(listRef.current, '[data-evt-id]')
    return leftStream.loadMore()
  }, [leftStream.loadMore])
  // Keep a current copy for the stable handleScroll callback so that it can
  // trigger an early prefetch without going stale.
  const loadMoreRef = useRef(loadMoreEvents)
  loadMoreRef.current = loadMoreEvents

  // Auto-load more events when scrolling to top.
  useEffect(() => {
    if (view !== 'events' || events.length === 0) return
    const el = sentinelRef.current
    if (!el) return
    const observer = new IntersectionObserver((entries) => {
      if (!entries[0].isIntersecting) return
      // Same runaway guard as the talk sentinel: only auto-load when the list
      // actually overflows, so a short/empty (fully-filtered) timeline can't
      // keep the top sentinel in view and page forever.
      const list = listRef.current
      if (list && list.scrollHeight <= list.clientHeight + 1) return
      void loadMoreEvents()
    }, { rootMargin: '600px 0px' })
    observer.observe(el)
    return () => observer.disconnect()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, events.length, loadMoreEvents])


  const handleScroll = useCallback(() => {
    const el = listRef.current
    if (!el) return
    // Same rationale as TalkView: keep the prepend anchor current while the
    // reader scrolls, so content that lands mid-gesture is not mistaken for one.
    const anchor = pendingAnchorRef.current
    if (anchor && !settleScrollAnchor(el, anchor)) pendingAnchorRef.current = null
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight
    const prev = prevEventsScrollRef.current
    // Sticky follow switch (mirrors TalkView): off only on an explicit up-
    // scroll, on again once the user gets back down to the bottom. Content
    // growth never flips it, so a message pushing the bottom past the old
    // threshold can't accidentally drop follow.
    if (autoScrollRef.current && eventsManualRef.current && el.scrollTop < prev) {
      autoScrollRef.current = false
    } else if (!autoScrollRef.current && el.scrollTop > prev && dist < 50) {
      autoScrollRef.current = true
    }
    prevEventsScrollRef.current = el.scrollTop
    // Drives the scroll-to-bottom button; React bails out when unchanged.
    setEventsAtBottom(autoScrollRef.current)
    leftStream.setFollowing(autoScrollRef.current)
    // Early prefetch: approach the top -> start loading older events while
    // there is still scroll room, so the prepend lands before reaching the
    // oldest row. scrollTop is the remaining distance upward; the prepend's
    // anchor correction pushes it past LOAD_EARLY_PX so this can't loop, and a
    // non-overflowing (short/empty) timeline is left to the sentinel/backfill.
    if (el.scrollTop < nearTopPx(el) && el.scrollHeight > el.clientHeight + 1) {
      loadMoreRef.current?.()
    }
  }, [leftStream.setFollowing])

  const workerTypes = useMemo(() => {
    const map: Record<string, string> = {}
    for (const w of talkRoster) {
      map[w.id] = w.type
    }
    return map
  }, [talkRoster])

  // Declared display names (备注名). Talk rows render them in place of the id,
  // so a renamed worker reads the same everywhere; the id stays the identity.
  const workerLabels = useMemo(() => {
    const map: Record<string, string> = {}
    for (const w of talkRoster) {
      if (w.label && w.label.trim()) map[w.id] = w.label.trim()
    }
    return map
  }, [talkRoster])

  // Workers currently doing work (the sidebar's "工作中" verdict). TalkView
  // animates its jump-to-bottom button while any worker in that pane is here.
  const workingWorkers = useStableStringSet(useMemo(() => {
    const set = new Set<string>()
    for (const w of workers) if (isWorkerWorking(w)) set.add(w.id)
    return set
  }, [workers]))

  // Latest capability contract per worker: the payload of a request.completed
  // answering a directed worker.discover. The index answer ({event, desc}) is
  // thin by design; the schemas come from a follow-up discover with "cap". A
  // thin answer never replaces a detailed one for the same capability set, so
  // re-asking on open does not blank the forms in between.
  // A detail can be opened for a worker that is not in the talk conversation.
  // The talk stream is scoped to that conversation, so the contract reply (a
  // transient request.completed) would never reach this page; while a detail is
  // open, a second stream scoped to that worker listens for it alone.
  const [detailReplies, setDetailReplies] = useState<EventPayload[]>([])
  // A detail is active while its overlay is open, the workers view is showing
  // one, or either split pane hosts a worker detail. Several details can be
  // open at once, so keep one id set for the extra completion streams and the
  // discover polling below.
  const detailIds = useMemo(() => {
    const ids = new Set<string>()
    if (detailOverlayId) ids.add(detailOverlayId)
    if (view === 'workers' && selectedWorkerId) ids.add(selectedWorkerId)
    if (view === 'talk') {
      const panes = splitShown ? paneContents : [paneContents[0]]
      for (const content of panes) if (content.kind === 'detail') ids.add(content.workerId)
    }
    return [...ids]
  }, [detailOverlayId, view, selectedWorkerId, splitShown, paneContents])
  const detailIdsKey = detailIds.join('\n')
  useEffect(() => {
    const ids = detailIdsKey ? detailIds : []
    const clearReplies = () => setDetailReplies((prev) => (prev.length === 0 ? prev : []))
    if (ids.length === 0 || mode !== 'project' || !projectName || projRunning === false || panel) {
      clearReplies()
      return
    }
    clearReplies()
    const sources = ids.map((id) => {
      const params = new URLSearchParams({ worker: id, type: 'request.completed' })
      const src = new EventSource(projectBase + '/api/stream?' + params.toString())
      src.onmessage = (m) => {
        try {
          const evt = JSON.parse(m.data) as EventPayload
          if (!evt || evt.type !== 'request.completed' || !Array.isArray(evt.payload?.responds_to)) return
          setDetailReplies((prev) => [...prev.slice(-31), evt])
        } catch { /* keepalives and non-JSON frames */ }
      }
      return src
    })
    return () => { for (const src of sources) src.close() }
    // detailIdsKey captures the set; detailIds is read from the same render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [detailIdsKey, mode, projectName, projRunning, panel, projectBase])

  const workerWatch = useMemo(() => {
    const map: Record<string, { entries: WatchEntry[]; detailed: boolean }> = {}
    const apply = (evt: EventPayload) => {
      if (evt.type !== 'request.completed') return
      const wid = evt.worker_id || (evt.payload?.worker_id as string | undefined)
      if (!wid) return
      const raw = evt.payload?.responds_to
      if (!Array.isArray(raw)) return
      const entries = raw
        .map((e: any): WatchEntry | null => {
          if (!e || typeof e.event !== 'string') return null
          return { event: e.event, desc: e.desc, parameters: e.parameters }
        })
        .filter((e): e is WatchEntry => e !== null)
      const detailed = evt.payload?.detail === true
      const prev = map[wid]
      const sameNames = prev && prev.entries.length === entries.length
        && prev.entries.every((e, i) => e.event === entries[i].event)
      if (!detailed && prev?.detailed && sameNames) return
      map[wid] = { entries, detailed }
    }
    for (const evt of events) apply(evt)
    // The detail stream's replies are newer: apply them last.
    for (const evt of detailReplies) apply(evt)
    return map
  }, [events, detailReplies])

  // Ask each displayed detail worker for its contract every time a detail
  // opens — including a reopen of the same worker: the catalogue is live and
  // may have changed, and the reply (like all live requests) can be lost.
  // Retry a few times until it answers; an answered empty list counts as
  // answered.
  const workerWatchRef = useRef(workerWatch)
  workerWatchRef.current = workerWatch
  const workersRef = useRef(workers)
  workersRef.current = workers
  useEffect(() => {
    const ids = detailIdsKey ? detailIds : []
    if (ids.length === 0) return
    let cancelled = false
    const timers = new Set<number>()
    const states = new Map<string, { index: number; detail: number; tick: number }>()
    const contract = (id: string) => workerWatchRef.current[id]
    const offline = (id: string) => {
      const w = workersRef.current.find((x) => x.id === id)
      return !!(w && w.online === false)
    }
    const askIndex = (id: string) => {
      sendWorkerEvent(id, 'worker.discover', { detail: true }).catch(() => {})
    }
    const later = (id: string, fn: () => void, ms: number) => {
      const timer = window.setTimeout(() => { timers.delete(timer); fn() }, ms)
      timers.add(timer)
    }
    const tick = (id: string) => {
      if (cancelled || offline(id)) return
      const state = states.get(id)
      if (!state) return
      state.tick += 1
      const c = contract(id)
      if (!c) {
        if (state.index < 5) { state.index += 1; askIndex(id) }
      } else if (!c.detailed && c.entries.length > 0 && state.detail < 3) {
        state.detail += 1
        sendWorkerEvent(id, 'worker.discover', { detail: true, cap: c.entries.map((e) => e.event) }).catch(() => {})
      }
      if (state.tick < 8) later(id, () => tick(id), 800)
    }
    for (const id of ids) {
      states.set(id, { index: 1, detail: 0, tick: 0 })
      askIndex(id)
      later(id, () => tick(id), 300)
    }
    return () => {
      cancelled = true
      for (const timer of timers) window.clearTimeout(timer)
    }
    // detailIdsKey captures the set; detailIds is read from the same render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [detailIdsKey])

  // Worker currently shown in the right-hand detail panel (workers view only).
  const selectedWorker = view === 'workers' ? workers.find(w => w.id === selectedWorkerId) : undefined

  // ── Split view ──
  const workersOfPane = (pi: 0 | 1) => (pi === 0 ? leftWorkers : rightWorkers)
  // The reason worker a pane's composer is aimed at: the first talk partner in
  // its selection (typed @-mentions refine it as usual).
  const paneReasonId = (pi: 0 | 1) => {
    for (const id of workersOfPane(pi)) {
      const w = workers.find((x) => x.id === id)
      if (w && isTalkPartnerType(w.type)) return id
    }
    return ''
  }
  const setModeFor = (workerId: string, m: string) => {
    setInputModes((prev) => {
      const next = { ...prev, [workerId]: m }
      setProjectStorage(INPUT_MODES_KEY, JSON.stringify(next))
      return next
    })
  }
  // Entering split goes full width: two conversations in one row do not fit the
  // single-column cap.
  // The single view's width while the split borrows the space: two columns need
  // the full width, but leaving the split must give the one column its own
  // setting back instead of keeping the split's. Kept in storage, not a ref, so
  // it survives a reload that lands back in the split.
  // Entering and leaving the split, kept separate so the sidebar's "open in
  // split" can enter it too. Each layout owns its settings slot: entering loads
  // the split pair (the single settings only seed a brand-new split), leaving
  // restores the single-pane settings untouched.
  const enterSplit = useCallback(() => {
    setPaneViewSettings(loadSplitViewSettings(paneViewSettings[0]))
    setSplit(true)
    // The new right pane starts as the empty chooser; callers that open a
    // specific view (a worker, a file preview, the other conversation) replace
    // it in the same batch after this call.
    setPaneContent(1, { kind: 'empty' })
    setPaneHistories(prev => [prev[0], emptyPaneHistory()])
  }, [paneViewSettings, setPaneContent])
  const leaveSplit = useCallback(() => {
    setPendingOtherFullscreenKey(null)
    const single = loadSingleViewSettings()
    setPaneViewSettings([single, single])
    setSplit(false)
    // The left pane survives as the single view (talk or detail); the right
    // pane's content and its talk state are dropped.
    setPaneContents(prev => [prev[0], { kind: 'talk' }])
    setPaneHistories(prev => [prev[0], emptyPaneHistory()])
    setRightWorkers(new Set())
    setComposers(([a]) => [a, emptyComposer()])
  }, [setPendingOtherFullscreenKey])
  const toggleSplit = useCallback(() => { if (split) leaveSplit(); else enterSplit() }, [split, leaveSplit, enterSplit])
  // The fullscreen "other pane" action exists in single view too: it opens
  // the split, carries the request across the remount, and lets the newly
  // mounted left pane host the surface inside the newly opened right pane.
  const openInOtherPane = useCallback((key: string) => {
    if (isMobile) return
    setPendingOtherFullscreenKey(key)
    if (!splitShown) enterSplit()
  }, [isMobile, splitShown, enterSplit, setPendingOtherFullscreenKey])
  const consumePendingOtherFullscreen = useCallback((key: string) => {
    if (pendingOtherFullscreenKeyRef.current !== key) return false
    setPendingOtherFullscreenKey(null)
    return true
  }, [setPendingOtherFullscreenKey])
  const otherPaneFullscreenBridge = useMemo(() => ({
    pendingKey: pendingOtherFullscreenKey,
    open: openInOtherPane,
    consume: consumePendingOtherFullscreen,
  }), [pendingOtherFullscreenKey, openInOtherPane, consumePendingOtherFullscreen])
  // If the split remount never claims the request (the surface disappeared or
  // another navigation won), drop it so it cannot surprise a later split.
  useEffect(() => {
    if (pendingOtherFullscreenKey === null) return
    const id = window.setTimeout(() => {
      if (pendingOtherFullscreenKeyRef.current === pendingOtherFullscreenKey) setPendingOtherFullscreenKey(null)
    }, 2000)
    return () => window.clearTimeout(id)
  }, [pendingOtherFullscreenKey, setPendingOtherFullscreenKey])
  // The sidebar's focused worker row (reported by Sidebar) and whether the
  // sidebar selector can own keyboard focus at all.
  const sidebarFocusWorkerRef = useRef<string | null>(null)
  const handleSidebarFocusWorker = useCallback((id: string | null) => {
    sidebarFocusWorkerRef.current = id
  }, [])
  // Stable handlers for the memoized Sidebar: inline arrows here would be new
  // on every live timeline render and re-render the worker list per chunk.
  const openSidebarEvent = useCallback((evt: EventPayload) => {
    if (isMobile) setSidebarOpen(false)
    openEventDetail(evt)
  }, [isMobile, openEventDetail])
  const closeSidebar = useCallback(() => setSidebarOpen(false), [])
  const hideSidebar = useCallback(() => setSidebarHidden(true), [])
  const sidebarFocusable = !isMobile && !sidebarHidden && !panel
  useEffect(() => {
    if (!sidebarFocusable && focusOwner === 'sidebar') {
      setFocusOwner(splitShown ? activePane : 0)
      sidebarFocusWorkerRef.current = null
    }
  }, [sidebarFocusable, focusOwner, splitShown, activePane])
  useEffect(() => {
    // The single view is always pane 0, even if a saved split left activePane 1.
    if (!splitShown && focusOwner === 1) focusPane(0)
  }, [splitShown, focusOwner, focusPane])
  // The sidebar's "open in split" (cmd+click, and the row menu in the single
  // view). From the single view it puts the worker in the right pane and makes
  // that pane active; already split, it opens the worker in the pane that is
  // NOT active (the active one keeps what it was showing).
  const openWorkerInSplit = useCallback((id: string) => {
    if (!split) {
      enterSplit()
      setPaneDetail(1, null)
      setRightWorkers(new Set([id]))
      focusPane(1)
    } else if (activePane === 0) {
      setPaneDetail(1, null)
      setRightWorkers(new Set([id]))
      focusPane(1)
    } else {
      setPaneDetail(0, null)
      setLeftWorkers(new Set([id]))
      focusPane(0)
    }
    selectView('talk')
  }, [split, activePane, enterSplit, focusPane, selectView, setPaneDetail])
  // The split's per-side hint/menu entries: open the worker in the named pane
  // (from the single view there is only the split action, so it falls back to
  // the same thing).
  const openWorkerInPane = useCallback((id: string, pi: 0 | 1) => {
    if (!split) { openWorkerInSplit(id); return }
    setPaneDetail(pi, null)
    if (pi === 0) setLeftWorkers(new Set([id]))
    else setRightWorkers(new Set([id]))
    focusPane(pi)
    selectView('talk')
  }, [split, openWorkerInSplit, focusPane, selectView, setPaneDetail])
  // Open a worker's detail view directly in a split pane, used by the
  // workspace group header's Cmd/Ctrl-held hint. From the single view this
  // enters the split with the detail in the new right pane.
  const openWorkerDetailInSplit = useCallback((id: string, tab?: WorkerDetailTab) => {
    clearWorkerUnread(id)
    if (!split) {
      enterSplit()
      setPaneDetail(1, { workerId: id, tab })
      focusPane(1)
    } else if (activePane === 0) {
      setPaneDetail(1, { workerId: id, tab })
      focusPane(1)
    } else {
      setPaneDetail(0, { workerId: id, tab })
      focusPane(0)
    }
    selectView('talk')
  }, [split, activePane, clearWorkerUnread, enterSplit, focusPane, selectView, setPaneDetail])
  const openWorkerDetailInPane = useCallback((id: string, pi: 0 | 1, tab?: WorkerDetailTab) => {
    if (!split) { openWorkerDetailInSplit(id, tab); return }
    clearWorkerUnread(id)
    setPaneDetail(pi, { workerId: id, tab })
    focusPane(pi)
    selectView('talk')
  }, [split, openWorkerDetailInSplit, clearWorkerUnread, focusPane, selectView, setPaneDetail])
  // Open a file in the global preview tab set and show the file preview view in
  // a split pane. Clicking a path in a talk pane opens the opposite pane (so
  // the conversation stays visible), replacing it if it was a talk/detail view
  // or reusing the preview pane when it already exists.
  const openFilePreview = useCallback((rawUrl: string, opts?: OpenFilePreviewOptions) => {
    const tab = openFilePreviewTab(rawUrl, opts?.renderType)
    if (!tab) return
    if (viewRef.current !== 'talk') selectView('talk')
    if (isMobile) { setPaneContent(0, { kind: 'files' }); return }
    if (!split) {
      enterSplit()
      setPaneContent(1, { kind: 'files' })
      return
    }
    const source = opts?.sourcePane ?? activePaneIndex
    let target = opts?.targetPane
    if (target == null) {
      // A click in the preview pane itself just adds/focuses a tab there.
      target = paneContents[source]?.kind === 'files' ? source : (source === 0 ? 1 : 0)
    }
    if (paneContents[target]?.kind !== 'files') setPaneContent(target, { kind: 'files' })
  }, [isMobile, split, activePaneIndex, enterSplit, selectView, setPaneContent, paneContents])
  // Open the file preview view with no address (from a menu); the preview's
  // own add bar takes the file address.
  const showFilePreviewInSplit = useCallback(() => {
    if (viewRef.current !== 'talk') selectView('talk')
    if (isMobile) { setPaneContent(0, { kind: 'files' }); return }
    if (!split) {
      enterSplit()
      setPaneContent(1, { kind: 'files' })
      focusPane(1)
      return
    }
    const target = paneContents[activePaneIndex]?.kind === 'files'
      ? activePaneIndex
      : (activePaneIndex === 0 ? 1 : 0)
    if (paneContents[target]?.kind !== 'files') setPaneContent(target, { kind: 'files' })
    focusPane(target)
  }, [isMobile, split, activePaneIndex, paneContents, enterSplit, focusPane, selectView, setPaneContent])
  const chooseEmptyTalk = useCallback((pi: 0 | 1) => {
    // Choosing the talk view from the placeholder or the view switcher never
    // copies another pane's conversation: it opens an awaiting prompt telling
    // the reader to pick a worker in the sidebar.
    setPaneContent(pi, { kind: 'talk', awaiting: true })
    if (pi === 0) setLeftWorkers(new Set())
    else setRightWorkers(new Set())
    setComposers(prev => {
      const empty = emptyComposer()
      return pi === 0 ? [empty, prev[1]] : [prev[0], empty]
    })
    setTargetPromptPane(prev => (prev === pi ? null : prev))
  }, [setPaneContent])
  const chooseEmptyFiles = useCallback((pi: 0 | 1) => {
    setPaneContent(pi, { kind: 'files' })
  }, [setPaneContent])
  const chooseEmptyDetail = useCallback((pi: 0 | 1, id: string) => {
    clearWorkerUnread(id)
    setPaneDetail(pi, { workerId: id })
  }, [clearWorkerUnread, setPaneDetail])
  // Right-click on the header's split button picks the new split's view in one
  // step instead of opening the empty chooser first.
  const openNewSplitWithView = useCallback((kind: PaneViewKind, workspaceId?: string) => {
    if (isMobile || split) return
    enterSplit()
    selectView('talk')
    focusPane(1)
    if (kind === 'talk') {
      chooseEmptyTalk(1)
      return
    }
    if (kind === 'files') {
      setPaneContent(1, { kind: 'files' })
      return
    }
    if (workspaceId) chooseEmptyDetail(1, workspaceId)
  }, [isMobile, split, enterSplit, selectView, focusPane, chooseEmptyTalk, setPaneContent, chooseEmptyDetail])
  // While the active pane shows a detail, clicking a sidebar worker swaps that
  // detail to the clicked worker instead of mutating a hidden talk selection.
  const selectActiveDetailWorker = useCallback((id: string) => {
    clearWorkerUnread(id)
    if (activeDetail) setPaneDetail(activePaneIndex, { workerId: id })
  }, [activeDetail, activePaneIndex, clearWorkerUnread, setPaneDetail])
  // Per-pane composer wiring, kept stable across live timeline events so the
  // memoized TalkInput skips re-rendering when only the conversation stream
  // advanced. Only selection/roster changes rebuild it (the reason-worker pick
  // and the prompt choices are derived from the pane's selected workers).
  const composerApi = useMemo(() => ([0, 1] as const).map((pi) => {
    const paneWorkers = pi === 0 ? leftWorkers : rightWorkers
    const reasonId = () => {
      for (const id of paneWorkers) {
        const w = talkRoster.find((x) => x.id === id)
        if (w && isTalkPartnerType(w.type)) return id
      }
      return ''
    }
    return {
      onInputChange: (v: string) => setPaneInput(pi, v),
      onModeChange: (m: string) => setModeFor(reasonId(), m),
      onTargetsChange: (next: string[]) => patchComposer(pi, { targets: next }),
      onAttachmentsChange: (a: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => setPaneAttachments(pi, a),
      onFocus: () => focusPane(pi),
      promptChoices: [...paneWorkers].filter(isPartnerId),
    }
  }), [leftWorkers, rightWorkers, talkRoster, isPartnerId, focusPane, patchComposer, setPaneInput, setPaneAttachments])
  // Right-click / Cmd+click on the jump-to-bottom arrow: open the current
  // pane's worker view in split (or the other pane when already split) at the
  // newest messages, while keeping a single view's scrolled-up reading place
  // in the left pane.
  const openViewInSplit = useCallback((from: 0 | 1) => {
    const source = from === 1 ? rightWorkers : leftWorkers
    const copy = new Set(source)
    if (!splitShown) {
      const scroller = document.querySelector('[data-pane-shell="0"] .talk-scroll') as HTMLElement | null
      const restore = captureScrollRestore(scroller)
      if (restore) setLeftScrollRestore(restore)
      enterSplit()
      setPaneDetail(1, null)
      setRightWorkers(copy)
      focusPane(1)
    } else {
      const target: 0 | 1 = from === 0 ? 1 : 0
      setPaneDetail(target, null)
      if (target === 1) setRightWorkers(copy)
      else setLeftWorkers(copy)
      setPinToLatestSignals(prev => target === 1
        ? [prev[0], prev[1] + 1]
        : [prev[0] + 1, prev[1]])
      focusPane(target)
    }
    selectView('talk')
  }, [splitShown, leftWorkers, rightWorkers, enterSplit, focusPane, selectView, setPaneDetail])

  // Stable per-pane split/menu callbacks for the memoized conversation view.
  const paneOpenInSplit = useMemo(() => ([0, 1] as const).map(pi => () => openViewInSplit(pi)), [openViewInSplit])
  const paneViewSwitches = useMemo<PaneViewSwitch[]>(() => {
    const workspaces = talkRoster
      .filter((w) => w.type === 'workspace')
      .slice()
      .sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id))
    return ([0, 1] as const).map(pi => ({
      workspaces,
      onSelect: (kind, workspaceId) => {
        focusPane(pi)
        if (kind === 'talk') {
          chooseEmptyTalk(pi)
          return
        }
        if (kind === 'files') {
          setPaneContent(pi, { kind: 'files' })
          return
        }
        if (workspaceId) chooseEmptyDetail(pi, workspaceId)
      },
    }))
  }, [talkRoster, focusPane, chooseEmptyTalk, setPaneContent, chooseEmptyDetail])

  // The restored pane already took its initial position in a child layout
  // effect; drop the request so a later remount (leaving the split) starts at
  // the live tail instead of replaying the old reading place.
  useEffect(() => {
    if (!leftScrollRestore || !splitShown) return
    setLeftScrollRestore(null)
  }, [leftScrollRestore, splitShown])

  // Closing a split window keeps the other pane and promotes it to the single
  // full-width view (Vim's :close / :only). The promoted pane can be a talk
  // conversation or a worker detail; the closed pane's content is discarded
  // rather than kept hidden underneath.
  const promotePaneToSingle = useCallback((keep: 0 | 1) => {
    if (!split) { focusPane(0); return }
    setPaneHistories(prev => [keep === 1 ? prev[1] : prev[0], emptyPaneHistory()])
    if (keep === 1) {
      const kept = paneContents[1]
      setPaneContents(prev => [prev[1], { kind: 'talk' }])
      setLeftWorkers(kept.kind === 'talk' ? new Set(rightWorkers) : new Set())
      setRightWorkers(new Set())
      setComposers(([, b]) => [b, emptyComposer()])
    }
    setTargetPromptPane(null)
    // leaveSplit drops the right pane and keeps the left content, so run it
    // after moving the kept right content into slot 0.
    leaveSplit()
    focusPane(0)
  }, [split, paneContents, rightWorkers, leaveSplit, focusPane])
  // Closing a detail view closes its pane like any other split window; with no
  // other pane (single view) it returns that pane to a fresh talk view. The
  // replaced conversation is never restored.
  const closePaneDetail = useCallback((pi: 0 | 1) => {
    if (splitShown) {
      promotePaneToSingle(pi === 0 ? 1 : 0)
    } else {
      setPaneContent(0, { kind: 'talk' })
    }
  }, [splitShown, promotePaneToSingle, setPaneContent])
  const closeCurrentWindow = useCallback(() => {
    if (focusOwner === 'sidebar') {
      if (sidebarFocusable) setSidebarHidden(true)
      return
    }
    if (!split) return // the last pane never closes the app
    promotePaneToSingle(focusOwner === 0 ? 1 : 0)
  }, [focusOwner, sidebarFocusable, split, sidebarHidden, promotePaneToSingle])
  const onlyCurrentWindow = useCallback(() => {
    if (focusOwner !== 0 && focusOwner !== 1) return
    if (split) promotePaneToSingle(focusOwner)
  }, [focusOwner, split, promotePaneToSingle])
  // Vim window rearrangement: each pane's conversations, composer, view
  // settings and prompt travel together, and the active pane follows its own
  // content, so the sidebar and input keep acting on the conversation the
  // reader was working in. The permutation helper is slot-count agnostic for
  // the eventual N-pane row; the state pairs below are its two-pane case.
  const movePane = useCallback((move: WindowMove) => {
    if (!splitShown) return
    const current: 0 | 1 = focusOwner === 'sidebar' ? activePane : focusOwner
    const perm = windowPermutation(2, current, move)
    if (perm.every((to, from) => to === from)) return
    const nextWorkers = permutePair<Set<string>>([leftWorkers, rightWorkers], perm)
    setLeftWorkers(nextWorkers[0])
    setRightWorkers(nextWorkers[1])
    setPaneContents((prev) => permutePair(prev, perm))
    setPaneHistories((prev) => permutePair(prev, perm))
    setComposers((prev) => permutePair(prev, perm))
    // Settings belong to the pane's content, so they travel with it.
    setPaneViewSettings((prev) => {
      const next = permutePair(prev, perm)
      saveSplitViewSettings(next[0], next[1])
      return next
    })
    setTargetPromptPane((prev) => (prev == null ? prev : (perm[prev] as 0 | 1)))
    const nextActive = perm[current] as 0 | 1
    setActivePane(nextActive)
    setFocusOwner((prev) => (typeof prev === 'number' ? nextActive : prev))
  }, [splitShown, focusOwner, activePane, leftWorkers, rightWorkers])
  const swapPanes = () => movePane('exchange')
  useWindowCommands({
    focusOwner,
    prevFocusOwnerRef,
    split,
    sidebarFocusable,
    sidebarFocusWorkerRef,
    focusPane,
    focusSidebar,
    enterSplit,
    openWorkerInSplit,
    movePane,
    closeCurrentWindow,
    onlyCurrentWindow,
  })
  // The ex command line's commands: the everyday actions that would otherwise
  // need a trip to the sidebar or the header. A command with children opens a
  // second level (workers to target, send modes) and runs on the leaf.
  const exTargets = useMemo(() => {
    const inView = [...talkWorkers].filter(isPartnerId)
    return inView.length > 0 ? inView : workers.filter(w => isTalkPartnerType(w.type)).map(w => w.id)
  }, [talkWorkers, isPartnerId, workers])
  // :tree opens the sidebar if it was hidden, makes sure the worker selector
  // is on screen (talk/events view, no management panel) and gives keyboard
  // focus to it; o/Enter then opens into the last focused talk pane.
  const focusTree = useCallback(() => {
    if (view !== 'talk' || panel) {
      selectView('talk')
    }
    setSidebarHidden(false)
    if (isMobile) {
      setSidebarOpen(true)
      return
    }
    focusSidebar()
  }, [view, panel, isMobile, sidebarHidden, focusSidebar, selectView])
  const exCommands: ExItem[] = useMemo(() => [
    {
      id: 'target',
      word: 'target',
      label: t('ex.target'),
      hint: t('ex.target.hint'),
      children: exTargets.map((id) => {
        const w = workers.find(x => x.id === id)
        return {
          id: 'target-' + id,
          label: w ? (w.label || w.id) : id,
          hint: targets.includes(id) ? t('ex.mode.current') : id,
          run: () => setTargets(Array.from(new Set([...targets, id]))),
        }
      }),
    },
    { id: 'stop', word: 'stop', label: t('ex.stop'), run: () => handleAbort() },
    {
      id: 'mode',
      word: 'mode',
      label: t('ex.mode'),
      children: (['append', 'interrupt', 'schedule'] as const).map(m => ({
        id: 'mode-' + m,
        word: m,
        label: t(('mode.' + m) as Parameters<typeof t>[0]),
        hint: currentInputMode === m ? t('ex.mode.current') : undefined,
        run: () => handleInputModeChange(m),
      })),
    },
    { id: 'split', word: 'split', label: t('ex.split'), run: () => toggleSplit() },
    {
      id: 'close', word: 'close', aliases: ['q', 'quit'],
      label: t('ex.close'), hint: t('ex.close.hint'),
      run: closeCurrentWindow,
    },
    {
      id: 'only', word: 'only',
      label: t('ex.only'), hint: t('ex.only.hint'),
      run: onlyCurrentWindow,
    },
    {
      id: 'theme',
      word: 'theme',
      label: t('ex.theme'),
      hint: t('ex.theme.hint'),
      children: (['auto', 'light', 'dark'] as const).map(m => ({
        id: 'theme-' + m,
        word: m,
        label: t(('theme.state.' + m) as Parameters<typeof t>[0]),
        hint: themeMode === m ? t('ex.mode.current') : undefined,
        run: () => setThemeMode(m),
      })),
    },
    {
      id: 'colorscheme',
      word: 'colorscheme',
      aliases: ['colorschema', 'color scheme', 'color', 'scheme'],
      label: t('ex.colorscheme'),
      hint: t('ex.colorscheme.hint'),
      children: (() => {
        const hidden = new Set(hiddenSchemes)
        const list = schemes.filter(sc => !hidden.has(sc.id))
        return (list.length > 0 ? list : schemes).map(sc => {
          const label = sc.labelKey ? t(sc.labelKey as Parameters<typeof t>[0]) : sc.name
          const current = selectedByGroup[sc.dark ? 'dark' : 'light'] === sc.id
          return {
            id: 'colorscheme-' + sc.id,
            label,
            hint: current ? t('ex.mode.current') : t(sc.dark ? 'theme.scheme.darkGroup' : 'theme.scheme.lightGroup'),
            onActive: () => {
              setPreviewScheme(sc)
              return () => setPreviewScheme(null)
            },
            run: () => confirmScheme(sc.id),
          }
        })
      })(),
    },
    { id: 'help', word: 'help', label: t('ex.help'), run: () => setShortcutsOpen(true) },
    { id: 'sidebar', word: 'sidebar', label: t('ex.sidebar'), run: () => setSidebarHidden(!sidebarHidden) },
    { id: 'tree', word: 'tree', label: t('ex.tree'), hint: t('ex.tree.hint'), run: focusTree },
  ], [t, exTargets, workers, targets, setTargets, handleAbort, currentInputMode, handleInputModeChange, toggleSplit, sidebarHidden, focusTree, closeCurrentWindow, onlyCurrentWindow, themeMode, setThemeMode, schemes, hiddenSchemes, selectedByGroup, confirmScheme, setPreviewScheme])
  // ── Global shortcuts ──
  // ⌘/Ctrl+P opens the command palette (worker switcher) and "?" the key list,
  // the WebUI's counterpart of the TUI's popups and help page. Browsers map
  // ⌘P/Ctrl+P to Print: preventDefault suppresses that where the browser allows
  // it, and where it does not the print dialog simply opens as well.
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  // The Vim-style ex command line: ':' or '/' pressed in normal mode (the
  // composer not focused). While the composer has focus those are characters.
  const [exMenu, setExMenu] = useState<':' | '/' | null>(null)
  useGlobalKeys({
    focusOwner,
    setPaletteOpen,
    setShortcutsOpen,
    setExMenu,
    focusComposer,
  })
  // Enter in the palette: make the chosen worker the active conversation.
  const switchToWorker = useCallback((id: string) => {
    clearWorkerUnread(id)
    if (activeDetail) setPaneDetail(activePaneIndex, null)
    selectOnlyWorker(id)
    selectView('talk')
    setPaletteOpen(false)
  }, [clearWorkerUnread, activeDetail, activePane, setPaneDetail, selectOnlyWorker, selectView])
  // Apply one history snapshot to its pane. Talk entries also restore that
  // pane's worker selection; detail and file preview entries replace the pane
  // content just like their original navigation actions did.
  const applyPaneHistoryEntry = useCallback((pi: 0 | 1, entry: PaneViewEntry) => {
    focusPane(pi)
    if (entry.kind === 'talk') {
      const next = new Set(entry.workers)
      setPaneContent(pi, { kind: 'talk' })
      if (pi === 0) setLeftWorkers(next)
      else setRightWorkers(next)
      writeTalkWorkersToUrl(next)
      if (next.size === 1) setMentionTarget([...next][0])
      else if (next.size === 0) setMentionTarget('')
      return
    }
    if (entry.kind === 'files') {
      setPaneContent(pi, { kind: 'files' })
      return
    }
    setPaneContent(pi, { kind: 'detail', workerId: entry.workerId, ...(entry.tab ? { tab: entry.tab } : {}) })
  }, [focusPane, setPaneContent])
  const goPaneHistory = useCallback((pi: 0 | 1, delta: -1 | 1) => {
    if (view !== 'talk' || mode !== 'project' || panel) return
    if (pi === 1 && !splitShown) return
    const hist = paneHistories[pi]
    const nextIndex = hist.index + delta
    if (nextIndex < 0 || nextIndex >= hist.entries.length) return
    const entry = hist.entries[nextIndex]
    setPaneHistories(prev => {
      const current = prev[pi]
      if (!current.entries[nextIndex]) return prev
      const next: [PaneHistory, PaneHistory] = [prev[0], prev[1]]
      next[pi] = { entries: current.entries, index: nextIndex }
      return next
    })
    applyPaneHistoryEntry(pi, entry)
  }, [view, mode, panel, splitShown, paneHistories, applyPaneHistoryEntry])
  const paneNavs = useMemo(() => ([0, 1] as const).map(pi => {
    const hist = paneHistories[pi]
    const available = view === 'talk' && mode === 'project' && !panel && (pi === 0 || splitShown)
    return (
      <PaneNavButtons
        paneIndex={pi}
        canBack={available && hist.index > 0}
        canForward={available && hist.index >= 0 && hist.index < hist.entries.length - 1}
        onBack={() => goPaneHistory(pi, -1)}
        onForward={() => goPaneHistory(pi, 1)}
      />
    )
  }), [paneHistories, view, mode, panel, splitShown, goPaneHistory])
  // One pane's composer, wired to that pane's own state. Focusing it activates
  // the pane, so send/abort (which read the active aliases) act on the side the
  // reader is typing in.
  const composerFor = (pi: 0 | 1) => (
    <TalkInput
      talkPartner={''}
      input={composers[pi].text}
      inputMode={inputModes[paneReasonId(pi)] || DEFAULT_INPUT_MODE}
      onInputChange={composerApi[pi].onInputChange}
      onSend={sendMessage}
      onAbort={handleAbort}
      onSlashCommand={handleSlashCommand}
      onModeChange={composerApi[pi].onModeChange}
      workers={talkRoster}
      archived={archived}
      mentionKey={composerFocus.pane === pi ? composerFocus.seq : 0}
      targets={composers[pi].targets}
      onTargetsChange={composerApi[pi].onTargetsChange}
      promptTarget={targetPromptPane === pi}
      onTargetPrompt={resolveTargetPrompt}
      // The prompt asks inside the current view: offer its workers (all of
      // them when the view is "all").
      promptChoices={composerApi[pi].promptChoices}
      isMobile={isMobile}
      singleSelect={workerSelectMode === 'single' && workersOfPane(pi).size > 0}
      fixedWorker={workerSelectMode === 'single' && workersOfPane(pi).size === 1 ? [...workersOfPane(pi)][0] : undefined}
      attachments={composers[pi].attachments}
      onAttachmentsChange={composerApi[pi].onAttachmentsChange}
      onFocus={composerApi[pi].onFocus}
      contentWidth={talkColumnMax(paneViewSettings[pi])}
      onOpenDetail={openWorkerDetail}
      roundUsages={pi === 1 ? rightRoundUsages : leftRoundUsages}
      onRefreshWorkers={refreshWorkers}
    />
  )

  // One conversation pane. In split view each pane keeps its own worker scope
  // and both stay visible; `active` (the pane the controls act on) decides who
  // takes the jump-to-bottom pulse and reports follow state to the trim gate.
  const talkPane = (key: string, paneWorkers: Set<string>, visible: boolean, active: boolean, pi: 0 | 1) => {
  const stream = pi === 1 ? rightStream : leftStream
  // This pane's own copy of the view settings: what the header popover edits
  // and the timeline renders with, independent of the other pane.
  const paneVS = paneViewSettings[pi]
  const paneContent = paneContents[pi]
  const awaitingWorker = paneContent.kind === 'talk' && paneContent.awaiting === true
  return (
    <div
      key={key}
      // Which pane this DOM belongs to (the Cmd+wheel text-size handler reads
      // it to resize only the pane under the pointer).
      data-pane={pi}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden',
        // visibility, not display: a hidden view keeps its layout and
        // therefore its scroll position.
        visibility: visible ? 'visible' : 'hidden',
        pointerEvents: visible ? 'auto' : 'none',
      }}
    >
      <PaneIndexContext.Provider value={pi}>
      <QuickSendDraftContext.Provider value={pi === 0 ? quickDraft0 : quickDraft1}>
      <FreezeWhenHidden active={visible}>
      <TalkView
        events={stream.events}
        talkWorkers={paneWorkers}
        onTraceClick={handleTraceClick}
        onShowEvent={openEventDetail}
        onLoadMore={stream.loadMore}
        hasOlder={stream.hasOlder}
        onMention={handleMention}
        onOpenDetail={openWorkerDetail}
        onAddFilter={addFilterWorker}
        onFocusWorker={filterOnlyWorker}
        deliveries={stream.deliveries}
        humanId={humanId}
        workerTypes={workerTypes}
        workerLabels={workerLabels}
        workers={talkRoster}
        workingWorkers={workingWorkers}
        thinkingExpanded={paneVS.thinkingExpanded}
        collapseEvents={paneVS.collapseEvents}
        streamingMode={paneVS.streamingMode}
        responseOnly={paneVS.responseOnly}
        viewSettings={paneVS}
        onToggleViewSetting={paneViewSettingApi[pi].onToggleViewSetting}
        onFontScale={paneViewSettingApi[pi].onFontScale}
        onTalkWidth={paneViewSettingApi[pi].onTalkWidth}
        isMobile={isMobile}
        onDecide={handleDecide}
        onCancelRequest={handleCancelRequest}
        pendingApprovals={pendingApprovals}
        onOpenApproval={openApprovalElicitation}
        onOpenApprovals={openAllApprovals}
        split={split && !isMobile}
        onToggleSplit={toggleSplit}
        onSplitWithView={openNewSplitWithView}
        onOpenInSplit={isMobile ? undefined : paneOpenInSplit[pi]}
        restoreScroll={pi === 0 ? leftScrollRestore : undefined}
        pinToLatestSignal={pinToLatestSignals[pi]}
        // A pane that is not the active one must not steer the other: only the
        // active conversation reports follow state or takes the pulse.
        scrollToBottomSignal={active ? sendPulse : undefined}
        // Each pane's follow state guards its own live-window trim; a hidden
        // cached view must not speak for the visible one.
        onFollowChange={visible ? stream.setFollowing : undefined}
        fetchOlder={fetchTalkOlder}
        fetchTrigger={fetchTalkTrigger}
        onQuickSend={pi === 1 ? quickSendRight : quickSendLeft}
        hideSidebarReveal={pi === 1}
        active={active}
        visible={visible}
        paneIndex={pi}
        paneNav={paneNavs[pi]}
        viewSwitch={paneViewSwitches[pi]}
        awaitingWorker={awaitingWorker}
        loading={(stream.initialLoading && streamEnabled) || !contextLoaded}
        scopeSeq={stream.scopeSeq}
      />
      </FreezeWhenHidden>
      </QuickSendDraftContext.Provider>
      </PaneIndexContext.Provider>
    </div>
  )
  }

  // One pane's detail surface. A pane shows either this or the talk view;
  // WorkerDetail's own fillHeight mode makes it a full-height pane surface
  // instead of a dialog. Worker-type extensions are supplied by WorkerDetail
  // (see workerDetailExtensions.ts).
  const detailPane = (pi: 0 | 1, detail: PaneDetail) => {
    const worker = workers.find((w) => w.id === detail.workerId)
    return (
      <PaneIndexContext.Provider value={pi}>
        <div
          data-pane={pi}
          style={{
            position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
            overflow: 'hidden', background: colors.panelBg,
          }}
        >
          {worker && worker.type === 'workspace' && (
            <WorkspaceView
              key={worker.id}
              worker={worker}
              paneIndex={pi}
              focused={splitShown && activePane === pi && focusOwner === pi}
              nav={paneNavs[pi]}
              viewSwitch={paneViewSwitches[pi]}
              onClose={() => closePaneDetail(pi)}
              onOpenDetail={() => openWorkerDetail(worker.id)}
            />
          )}
          {worker && worker.type !== 'workspace' && (
            <WorkerDetail
              key={worker.id + ':' + (detail.tab ?? 'info')}
              initialTab={detail.tab}
              worker={worker}
              allWorkers={workers}
              watch={workerWatch[worker.id]?.entries ?? []}
              watchResolved={!!workerWatch[worker.id]}
              onClose={() => closePaneDetail(pi)}
              headerAfter={paneNavs[pi]}
              viewSwitch={paneViewSwitches[pi]}
              archived={archived}
              onToggleArchived={toggleArchived}
              onDeleted={() => { closePaneDetail(pi); refreshWorkers() }}
              onRefresh={refreshWorkers}
              onOpenEvents={openWorkerEvents}
              busPort={context.bus_port}
              projectId={projectName}
              fillHeight
            />
          )}
        </div>
      </PaneIndexContext.Provider>
    )
  }

  const filePane = (pi: 0 | 1) => (
    <PaneIndexContext.Provider value={pi}>
      <div data-pane={pi} style={{ position: 'absolute', inset: 0 }}>
        <FilePreviewView
          paneIndex={pi}
          focused={splitShown && activePane === pi && focusOwner === pi}
          nav={paneNavs[pi]}
          viewSwitch={paneViewSwitches[pi]}
          onClose={() => closePaneDetail(pi)}
        />
      </div>
    </PaneIndexContext.Provider>
  )

  const emptyPane = (pi: 0 | 1) => (
    <PaneIndexContext.Provider value={pi}>
      <div data-pane={pi} style={{ position: 'absolute', inset: 0 }}>
        <EmptyPaneView
          paneIndex={pi}
          workers={workers}
          onChooseTalk={() => chooseEmptyTalk(pi)}
          onChooseFiles={() => chooseEmptyFiles(pi)}
          onChooseDetail={(id) => chooseEmptyDetail(pi, id)}
          onClose={() => closePaneDetail(pi)}
        />
      </div>
    </PaneIndexContext.Provider>
  )

  const renderPane = (pi: 0 | 1) => {
    const content = paneContents[pi]
    if (content.kind === 'detail') return detailPane(pi, content)
    if (content.kind === 'files') return filePane(pi)
    if (content.kind === 'empty') return emptyPane(pi)
    return talkPane('pane-' + pi, pi === 0 ? leftWorkers : rightWorkers, true, activePane === pi, pi)
  }

  // ── Render ──
  const bgUrl = (backgroundKind === 'image' && background.enabled !== false && background.image) ? `url("${background.image.replace(/"/g, '\\"')}")` : ''
  const appBackground = !!bgUrl && background.scope === 'app'
  // The talk-only scope paints behind the conversation column only, and is
  // limited to the actual talk view (not management panels / other views).
  const talkBackground = !!bgUrl && background.scope === 'talk' && view === 'talk' && !panel
  const imageOpacity = Math.min(1, Math.max(0.05, background.imageOpacity))
  const appSurfaceTranslucent = background.enabled !== false && background.scope === 'app'
  const headerBg = withAlphaColor(colors.bg, appSurfaceTranslucent ? background.sidebarOpacity : 1)
  const bgLayerStyle: React.CSSProperties = {
    position: 'absolute', inset: 0, zIndex: 0, pointerEvents: 'none',
    backgroundImage: bgUrl, backgroundSize: 'cover', backgroundPosition: 'center center', backgroundRepeat: 'no-repeat',
    opacity: imageOpacity,
  }
  const viewBack = useMemo(() => {
    if (!backToTalk || mode !== 'project' || panel || view === 'talk') return null
    return {
      onBack: () => { setFocusedElicitationId(null); selectView('talk') },
      title: t('nav.backToTalk'),
    }
  }, [backToTalk, mode, panel, view, selectView, t])
  const sidebarReveal = useMemo(() => ({
    hidden: !isMobile && sidebarHidden,
    folded: !isMobile && sidebarHidden,
    show: () => setSidebarHidden(false),
  }), [isMobile, sidebarHidden, setSidebarHidden])
  return (
    <FullscreenProfilesProvider value={{ profiles: fullscreenProfiles, updateProfile: updateFullscreenProfile }}>
    <FilePreviewOpenContext.Provider value={openFilePreview}>
    <ViewBackContext.Provider value={viewBack}>
    <FocusProvider value={focusContext}>
    <SidebarRevealContext.Provider value={sidebarReveal}>
    {appBackground && (
      <div
        data-niq-app-background=""
        style={{
          position: 'fixed', inset: 0, zIndex: 0, pointerEvents: 'none',
          backgroundImage: bgUrl, backgroundSize: 'cover', backgroundPosition: 'center center', backgroundRepeat: 'no-repeat',
          opacity: imageOpacity,
        }}
      />
    )}
    <div
      data-theme={dark ? 'dark' : 'light'}
      data-scheme={activeScheme.id}
      className="app-shell"
      style={{
        display: 'flex', color: colors.text,
        background: appBackground ? 'transparent' : colors.bg,
        position: 'relative', zIndex: 1,
        ['--niq-accent' as string]: colors.accent,
      } as React.CSSProperties}
    >
      <Sidebar
        key={'sidebar:' + projectBase}
        view={view}
        setView={selectView}
        workerSelectMode={workerSelectMode}
        onWorkerSelectModeChange={setWorkerSelectMode}
        filterWorkers={filterWorkers}
        onToggleFilterWorker={toggleFilterWorker}
        workers={workers}
        workspaceBranches={workspaceBranches}
      	  talkWorkers={sidebarTalkWorkers}
        onToggleWorker={toggleWorker}
        onSelectOnlyWorker={selectOnlyWorker}
        onSelectOnlyFilterWorker={selectOnlyFilterWorker}
        unreadWorkers={unreadWorkers}
        onClearWorkerUnread={clearWorkerUnread}
        onClearTalkWorkers={clearTalkWorkers}
        onClearFilterWorkers={clearFilterWorkers}
        mode={mode}
        project={projectName}
        onOpenResources={openResources}
        fromProject={fromProject ?? undefined}
        onReturnToProject={returnToProject}
        panel={panel}
        onSelectPanel={selectPanel}
        archived={archived}
        pendingApprovals={pendingElicitationCount}
        notifyPermission={notifyPermission}
        notifyOn={notifyOn}
        onToggleNotify={toggleNotify}
        notifySound={notifySound}
        onSetNotifySound={setNotifySound}
        notifyTone={notifyTone}
        onSetNotifyTone={setNotifyTone}
        isMobile={isMobile}
        open={sidebarOpen}
        onMention={handleMention}
        onOpenDetail={openWorkerDetail}
        onOpenEvent={openSidebarEvent}
        onOpenInSplit={isMobile ? undefined : openWorkerInSplit}
        onOpenInPane={isMobile ? undefined : openWorkerInPane}
        onOpenDetailInSplit={isMobile ? undefined : openWorkerDetailInSplit}
        onOpenDetailInPane={isMobile ? undefined : openWorkerDetailInPane}
        activeDetailId={activeDetail?.workerId}
        onSelectDetailWorker={selectActiveDetailWorker}
        onOpenFilePreview={showFilePreviewInSplit}
        splitShown={splitShown}
        onRefreshWorkers={refreshWorkers}
        onNavigate={closeSidebar}
        onHideSidebar={hideSidebar}
        onWidthChange={setSidebarWidthPx}
        onResizingChange={setSidebarResizing}
        collapsed={!isMobile && sidebarHidden}
        onKeyboardFocusWorker={handleSidebarFocusWorker}
        onQuickCreateWorker={handleQuickCreateWorker}
      />

      <div
        style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', position: 'relative' }}
        onMouseDownCapture={() => { if (focusOwner === 'sidebar') focusPane(splitShown ? activePane : 0) }}
      >
        {talkBackground && (
          <div data-niq-talk-background="" style={bgLayerStyle} />
        )}
        <div style={{
          position: 'relative', zIndex: 1, flex: 1, minWidth: 0, minHeight: 0,
          display: 'flex', flexDirection: 'column',
        }}>
        {/* Mobile top bar: hamburger opens the sidebar drawer, label shows the
            current view. Absent on desktop where the sidebar is always visible.
            Fixed border-box height keeps the detail overlay's top aligned to
            its bottom border. */}
        {isMobile && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, height: mobileTopBarHeight, boxSizing: 'border-box', padding: '0 16px', paddingTop: 'env(safe-area-inset-top, 0px)', borderBottom: '1px solid ' + colors.border, flexShrink: 0, background: headerBg, zIndex: 10 }}>
            <button
              onClick={() => setSidebarOpen(true)}
              title={t('app.menu')}
              style={{ background: 'none', border: '1px solid ' + colors.border, borderRadius: 4, padding: '5px 8px', cursor: 'pointer', display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
            >
              {/* Three drawn bars — the ☰ glyph is not vertically centered in
                  the monospace font, so draw it with real lines instead. */}
              <span style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                <span style={{ width: 14, height: 2, background: colors.textDim, borderRadius: 4 }} />
                <span style={{ width: 14, height: 2, background: colors.textDim, borderRadius: 4 }} />
                <span style={{ width: 14, height: 2, background: colors.textDim, borderRadius: 4 }} />
              </span>
            </button>
            <ViewBackButton compact />
            <strong style={{ fontSize: fontSizes.md, color: colors.text }}>
              {panel === 'templates' ? t('sidebar.templates')
                : panel === 'providers' ? t('sidebar.providers')
                : panel === 'projects' ? t('sidebar.projects')
                : mode !== 'project' ? t('sidebar.projects')
                : view === 'talk' ? t('nav.talk')
                : view === 'events' ? t('nav.events')
                : view === 'approvals' ? t('nav.approvals')
                : view === 'mcp' ? t('nav.mcp')
                : view === 'programs' ? t('sidebar.programs')
                : t('nav.workers')}
            </strong>
            {mode === 'project' && !panel && view === 'talk' && (
              <span style={{ marginLeft: 'auto' }}>
                <ViewSettingsControl settings={viewSettings} onToggle={toggleViewSetting} onFontScale={setFontScale} onWidth={setTalkWidth} />
              </span>
            )}
          </div>
        )}
        {mode === 'project' && !panel && projectName && projRunning === false && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, padding: '10px 24px', borderBottom: '1px solid ' + colors.border, background: colors.bgLight, flexShrink: 0 }}>
            <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>●</span>
            <span style={{ flex: 1, color: colors.text, fontSize: fontSizes.sm }}>
              {t('project.stoppedBanner')}
            </span>
            {startProjErr && (
              <span title={startProjErr} style={{ color: colors.toolFailed, fontSize: fontSizes.sm, maxWidth: '40%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{startProjErr}</span>
            )}
            <span
              onClick={startCurrentProject}
              className="btn-hover"
              style={{ cursor: startingProj ? 'default' : 'pointer', opacity: startingProj ? 0.6 : 1, display: 'inline-flex', alignItems: 'center', gap: 6, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
            >
              {startingProj && <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />}
              {startingProj ? t('projects.starting') : t('projects.start')}
            </span>
          </div>
        )}
        {mode !== 'project' && panel !== 'providers' && providerReady === false && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, padding: '10px 24px', borderBottom: '1px solid ' + colors.border, background: colors.bgLight, flexShrink: 0 }}>
            <span style={{ color: colors.accent, fontSize: fontSizes.sm }}>●</span>
            <span style={{ flex: 1, color: colors.text, fontSize: fontSizes.sm }}>
              {t('providers.setupBanner')}
            </span>
            <span
              onClick={() => selectPanel('providers')}
              className="btn-hover"
              style={{ cursor: 'pointer', display: 'inline-flex', alignItems: 'center', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
            >
              {t('providers.setupAction')}
            </span>
          </div>
        )}
        {showFirstRun ? (
          // First run: the guide takes the main area; the sidebar beside it stays
          // live (its project/provider panels are what the steps point at).
          <Onboarding embedded onFinish={finishOnboarding} />
        ) : mode !== 'project' ? (
          panel === 'onboarding' ? <Onboarding embedded onFinish={finishOnboarding} onOpenProviders={() => selectPanel('providers')} /> : panel === 'templates' ? <TemplatesView isMobile={isMobile} /> : panel === 'vault' ? <VaultView /> : panel === 'providers' ? <ProvidersView /> : <ProjectsView onOpenProject={openProject} onGoToProviders={() => selectPanel('providers')} />
        ) : panel === 'onboarding' ? (
          <Onboarding embedded onFinish={finishOnboarding} />
        ) : panel === 'templates' ? (
          <TemplatesView isMobile={isMobile} />
        ) : panel === 'vault' ? (
          <VaultView />
        ) : panel === 'providers' ? (
          <ProvidersView />
        ) : panel === 'projects' ? (
          <ProjectsView onOpenProject={openProject} />
        ) : view === 'programs' ? (
          <div key="programs" className="fade-in" style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            <ProgramsView project={projectName} isMobile={isMobile} />
          </div>
        // Re-key the talk wrapper on the stream scope so switching the selected
        // conversation remounts with a fresh list instead of keeping a stale
        // one. Only the message list fades (see TalkView's scroller): the
        // composer and the view header stay put, so the input box does not
        // blink on every worker switch. Mirrors the events view, which re-keys
        // the same way on its filter stream.
        // In single mode each open conversation keeps its own mounted view
        // (hidden when not shown), so switching back restores its scroll
        // position, open runs and full-screen reader instead of remounting.
        // Multi mode keeps the one combined view, re-keyed on the stream scope
        // as before.
        ) : view === 'talk' ? (
          <SplitShownContext.Provider value={splitShown}>
          <OtherPaneFullscreenContext.Provider value={otherPaneFullscreenBridge}>
          <div key={splitShown ? 'talk-split' : workerSelectMode === 'single' ? 'talk-single' : 'talk'} data-pane-shell={splitShown ? undefined : 0} style={{ position: 'relative', flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            {splitShown ? (
              <SplitLayout
                panes={[
                  {
                    key: 'pane-0',
                    content: renderPane(0),
                    footer: paneContents[0].kind === 'talk' && !paneContents[0].awaiting ? composerFor(0) : undefined,
                  },
                  {
                    key: 'pane-1',
                    content: renderPane(1),
                    footer: paneContents[1].kind === 'talk' && !paneContents[1].awaiting ? composerFor(1) : undefined,
                  },
                ]}
                activeIndex={activePane}
                ratio={splitRatio}
                onRatioChange={setSplitRatio}
                onActivate={focusPane}
                onSwap={swapPanes}
                minRatio={SPLIT_RATIO_MIN}
                maxRatio={SPLIT_RATIO_MAX}
                labels={{
                  resize: t('talk.split.resize'),
                  menuOpen: t('talk.split.menu.open'),
                  presets: [t('talk.split.menu.left'), t('talk.split.menu.even'), t('talk.split.menu.right')],
                  swap: t('talk.split.swap'),
                }}
              />
            ) : (
              <>
                {/* Re-key the talk wrapper on the stream scope so switching the
                    selected conversation remounts with a fresh list instead of
                    keeping a stale one. In single mode each open conversation
                    keeps its own mounted view (hidden when not shown), so
                    switching back restores its scroll position, open runs and
                    full-screen reader instead of remounting. Multi mode keeps
                    the one combined view. */}
                {paneContents[0].kind === 'talk' ? (
                  <>
                    <div style={{ flex: 1, minWidth: 0, minHeight: 0, position: 'relative' }}>
                      {[...talkViewIds].sort().map((id) => {
                        const scoped = id ? new Set([id]) : talkWorkers
                        const shown = id === talkViewIds[0]
                        return talkPane(id || 'all', scoped, shown, shown, 0)
                      })}
                    </div>
                    {paneContents[0].kind === 'talk' && !paneContents[0].awaiting ? composerFor(pane) : null}
                  </>
                ) : renderPane(0)}
              </>
            )}
          </div>
          </OtherPaneFullscreenContext.Provider>
          </SplitShownContext.Provider>
        ) : view === 'approvals' ? (
          <div key="approvals" className="fade-in" style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            <ApprovalsView pending={elicitations.pending} decided={elicitations.decided} onAnswer={answerElicitation} isMobile={isMobile} focusId={focusedElicitationId} />
          </div>
        ) : view === 'mcp' ? (
          <div key="mcp" className="fade-in" style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            <McpView
              workers={workers}
              isMobile={isMobile}
              onRefresh={refreshWorkers}
            />
          </div>
        ) : view === 'workers' ? (
          <div key="workers" className="fade-in" style={{ flex: 1, position: 'relative', display: 'flex', overflow: 'hidden' }}>
            <WorkersView
              workers={workers}
              archived={archived}
              selectedId={selectedWorkerId}
              onSelect={selectWorker}
              isMobile={isMobile}
              onRefresh={refreshWorkers}
              busPort={context.bus_port}
              pendingCreateJson={pendingWorkerCreate}
              onPendingCreateConsumed={() => setPendingWorkerCreate(null)}
            />
            {selectedWorker && (
              <Modal
                onClose={() => setSelectedWorkerId(null)}
                // Same centered dialog footprint as the worker detail overlay
                // opened from talk, so every worker detail opens as a modal.
                width={520}
                maxHeight="84vh"
                zIndex={300}
                bare
              >
                <WorkerDetail
                  key={selectedWorker.id}
                  worker={selectedWorker}
                  allWorkers={workers}
                  watch={workerWatch[selectedWorker.id]?.entries ?? []}
                  watchResolved={!!workerWatch[selectedWorker.id]}
                  onClose={() => setSelectedWorkerId(null)}
                  archived={archived}
                  onToggleArchived={toggleArchived}
                  onDeleted={(id) => { setSelectedWorkerId(null); refreshWorkers() }}
                  onRefresh={refreshWorkers}
                  onOpenEvents={openWorkerEvents}
                  busPort={context.bus_port}
                  projectId={projectName}
                />
              </Modal>
            )}
          </div>
        ) : (
          <>
            {/* On mobile the app-level top bar heads the page, so the in-view
                header is skipped (same as the talk view). */}
            {!isMobile && (
              <ViewHeader
                title={t('nav.events')}
                right={
                <span style={{ fontSize: fontSizes.sm, color: colors.textMuted, display: 'flex', alignItems: 'center', gap: 8 }}>
                  {filterWorkers.size > 0 && (
                    <>
                      {t('events.filtering')} <strong style={{ color: colors.textDim }}>[{[...filterWorkers].join(', ')}]</strong>
                      {/* Traffic direction: which side of the filtered
                          workers' events to show. Both checked = default. */}
                      {(['sent', 'received'] as const).map(role => (
                        <label key={role} style={{ display: 'inline-flex', alignItems: 'center', gap: 4, marginLeft: 12, cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm }}>
                          <input type="checkbox" checked={filterRoles.has(role)} onChange={() => toggleFilterRole(role)} style={{ margin: 0 }} />
                          {t(role === 'sent' ? 'events.role.sent' : 'events.role.received')}
                        </label>
                      ))}
                      {traceFilter && ' · '}
                    </>
                  )}
                  {traceFilter && (
                    <>
                      {t('events.trace')} <strong style={{ color: colors.textDim }}>{traceFilter}</strong>
                    </>
                  )}
                  {filterWorkers.size === 0 && !traceFilter && (
                    <strong style={{ color: colors.textDim }}>{t('events.allWorkers')}</strong>
                  )}
                  {traceFilter && (
                    <span
                      onClick={clearTraceFilter}
                      style={{ cursor: 'pointer', color: colors.textDimmed, textDecoration: 'underline', marginLeft: 12, fontSize: fontSizes.sm }}
                    >
                      {t('app.clear')}
                    </span>
                  )}
                </span>
              }
            />
            )}

            <div key="events" className="fade-in" style={{ flex: 1, position: 'relative', display: 'flex', overflow: 'hidden' }}>
              <div key={eventsStreamKey} ref={listRef} onScroll={handleScroll} onWheel={markEventsManual} onPointerDown={markEventsManual} onTouchStart={markEventsManual} className="fade-in" style={{ flex: 1, minWidth: 0, overflow: 'auto', fontSize: fontSizes.md, padding: '0 24px 16px 24px', overflowAnchor: 'none' }}>
                {events.length > 0 && <div ref={sentinelRef} style={{ height: 1 }} />}
                {/* min-width lets the wide fixed columns scroll horizontally on
                    narrow (phone) viewports instead of collapsing. */}
                <table style={{ width: '100%', minWidth: 680, borderCollapse: 'separate', borderSpacing: 0, tableLayout: 'fixed', fontSize: fontSizes.md }}>
                  <thead>
                    <tr style={{ textAlign: 'left', color: colors.textDimmed, fontSize: fontSizes.xs }}>
                      <th style={{ padding: '6px 6px', width: 80, position: 'sticky', top: 0, background: colors.bg, zIndex: 1, boxShadow: 'inset 0 -1px 0 ' + colors.border }} title={t('events.col.time.tooltip')}>{t('events.col.time')}</th>
                      <th style={{ padding: '6px 6px', width: 180, position: 'sticky', top: 0, background: colors.bg, zIndex: 1, boxShadow: 'inset 0 -1px 0 ' + colors.border }} title={t('events.col.type.tooltip')}>{t('events.col.type')}</th>
                      <th style={{ padding: '6px 6px', width: 240, position: 'sticky', top: 0, background: colors.bg, zIndex: 1, boxShadow: 'inset 0 -1px 0 ' + colors.border }} title={t('events.col.workerId.tooltip')}>{t('events.col.workerId')}</th>
                      <th style={{ padding: '6px 6px', width: 120, position: 'sticky', top: 0, background: colors.bg, zIndex: 1, boxShadow: 'inset 0 -1px 0 ' + colors.border }} title={t('events.col.reception.tooltip')}>{t('events.col.reception')}</th>
                      <th style={{ padding: '6px 6px', position: 'sticky', top: 0, background: colors.bg, zIndex: 1, boxShadow: 'inset 0 -1px 0 ' + colors.border }} title={t('events.col.content.tooltip')}>{t('events.col.content')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {events.map((evt) => (
                      <EventRow key={evt.id} evt={evt} selected={evt.id === selectedEventId} onSelect={selectEvent} onOpenWorker={handleSelectWorker} deliveries={deliveries} workerTypes={workerTypes} isMobile={isMobile} />
                    ))}
                  </tbody>
                </table>
              </div>
              {/* Floating jump-to-bottom: shown while the list isn't pinned to
                  the bottom. Clicking re-pins so live updates follow again. */}
              {!eventsAtBottom && (
                <ScrollToBottomButton
                  onClick={() => {
                    autoScrollRef.current = true
                    setEventsAtBottom(true)
                    leftStream.setFollowing(true)
                    listRef.current?.scrollTo({ top: listRef.current.scrollHeight, behavior: 'smooth' })
                  }}
                  title={t('app.scrollToBottom')}
                  colors={colors}
                  bottom={16}
                />
              )}
            </div>
          </>
        )}

        {/* Detail panel anchored to the page-level column, so it spans the full
            height including the view title — the same drawer the events list
            uses, reachable from the talk timeline's tool cards. */}
        {detailEvt && (
          isMobile ? (
            <MobileDetailPanel>
              <EventDetail evt={detailEvt} deliveries={deliveries} canGoBack={detailStack.length > 0} onBack={handleDetailBack} onFindPair={handleFindRequestPair} onTraceClick={handleTraceClick} onClose={() => { setSelectedEventId(null); setDetailEvt(null) }} />
            </MobileDetailPanel>
          ) : (
            <ResizablePanel width={detailWidth} minWidth={DETAIL_MIN_WIDTH} onWidthChange={handlePanelResize}>
              <EventDetail evt={detailEvt} deliveries={deliveries} canGoBack={detailStack.length > 0} onBack={handleDetailBack} onFindPair={handleFindRequestPair} onTraceClick={handleTraceClick} onClose={() => { setSelectedEventId(null); setDetailEvt(null) }} />
            </ResizablePanel>
          )
        )}
        </div>
      </div>

      {/* In-place worker detail overlay (opened from talk via right-click), so
          the detail pops up over the current view instead of navigating away. */}
      {(() => {
        const w = detailOverlayId ? workers.find(x => x.id === detailOverlayId) : undefined
        if (!w) return null
        return (
          <Modal
            onClose={() => setDetailOverlayId(null)}
            // The same footprint as the create-unit dialog: this is a read
            // panel with a few forms, not a page, and the old 780×780 box was
            // mostly empty space.
            width={520}
            maxHeight="84vh"
            zIndex={300}
            bare
          >
            <WorkerDetail
              // Keyed by the requested tab: asking for another tab while the
              // panel is already open must remount, since the tab is local
              // state initialized on mount.
              key={w.id + ':' + (detailOverlayTab ?? 'info')}
              initialTab={detailOverlayTab ?? undefined}
              worker={w}
              allWorkers={workers}
              watch={workerWatch[w.id]?.entries ?? []}
              watchResolved={!!workerWatch[w.id]}
              onClose={() => setDetailOverlayId(null)}
              archived={archived}
              onToggleArchived={toggleArchived}
              onDeleted={(id) => { setDetailOverlayId(null); refreshWorkers() }}
              onRefresh={refreshWorkers}
              onOpenEvents={openWorkerEvents}
              busPort={context.bus_port}
              projectId={projectName}
            />
          </Modal>
        )
      })()}

      {/* Quick switcher (⌘P) and the key list (?) — both portal to the body. */}
      <CommandPalette
        open={paletteOpen}
        workers={workers}
        selected={talkWorkers}
        onClose={() => setPaletteOpen(false)}
        onPick={switchToWorker}
      />
      <ShortcutHelp open={shortcutsOpen} onClose={() => setShortcutsOpen(false)} />
      {exMenu && (
        <ExCommandPalette prefix={exMenu} commands={exCommands} onClose={() => setExMenu(null)} />
      )}
      <CredentialPromptModal
        entry={credentialPromptEntry}
        onAnswer={answerElicitation}
      />
      {clipboardWorkerPrompt && (
        <div
          data-clipboard-worker-prompt=""
          style={{
            position: 'fixed', right: 16, bottom: 16, zIndex: 600,
            width: 340, maxWidth: 'calc(100vw - 32px)',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
            padding: '12px 14px', display: 'flex', flexDirection: 'column', gap: 10,
          }}
        >
          <div style={{ color: colors.text, fontSize: fontSizes.sm, fontWeight: 600 }}>
            {t('workers.clipboard.title')}
          </div>
          <div style={{ color: colors.textDim, fontSize: fontSizes.sm, lineHeight: 1.5 }}>
            {t('workers.clipboard.desc', {
              id: String(clipboardWorkerPrompt.id ?? ''),
              type: String(clipboardWorkerPrompt.type ?? ''),
            })}
          </div>
          <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
            <span
              onClick={() => setClipboardWorkerPrompt(null)}
              className="btn-hover"
              style={{ cursor: 'pointer', userSelect: 'none', color: colors.textDim, border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', fontSize: fontSizes.sm }}
            >
              {t('workers.clipboard.dismiss')}
            </span>
            <span
              onClick={confirmClipboardWorker}
              className="btn-hover"
              style={{ cursor: 'pointer', userSelect: 'none', color: colors.accent, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 10px', fontSize: fontSizes.sm }}
            >
              {t('workers.clipboard.create')}
            </span>
          </div>
        </div>
      )}
      {isMacOS() && !isMobile && (
        <div
          data-sidebar-toggle-layer=""
          style={{
            position: 'absolute', top: 0, left: 0,
            // In the macOS desktop shell the native traffic lights sit at the
            // window's top-left, so the folded toggle starts after them. Move
            // the layer with transform (compositor-friendly) on the same
            // timing as the sidebar's margin transition.
            transform: `translateX(${sidebarHidden
              ? (isMacDesktopApp() ? 90 : 10)
              : Math.max(0, sidebarWidthPx - 47)}px)`,
            height: viewHeaderHeight(),
            display: 'flex', alignItems: 'center', zIndex: 40,
            transition: sidebarResizing
              ? 'none'
              : `transform ${SIDEBAR_SLIDE_MS}ms ${SIDEBAR_SLIDE_EASE}`,
          }}
        >
          <SidebarRevealButton
            onClick={() => setSidebarHidden(!sidebarHidden)}
            label={sidebarHidden ? t('sidebar.show') : t('sidebar.hide')}
          />
        </div>
      )}
    </div>
    </SidebarRevealContext.Provider>
    </FocusProvider>
    </ViewBackContext.Provider>
    </FilePreviewOpenContext.Provider>
    </FullscreenProfilesProvider>
  )
}
