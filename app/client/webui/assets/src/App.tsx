import { Fragment, useEffect, useState, useRef, useCallback, useMemo, useLayoutEffect, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
import Sidebar from './views/Sidebar'
import ChevronButton from './components/ChevronButton'
import EventRow from './views/EventRow'
import EventDetail from './views/EventDetail'
import TalkView from './views/TalkView'
import WorkersView from './views/WorkersView'
import WorkerDetail from './views/WorkerDetail'
import Modal from './components/Modal'
import ProjectsView from './views/ProjectsView'
import TemplatesView from './views/TemplatesView'
import ProvidersView from './views/ProvidersView'
import VaultView from './views/VaultView'
import ProgramsView from './views/ProgramsView'
import McpView from './views/McpView'
import ViewHeader from './components/ViewHeader'
import ViewSettingsControl from './components/ViewSettingsControl'
import Onboarding from './components/Onboarding'
import { leadingMentions, mentionsIn, mergeTargets, getRoundMeta } from './components/talk-utils'
import ApprovalsView from './views/ApprovalsView'
import TalkInput from './components/TalkInput'
import ResizablePanel from './components/ResizablePanel'
import { useTheme, fontSizes } from './theme'
import { useI18n } from './i18n'
import { usePolling } from './hooks/usePolling'
import { useApprovalNotifications } from './hooks/useApprovalNotifications'
import { useIsMobile } from './hooks/useIsMobile'
import { CONTROL } from './services/api'
import { captureScrollAnchor, settleScrollAnchor, type ScrollAnchor } from './views/talk/scrollAnchor'
import ScrollToBottomButton from './views/talk/ScrollToBottomButton'
import { nearTopPx } from './views/talk/useChatScroll'
import { talkColumnMax, normalizeTalkWidth, TALK_WIDTH_FULL, TALK_WIDTH_STANDARD } from './views/talk/column'
import { loadWorkerSelectMode, saveWorkerSelectMode, type WorkerSelectMode } from './workerSelectorPrefs'
import { isDesktopShell } from './services/desktop'
import { isVisibleRow } from './views/talk/timeline'
import { sendInput, abortWorker, fetchWorkers, loadEventsBefore, fetchEventsByRequest, fetchContext, getApiBase, fetchArchived, setArchived as apiSetArchived, fetchApprovals, decideApproval, startProject, sendWorkerEvent, fetchProviders, fetchOnboarding, updateOnboarding, providersUsable, projectPath } from './services/api'
import { isTalkPartnerType, USER_WORKER_ID, RESPONSE_ONLY_TYPES, type ApprovalEntry, type ContextInfo, type EventPayload, type InputContent, type ProjectInfo, type OnboardingState, type StagedAttachment, type ViewMode, type ViewSettings, type ViewSettingKey, type WatchEntry, type WorkerDetailTab, type WorkerInfo } from './types'

// How many history events the WebUI pages back per /api/events/before call
// (both the initial watermark backfill and the load-more pagination).
const HISTORY_PAGE = 100
// Older events are merged into the timeline in small frames rather than as one
// 100-row commit. A single commit spends ~100ms mounting rows and parsing
// markdown, which is a visible hitch (especially at 120Hz); the scroll anchor
// holds across the chunks, so the reader stays put while history fills in.
const HISTORY_CHUNK = 10

// The talk view's noise blacklist: live-only partials. A blacklist, not a
// whitelist of content, so a new capability event (worker.discover, a future
// meta tool, …) reaches the timeline by default instead of silently vanishing.
// Lifecycle presence is filtered from the rows in TalkView; worker.ready stays
// on the wire because the worker detail derives its watch contract from it.
const TALK_EXCLUDE = ['reason.thinking_delta', 'reason.text_delta', 'request.progressed']

// How long the desktop sidebar takes to slide shut. Matches the width
// transition on its root (see Sidebar's rootStyle); the panel stays mounted for
// this long and is then dropped.
const SIDEBAR_COLLAPSE_MS = 240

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
const DEFAULT_VIEW_SETTINGS: ViewSettings = {
  thinkingExpanded: true,
  streamingMode: false,
  responseOnly: false,
  collapseEvents: false,
  fontScale: 1,
  talkWidth: TALK_WIDTH_STANDARD,
  fullscreenFontScale: 1,
  fullscreenWidth: 65,
  centered: false,
}
function loadViewSettings(): ViewSettings {
  // A phone starts at the full width, which is what it always had; the width
  // control can still narrow it, and a stored choice always wins.
  const phone = typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 768px)').matches
  try {
    const raw = localStorage.getItem(VIEW_SETTINGS_KEY)
    if (raw) {
      const saved = JSON.parse(raw) as Partial<ViewSettings>
      // An older build stored the width as a percentage; normalizeTalkWidth
      // maps it onto a fixed step (100 stays "full").
      const talkWidth = saved.talkWidth === undefined
        ? (phone ? TALK_WIDTH_FULL : undefined)
        : normalizeTalkWidth(saved.talkWidth)
      return {
        ...DEFAULT_VIEW_SETTINGS,
        ...saved,
        ...(talkWidth !== undefined ? { talkWidth } : null),
      }
    }
  } catch { /* fall through to defaults */ }
  return phone ? { ...DEFAULT_VIEW_SETTINGS, talkWidth: TALK_WIDTH_FULL } : DEFAULT_VIEW_SETTINGS
}

// The range Cmd/Ctrl + wheel can reach. Wider than the popover's four presets
// (which stay the quick choices) but small enough that every step still reads.
const FONT_SCALE_MIN = 0.7
const FONT_SCALE_MAX = 2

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
// window is bounded separately by trimLive (App.tsx), never here.
function mergeEvents(existing: EventPayload[], incoming: EventPayload[]): EventPayload[] {
  const seen = new Set(existing.map((e) => e.id))
  const out = existing.slice()
  for (const e of incoming) {
    if (!seen.has(e.id)) {
      seen.add(e.id)
      out.push(e)
    }
  }
  out.sort((a, b) => a.timestamp - b.timestamp || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  return out
}

// The reason worker arms a defensive round watchdog every round (a `timeout`
// timer) and cancels it once the tools resolve. Its request_id carries this
// stable prefix (see core/impl/reason/capability.go watchdogCallIDPrefix), which
// tags the arm, its reply and its cancellation alike. The events are delivered
// live but never persisted; dropping them here keeps the talk/events views from
// being flooded with bookkeeping the human never needs to see. Keep this in sync
// with the Go constant.
const WATCHDOG_REQUEST_PREFIX = 'niq_wd_'
function isWatchdogNoise(evt: EventPayload): boolean {
  return !!evt.request_id && evt.request_id.startsWith(WATCHDOG_REQUEST_PREFIX)
}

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
function composeInput(text: string, attachments: StagedAttachment[], targets: string[]): InputContent[] {
  const content: InputContent[] = []
  const note = [stampNow()]
  if (targets.length > 1) {
    note.push(`This message was addressed to ${targets.length} workers: ${targets.map(id => '@' + id).join(', ')}.\nEach of them received this same message.`)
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
function pushLocation(panel: Panel | null, view: ViewMode | null) {
  const url = new URL(window.location.href)
  if (panel) url.searchParams.set('panel', panel)
  else url.searchParams.delete('panel')
  if (view && view !== 'talk') url.searchParams.set('view', view)
  else url.searchParams.delete('view')

  const next = url.pathname + url.search + url.hash
  const current = window.location.pathname + window.location.search + window.location.hash
  if (next === current) return
  window.history.pushState({ panel, view }, '', next)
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

export default function App() {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const [sidebarOpen, setSidebarOpen] = useState(false)

  // ── Theme sync ──
  useEffect(() => {
    document.documentElement.style.background = colors.bg
    document.body.style.background = colors.bg
    const root = document.getElementById('root')
    if (root) root.style.background = colors.bg
  }, [colors.bg])

  // Mirror the theme onto <html> as well: styles.css keys off [data-theme],
  // and portaled UI (context menus, pickers) mounts outside .app-shell, so the
  // attribute has to live on the root for those subtree rules to apply.
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  }, [dark])

  // ── State ──
  const [events, setEvents] = useState<EventPayload[]>([])
  const [workers, setWorkers] = useState<WorkerInfo[]>([])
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
  const [context, setContext] = useState<ContextInfo>({ mode: 'project' })
  const [panel, setPanel] = useState<Panel | null>(() => {
    // ?panel=<tab> keeps the open management tab in the address bar, so a reload
    // (or a link) lands on the tab you were looking at instead of back in the
    // project's talk view.
    return panelFromLocation()
  })
  // Ask /api/context which surface the current URL is: the control plane's own
  // page answers "control", a project page (/p/<id>/) answers "project". The
  // base is read from the CURRENT pathname, so this also resolves after an
  // in-SPA mode switch done with history.pushState.
  const refreshContext = useCallback(() => {
    fetchContext().then(setContext).catch(() => {
      // A stopped project's own API is unreachable, but the control plane still
      // serves the shell — fall back to the pathname (control has no match).
      const m = window.location.pathname.match(/^\/p\/([^/]+)/)
      setContext(m
        ? { mode: 'project', project: decodeURIComponent(m[1]) }
        : { mode: 'control' })
    })
  }, [])

  useEffect(() => { refreshContext() }, [refreshContext])

  // Back/Forward walk the panel history: the URL is the source of truth, so a
  // popstate re-derives the open tab — and the surface — instead of leaving the
  // view behind.
  useEffect(() => {
    const onPop = () => {
      setPanel(panelFromLocation())
      setView(viewFromLocation() ?? 'talk')
      refreshContext()
    }
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [refreshContext])
  const [archived, setArchived] = useState<Set<string>>(new Set())
  // Input mode is remembered per reason worker (the @ target the message is
  // aimed at), defaulting to append; see INPUT_MODES_KEY / DEFAULT_INPUT_MODE.
  const [inputModes, setInputModes] = useState<Record<string, string>>(() => {
    try { return JSON.parse(localStorage.getItem(INPUT_MODES_KEY) || '{}') } catch { return {} }
  })
  // Set while the live event stream is down / auto-reconnecting, so we can
  // surface a visible "grab the logs" banner instead of silently missing new
  // messages.
  const [streamDropped, setStreamDropped] = useState(false)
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
  const sseOpenAtRef = useRef(0)
  const sseReconnectsRef = useRef(0)
  const sseLastEvtAtRef = useRef(0)
  const [mentionKey, setMentionKey] = useState(0)
  const [filterWorkers, setFilterWorkers] = useState<Set<string>>(new Set())
  const [selectedEventId, setSelectedEventId] = useState<string | null>(null)
  const [selectedWorkerId, setSelectedWorkerId] = useState<string | null>(null)
  // Worker shown in an in-place detail overlay (opened from the talk view by
  // right-clicking a badge), without navigating to the workers view.
  const [detailOverlayId, setDetailOverlayId] = useState<string | null>(null)
  // Tab the overlay should open on (null = its default). Set beside the id so a
  // deep link ("Readme") and a plain open are the same state transition.
  const [detailOverlayTab, setDetailOverlayTab] = useState<WorkerDetailTab | null>(null)
  const [detailWidth, setDetailWidth] = useState<number>(detailDefaultWidth)
  // Worker detail drawer: the same wide default the program drawer uses ('80%' of
  // the container, which also follows window resizes). A readme is prose and
  // benefits from the room; dragging snaps it to a pixel width.
  const [workerDetailWidth, setWorkerDetailWidth] = useState<number | string>('80%')
  const detailDraggedRef = useRef(false)
  const [deliveries, setDeliveries] = useState<Record<string, string[]>>({})
  // Selected talk worker(s), restored from the URL (?talk=id1,id2) so a refresh
  // re-establishes the same conversation.
  //
  // Split view keeps one selection per pane: the sidebar and the composer act
  // on the ACTIVE pane (see talkWorkers below), and the stream subscribes to
  // the union so neither pane loses its events.
  const [leftWorkers, setLeftWorkers] = useState<Set<string>>(() => readTalkWorkersFromUrl())
  const [rightWorkers, setRightWorkers] = useState<Set<string>>(() => readTalkWorkersFromUrl())
  const [split, setSplit] = useState(false)
  const [activePane, setActivePane] = useState<0 | 1>(0)
  // Share of the row the left pane takes. The divider drag writes it, clamped
  // so neither side can be dragged away.
  const [splitRatio, setSplitRatio] = useState(0.5)
  // One composer per pane (see ComposerState). The sidebar and @-mentions act on
  // the ACTIVE pane, so the aliases below follow it; each pane's TalkInput is
  // wired to its own entry explicitly.
  const [composers, setComposers] = useState<[ComposerState, ComposerState]>(() => [emptyComposer(), emptyComposer()])
  // The pane everything reads from: the active one while split, the only one
  // otherwise (leaving split with the right pane active falls back to the left).
  const pane: 0 | 1 = split ? activePane : 0
  const composer = composers[pane]
  const input = composer.text
  const targets = composer.targets
  const attachments = composer.attachments
  const mentionTarget = composer.mentionTarget
  const sending = composer.sending
  // The pane the controls act on. Everything below keeps reading `talkWorkers`
  // and calling `setTalkWorkers`, so switching panes redirects the sidebar, the
  // composer, its targets and drafts without touching each call site.
  const talkWorkers = split && activePane === 1 ? rightWorkers : leftWorkers
  const paneRef = useRef({ split, activePane })
  paneRef.current = { split, activePane }
  // Stable on purpose: callbacks capture it once (useCallback deps hold their
  // own lists) and it still writes to whichever pane is active when called.
  const setTalkWorkers = useCallback((next: Set<string>) => {
    if (paneRef.current.split && paneRef.current.activePane === 1) setRightWorkers(next)
    else setLeftWorkers(next)
  }, [])
  const patchComposer = useCallback((pane: 0 | 1, patch: Partial<ComposerState>) => {
    setComposers((prev) => {
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], ...patch }
      return next
    })
  }, [])
  const setPaneInput = useCallback((pane: 0 | 1, v: string | ((prev: string) => string)) => {
    setComposers((prev) => {
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], text: typeof v === 'function' ? v(prev[pane].text) : v }
      return next
    })
  }, [])
  const setPaneAttachments = useCallback((pane: 0 | 1, v: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => {
    setComposers((prev) => {
      const next: [ComposerState, ComposerState] = [{ ...prev[0] }, { ...prev[1] }]
      next[pane] = { ...next[pane], attachments: typeof v === 'function' ? v(prev[pane].attachments) : v }
      return next
    })
  }, [])
  const setInput = useCallback((v: string | ((prev: string) => string)) => setPaneInput(paneRef.current.activePane, v), [setPaneInput])
  const setTargets = useCallback((v: string[]) => patchComposer(paneRef.current.activePane, { targets: v }), [patchComposer])
  const setAttachments = useCallback((v: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => setPaneAttachments(paneRef.current.activePane, v), [setPaneAttachments])
  const setMentionTarget = useCallback((v: string) => patchComposer(paneRef.current.activePane, { mentionTarget: v }), [patchComposer])
  const setSending = useCallback((v: boolean) => patchComposer(paneRef.current.activePane, { sending: v }), [patchComposer])
  // Desktop: the sidebar can be hidden (the pattern logo hides it; the header's
  // left button restores it). Persisted like the other UI prefs.
  const [sidebarHidden, setSidebarHiddenState] = useState<boolean>(() => {
    try { return globalThis.localStorage?.getItem('niq-sidebar-hidden') === '1' } catch { return false }
  })
  // Collapsing and revealing are slides, not mounts: the panel is pulled out of
  // the flex row by its own width (negative margin) and dropped once it is
  // off-screen. Revealing mounts it displaced, then releases it on the next
  // painted frame so the same transition plays inward. Reversing mid-flight
  // just cancels the pending step and lets the slide run back from where it is.
  // Nothing about the panel's own geometry changes, so its content never
  // reflows and the composer-alignment measurement stays valid throughout.
  const [sidebarClosing, setSidebarClosing] = useState(false)
  const [sidebarEntering, setSidebarEntering] = useState(false)
  const sidebarCloseTimer = useRef(0)
  const sidebarEnterFrame = useRef(0)
  const setSidebarHidden = (v: boolean) => {
    const wasHidden = sidebarHidden
    setSidebarHiddenState(v)
    try { globalThis.localStorage?.setItem('niq-sidebar-hidden', v ? '1' : '0') } catch { /* ignore */ }
    window.clearTimeout(sidebarCloseTimer.current)
    cancelAnimationFrame(sidebarEnterFrame.current)
    if (v) {
      if (wasHidden) return
      // Mounted and visible: let the slide finish, then unmount.
      setSidebarEntering(false)
      setSidebarClosing(true)
      sidebarCloseTimer.current = window.setTimeout(() => setSidebarClosing(false), SIDEBAR_COLLAPSE_MS)
      return
    }
    if (sidebarClosing) {
      // Reversed while collapsing: the element is still mounted, so dropping
      // the flag slides it back in from where it is.
      setSidebarClosing(false)
      return
    }
    if (wasHidden) {
      // Fresh mount: start displaced, then release on the next painted frame.
      setSidebarEntering(true)
      sidebarEnterFrame.current = requestAnimationFrame(() => {
        sidebarEnterFrame.current = requestAnimationFrame(() => setSidebarEntering(false))
      })
    }
  }
  useEffect(() => () => {
    window.clearTimeout(sidebarCloseTimer.current)
    cancelAnimationFrame(sidebarEnterFrame.current)
  }, [])
  // ⌘B (ctrl+B off macOS) folds the sidebar away and back -- the same toggle
  // the header button and the edge chevron drive. Only in the desktop shell:
  // in a browser tab ⌘B belongs to the browser (bookmarks bar) and is not
  // reliably cancellable. A dialog owns the keyboard while it is open.
  useEffect(() => {
    if (!isDesktopShell()) return
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return
      if (e.key.toLowerCase() !== 'b') return
      if (document.querySelector('[role="dialog"]')) return
      e.preventDefault()
      setSidebarHidden(!sidebarHidden)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [sidebarHidden, sidebarClosing])
  // Talk view settings (moved from TalkView's header to the sidebar), persisted
  // to localStorage so they survive reloads / new sessions.
  const [viewSettings, setViewSettings] = useState<ViewSettings>(loadViewSettings)
  // Shared with the sidebar (the rows) and the composer (whether a lone target
  // may be configured). Persisted like the other selector preferences.
  const [workerSelectMode, setWorkerSelectMode] = useState<WorkerSelectMode>(loadWorkerSelectMode)
  // The worker a single-selection sidebar has fixed on, if exactly one.
  const singleTalkWorker = workerSelectMode === 'single' && talkWorkers.size === 1 ? [...talkWorkers][0] : ''
  useEffect(() => { saveWorkerSelectMode(workerSelectMode) }, [workerSelectMode])
  // One draft per worker in single mode: switching conversations swaps the
  // composer's text, so a half-written message follows the worker it was meant
  // for (and comes back when you return). Multi mode keeps the one shared draft.
  const talkDraftsRef = useRef<Record<string, string>>({})
  const draftOwnerRef = useRef('')
  useLayoutEffect(() => {
    // Split view has a composer per pane: each keeps its own text, so there is
    // nothing to swap between panes.
    if (split) return
    if (workerSelectMode !== 'single') {
      if (draftOwnerRef.current) talkDraftsRef.current[draftOwnerRef.current] = input
      draftOwnerRef.current = ''
      return
    }
    const prev = draftOwnerRef.current
    const next = singleTalkWorker
    if (prev === next) return
    if (prev) talkDraftsRef.current[prev] = input
    draftOwnerRef.current = next
    setInput(next ? talkDraftsRef.current[next] ?? '' : '')
  }, [workerSelectMode, singleTalkWorker, input, split])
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
  const toggleViewSetting = (k: ViewSettingKey) => {
    setViewSettings(vs => {
      const next = { ...vs, [k]: !vs[k] }
      try { localStorage.setItem(VIEW_SETTINGS_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // Font size is a choice rather than a switch, so it has its own setter (and
  // skips toggleViewSetting, whose boolean flip would corrupt the multiplier).
  const setFontScale = (fontScale: number) => {
    setViewSettings(vs => {
      const next = { ...vs, fontScale }
      try { localStorage.setItem(VIEW_SETTINGS_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // The conversation column's width, a choice like the text size.
  const setTalkWidth = (talkWidth: number) => {
    setViewSettings(vs => {
      const next = { ...vs, talkWidth }
      try { localStorage.setItem(VIEW_SETTINGS_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // The full-screen reader has its own multiplier, stored beside the
  // conversation's so the two never move each other.
  const setFullscreenFontScale = (fullscreenFontScale: number) => {
    setViewSettings(vs => {
      const next = { ...vs, fullscreenFontScale }
      try { localStorage.setItem(VIEW_SETTINGS_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // The reader's measure cap, stored with its font size.
  const setFullscreenWidth = (fullscreenWidth: number) => {
    setViewSettings(vs => {
      const next = { ...vs, fullscreenWidth }
      try { localStorage.setItem(VIEW_SETTINGS_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // Cmd/Ctrl + wheel over the conversation (or the full-screen reader, which
  // portals out of the view but keeps this state) scales the reading text the
  // same way the view-settings popover does, only continuously — and each
  // surface has its own size. A trackpad emits a burst of small deltas, so they
  // are accumulated and committed once a frame, which keeps a single gesture
  // from racing through the whole range. Diagrams own their own Cmd+wheel zoom
  // and are left alone.
  const fontScaleRef = useRef(viewSettings.fontScale || 1)
  fontScaleRef.current = viewSettings.fontScale || 1
  const fullscreenFontScaleRef = useRef(viewSettings.fullscreenFontScale || 1)
  fullscreenFontScaleRef.current = viewSettings.fullscreenFontScale || 1
  useEffect(() => {
    let acc = 0
    let raf = 0
    // Which size this gesture is changing: the reader that received the wheel.
    let fullscreen = false
    const flush = () => {
      raf = 0
      const delta = acc
      acc = 0
      if (!delta) return
      const current = fullscreen ? fullscreenFontScaleRef.current : fontScaleRef.current
      const next = Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, Math.round(current * Math.exp(-delta * 0.0018) * 100) / 100))
      if (Math.abs(next - current) < 0.005) return
      if (fullscreen) {
        fullscreenFontScaleRef.current = next
        setFullscreenFontScale(next)
      } else {
        fontScaleRef.current = next
        setFontScale(next)
      }
    }
    const onWheel = (e: WheelEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return
      const target = e.target as Element | null
      if (target?.closest?.('.niq-mermaid-zone')) return
      const zone = target?.closest?.('[data-font-zoom]')
      if (!zone) return
      fullscreen = zone.getAttribute('data-font-zoom') === 'fullscreen'
      // Also stops the browser's own page zoom, which Cmd+wheel would trigger.
      e.preventDefault()
      acc += e.deltaY
      if (!raf) raf = requestAnimationFrame(flush)
    }
    document.addEventListener('wheel', onWheel, { passive: false, capture: true })
    return () => {
      document.removeEventListener('wheel', onWheel, true)
      if (raf) cancelAnimationFrame(raf)
    }
    // setFontScale is a stable closure over the state setter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // The talk input's default panel height, reported by the sidebar from its
  // fixed bottom band. The composer sizes itself to this line; the sidebar
  // never stretches to the composer, so a memory of a manually resized box
  // cannot drag the sidebar's divider with it.
  const [composerDefaultHeight, setComposerDefaultHeight] = useState<number | undefined>(undefined)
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

  const eventsRef = useRef<EventPayload[]>([])
  const seenRef = useRef<Set<string>>(new Set())
  const deliveriesRef = useRef<Record<string, string[]>>({})
  const watermarkRef = useRef('')
  const listRef = useRef<HTMLDivElement>(null)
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
  // Which scroller is currently following the live tail (true = pinned to the
  // bottom). Both the talk and events scrollers report through setActiveFollowing.
  // It exists only to guard the live-window trim below: a trim must never run
  // while the reader is scrolled up, or it would shift their viewport.
  const activeFollowingRef = useRef(true)
  // "No older history" latch for the current paging scope. The ref answers the
  // synchronous checks inside loadMore; the state mirrors it so the talk view
  // can hide its "load earlier" control and stop the wheel from asking again.
  const noMoreRef = useRef(false)
  const [noMore, setNoMore] = useState(false)
  const markNoMore = useCallback((v: boolean) => {
    noMoreRef.current = v
    setNoMore((prev) => (prev === v ? prev : v))
  }, [])

  // Bound the live list's memory/DOM as new events stream in. Applied inline in
  // the append commit (so growth and trim are one render, never a flash of an
  // oversized list). Runs only while following (new content is at the bottom, so
  // trimming the top is invisible) and only past TRIM_HIGH; keeps the newest
  // TRIM_LOW events aligned to a block boundary so a folded run is never cut in
  // half. The dropped events are older history still in the store, so the "no
  // older history" latch is cleared to let the reader page them back if they
  // scroll up.
  const trimLive = useCallback((list: EventPayload[]): EventPayload[] => {
    if (!activeFollowingRef.current || list.length <= TRIM_HIGH) return list
    let start = list.length - TRIM_LOW
    while (start > 0 && !isVisibleRow(list[start])) start--
    if (start <= 0) return list
    markNoMore(false)
    return list.slice(start)
  }, [markNoMore])
  const setActiveFollowing = useCallback((v: boolean) => { activeFollowingRef.current = v }, [])
  // Switching the visible view mounts a fresh scroller, which starts pinned to
  // the bottom until it reports its first scroll.
  useEffect(() => { activeFollowingRef.current = true }, [view])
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
  const finishOnboarding = async (viewMode: 'resident' | 'task') => {
    try {
      const raw = localStorage.getItem('niq-sidebar-worker-filter')
      const f = raw ? JSON.parse(raw) : {}
      localStorage.setItem('niq-sidebar-worker-filter', JSON.stringify({ ...f, groupBy: viewMode === 'task' ? 'workspace' : 'none' }))
    } catch { /* ignore storage failure */ }
    const next: OnboardingState = { done: true, skipped: false }
    setOnboarding(next)
    try { await updateOnboarding(next) } catch { /* the guide is local until told otherwise */ }
    window.location.reload()
  }

  // selectPanel opens a management tab in place — you keep the project you are
  // in while checking its providers or templates — but records the tab in the
  // URL (?panel=<tab>), so the address always says which surface is showing and
  // reload / back behave like pages. Leaving the panels drops the parameter
  // again.
  const selectPanel = (next: Panel) => {
    setPanel(next)
    pushLocation(next, null)
  }

  const projectBase = getApiBase()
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
    window.history.pushState({ spa: true }, '', CONTROL + '/' + from)
    setPanel(null)
    refreshContext()
  }, [refreshContext, projectName])

  const openProject = useCallback((id: string) => {
    window.history.pushState({ spa: true }, '', projectPath(id))
    setPanel(null)
    setView('talk')
    refreshContext()
  }, [refreshContext])

  const returnToProject = useCallback(() => {
    if (fromProject) openProject(fromProject)
  }, [fromProject, openProject])
  // Page title: append the attached project name when there is one.
  useEffect(() => {
    document.title = projectName ? `niq · ${projectName}` : 'niq'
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

  // Picking a View (talk/events/workers) leaves the management panels and
  // closes the mobile drawer.
  const selectView = (v: ViewMode) => {
    setPanel(null)
    setView(v)
    pushLocation(null, v)
    setSidebarOpen(false)
  }

  // ── SSE stream key ──
  // The SSE is a *project-level* subscription to the event stream. It
  // reconnects (rebuilding the timeline) whenever the stream's filter actually
  // changes: the events view's worker/trace filter, or the talk view's selected
  // conversation worker(s). Selecting a talk worker therefore tears down and
  // re-establishes the stream scoped to that worker server-side — the events
  // array holds only that conversation, so the newest-N trim can never drop it
  // and the earlier client-side re-scope fetch is unnecessary.
  	const responseOnly = viewSettings.responseOnly
  const streamingMode = viewSettings.streamingMode
  const collapseEvents = viewSettings.collapseEvents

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
  const streamTalkWorkers = useMemo(() => {
    // Split: the stream serves both panes, so it subscribes to their union. A
    // pane with no pick watches everything, and a union filter would hide those
    // events from it -- so one empty pane means no worker filter at all (each
    // TalkView still narrows locally).
    if (split) {
      if (leftWorkers.size === 0 || rightWorkers.size === 0) return new Set<string>()
      const ids = new Set(leftWorkers)
      for (const id of rightWorkers) ids.add(id)
      return ids
    }
    if (!KEEP_TALK_VIEWS || workerSelectMode !== 'single' || !singleTalkWorker) return talkWorkers
    const ids = new Set(talkWorkers)
    for (const id of openTalkViews) ids.add(id)
    return ids
  }, [split, leftWorkers, rightWorkers, workerSelectMode, singleTalkWorker, talkWorkers, openTalkViews])
  const talkScope = useMemo(() => [...streamTalkWorkers].sort(), [streamTalkWorkers])

  // The history query for the talk timeline. Shared by the load-more pager and
  // the turn-usage backfill so both walk the same slice of the store.
  const talkLoadOpts = useMemo(() => ({
    workers: talkScope,
    types: responseOnly ? [...RESPONSE_ONLY_TYPES] as string[] : [],
    exclude: TALK_EXCLUDE,
  }), [talkScope, responseOnly])

  // The talk stream scopes server-side over talkScope when a worker is picked;
  // with none picked it leaves the worker filter off entirely (see talkScope)
  // and the client-side scope in TalkView does the narrowing.
  // streamingMode is part of the key because it decides whether delta partials
  // are needed on the live stream — toggling it re-scopes the stream's blacklist.
  // collapseEvents does not filter the stream, but it changes the visible block
  // structure wholesale: re-keying rebuilds the timeline from the latest page
  // and pins the bottom, instead of trying to preserve a position through a
  // fold/unfold that can change the row count by orders of magnitude.
  const talkScopeKey = talkScope.join(',')
  const streamKey = view === 'events'
    ? 'events-' + [...filterWorkers].sort().join(',') + '-' + [...filterRoles].sort().join(',') + '-' + traceFilter
    : view === 'talk'
      ? 'talk-' + talkScopeKey + (responseOnly ? '-ro' : '') + (streamingMode ? '-live' : '') + (collapseEvents ? '-fold' : '')
      : 'all'
  // Mirrors streamKey for async callbacks (the history fetch) to detect that
  // their stream was torn down while the request was in flight.
  const streamKeyRef = useRef(streamKey)
  streamKeyRef.current = streamKey
  // The scope the timeline currently holds, so a stream change that only ADDS
  // a conversation (another cached single-mode view) can keep its events: the
  // new stream is a superset, so nothing on screen can be stale.
  const streamScopeRef = useRef<{ ids: string[]; suffix: string; talk: boolean }>({ ids: [], suffix: '', talk: false })

  // The stream handler runs below the notifications hook's declaration order,
  // so it reaches it through a ref: a terminal response (a reply that asked
  // for no tool calls) announces itself when it arrives live.
  const announceResponseRef = useRef<(evt: EventPayload, onOpen: () => void) => void>(() => {})

  // The talk view's blacklist of "invisible" events. It is deliberately short
  // (a blacklist, not a whitelist): anything not named here reaches the
  // timeline, so a newly added event type shows up without touching this list.
  // Delta partials are hidden unless streaming is on, because the live stream
  // needs them to render in-flight thinking/text while history never does.
	const talkExclude: string[] = streamingMode ? [] : TALK_EXCLUDE

  useEffect(() => {
    // No project → no event stream. This also has to wait for the project name:
    // context starts out optimistically as "project" before /api/context
    // answers, so guarding on the mode alone opened a stream on the control
    // page, whose 404 then lit the "stream dropped" banner there for good.
    if (mode !== 'project' || !projectName) return
    // A stopped project has no bus to subscribe to: the stopped banner owns
    // that state, and connecting to a dead port would only race the reconnect
    // loop behind it.
    if (projRunning === false) return
    // A management panel shows control-plane data; the project's event stream is
    // not on screen, so it is not opened (and cannot drop behind one).
    if (panel) return
    // The SSE is a project-level subscription; its filter follows the active
    // view. The events view scopes by its worker/trace filter; the talk view
    // scopes to the selected conversation worker(s) (worker_id OR target OR
    // recipient — the same envelope semantics as TalkView's relevantEvents and
    // the backend's workerMatchesAny), so the stream only ever ships that
    // conversation. An empty talk selection means the unfiltered stream.
    const params = new URLSearchParams()
  	  if (view === 'events') {
      for (const id of filterWorkers) params.append('worker', id)
      for (const role of filterRoles) params.append('role', role)
      if (traceFilter) params.set('trace', traceFilter)
    } else if (view === 'talk') {
      // Scope to the picked conversation workers only. An empty selection sends
      // no worker param at all (an unfiltered stream, narrowed client-side by
      // TalkView) rather than every talk partner — see talkScope.
      for (const id of talkScope) params.append('worker', id)
      if (responseOnly) for (const t of RESPONSE_ONLY_TYPES) params.append('type', t)
      for (const t of talkExclude) params.append('exclude', t)
    }
    const url = projectBase + `/api/stream?${params}`

    // A streamKey change normally clears the timeline immediately: the
    // incoming stream has a different scope, so no stale rows may flash before
    // history arrives. The exception is a change of the talk worker set alone
    // (a cached conversation joins or leaves the subscription): every view
    // filters rows by its own worker set, so rows the stream no longer covers
    // are simply not rendered, while keeping them lets the open views keep
    // their scroll position instead of being emptied and refilled.
    const suffix = view === 'talk' ? streamKey.slice('talk-'.length + talkScopeKey.length) : ''
    const prevScope = streamScopeRef.current
    // Split keeps its timeline across a scope change too: the stream only
    // re-subscribes (the union changed), each pane filters rows by its own
    // worker set, and wiping the list would re-pin both panes to the bottom
    // under a reader who was halfway up. Only talk-to-talk counts: coming back
    // from the events view must not keep that view's timeline.
    const kept = view === 'talk' && prevScope.talk && prevScope.suffix === suffix &&
      (split || (KEEP_TALK_VIEWS && prevScope.ids.length > 0))
    streamScopeRef.current = { ids: view === 'talk' ? talkScope : [], suffix, talk: view === 'talk' }
    if (!kept) {
      setEvents([])
      eventsRef.current = []
      seenRef.current.clear()
      // A rebuilt timeline remounts its scroller pinned to the bottom.
      activeFollowingRef.current = true
      setDeliveries({})
      deliveriesRef.current = {}
      setSelectedEventId(null)
      setDetailEvt(null)
      setDetailStack([])
    }

    // Page backwards from the watermark to fill history. Issued once the stream
    // advertises its watermark. History is merged into the current timeline
    // (dedup by id, sorted) rather than replacing it: the live stream may have
    // already delivered events — including the watermark event itself — and a
    // wipe would drop them. The merged result is the same clean, correctly-
    // ordered timeline a rebuild would produce.
    const myKey = streamKey
    const loadInitialHistory = async (watermark: string) => {
    	  if (!watermark) return
      markNoMore(false)
      const limit = HISTORY_PAGE
      const isTalk = view === 'talk'
      const workers = view === 'events' ? [...filterWorkers] : isTalk ? talkScope : []
      const roles = view === 'events' ? [...filterRoles] : []
      const trace = view === 'events' ? traceFilter : ''
      const opts = isTalk
        // History never streams, so delta partials are hidden here even when
        // the live stream keeps them for in-flight rendering.
        ? { workers: talkScope, types: responseOnly ? [...RESPONSE_ONLY_TYPES] as string[] : [],
            exclude: TALK_EXCLUDE }
        : { workers, roles, trace }
      try {
        // Merge history into whatever the live stream has already delivered
        // (the watermark event itself arrives this way) instead of wiping:
        // events consumed between connect and this response are newer than
        // the history page and would be lost to a wipe. mergeEvents dedupes
        // by id and sorts, so the result is the clean timeline a rebuild
        // would produce. The streamKey guard drops responses from a torn-
        // down stream, so a slow fetch can't pollute the successor timeline.
      	  const older = (await loadEventsBefore(watermark, limit, opts)) as EventPayload[]
        if (streamKeyRef.current !== myKey) return
        // Watchdog bookkeeping persisted before it became transient (and
        // anything else carrying the marker) must not surface from history
        // either — the live-stream filter alone leaves old pages polluted.
        const filtered = older.filter((e) => e.type !== 'event.delivered' && !isWatchdogNoise(e))
        const merged = mergeEvents(eventsRef.current, filtered)
        eventsRef.current = merged
        setEvents(merged)
        // Diagnostic: after a history re-pull (initial load or a reconnect
        // re-fetch), report whether the most recent send is present again. This
        // tells us, when the live stream dropped right after a send, whether
        // the re-pull recovered it or it's still missing (and thus being
        // dropped/taken by seenRef rather than a backfill gap).
        const ls = lastSendRef.current
        if (ls && Date.now() - ls.t < 60_000) {
          const found = merged.some(e => e.type === 'worker.input' &&
            typeof e.payload?.text === 'string' && (e.payload.text as string).includes(ls.text))
          console.warn(`[stream-diag] re-pull: recent-send=${found ? 'found' : 'MISSING'} sent='${ls.text}' evts=${merged.length}`)
        }
      } catch {}
    }

    // The browser's EventSource reconnects on its own ONLY while every attempt
    // gets 200 + text/event-stream. A non-200 — notably the 502 the control-plane
    // proxy returns while the project restarts or is briefly unreachable (see
    // app/control/proxy.go) — makes it fail the connection for good (readyState
    // CLOSED) with no further retries, so the live stream would stay dead until a
    // manual reload. We therefore drive reconnection ourselves: whenever the
    // EventSource lands in CLOSED we close it and reconnect on a capped backoff;
    // onopen resets the backoff and clears the dropped banner. The `src !== es`
    // guard drops a stale source's late events after we've replaced it.
    let es: EventSource | null = null
    let disposed = false
    let retry = 0
    let retryTimer = 0

    // Housekeeping queries the UI sends while a detail panel is open (the
    // worker contract, a readme) and their replies. TalkView already hides their
    // rows, but leaving them in the list made opening a detail append events in
    // an unfiltered conversation; crossing the trim threshold then re-paged the
    // timeline under the reader (a visible jump). Keep them out of the talk
    // list entirely; the events view still receives them for debugging.
    const talkStream = streamKey.startsWith('talk-')
    const uiQueryIds = new Set<string>()
    const isUiHousekeeping = (evt: EventPayload): boolean => {
      if (evt.worker_id === humanId &&
        (evt.transient === true || evt.type === 'worker.discover' || evt.type === 'worker.readme')) {
        if (evt.request_id) {
          uiQueryIds.add(evt.request_id)
          // Replies land within a second; keep the set from growing over a long
          // session.
          if (uiQueryIds.size > 200) {
            const oldest = uiQueryIds.values().next().value
            if (oldest) uiQueryIds.delete(oldest)
          }
        }
        return true
      }
      return !!evt.request_id && uiQueryIds.has(evt.request_id)
    }

    const connect = () => {
      if (disposed) return
      const src = new EventSource(url)
      es = src
      src.onopen = () => {
        if (disposed || src !== es) return
        setStreamDropped(false)
        retry = 0
        sseOpenAtRef.current = Date.now()
        sseReconnectsRef.current += 1
        // Treat every (re)open as a clean new stream: reset the per-connection
        // bookkeeping so a reconnected timeline can't be polluted by the old
        // connection's already-seen ids / deliveries. The watermark re-pull that
        // follows (loadInitialHistory) rebuilds both from the recent history, so
        // nothing is lost — and a message the old connection had consumed but
        // never rendered is no longer swallowed by the stale seenRef.
        seenRef.current = new Set()
        deliveriesRef.current = {}
        const ls = lastSendRef.current
        console.debug(
          `[stream-diag] SSE opened ${url} reconnect#${sseReconnectsRef.current}` +
            (ls ? ` (${Math.round((Date.now() - ls.t) / 1000)}s since last send)` : ''),
        )
      }
      // A dropped / erroring stream (server closed the connection, a reconnect
      // failed, or a network blip) surfaces a banner telling the user to grab the
      // project logs — otherwise a silently missing live stream looks like "the
      // app ignored me". onopen clears it again; the streamKey guard drops a
      // stale stream's error so a torn-down subscription can't raise a phantom
      // banner after its view switched.
      src.onerror = () => {
        if (disposed || src !== es) return
        if (streamKeyRef.current === myKey) {
          setStreamDropped(true)
          const now = Date.now()
          const ls = lastSendRef.current
          // readyState discriminates the failure mode: CLOSED (2) after a server-
          // initiated close or a give-up, CONNECTING (0) on a network / proxy drop
          // where the browser is about to retry. Up-time + time since the last
          // live event / send + reconnect count expose the drop cadence.
          const rsName =
            src.readyState === 1 ? 'OPEN' : src.readyState === 2 ? 'CLOSED' : 'CONNECTING'
          const up = sseOpenAtRef.current
            ? `${Math.round((now - sseOpenAtRef.current) / 1000)}s up`
            : '0s up'
          const sinceEvt = sseLastEvtAtRef.current
            ? `${Math.round((now - sseLastEvtAtRef.current) / 1000)}s since last event`
            : 'no event yet'
          const sinceSend = ls
            ? `${Math.round((now - ls.t) / 1000)}s since last send ("${ls.text}")`
            : 'no recent send'
          console.warn(
            `[stream-diag] SSE ERROR at ${new Date().toISOString()} readyState=${rsName}(${src.readyState}) ${up}, ${sinceEvt}, ${sinceSend}, reconnect#${sseReconnectsRef.current}`,
          )
        }
        // If the browser has given up (CLOSED), take over with our own retry.
        if (src.readyState === EventSource.CLOSED) {
          src.close()
          if (es === src) es = null
          const delay = Math.min(30_000, 1000 * 2 ** Math.min(retry, 5))
          retry += 1
          retryTimer = window.setTimeout(connect, delay)
        }
      }
      // Keep a per-connection "last live event" timestamp so the error handler
      // can report whether a drop happened mid-activity (events flowing right up
      // to the disconnect) or after a quiet span.
      const recordLiveEvent = () => { sseLastEvtAtRef.current = Date.now() }
      // The server advertises the subscription watermark as a control event
      // before any data; we use it to kick off backwards pagination for history.
      const onWatermark = (e: MessageEvent) => { watermarkRef.current = e.data as string; loadInitialHistory(e.data as string) }
      src.addEventListener('watermark', onWatermark)
      src.onmessage = (msg) => {
        if (src !== es) return
        recordLiveEvent()
        const evt = JSON.parse(msg.data) as EventPayload
        if (evt.type === 'event.delivered') {
          const eventId = evt.payload?.event_id as string | undefined
          const recipients = evt.payload?.recipients as string[] | undefined
          if (eventId && recipients) {
            deliveriesRef.current = { ...deliveriesRef.current, [eventId]: recipients }
            setDeliveries(deliveriesRef.current)
          }
          return
        }
        if (seenRef.current.has(evt.id)) return
        if (talkStream && isUiHousekeeping(evt)) return
        // Round-watchdog bookkeeping (see isWatchdogNoise): delivered live but
        // never persisted, and never worth showing. Drop it before it reaches
        // the timeline so both views stay free of mechanism noise.
        if (isWatchdogNoise(evt)) return
        // Steady live-stream events arrive in order, so the common case is a cheap
        // sorted append: build one new array (for React to see a new reference)
        // but skip the full-array sort and the dedupe-set rebuild. Only a rare
        // genuinely out-of-order delivery falls back to mergeEvents, which sorts
        // to keep the timeline ordered. This is the difference between a per-event
        // O(n·log n) sort and a linear copy — with thousands of rows that was the
        // dominant dom/script cost, which is why trims had to kick in so early.
        const prev = eventsRef.current
        const lastEvt = prev[prev.length - 1]
        const inOrder = !!lastEvt && (
          evt.timestamp > lastEvt.timestamp ||
          (evt.timestamp === lastEvt.timestamp && evt.id > lastEvt.id)
        )
        let next: EventPayload[]
        if (inOrder) {
          next = prev.concat([evt])
          seenRef.current.add(evt.id)
        } else {
          next = mergeEvents(prev, [evt])
          seenRef.current = new Set(next.map((e) => e.id))
        }
        // Trim in the same commit as the append when the window is exceeded.
        const trimmed = trimLive(next)
        if (trimmed !== next) {
          next = trimmed
          seenRef.current = new Set(next.map((e) => e.id))
        }
        eventsRef.current = next
        setEvents(next)
        // A response with no tool calls is the model saying "this turn is
        // done" (the message that carries the turn summary). Announce it;
        // clicking the notification reopens that worker's conversation.
        if (evt.type === 'reason.response' && (getRoundMeta(evt)?.toolCalls ?? 0) === 0) {
          announceResponseRef.current(evt, () => {
            selectOnlyWorker(evt.worker_id)
            selectView('talk')
          })
        }
      }
    }

    connect()

    return () => {
      disposed = true
      window.clearTimeout(retryTimer)
      if (es) es.close()
    }
    // Re-run whenever the filter changes (events view), or the selected talk
    // conversation changes — both are captured in streamKey — and when the
    // project name arrives (it is undefined until /api/context answers, and the
    // stream must not open before then). `view` itself is intentionally not a
    // dep; it is already encoded by streamKey.
  }, [streamKey, mode, projectName, panel, projectBase, projRunning])

  // ── Polling (only meaningful when a project is attached). The URL carries the
  // project base so a project page reached through /p/<id>/ hits that project's
  // own API rather than the control plane's.
  const workersURL = projectBase + '/api/workers'
  // Poll only while an agent view (not a management panel) is showing. The
  // immediate first load is required so the talk mention dropdown has the
  // worker list right away.
  usePolling<WorkerInfo[]>(workersURL, 5000, setWorkers, mode === 'project' && !panel)

  // Manual refresh: re-fetch the worker list immediately, so a worker just
  // declared in project.json appears without waiting for the next poll.
  const refreshWorkers = useCallback(async () => {
    try {
      const res = await fetch(workersURL)
      if (res.ok) setWorkers(await res.json())
    } catch { /* next poll retries */ }
  }, [workersURL])

  // ── Approvals: the HIW tracks boundary-expansion approval requests; the
  // app polls them for the nav badge and passes them to the approvals view and
  // the talk view's inline quick-approve.
  const [approvals, setApprovals] = useState<ApprovalEntry[]>([])
  // Browser notifications for newly arrived approval requests. The scope is
  // the attached project, so switching projects does not announce the other
  // project's backlog.
  const notifyScope = mode === 'project' ? projectBase : ''
  const {
    permission: notifyPermission,
    on: notifyOn,
    toggle: toggleNotify,
    announce: announceApprovals,
    announceResponse,
  } = useApprovalNotifications(notifyScope, view, () => selectView('approvals'))
  announceResponseRef.current = announceResponse
  useEffect(() => {
    if (mode !== 'project') { setApprovals([]); return }
    let alive = true
    const load = () => fetchApprovals()
      .then(r => {
        if (!alive) return
        const list = r.approvals ?? []
        setApprovals(list)
        announceApprovals(list)
      })
      .catch(() => { /* next poll retries */ })
    load()
    const t = setInterval(load, 5000)
    return () => { alive = false; clearInterval(t) }
  }, [mode, projectBase, announceApprovals])

  const pendingApprovalCount = approvals.filter(a => !a.decision).length

  // decide resolves one approval through HIW and refreshes immediately so the
  // views reflect the decision without waiting for the next poll.
  const handleDecide = useCallback(async (id: string, approved: boolean, note = '') => {
    try {
      await decideApproval(id, approved, note)
    } catch { /* surfaced via the entry's state on next poll */ }
    // The refresh goes through the same path as the poll, so a request that
    // arrived meanwhile is announced right away instead of on the next tick.
    fetchApprovals()
      .then(r => {
        const list = r.approvals ?? []
        setApprovals(list)
        announceApprovals(list)
      })
      .catch(() => {})
  }, [announceApprovals])

  // A talk partner by id — the workers a message can be addressed to.
  const isPartnerId = useCallback((id: string) => {
    const w = workers.find(x => x.id === id)
    return !!w && isTalkPartnerType(w.type)
  }, [workers])

  // Default recipients: the workers checked in the sidebar selector.
  const defaultTargets = useMemo(() => [...talkWorkers].filter(isPartnerId), [talkWorkers, isPartnerId])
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
    const partners = workers.filter(w => isTalkPartnerType(w.type))
    if (partners.length !== 1) return
    autoSelectedRef.current = true
    if (talkWorkers.size > 0) return
    const next = new Set([partners[0].id])
    setTalkWorkers(next)
    writeTalkWorkersToUrl(next)
    setMentionTarget(partners[0].id)
  }, [workers, talkWorkers])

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
    if (!prev || prev === projectBase) return
    const empty = new Set<string>()
    setLeftWorkers(empty)
    setRightWorkers(empty)
    setActivePane(0)
    writeTalkWorkersToUrl(empty)
    setMentionTarget('')
    setOpenTalkViews([])
    talkDraftsRef.current = {}
    draftOwnerRef.current = ''
    autoSelectedRef.current = false
  }, [projectBase])

  // ── Callbacks ──
  // Which reason worker the input is currently aimed at — drives the per-worker
  // input mode. The @mentions being typed win (that is who the message goes
  // to), then the last explicit choice (sidebar / last send), then the first
  // selected talk worker.
  const activeWorker = useMemo(() => {
    const reasons = workers.filter(w => isTalkPartnerType(w.type))
    const isReason = (id: string) => reasons.some(r => r.id === id)
    const addressed = mentionsIn(input, reasons)
    if (addressed.length > 0) return addressed[0]
    if (mentionTarget && isReason(mentionTarget)) return mentionTarget
    const sel = [...talkWorkers].filter(isReason)
    return sel.length ? sel[0] : ''
  }, [input, mentionTarget, talkWorkers, workers])
  const currentInputMode = inputModes[activeWorker] || DEFAULT_INPUT_MODE

  // Persist a per-worker mode change under the active worker.
  const handleInputModeChange = useCallback((m: string) => {
    setInputModes(prev => {
      const next = { ...prev, [activeWorker]: m }
      try { localStorage.setItem(INPUT_MODES_KEY, JSON.stringify(next)) } catch {}
      return next
    })
  }, [activeWorker])

  const sendMessage = useCallback(() => {
    if (sending) return
    // Recipients: the target set plus whatever the text @-mentions — typing
    // appends (de-duplicated), it does not replace the set. A send that still
    // resolves to nobody is refused: with no addressee there is nowhere for it
    // to go (no broadcast path).
    const reasonWorkers = workers.filter(w => isTalkPartnerType(w.type))
    const msgTargets = mergeTargets(targets, mentionsIn(input, reasonWorkers))
    const msgText = leadingMentions(input, reasonWorkers).rest.trim()
    if (msgTargets.length === 0 || (!msgText && attachments.length === 0)) return
    setSending(true)
    // Returning to the live bottom: bump the signal TalkView listens for.
    setSendPulse(p => p + 1)
    // Keep the per-worker input mode (and the abort fallback) anchored on the
    // first addressee.
    setMentionTarget(msgTargets[0])
    lastSendRef.current = { t: Date.now(), text: msgText.slice(0, 80) }
    sendInput(composeInput(msgText, attachments, msgTargets), msgTargets, currentInputMode).then(() => {
      // Keep addressing the same set for the next message: whatever this send
      // resolved to — the target set plus any @-mentions typed into the draft —
      // becomes the target set. Clearing the draft must not clear who you are
      // talking to.
      setTargets(msgTargets)
      setInput('')
      // The draft was sent: do not bring it back when this worker is reselected.
      if (draftOwnerRef.current) talkDraftsRef.current[draftOwnerRef.current] = ''
      setAttachments([])
      setSending(false)
    }).catch(() => {
      setSending(false)
    })
  }, [input, currentInputMode, sending, workers, attachments, targets])

  const handleAbort = useCallback(() => {
    const reasonWorkers = workers.filter(w => isTalkPartnerType(w.type))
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
  }, [workers, mentionTarget, talkWorkers, input, targets])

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

  // Open a worker's detail page directly (e.g. right-click on a talk badge):
  // select it and switch to the workers view, which renders the detail panel.
  // Open a worker's detail page as an in-place overlay (e.g. right-click on a
  // talk badge), without navigating away from the current view. An optional tab
  // lands directly on it — the badge menu's Readme entry uses that.
  const openWorkerDetail = useCallback((id: string, tab?: WorkerDetailTab) => {
    setDetailOverlayTab(tab ?? null)
    setDetailOverlayId(id)
  }, [])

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
    setView('events')
    pushLocation(null, 'events')
  }, [])

  // Mentioning a worker from a talk badge appends @id to the input — an explicit
  // mention, so it does show up in the text. Kept stable (useCallback) so the
  // memoized talk rows don't re-render on every event.
  const handleMention = useCallback((id: string, opts?: { selectTarget?: boolean }) => {
    // A ⌘-click on an avatar with no recipient yet just adds that recipient:
    // there is nothing to disambiguate, so no @ needs to be typed. Once a
    // recipient exists, the @ is what says which worker the text is for.
    if (opts?.selectTarget && targets.length === 0) {
      setTargets([id])
      return
    }
    setInput(prev => prev + '@' + id + ' ')
    setMentionTarget(id)
    setMentionKey(k => k + 1)
  }, [targets])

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
  const handleSelectWorker = useCallback((id: string) => {
    setFilterWorkers(new Set([id]))
    setView('events')
    pushLocation(null, 'events')
  }, [])

  // Same jump, but from the detail drawer's Info tab: clear any open panel
  // first so the events list isn't covered by the drawer that launched it.
  const openWorkerEvents = useCallback((id: string) => {
    setDetailOverlayId(null)
    setSelectedWorkerId(null)
    handleSelectWorker(id)
  }, [handleSelectWorker])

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
  const loadingMoreRef = useRef(false)
  // Viewport anchor for the prepend: the first visible row, captured before the
  // fetch and reconciled by the layout effect below so the visible frame doesn't
  // jump and the sentinel moves out of view instead of staying pinned at the
  // top. A row anchor (scrollAnchor.ts) survives the live appends that land
  // while the page is in flight, which a height snapshot does not.
  const pendingAnchorRef = useRef<ScrollAnchor | null>(null)

  // Returns true only when a page of older events was actually merged, so callers
  // (the header prev/next jump) can keep paging until an older row exists or the
  // store is exhausted.
  const loadMore = useCallback(async (): Promise<boolean> => {
    if (loadingMoreRef.current || noMoreRef.current) return false
    const oldest = eventsRef.current[0]?.id
    if (!oldest) return false
    loadingMoreRef.current = true
    try {
      const myKey = streamKeyRef.current
      const anchor = captureScrollAnchor(listRef.current, '[data-evt-id]')
      const isTalk = view === 'talk'
      const opts = isTalk
        ? talkLoadOpts
        : { workers: [...filterWorkers], roles: [...filterRoles], trace: traceFilter }
      const older = (await loadEventsBefore(oldest, HISTORY_PAGE, opts)) as EventPayload[]
      if (streamKeyRef.current !== myKey) return false
      // Fewer than a full page means the store has nothing older that matches.
      if (older.length < HISTORY_PAGE) markNoMore(true)
      const filtered = older.filter((e) => e.type !== 'event.delivered')
      if (filtered.length === 0) {
        // Nothing visible merged, so `oldest` will not advance and the next
        // call would fetch this same page forever. For this scope that is
        // effectively the end of the history.
        markNoMore(true)
        return false
      }
      // Hold the visible row across every chunk, not just the first commit.
      pendingAnchorRef.current = anchor
      for (let i = 0; i < filtered.length; i += HISTORY_CHUNK) {
        if (streamKeyRef.current !== myKey) return false
        const chunk = filtered.slice(i, i + HISTORY_CHUNK)
        const merged = mergeEvents(eventsRef.current, chunk)
        eventsRef.current = merged
        setEvents(merged)
        if (i + HISTORY_CHUNK < filtered.length) {
          // Let the browser paint this chunk (and settle the anchor) before the
          // next commit; otherwise React recreates the same 100ms task.
          await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
        }
      }
      return true
    } catch {
      return false
    } finally {
      loadingMoreRef.current = false
    }
    // events is read through eventsRef, not the (re-created-every-event) prop, so
    // this callback (and the paging refs that hold it) stays stable.
  }, [view, filterWorkers, filterRoles, traceFilter, talkLoadOpts, markNoMore])

  // Side-channel paging for the talk view's turn-usage backfill. The page is
  // returned to the caller and never merged into `events`, so the rendered
  // timeline, its pagination state and the scroll anchor stay untouched.
  const fetchTalkOlder = useCallback(async (beforeId: string) => {
    // Same scope as the rendered timeline's paging: once it is exhausted there
    // is no older trigger to find, so the turn-usage walk must not keep asking.
    if (noMoreRef.current) return []
    const page = (await loadEventsBefore(beforeId, HISTORY_PAGE, talkLoadOpts)) as EventPayload[]
    return page.filter((e) => e.type !== 'event.delivered')
  }, [talkLoadOpts])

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

  // A new filter scope may have older events again — clear the exhausted flag
  // set by a previous history walk. talkWorkers is included because the talk
  // view pages by its selection scope, so switching the selected worker must
  // re-open its own history.
  useEffect(() => {
    markNoMore(false)
  }, [view, filterWorkers, filterRoles, traceFilter, talkScope, markNoMore])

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
      loadMore()
    }, { rootMargin: '600px 0px' })
    observer.observe(el)
    return () => observer.disconnect()
  }, [view, events.length, loadMore])

  // Keep a current copy of loadMore for the stable handleScroll callback so
  // that it can trigger an early prefetch without going stale.
  const loadMoreRef = useRef(loadMore)
  loadMoreRef.current = loadMore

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
    setActiveFollowing(autoScrollRef.current)
    // Early prefetch: approach the top -> start loading older events while
    // there is still scroll room, so the prepend lands before reaching the
    // oldest row. scrollTop is the remaining distance upward; the prepend's
    // anchor correction pushes it past LOAD_EARLY_PX so this can't loop, and a
    // non-overflowing (short/empty) timeline is left to the sentinel/backfill.
    if (el.scrollTop < nearTopPx(el) && el.scrollHeight > el.clientHeight + 1) {
      loadMoreRef.current?.()
    }
  }, [setActiveFollowing])

  const workerTypes = useMemo(() => {
    const map: Record<string, string> = {}
    for (const w of workers) {
      map[w.id] = w.type
    }
    return map
  }, [workers])

  // Declared display names (备注名). Talk rows render them in place of the id,
  // so a renamed worker reads the same everywhere; the id stays the identity.
  const workerLabels = useMemo(() => {
    const map: Record<string, string> = {}
    for (const w of workers) {
      if (w.label && w.label.trim()) map[w.id] = w.label.trim()
    }
    return map
  }, [workers])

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
  useEffect(() => {
    const id = detailOverlayId || selectedWorkerId
    if (!id || mode !== 'project' || !projectName || projRunning === false || panel) {
      setDetailReplies([])
      return
    }
    setDetailReplies([])
    const params = new URLSearchParams({ worker: id, type: 'request.completed' })
    const src = new EventSource(projectBase + '/api/stream?' + params.toString())
    src.onmessage = (m) => {
      try {
        const evt = JSON.parse(m.data) as EventPayload
        if (!evt || evt.type !== 'request.completed' || !Array.isArray(evt.payload?.responds_to)) return
        setDetailReplies((prev) => [...prev.slice(-15), evt])
      } catch { /* keepalives and non-JSON frames */ }
    }
    return () => src.close()
  }, [detailOverlayId, selectedWorkerId, mode, projectName, projRunning, panel, projectBase])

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

  // Ask the worker for its contract every time a detail opens — including a
  // reopen of the same worker: the catalogue is live and may have changed, and
  // the reply (like all live requests) can be lost. Retry a few times until it
  // answers; an answered empty list counts as answered.
  const workerWatchRef = useRef(workerWatch)
  workerWatchRef.current = workerWatch
  const workersRef = useRef(workers)
  workersRef.current = workers
  useEffect(() => {
    const id = detailOverlayId || selectedWorkerId
    if (!id) return
    let cancelled = false
    let timer: number | undefined
    let indexTries = 0
    let detailTries = 0
    const contract = () => workerWatchRef.current[id]
    const offline = () => {
      const w = workersRef.current.find((x) => x.id === id)
      return !!(w && w.online === false)
    }
    const askIndex = () => {
      indexTries += 1
      sendWorkerEvent(id, 'worker.discover', { detail: true }).catch(() => {})
    }
    // One poll: until the worker answers, keep asking for the index; once its
    // names arrive, ask for their schemas. Every open starts a fresh index ask,
    // since the catalogue is live, and the poll keeps watching long enough to
    // follow a name change that the fresh index brings back.
    let ticks = 0
    const tick = () => {
      if (cancelled || offline()) return
      ticks += 1
      const c = contract()
      if (!c) {
        if (indexTries < 5) askIndex()
      } else if (!c.detailed && c.entries.length > 0 && detailTries < 3) {
        detailTries += 1
        sendWorkerEvent(id, 'worker.discover', { detail: true, cap: c.entries.map((e) => e.event) }).catch(() => {})
      }
      if (ticks < 8) timer = window.setTimeout(tick, 800)
    }
    askIndex()
    timer = window.setTimeout(tick, 300)
    return () => { cancelled = true; if (timer) window.clearTimeout(timer) }
  }, [detailOverlayId, selectedWorkerId])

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
      try { localStorage.setItem(INPUT_MODES_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }
  // Entering split goes full width: two conversations in one row do not fit the
  // single-column cap.
  const toggleSplit = () => {
    if (!split) setTalkWidth(TALK_WIDTH_FULL)
    setSplit(!split)
  }
  // Drag the mid divider: it sets the share of the row the left pane takes,
  // clamped so neither side can be dragged away.
  const startSplitDrag = (e: ReactMouseEvent<HTMLDivElement>) => {
    e.preventDefault()
    const row = e.currentTarget.parentElement
    if (!row) return
    const rect = row.getBoundingClientRect()
    const move = (ev: MouseEvent) => {
      // Share of the space the panes actually divide (the row minus the 1px
      // divider), snapped to a whole pixel: a fractional pane width leaves a
      // hairline at the edge of its bands.
      const avail = rect.width - 1
      if (avail <= 0) return
      const left = Math.min(avail * 0.8, Math.max(avail * 0.2, ev.clientX - rect.left))
      setSplitRatio(Math.round(left) / avail)
    }
    const up = () => {
      window.removeEventListener('mousemove', move)
      window.removeEventListener('mouseup', up)
    }
    window.addEventListener('mousemove', move)
    window.addEventListener('mouseup', up)
  }
  // One pane's composer, wired to that pane's own state. Focusing it activates
  // the pane, so send/abort (which read the active aliases) act on the side the
  // reader is typing in.
  const composerFor = (pi: 0 | 1) => (
    <TalkInput
      talkPartner={''}
      input={composers[pi].text}
      inputMode={inputModes[paneReasonId(pi)] || DEFAULT_INPUT_MODE}
      onInputChange={(v) => setPaneInput(pi, v)}
      onSend={sendMessage}
      onAbort={handleAbort}
      onModeChange={(m) => setModeFor(paneReasonId(pi), m)}
      workers={workers}
      archived={archived}
      mentionKey={mentionKey}
      targets={composers[pi].targets}
      onTargetsChange={(next) => patchComposer(pi, { targets: next })}
      isMobile={isMobile}
      singleSelect={workerSelectMode === 'single' && workersOfPane(pi).size > 0}
      fixedWorker={workerSelectMode === 'single' && workersOfPane(pi).size === 1 ? [...workersOfPane(pi)][0] : undefined}
      attachments={composers[pi].attachments}
      onAttachmentsChange={(a) => setPaneAttachments(pi, a)}
      onFocus={() => setActivePane(pi)}
      contentWidth={talkColumnMax(viewSettings)}
      defaultPanelHeight={composerDefaultHeight}
      onOpenDetail={openWorkerDetail}
    />
  )

  // One conversation pane. In split view each pane keeps its own worker scope
  // and both stay visible; `active` (the pane the controls act on) decides who
  // takes the jump-to-bottom pulse and reports follow state to the trim gate.
  const talkPane = (key: string, paneWorkers: Set<string>, visible: boolean, active: boolean) => (
    <div
      key={key}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden',
        // visibility, not display: a hidden view keeps its layout and
        // therefore its scroll position.
        visibility: visible ? 'visible' : 'hidden',
        pointerEvents: visible ? 'auto' : 'none',
      }}
    >
      <FreezeWhenHidden active={visible}>
      <TalkView
        events={events}
        talkWorkers={paneWorkers}
        onTraceClick={handleTraceClick}
        onShowEvent={openEventDetail}
        onLoadMore={loadMore}
        hasOlder={!noMore}
        onMention={handleMention}
        onOpenDetail={openWorkerDetail}
        onAddFilter={addFilterWorker}
        onFocusWorker={filterOnlyWorker}
        deliveries={deliveries}
        humanId={humanId}
        workerTypes={workerTypes}
        workerLabels={workerLabels}
        thinkingExpanded={viewSettings.thinkingExpanded}
        collapseEvents={viewSettings.collapseEvents}
        streamingMode={viewSettings.streamingMode}
        responseOnly={viewSettings.responseOnly}
        viewSettings={viewSettings}
        onToggleViewSetting={toggleViewSetting}
        onFontScale={setFontScale}
        onTalkWidth={setTalkWidth}
        onFullscreenFontScale={setFullscreenFontScale}
        onFullscreenWidth={setFullscreenWidth}
        isMobile={isMobile}
        sidebarHidden={sidebarHidden}
        onShowSidebar={() => setSidebarHidden(false)}
        onDecide={handleDecide}
        pendingApprovals={approvals.filter(a => !a.decision)}
        onOpenApprovals={() => selectView('approvals')}
        split={split && !isMobile}
        onToggleSplit={toggleSplit}
        // A pane that is not the active one must not steer the other: only the
        // active conversation reports follow state or takes the pulse.
        scrollToBottomSignal={active ? sendPulse : undefined}
        onFollowChange={active ? setActiveFollowing : undefined}
        fetchOlder={fetchTalkOlder}
        active={active}
      />
      </FreezeWhenHidden>
    </div>
  )

  // ── Render ──
  return (
    <div data-theme={dark ? 'dark' : 'light'} className="app-shell" style={{ display: 'flex', color: colors.text, background: colors.bg }}>
      {isMobile || !sidebarHidden || sidebarClosing ? (
      <Sidebar
        view={view}
        setView={selectView}
        workerSelectMode={workerSelectMode}
        onWorkerSelectModeChange={setWorkerSelectMode}
        filterWorkers={filterWorkers}
        onToggleFilterWorker={toggleFilterWorker}
        workers={workers}
      	  talkWorkers={talkWorkers}
        onToggleWorker={toggleWorker}
        onSelectOnlyWorker={selectOnlyWorker}
        onSelectOnlyFilterWorker={selectOnlyFilterWorker}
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
        pendingApprovals={pendingApprovalCount}
        notifyPermission={notifyPermission}
        notifyOn={notifyOn}
        onToggleNotify={toggleNotify}
        isMobile={isMobile}
        open={sidebarOpen}
        onMention={handleMention}
        onOpenDetail={openWorkerDetail}
        onRefreshWorkers={refreshWorkers}
        onNavigate={() => setSidebarOpen(false)}
        onDefaultHeightChange={setComposerDefaultHeight}
        onHideSidebar={() => setSidebarHidden(true)}
        collapsed={sidebarClosing || sidebarEntering}
      />
      ) : null}

      <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', position: 'relative' }}>
        {/* Desktop, sidebar hidden, outside the talk view: the talk header's
            own "show sidebar" control is not on screen here, so the approvals
            view (and every other page reached from a notification) would have
            no way back. One edge strip on every non-talk view keeps the
            sidebar recoverable from wherever the user lands. */}
        {!isMobile && sidebarHidden && !sidebarClosing && !(mode === 'project' && !panel && view === 'talk') && (
          <div style={{ position: 'absolute', left: 0, top: '50%', transform: 'translateY(-50%)', zIndex: 30 }}>
            <ChevronButton direction="right" onClick={() => setSidebarHidden(false)} title={t('sidebar.show')} width={16} height={26} />
          </div>
        )}
        {/* Mobile top bar: hamburger opens the sidebar drawer, label shows the
            current view. Absent on desktop where the sidebar is always visible.
            Fixed border-box height keeps the detail overlay's top aligned to
            its bottom border. */}
        {isMobile && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, height: mobileTopBarHeight, boxSizing: 'border-box', padding: '0 16px', paddingTop: 'env(safe-area-inset-top, 0px)', borderBottom: '1px solid ' + colors.border, flexShrink: 0, background: colors.bg, zIndex: 10 }}>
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
        {mode === 'project' && !panel && streamDropped && projRunning !== false && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, padding: '10px 24px', borderBottom: '1px solid ' + colors.border, background: colors.bgLight, flexShrink: 0 }}>
            <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>●</span>
            <span style={{ flex: 1, color: colors.text, fontSize: fontSizes.sm }}>
              {t('stream.dropped')}
            </span>
            <span
              onClick={() => window.location.reload()}
              className="btn-hover"
              style={{ cursor: 'pointer', display: 'inline-flex', alignItems: 'center', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
            >
              {t('stream.reload')}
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
          panel === 'onboarding' ? <Onboarding embedded onFinish={finishOnboarding} /> : panel === 'templates' ? <TemplatesView isMobile={isMobile} /> : panel === 'vault' ? <VaultView /> : panel === 'providers' ? <ProvidersView /> : <ProjectsView onOpenProject={openProject} onGoToProviders={() => selectPanel('providers')} />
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
          <div key={split && !isMobile ? 'talk-split' : workerSelectMode === 'single' ? 'talk-single' : streamKey} style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            {split && !isMobile ? (
              // Two independent conversations, one composer each. The divider
              // between them drags the width share.
              <div style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'row' }}>
                {([0, 1] as const).map((pi) => (
                  <Fragment key={pi}>
                    {pi === 1 && (
                      // One hairline between the panes: the panes themselves meet
                      // it edge to edge, so no band is cut short by a gap. The
                      // hit area is a wider, layout-free overlay (a 1px line is
                      // nearly impossible to grab).
                      <div
                        onMouseDown={startSplitDrag}
                        title={t('talk.split.resize')}
                        style={{ position: 'relative', width: 1, flexShrink: 0, background: colors.border, cursor: 'col-resize', zIndex: 5 }}
                      >
                        <div style={{ position: 'absolute', left: -4, right: -4, top: 0, bottom: 0, cursor: 'col-resize' }} />
                      </div>
                    )}
                    <div
                      // Any press inside a pane makes it the one the sidebar and
                      // its composer drive; capture so it wins over the pane's own
                      // handlers (a link, a selection, a menu).
                      onMouseDownCapture={() => setActivePane(pi)}
                      style={{
                        flexGrow: pi === 0 ? splitRatio : 1 - splitRatio, flexShrink: 1, flexBasis: 0,
                        minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden',
                      }}
                    >
                      <div style={{ flex: 1, minWidth: 0, minHeight: 0, position: 'relative' }}>
                        {talkPane('pane-' + pi, pi === 0 ? leftWorkers : rightWorkers, true, activePane === pi)}
                      </div>
                      {composerFor(pi)}
                    </div>
                  </Fragment>
                ))}
              </div>
            ) : (
              <>
                {/* Re-key the talk wrapper on the stream scope so switching the
                    selected conversation remounts with a fresh list instead of
                    keeping a stale one. In single mode each open conversation
                    keeps its own mounted view (hidden when not shown), so
                    switching back restores its scroll position, open runs and
                    full-screen reader instead of remounting. Multi mode keeps
                    the one combined view. */}
                <div style={{ flex: 1, minWidth: 0, minHeight: 0, position: 'relative' }}>
                  {[...talkViewIds].sort().map((id) => {
                    const scoped = id ? new Set([id]) : talkWorkers
                    const shown = id === talkViewIds[0]
                    return talkPane(id || 'all', scoped, shown, shown)
                  })}
                </div>
                {composerFor(pane)}
              </>
            )}
          </div>
        ) : view === 'approvals' ? (
          <div key="approvals" className="fade-in" style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            <ApprovalsView approvals={approvals} onDecide={handleDecide} isMobile={isMobile} />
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
            />
            {selectedWorker && (
              isMobile ? (
                <MobileDetailPanel>
                  <WorkerDetail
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
                busPort={context.bus_port} fillHeight
                  					/>
                  				</MobileDetailPanel>
                  			  ) : (
				                <ResizablePanel width={workerDetailWidth} minWidth={DETAIL_MIN_WIDTH} onWidthChange={setWorkerDetailWidth}>
				                  <WorkerDetail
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
                busPort={context.bus_port} fillHeight
                  					/>
                </ResizablePanel>
              )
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
              <div key={streamKey} ref={listRef} onScroll={handleScroll} onWheel={markEventsManual} onPointerDown={markEventsManual} onTouchStart={markEventsManual} className="fade-in" style={{ flex: 1, minWidth: 0, overflow: 'auto', fontSize: fontSizes.md, padding: '0 24px 16px 24px', overflowAnchor: 'none' }}>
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
                      <EventRow key={evt.id} evt={evt} selected={evt.id === selectedEventId} onSelect={() => selectEvent(evt.id)} onOpenWorker={handleSelectWorker} deliveries={deliveries} workerTypes={workerTypes} isMobile={isMobile} />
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
                    setActiveFollowing(true)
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
        {detailEvt && (view === 'events' || view === 'talk') && (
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
            />
          </Modal>
        )
      })()}
    </div>
  )
}
