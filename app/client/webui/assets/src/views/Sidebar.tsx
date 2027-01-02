import { Fragment, memo, useState, useRef, useEffect, useLayoutEffect, type CSSProperties, type PointerEvent as ReactPointerEvent, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, VIEW_HEADER_HEIGHT, sidebarHeaderHeight, SIDEBAR_SLIDE_MS, SIDEBAR_SLIDE_EASE, type Palette, type ColorScheme, POPUP_RADIUS, withAlphaColor } from '../theme'
import { useI18n } from '../i18n'
import { isTalkPartnerType, isTalkVisibleType, isReasonFamilyType, isWorkerAsleep, isWorkerWorking, asyncTrackedTools, workerTimers, canToggleWorkerSleep, type EventPayload, type WorkerInfo, type WorkerDetailTab, type ViewMode } from '../types'
import WorkerViewMenu from '../components/worker/WorkerViewMenu'
import ActivityStatusLabel from '../components/worker/ActivityStatusLabel'
import { searchFieldStyle } from '../components/ui/MenuSearchInput'
import WorkerRowMenu from '../components/worker/WorkerRowMenu'
import ContextMenuSurface from '../components/ui/ContextMenuSurface'
import SlidingRowHighlight from '../components/ui/SlidingRowHighlight'
import CheckBox from '../components/CheckBox'
import { GRIP_LENGTH, GRIP_THICKNESS } from '../components/ui/ChevronButton'
import ChoicePills from '../components/ui/ChoicePills'
import PopupMenu from '../components/ui/PopupMenu'
import ClippedText from '../components/ui/ClippedText'
import { HoverCard } from '../components/ui/FadeText'
import ThemeSchemeDrawer from '../components/theme/ThemeSchemeDrawer'
import ThemeBackgroundDrawer from '../components/theme/ThemeBackgroundDrawer'
import ThemeVarsControls from '../components/theme/ThemeVarsControls'
import ThemeManagerDrawer from '../components/theme/ThemeManagerDrawer'
import { contextMenuElementStyle } from '../hooks/useContextMenu'
import { isEditableTarget, isMacOS } from '../shortcuts'
import { useMetaKey } from '../hooks/useMetaKey'
import { isMacDesktopApp } from '../services/desktop'
import { copyText } from '../services/clipboard'
import type { WorkspaceBranchRepo } from '../services/workspaceBranch'
import { menuMoveDelta, menuScrollDelta, scrollMenuViewport } from '../keyboard/menuKeys'
import { useFocusOwner } from '../keyboard/focus'
import { pushEscape } from '../components/ui/escapeStack'
import { updateWorkerMeta, suspendWorker, resumeWorker, createWorker } from '../services/api'
import type { NotifyPermission } from '../hooks/useApprovalNotifications'
import { NOTIFICATION_TONE_GROUPS, type NotificationTone } from '../services/notificationSound'
import { orderBySaved, moveWorkerOrder } from '../pinnedWorkers'
import { WEBUI_TAG_PREFIX, cloneWorkerFilter, defaultSavedWorkerViews, encodeSavedWorkerViews, groupingTags, loadCollapsedWorkspaceGroups, loadGroupOrder, loadSavedWorkerViews, loadWorkerFilter, resolveSavedWorkerViews, saveCollapsedWorkspaceGroups, saveGroupOrder, saveSavedWorkerViews, saveWorkerFilter, workerFilterActive, workerViewsStoragePath, workerWorkspaceIds, type SavedWorkerView, type WorkerFilter, type WorkerGrouping, type WorkerRowAux, type WorkerSelectMode } from '../workerSelectorPrefs'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../services/projectStorage'
import { readWebUIStorage, writeWebUIStorage } from '../services/webuiStorage'
import CreateUnitDialog from './CreateUnitDialog'
import CreateWorkspaceDialog from './CreateWorkspaceDialog'
import { generateWorkerId } from '../ids'

// Shorten a long path to maxWidth px by keeping both ends and hiding the
// middle behind an ellipsis, so the repository name stays readable.
let middleEllipsisCtx: CanvasRenderingContext2D | null | undefined
function middleEllipsis(text: string, maxWidth: number): string {
  if (typeof document === 'undefined' || !text) return text
  if (middleEllipsisCtx === undefined) middleEllipsisCtx = document.createElement('canvas').getContext('2d')
  const ctx = middleEllipsisCtx
  if (!ctx) return text
  ctx.font = `12px system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif`
  const measure = (value: string) => ctx.measureText(value).width
  if (measure(text) <= maxWidth) return text
  let head = Math.ceil(text.length / 2)
  let tail = text.length - head
  const build = () => text.slice(0, head) + '\u2026' + (tail > 0 ? text.slice(text.length - tail) : '')
  while (measure(build()) > maxWidth && (head > 1 || tail > 1)) {
    if (head >= tail) head -= 1
    else tail -= 1
  }
  return build()
}

// The catch-all groups. Sentinels, not worker ids: they are persisted as fold
// and order keys like the real groups. One per mode, so dragging the tag
// mode's catch-all cannot move the workspace mode's.
const UNBOUND_GROUP_ID = '__unbound__'
const UNTAGGED_GROUP_ID = '__untagged__'
// The flat (resident) list's two folds: the workers kept at hand, and the
// ones filed as temporary (a row drag across the boundary moves it).
const RESIDENT_GROUP_ID = '__resident__'
const TEMPORARY_GROUP_ID = '__temporary__'
// The filing lives in the workers' ordinary tags, so it persists with the
// project and needs no new storage: the WebUI reads these two tags for the
// folds, and writing one (drag, row menu) is a normal metadata edit.
const RESIDENT_TAG = WEBUI_TAG_PREFIX + 'resident'
const TEMPORARY_TAG = WEBUI_TAG_PREFIX + 'temporary'

// A transparent 1x1 drag image, loaded once at module scope. Built inside
// dragstart instead, a fresh Image has not decoded yet when setDragImage runs,
// and WebKit (the Tauri desktop webview) then falls back to the element's own
// snapshot with the default green "copy" badge for the first frames -- the plus
// that flashes before the move cursor settles. A preloaded image is always
// ready, so the drag starts with no image and no badge.
const BLANK_DRAG_IMAGE = new Image()
BLANK_DRAG_IMAGE.src = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7'

// The management surfaces the resources section navigates to. Mirrors App's
// Panel type.
type Panel = 'projects' | 'onboarding' | 'templates' | 'providers' | 'vault'

// What the Cmd/Ctrl-held hint over a worker row offers.
type RowHint = 'detail' | 'split' | 'sides' | null

interface SidebarProps {
  view: ViewMode
  setView: (v: ViewMode) => void
  // Single vs multi selection lives in App: the composer (a sibling) also
  // needs it to decide whether a lone target can be configured.
  workerSelectMode: WorkerSelectMode
  onWorkerSelectModeChange: (m: WorkerSelectMode) => void
  filterWorkers: Set<string>
  onToggleFilterWorker: (id: string) => void
  workers: WorkerInfo[]
  // Workspace worker id -> git branches, queried by the WebUI from the
  // workspace worker's bash tool over the existing bus event endpoint.
  workspaceBranches?: Record<string, WorkspaceBranchRepo[]>
  talkWorkers: Set<string>
  onToggleWorker: (id: string) => void
  // Single-select mode replaces the selection with this worker instead of
  // toggling it. The mode is a sidebar preference, so the callbacks stay
  // simple: the sidebar chooses which one to call.
  onSelectOnlyWorker: (id: string) => void
  onSelectOnlyFilterWorker: (id: string) => void
  // Workers that finished since the reader last opened them: a small unread
  // dot at the row's far right until clicked.
  unreadWorkers?: Set<string>
  onClearWorkerUnread?: (id: string) => void
  // Clear the whole selection (→ "all"). Backs the expanded picker's header
  // "clear selection" control; single-click-again does the same inline.
  onClearTalkWorkers?: () => void
  onClearFilterWorkers?: () => void
  mode: 'control' | 'project'
  project?: string
  // Footer's project block: jump to the root route's resource-management
  // surface instead of opening a lifecycle menu in place. On that surface the
  // same slot becomes a "back to <project>" button when ?from= is present.
  onOpenResources: () => void
  fromProject?: string
  onReturnToProject: () => void
  archived: Set<string>
  panel: Panel | null
  onSelectPanel: (p: Panel) => void
  // Mobile drawer mode: the sidebar slides in from the left and overlays the
  // main area; open toggles it, onNavigate is called after any navigation so
  // the caller can close the drawer.
  isMobile: boolean
  open: boolean
  onNavigate: () => void
  // Desktop only: the pattern logo (and the collapse strip on the divider)
  // hides the sidebar. The text logo no longer hides anything — clicking it
  // flips it to the project name, and a drag that reaches the right divider
  // flips it too.
  onHideSidebar?: () => void
  // Reports the current desktop sidebar width so App can position the shared
  // collapse/expand toggle in the header row.
  onWidthChange?: (width: number) => void
  // Reports an in-progress width drag so the shared toggle can follow it
  // without the collapse transition lag.
  onResizingChange?: (resizing: boolean) => void
  // True while the panel is slid out of the layout (margin pulled left by its
  // own width). The caller keeps it mounted for the slide and drops it once it
  // is off-screen.
  collapsed?: boolean
  // Pending approval requests (HIW-tracked) — shown as a nav badge.
  pendingApprovals?: number
  // Browser notifications for approval requests: the browser's permission
  // state, whether the user has the feature on, and the toggle that asks
  // for permission (a browser only grants it from a user gesture).
  notifyPermission?: NotifyPermission
  notifyOn?: boolean
  onToggleNotify?: () => void
  notifySound?: boolean
  onSetNotifySound?: (on: boolean) => void
  notifyTone?: NotificationTone
  onSetNotifyTone?: (tone: NotificationTone) => void
  // Right-click "mention" action for a talk-partner worker: prefixes the
  // talk input with an @mention for that worker (let handleMention do it).
  onMention?: (id: string) => void
  // Open a worker's detail panel (right-click → view details on a selector row).
  // Open a worker's detail panel, optionally landing on a tab (the row menu's
  // Readme entry deep links that way).
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
  // Open one event in the page-level detail drawer (the async-task label's
  // hover list). Same panel as the events list and the talk timeline.
  onOpenEvent?: (evt: EventPayload) => void
  // Cmd/Ctrl+click → open this worker in a split: the right pane from the
  // single view; already split, the hint offers the left and right panes.
  onOpenInSplit?: (id: string) => void
  onOpenInPane?: (id: string, pane: 0 | 1) => void
  // Open a workspace's detail directly in a split pane (used by the
  // Cmd/Ctrl-held group-header hint, alongside the talk split actions).
  onOpenDetailInSplit?: (id: string) => void
  onOpenDetailInPane?: (id: string, pane: 0 | 1) => void
  // Open the file-preview view in a split pane (from the workspace header menu).
  onOpenFilePreview?: () => void
  // Worker shown by the active split pane while that pane is in detail mode.
  // Row clicks then swap the detail target instead of the hidden talk scope.
  activeDetailId?: string
  onSelectDetailWorker?: (id: string) => void
  // Already split: the hint offers both panes instead of one split action.
  splitShown?: boolean
  // Reload the worker list after a display-metadata edit (the row menu's
  // rename), so the new label shows without waiting for the next poll.
  onRefreshWorkers?: () => void | Promise<void>
  // Reports which worker row the sidebar keyboard cursor is on (for Ctrl+W v).
  onKeyboardFocusWorker?: (id: string | null) => void
  // A quick-created worker is ready: enter its conversation and arm the
  // first-message title reminder.
  onQuickCreateWorker?: (id: string) => void
}

// Sidebar resize: the draggable width range, persisted in localStorage.
const DEFAULT_SIDEBAR_WIDTH = 258
const MIN_SIDEBAR_WIDTH = 180
function loadSidebarWidth(): number {
  const v = parseInt(getProjectStorage('niq-sidebar-width') ?? '', 10)
  if (Number.isNaN(v)) return DEFAULT_SIDEBAR_WIDTH
  return Math.min(Math.max(v, MIN_SIDEBAR_WIDTH), Math.round((typeof window !== 'undefined' ? window.innerWidth : 1280) * 0.5))
}

// Collapsed section ids, persisted so the sidebar keeps its shape across
// reloads. A section is open unless its id is listed here.
const COLLAPSED_SECTIONS_KEY = 'niq-sidebar-collapsed-sections'

function loadCollapsedSections(): Set<string> {
  try {
    const raw = getProjectStorage(COLLAPSED_SECTIONS_KEY)
    const arr = raw ? JSON.parse(raw) : []
    return new Set(Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}

// Section order: the worker selector can sit ABOVE the project's view/resource
// navigation instead of below it (the divider between them swaps them). A UI
// preference in localStorage, like the width and the collapsed sections.
const SECTION_ORDER_KEY = 'niq-sidebar-section-order'
function loadWorkersFirst(): boolean {
  const v = getProjectStorage(SECTION_ORDER_KEY)
  // No stored choice yet → default to the worker selector on top. An
  // explicit past choice ("projects-first") is still honored.
  if (v == null) return true
  return v === 'workers-first'
}

// The divider between the project nav and the worker selector, carrying the
// swap grip in its middle.
//
// Only the grip is the control: the line is just a line, so a click that was
// aimed at the empty stretch around it does nothing. Hover is CSS-only.
// Swapping puts the divider at the other end of the two blocks, which remounts
// it; a JS flag can outlive that (no mouseleave fires for a node that moved
// away) and leave the grip lit under a pointer elsewhere.
function SwapDivider({ onSwap, colors, label, x }: { onSwap: () => void; colors: Palette; label: string; x: number }) {
  return (
    <div
      data-swap-divider
      className="swap-divider"
      style={{
        '--swap-bg': colors.bgLight,
        '--swap-bg-hover': colors.bgLighter,
        '--swap-border': colors.border,
        '--swap-border-hover': colors.textDim,
        '--swap-glyph': colors.textDim,
        '--swap-glyph-hover': colors.textMuted,
        position: 'relative', height: 17, margin: '8px ' + x + 'px', flexShrink: 0,
        display: 'flex', alignItems: 'center', userSelect: 'none',
      } as CSSProperties}
    >
      <div style={{ flex: 1, borderTop: '1px solid ' + colors.border }} />
      {/* Always visible: the grip is a control, not a reveal. Hover only
          brightens it, the way the width grip on the right edge does -- and
          only over the grip itself, which is also the only thing that takes
          the click. */}
      <span
        role="button"
        aria-label={label}
        title={label}
        onClick={onSwap}
        className="swap-grip"
        style={{
          position: 'absolute', left: '50%', top: '50%', transform: 'translate(-50%, -50%)',
          display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          width: GRIP_LENGTH, height: GRIP_THICKNESS, borderRadius: 4,
          cursor: 'pointer',
        }}
      >
        {/* The split menu's half arrows, turned upright: up on the left, down
            on the right, each with a single barb. Shorter than the grip's full
            height so they read as marks, not as a fence. */}
        <svg width="14" height="9" viewBox="0 0 14 9" fill="none" aria-hidden>
          <path
            d="M4.5 7.5V1.5M2.7 3.3L4.5 1.5M9.5 1.5V7.5M11.3 5.7L9.5 7.5"
            stroke="var(--swap-glyph)" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round"
          />
        </svg>
      </span>
    </div>
  )
}

// The first mount in a workspace's declared params is its primary mount: the
// directory relative paths resolve against. The declaration is the durable
// mount list (mount.add/remove patch it), so the sidebar needs no extra fetch.
function primaryMountDir(w?: WorkerInfo): string | undefined {
  const raw = w?.params?.mounts
  if (!Array.isArray(raw)) return undefined
  for (const m of raw) {
    if (typeof m === 'string' && m.trim() !== '') return m.trim()
  }
  return undefined
}

// The branch label on a workspace group's second line: never wraps; when it
// is wider than its slot the tail fades out instead of cutting mid-glyph. The
// full branch stays available through the hover tooltip and click-to-copy.
const WorkspaceBranchLabel = memo(function WorkspaceBranchLabel({ text }: { text: string }) {
  const ref = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next = el.scrollWidth > el.clientWidth + 0.5
      setClipped((prev) => (prev === next ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [text])
  const fade = 'linear-gradient(to right, #000 calc(100% - 16px), transparent)'
  return (
    <span
      ref={ref}
      className="workspace-branch-copy-label"
      data-workspace-branch-clipped={clipped ? 'true' : undefined}
      style={{
        flex: '0 1 auto', minWidth: 0, overflow: 'hidden',
        whiteSpace: 'nowrap', lineHeight: '16px',
        ...(clipped ? { maskImage: fade, WebkitMaskImage: fade } : null),
      }}
    >
      {text}
    </span>
  )
})

// The primary mount shown at the right of a workspace group's branch line.
// When the path is wider than its slot, the line is packed against the right
// edge so the meaningful tail stays visible; the hidden beginning fades out
// through a mask instead of cutting hard mid-glyph.
const WorkspaceMountDir = memo(function WorkspaceMountDir({
  dir, copied, color, onMouseEnter, onMouseLeave, onMouseDown, onClick,
}: {
  dir: string
  copied: boolean
  color: string
  onMouseEnter: (e: ReactMouseEvent<HTMLElement>) => void
  onMouseLeave: () => void
  onMouseDown: (e: ReactMouseEvent<HTMLElement>) => void
  onClick: (e: ReactMouseEvent<HTMLElement>) => void
}) {
  const boxRef = useRef<HTMLSpanElement>(null)
  const textRef = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const box = boxRef.current
    const text = textRef.current
    if (!box || !text) return
    const measure = () => {
      const next = text.scrollWidth > box.clientWidth + 0.5
      setClipped((prev) => (prev === next ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const ro = new ResizeObserver(measure)
    ro.observe(box)
    ro.observe(text)
    return () => ro.disconnect()
  }, [dir])
  const fade = 'linear-gradient(to right, transparent 0, #000 12px, #000 100%)'
  return (
    <span
      ref={boxRef}
      role="button"
      aria-label={dir}
      data-workspace-mount-dir=""
      data-workspace-mount-clipped={clipped ? 'true' : undefined}
      data-workspace-mount-copied={copied ? 'true' : undefined}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      onMouseDown={onMouseDown}
      onClick={onClick}
      style={{
        flex: '0 0 auto', minWidth: 0, maxWidth: '48%', marginLeft: 'auto',
        display: 'flex', justifyContent: 'flex-end', overflow: 'hidden',
        color, fontSize: fontSizes.xs, lineHeight: '16px',
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
        whiteSpace: 'nowrap', cursor: 'pointer',
        ...(clipped ? { maskImage: fade, WebkitMaskImage: fade } : null),
      }}
    >
      <span ref={textRef} style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>{dir}</span>
    </span>
  )
})

function Sidebar({ view, setView, workerSelectMode, onWorkerSelectModeChange, filterWorkers, onToggleFilterWorker, workers, workspaceBranches = {}, talkWorkers, onToggleWorker, onSelectOnlyWorker, onSelectOnlyFilterWorker, unreadWorkers, onClearWorkerUnread, onClearTalkWorkers, onClearFilterWorkers, mode, project, onOpenResources, fromProject, onReturnToProject, panel, onSelectPanel, archived, isMobile, open, onNavigate, onHideSidebar, onWidthChange, onResizingChange, collapsed = false, pendingApprovals = 0, notifyPermission = 'unsupported', notifyOn = false, onToggleNotify, notifySound = true, onSetNotifySound, notifyTone = 'chime', onSetNotifyTone, onMention, onOpenDetail, onOpenEvent, onOpenInSplit, onOpenInPane, onOpenDetailInSplit, onOpenDetailInPane, onOpenFilePreview, activeDetailId, onSelectDetailWorker, splitShown = false, onRefreshWorkers, onKeyboardFocusWorker, onQuickCreateWorker }: SidebarProps) {
  const {
    dark, mode: themeMode, setMode: setThemeMode, colors,
    schemes, hiddenSchemes, selectedByGroup, activeScheme, previewScheme, setPreviewScheme, confirmScheme, background,
    setBackground, textureEnabled, setTextureEnabled,
  } = useTheme()
  const { lang, setLang, t } = useI18n()
  const projectScope = useProjectScope()
  const { owner: focusOwner, targetPane, focusPane, focusSidebar } = useFocusOwner()
  const keyboardFocused = focusOwner === 'sidebar'
  // Hovered sidebar option (non-toggle, non-checkbox rows) — shows a full-width
  // row highlight. Excludes the view-setting switches and the worker-selector
  // checkbox rows.
  const [hoverId, setHoverId] = useState<string | null>(null)
  // The scrolling worker list hosts the sliding selection / hover bands.
  const workerListRef = useRef<HTMLDivElement>(null)
  // The non-talk "back to Talk view" prompt fades out before the view changes,
  // so its text does not vanish in one frame.
  const [leavingTalkLink, setLeavingTalkLink] = useState(false)
  const leaveTalkTimerRef = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(leaveTalkTimerRef.current), [])
  const leaveForTalk = () => {
    if (leavingTalkLink) return
    setLeavingTalkLink(true)
    // Start the view switch / worker list load right away; the fading prompt
    // stays as a ghost overlay for 300ms, masking the load instead of delaying it.
    setView('talk')
    onNavigate()
    const reduce = typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    leaveTalkTimerRef.current = window.setTimeout(() => setLeavingTalkLink(false), reduce ? 0 : 150)
  }
  // The platform's "alternate" modifier held down (cmd on macOS, Ctrl
  // elsewhere — the same pair the badges' click handler accepts). On a hovered
  // selector row it swaps the trailing controls for a 查看详情 hint, and the
  // click then opens the detail dialog instead of selecting / folding. The
  // shared hook listens in the capture phase and clears on pointer/focus/blur,
  // so a keyup swallowed while the composer is focused cannot leave the hint
  // stuck until the app loses and regains focus.
  const modDown = useMetaKey()
  // Driver for the localStorage-backed picker preferences (order), whose
  // writes live outside React. The tick forces a re-render after one changes.
  // Sleeping is not a preference: it suspends the worker over the bus, so the
  // row list reads the worker's own lifecycle state (isWorkerAsleep).
  const [prefTick, setPrefTick] = useState(0)
  // The flat list's filing comes from the workers' own tags (RESIDENT_TAG /
  // TEMPORARY_TAG). Without either tag the defaults keep the first reason
  // worker at hand (normally it is the only worker when a project is first
  // opened) and everyone else temporary.
  // Stable pick: the first reason worker in the DISPLAY order (saved drag
  // order, then id) -- not the API's last-active order. Selecting a worker
  // sends it housekeeping queries (provider list, context status), which bump
  // its last-active stamp; keying the default on that moved untagged workers
  // between the resident and temporary folds while the user was just clicking
  // around.
  const firstReasonId = orderBySaved(
    workers.filter((w) => isReasonFamilyType(w.type)),
    (w) => w.id,
  )[0]?.id ?? ''
  // Optimistic filing while the tag write is in flight: id → resident?
  const [pendingFold, setPendingFold] = useState<Record<string, boolean>>({})
  // The server's tags are the source of truth: once the refreshed list lands,
  // the optimistic entries are no longer needed.
  useEffect(() => {
    setPendingFold((prev) => (Object.keys(prev).length === 0 ? prev : {}))
  }, [workers])
  const isResident = (id: string) => {
    if (id in pendingFold) return pendingFold[id]
    const tags = workers.find((w) => w.id === id)?.tags ?? []
    if (tags.includes(RESIDENT_TAG)) return true
    if (tags.includes(TEMPORARY_TAG)) return false
    return id === firstReasonId
  }
  const setTemporary = async (id: string, on: boolean) => {
    const w = workers.find((x) => x.id === id)
    if (!w) return
    const tags = (w.tags ?? []).filter((tag) => tag !== RESIDENT_TAG && tag !== TEMPORARY_TAG)
    tags.push(on ? TEMPORARY_TAG : RESIDENT_TAG)
    setPendingFold((prev) => ({ ...prev, [id]: !on }))
    try {
      await updateWorkerMeta(id, { label: w.label ?? '', tags, description: w.description ?? '' })
      onRefreshWorkers?.()
    } catch {
      setPendingFold((prev) => {
        const next = { ...prev }
        delete next[id]
        return next
      })
    }
  }
  // "Pin to top" is now just a shortcut for the drag: move the row to the head
  // of the list. There is no pinned section or marker any more.
  const moveWorkerToTop = (id: string) => {
    const visible = selectorList.map((w) => w.id)
    if (visible[0] === id) return
    moveWorkerOrder(id, visible[0], true, visible)
    setPrefTick(x => x + 1)
  }
  // 休眠 / 唤醒 is a real lifecycle action: ask the host worker (over the bus)
  // to suspend the worker (snapshot, stop, disconnect) or resume it from its
  // persisted snapshot, then refresh so the list shows the worker's own state.
  const toggleSleep = async (id: string) => {
    const w = workers.find(x => x.id === id)
    if (!w || !canToggleWorkerSleep(w)) return
    try {
      if (isWorkerAsleep(w)) await resumeWorker(id)
      else await suspendWorker(id)
    } catch (e) {
      console.error(`[sidebar] worker ${id}: sleep toggle failed`, e)
    } finally {
      onRefreshWorkers?.()
    }
  }
  // Right-click menu position for the worker under the cursor, or null.
  const [rowMenu, setRowMenu] = useState<{ id: string; rowKey: string; x: number; y: number; viaDots?: boolean } | null>(null)
  // A row occurrence key: the same worker can appear under several workspace
  // groups, so hover/focus/menu state must identify the rendered row rather
  // than only the worker id.
  const rowKeyOf = (scope: string, id: string) => `${scope}|${id}`
  // The worker row the keyboard cursor is on while the sidebar selector has
  // Ctrl+W keyboard focus. Stores the row occurrence key.
  const [keyboardRowKey, setKeyboardRowKey] = useState<string | null>(null)
  // Drag-and-drop reordering of ANY worker row. Like the group drag, the list
  // reorders live under the pointer, the dragged row tracks the cursor and the
  // rows that make room animate with FLIP.
  const [dragPinId, setDragPinId] = useState<string | null>(null)
  // The dragged row's occurrence key (scope|id), separate from the worker id:
  // a worker bound to several workspaces renders once per group, and only the
  // grabbed occurrence may follow the pointer or animate as the dragged row.
  const [dragRowKey, setDragRowKey] = useState<string | null>(null)
  const workerFlipRef = useRef<Map<string, number> | null>(null)
  const workerGrabRef = useRef<{ offsetY: number } | null>(null)
  const workerPointerYRef = useRef(0)
  const workerSavedStyleRef = useRef<{ el: HTMLElement; transition: string; transform: string; zIndex: string; position: string } | null>(null)
  // The row-drag step is kept in a ref so the auto-scroll loop below always
  // runs the latest render's closure (fresh filing, fresh bounds).
  const rowDragAtRef = useRef<(sc: HTMLElement, y: number) => void>(() => {})
  // Auto-scroll while a row is dragged near the list's edges: a long list can
  // then be crossed (and the fold at its bottom reached) without having to
  // shove the pointer out of the window.
  const autoScrollRef = useRef<{ raf: number; dy: number; sc: HTMLElement } | null>(null)
  const stopAutoScroll = () => {
    const st = autoScrollRef.current
    if (!st) return
    cancelAnimationFrame(st.raf)
    autoScrollRef.current = null
  }
  const startAutoScroll = (sc: HTMLElement, dy: number) => {
    const cur = autoScrollRef.current
    if (cur && cur.sc === sc && cur.dy === dy) return
    stopAutoScroll()
    const step = () => {
      const st = autoScrollRef.current
      if (!st) return
      const before = sc.scrollTop
      sc.scrollTop = before + st.dy
      if (sc.scrollTop === before) { stopAutoScroll(); return }
      // Keep the dragged row under the (stationary) pointer and let the
      // boundary/reorder tests see the freshly scrolled layout.
      rowDragAtRef.current(sc, workerPointerYRef.current)
      st.raf = requestAnimationFrame(step)
    }
    autoScrollRef.current = { raf: requestAnimationFrame(step), dy, sc }
  }
  useEffect(() => () => stopAutoScroll(), [])
  const workerRowEl = (rowKey: string) => document.querySelector(`[data-worker-list] [data-row-key="${CSS.escape(rowKey)}"]`) as HTMLElement | null
  // Viewport top of a row's LAYOUT position (our FLIP/drag transforms
  // ignored). offsetTop cannot be used for this: the scroll container is not
  // the offsetParent, so it reports the position as if the list were not
  // scrolled, and every hit test would be off by scrollTop. The rect is the
  // real position; subtracting the applied translateY gives back the layout
  // one, even mid-animation.
  const layoutTopOf = (el: HTMLElement) => {
    let top = el.getBoundingClientRect().top
    const tr = getComputedStyle(el).transform
    if (tr && tr !== 'none') {
      try { top -= new DOMMatrixReadOnly(tr).m42 } catch { /* keep the rect */ }
    }
    return top
  }
  // The resident fold headers are captured with the rows: they shift by a row
  // whenever a row changes fold, and animating them is what keeps the crossing
  // continuous instead of a header jump.
  const flipSelector = '[data-worker-list] [data-worker-row], [data-worker-list] [data-resident-header]'
  const flipKeyOf = (el: Element) => {
    const rowKey = el.getAttribute('data-row-key')
    if (rowKey) return 'row:' + rowKey
    const headerId = el.getAttribute('data-resident-header')
    return headerId ? 'hdr:' + headerId : ''
  }
  // Positions are kept in the scroller's content coordinates (viewport top +
  // scrollTop): the browser can adjust the scroll offset mid-drag (native drag
  // auto-scroll), and a raw viewport comparison would then animate every row by
  // the scroll delta.
  const captureWorkerTops = () => {
    const tops = new Map<string, number>()
    const sc = document.querySelector('[data-worker-list]')
    const st = sc?.scrollTop ?? 0
    document.querySelectorAll(flipSelector).forEach((el) => {
      const id = flipKeyOf(el)
      if (id) tops.set(id, el.getBoundingClientRect().top + st)
    })
    workerFlipRef.current = tops
  }
  const followDraggedWorker = (pointerY: number) => {
    if (!dragPinId || !dragRowKey) return
    const row = workerRowEl(dragRowKey)
    const grab = workerGrabRef.current
    if (!row || !grab) return
    if (!workerSavedStyleRef.current || workerSavedStyleRef.current.el !== row) {
      workerSavedStyleRef.current = { el: row, transition: row.style.transition, transform: row.style.transform, zIndex: row.style.zIndex, position: row.style.position }
    }
    // offsetTop, not a rect: a row mid-FLIP has an interpolated rect but a
    // stable layout offset, and hit tests must not chase the animation.
    const layoutTop = layoutTopOf(row)
    const list = row.closest('[data-worker-list]')
    const rows = list ? [...list.querySelectorAll('[data-worker-row]')] as HTMLElement[] : []
    // The row's own group is its box: dragging reorders inside it, it never
    // crosses a workspace boundary (that would be a different action).
    const groupEl = row.closest('[data-group-wrapper]')
    const groupId = groupEl?.getAttribute('data-group-wrapper') ?? ''
    const groupRows = rows.filter((r) => r.closest('[data-group-wrapper]') === groupEl)
    const firstRow = groupRows[0]
    const lastRow = groupRows[groupRows.length - 1]
    // Resident folds: the header is part of the box, so the dragged row may
    // follow the pointer all the way across it. Other groups keep the rows as
    // their box (their headers are never crossed).
    const foldBox = (groupId === RESIDENT_GROUP_ID || groupId === TEMPORARY_GROUP_ID) && groupEl
      ? groupEl.getBoundingClientRect()
      : null
    // In a fold the box is the header + rows, and the row may travel its full
    // extent: dragging down it can cover the header below exactly as dragging
    // up covers the one above (the boundary is the header's midpoint). Without
    // this the downward drag stopped a row short and then jumped.
    const topBound = foldBox ? foldBox.top : firstRow ? layoutTopOf(firstRow) : list?.getBoundingClientRect().top ?? -Infinity
    const bottomBound = foldBox ? foldBox.bottom : lastRow ? layoutTopOf(lastRow) : Infinity
    const desired = Math.min(Math.max(topBound, pointerY - grab.offsetY), Math.max(topBound, bottomBound))
    row.style.position = 'relative'
    row.style.transition = 'none'
    row.style.transform = `translateY(${desired - layoutTop}px)`
    row.style.zIndex = '3'
  }
  const endWorkerDrag = () => {
    const saved = workerSavedStyleRef.current
    if (saved) {
      saved.el.style.transition = saved.transition
      saved.el.style.transform = saved.transform
      saved.el.style.zIndex = saved.zIndex
      saved.el.style.position = saved.position
    }
    workerSavedStyleRef.current = null
    workerGrabRef.current = null
    stopAutoScroll()
    setDragPinId(null)
    setDragRowKey(null)
  }
  // Reconcile the FLIP after the reorder render (prefTick). Runs every render
  // and no-ops unless a capture is pending.
  useLayoutEffect(() => {
    const prev = workerFlipRef.current
    if (!prev) return
    workerFlipRef.current = null
    const sc = document.querySelector('[data-worker-list]')
    const st = sc?.scrollTop ?? 0
    const draggedKey = dragRowKey ? 'row:' + dragRowKey : null
    document.querySelectorAll(flipSelector).forEach((el) => {
      const key = flipKeyOf(el)
      const row = el as HTMLElement
      if (!key) return
      if (draggedKey && key === draggedKey) {
        followDraggedWorker(workerPointerYRef.current)
        return
      }
      const before = prev.get(key)
      if (before === undefined) return
      const dy = before - (row.getBoundingClientRect().top + st)
      if (Math.abs(dy) < 1) return
      row.style.transition = 'none'
      row.style.transform = `translateY(${dy}px)`
      void row.offsetHeight
      requestAnimationFrame(() => {
        row.style.transition = 'transform 180ms cubic-bezier(0.2, 0, 0, 1)'
        row.style.transform = ''
        row.addEventListener('transitionend', () => {
          row.style.transition = ''
          row.style.transform = ''
        }, { once: true })
      })
    })
  })
  const dragPropsFor = (id: string, rowKey: string) => {
    return {
      draggable: true,
      onDragStart: (e: React.DragEvent<HTMLDivElement>) => {
        setDragPinId(id)
        setDragRowKey(rowKey)
        const r = e.currentTarget.getBoundingClientRect()
        workerGrabRef.current = { offsetY: e.clientY - r.top }
        workerPointerYRef.current = e.clientY
        e.dataTransfer.effectAllowed = 'move'
        // Also name the operation now: WebKit shows the copy badge until the
        // first dragover answers, and this is the frame right after dragstart.
        e.dataTransfer.dropEffect = 'move'
        try { e.dataTransfer.setDragImage(BLANK_DRAG_IMAGE, 0, 0) } catch { /* noop */ }
        try { e.dataTransfer.setData('text/plain', id) } catch { /* noop */ }
      },
      onDragEnd: endWorkerDrag,
    }
  }
  const openRowMenu = (pos: { x: number; y: number }, id: string, rowKey: string, viaDots = false) => {
    setRowMenu({ id, rowKey, x: pos.x, y: pos.y, viaDots })
  }
  // Whether the worker under the right-click menu is a mentionable talk
  // partner (the menu then offers an @mention action). Mentioning picks an
  // addressee, so it is offered in multi mode and in single mode while nothing
  // is fixed yet; a fixed single target would make it contradictory.
  const mentionAllowed = view !== 'talk' || workerSelectMode === 'multi' || talkWorkers.size === 0
  const rowMenuMentionable = (() => {
    if (!rowMenu) return false
    const w = workers.find(x => x.id === rowMenu.id)
    return mentionAllowed && !!w && isTalkPartnerType(w.type)
  })()
  // Only reason-family workers have the detail panel's Context tab, so only
  // they get the menu's deep link to it.
  const rowMenuHasContext = (() => {
    if (!rowMenu) return false
    const w = workers.find(x => x.id === rowMenu.id)
    return !!w && isReasonFamilyType(w.type)
  })()
  // The sleep/wake entry follows the worker's real lifecycle state: the host
  // can suspend/resume only the workers it owns (canToggleWorkerSleep), and the
  // label reads 唤醒 while the worker is parked (isWorkerAsleep).
  const rowMenuWorker = rowMenu ? workers.find(x => x.id === rowMenu.id) : undefined
  const rowMenuAsleep = !!rowMenuWorker && isWorkerAsleep(rowMenuWorker)
  const rowMenuCanSleep = !!rowMenuWorker && canToggleWorkerSleep(rowMenuWorker)
  // Inline rename: the row label turns into an input. The edit is display
  // metadata only (the id stays the identity), so it is saved to the worker's
  // declaration and the list is refreshed — nothing touches the running worker.
  const [renaming, setRenaming] = useState<{ id: string; rowKey: string; value: string; busy: boolean; error: string } | null>(null)
  const renamingRef = useRef(false)
  const startRename = (id: string, rowKey: string) => {
    const w = workers.find(x => x.id === id)
    setRenaming({ id, rowKey, value: w?.label ?? '', busy: false, error: '' })
  }
  const commitRename = async () => {
    const r = renaming
    if (!r || r.busy) return
    renamingRef.current = true
    const w = workers.find(x => x.id === r.id)
    setRenaming({ ...r, busy: true, error: '' })
    try {
      await updateWorkerMeta(r.id, { label: r.value.trim(), tags: w?.tags ?? [], description: w?.description ?? '' })
      setRenaming(null)
      onRefreshWorkers?.()
    } catch (e) {
      setRenaming({ ...r, busy: false, error: (e as Error)?.message || 'rename failed' })
    } finally {
      renamingRef.current = false
    }
  }
  // The name a row shows: the label when the declaration has one, else the id.
  const displayName = (w: WorkerInfo) => (w.label && w.label.trim()) || w.id
  // Activity helpers: raw facts come from GET /api/workers; the "working"
  // verdict is derived here (any fact says there is work in flight or queued).
  // The state wording shown at the right edge, ordered rate-limit retry,
  // compacting, working. Compacting is an independent side flight, so it can
  // appear together with the working state (joined by a small dot); plain
  // reasoning / awaiting tools / queued work is what "working" means here.
  const workerActivityLabel = (w: WorkerInfo) => {
    const a = w.activity
    const working = isWorkerWorking(w)
    const parts: string[] = []
    if (a && w.online !== false) {
      if (a.rate_limit_pending) parts.push(t('worker.activity.label.rateLimit'))
      if (a.compacting) parts.push(t('worker.activity.label.compacting'))
      if (working) parts.push(t('worker.activity.label.working'))
      else if (asyncTrackedTools(w).length > 0) parts.push(t('worker.activity.label.async'))
    }
    return parts.join(' · ')
  }
  // The timer marker is a neutral tag beside the highlighted activity pill (or
  // alone when the worker is idle), deliberately without a count: it is
  // informational, not something the sidebar should shout about.
  const workerStatusLabel = (w: WorkerInfo) => {
    const activity = workerActivityLabel(w)
    const timer = workerTimers(w).length > 0 ? t('worker.timer.tag') : ''
    return [activity, timer].filter(Boolean).join(' · ')
  }
  // While compacting / rate-limited the label says the whole state (and these
  // transient states can make the row crowded), so the right-aligned id steps
  // aside as before.
  const workerActivityHidesId = (w: WorkerInfo) => {
    const a = w.activity
    return !!a && w.online !== false && (a.compacting || a.rate_limit_pending || (!isWorkerWorking(w) && asyncTrackedTools(w).length > 0))
  }
  // The trailing auxiliary slot (view menu → 辅助信息): nothing, the worker id,
  // or the last-active age as a coarse relative label (never seconds or an
  // absolute timestamp). The row's live activity wording still rides alongside
  // when the worker is working.
  const formatLastActive = (iso?: string) => {
    if (!iso) return '—'
    const ms = Date.parse(iso)
    if (!Number.isFinite(ms)) return '—'
    const sec = Math.max(0, Math.floor((Date.now() - ms) / 1000))
    if (sec < 60) return t('time.justNow')
    const min = Math.floor(sec / 60)
    if (min < 60) return t('time.minutesAgo', { n: min })
    const hr = Math.floor(min / 60)
    if (hr < 24) return t('time.hoursAgo', { n: hr })
    return t('time.daysAgo', { n: Math.floor(hr / 24) })
  }
  const workerAuxValue = (w: WorkerInfo, aux: WorkerRowAux, doubleLine = false): string | undefined => {
    if (aux === 'none') return undefined
    // In the single-line row the id steps aside when a longer activity pill
    // takes the trailing slot; the double-line row has the whole second line
    // for its auxiliaries, so it keeps them while the pill sits on line one.
    if (!doubleLine && workerActivityHidesId(w)) return undefined
    // On the second line the ID is useful even when the worker has no label
    // (the first line already shows the id as the name, so the second line
    // makes the identifier explicit for reason workers and unnamed units).
    if (aux === 'id') return doubleLine || (w.label || '').trim() ? w.id : undefined
    // Whenever an activity pill (工作中 / 压缩中 / 限流重试中 …) is shown it
    // owns the status slot: the last-active age is redundant and gives way on
    // both single- and double-line rows.
    if (aux === 'active') return workerStatusLabel(w) ? undefined : formatLastActive(w.last_active_at)
    return undefined
  }
  const workerAuxText = (w: WorkerInfo): string | undefined =>
    workerAuxValue(w, workerFilter.rowAux ?? 'none')
  // Double-line rows put up to two auxiliary items on the second line, one
  // flush left and one flush right. Missing values collapse to empty strings so
  // a row with neither configured simply omits the second line.
  const workerDoubleAux = (w: WorkerInfo): [string, string] => [
    workerAuxValue(w, workerFilter.rowAuxLeft ?? 'id', true) ?? '',
    workerAuxValue(w, workerFilter.rowAuxRight ?? 'active', true) ?? '',
  ]
  const workerHasMeta = (w: WorkerInfo): boolean => {
    if (workerStatusLabel(w)) return true
    if (workerFilter.rowLayout !== 'single') {
      const [left, right] = workerDoubleAux(w)
      return !!(left || right)
    }
    return !!workerAuxText(w)
  }
  const workerActivityTooltip = (w: WorkerInfo) => {
    const a = w.activity
    const parts: string[] = []
    if (a) {
      if (a.reasoning) parts.push(t('worker.activity.reasoning'))
      if (a.pending_tools > 0) parts.push(t('worker.activity.tools', { n: a.pending_tools }))
      if (a.unhandled > 0) parts.push(t('worker.activity.unhandled', { n: a.unhandled }))
      if (a.compacting) parts.push(t('worker.activity.compacting'))
      if (a.rate_limit_pending) parts.push(t('worker.activity.rateLimit', { n: a.rate_limit_remaining }))
    }
    const asyncCount = asyncTrackedTools(w).length
    if (asyncCount > 0) parts.push(t('worker.activity.async', { n: asyncCount }))
    const timers = workerTimers(w)
    if (timers.length > 0) parts.push(t('worker.activity.timer', { n: timers.length }))
    return parts.join(' · ')
  }
  // One row's name slot: the display name, or the inline rename input while
  // this worker is being renamed (Enter saves, Escape/blur cancels).
  const nameNode = (w: WorkerInfo, isActive: boolean, detailOnly = false, rowKey = '', doubleLine = false) => {
    if (renaming?.rowKey === rowKey) {
      return (
        <input
          autoFocus
          value={renaming.value}
          placeholder={w.id}
          title={renaming.error || t('sidebar.rename.hint')}
          onClick={(e) => e.stopPropagation()}
          onPointerDown={(e) => e.stopPropagation()}
          onChange={(e) => setRenaming({ ...renaming, value: e.target.value, error: '' })}
          onKeyDown={(e) => {
            if (e.key === 'Enter') { e.preventDefault(); void commitRename() }
            if (e.key === 'Escape') { e.preventDefault(); setRenaming(null) }
          }}
          onBlur={() => { if (!renamingRef.current) setRenaming(null) }}
          style={{
            minWidth: 0,
            flex: '1 1 auto',
            width: 'auto',
            // Mirror the checkbox + row gap on the right, so the field itself
            // is centred in the (resizable) sidebar content area. In single
            // mode there is no checkbox, so no inset is needed.
            marginRight: workerSelectMode === 'single' ? 0 : checkSize + 6,
            outline: 'none',
            background: colors.inputBg, color: colors.text, fontSize: optSize, lineHeight: optLine,
            border: '1px solid ' + (renaming.error ? colors.toolFailed : withAlphaColor(colors.sidebarAccent, dark ? 0.25 : 0.20)),
            borderRadius: 4, padding: '0 4px',
          }}
        />
      )
    }
    const label = (w.label || '').trim()
    const activityStatus = workerActivityLabel(w)
    const timers = workerTimers(w)
    const status = workerStatusLabel(w)
    const statusNode = status
      ? <ActivityStatusLabel workerId={w.id} workerName={label || w.id} workerType={w.type} label={activityStatus} activity={w.activity} timers={timers} tools={w.activity?.tracked_tools ?? []} onOpenEvent={onOpenEvent} />
      : undefined
    return (
      <WorkerRowHead
        name={label || w.id}
        rowHovered={hoverId === 'row:' + rowKey}
        hideMeta={detailOnly}
        aux={doubleLine ? undefined : workerAuxText(w)}
        status={status}
        statusTitle={workerActivityTooltip(w)}
        statusNode={statusNode}
        title={label ? `${label} · ${w.id}` : w.id}
        active={isActive}
        colors={colors}
        fontSize={optSize}
        lineHeight={optLine}
        idFontSize={fontSizes.xs}
      />
    )
  }
  // The top-left wordmark is the flip: "niq" mirrors to "pin" (the letters are
  // drawn pre-mirrored, see LogoWordmark). Clicking it plays one full cycle —
  // out to an apex, one 180° flip, back — and dragging it all the way to the
  // divider flips it in place on release. The header always shows the brand
  // mark; the pattern logo on the right is the hide control.
  // Bottom-left slot: plain text links, tinted to the accent on hover.
  // The footer's theme / language / notification controls collapse into one
  // "⋯" menu; this is its open state and the anchor for outside-click close.
  const [footerMenuOpen, setFooterMenuOpen] = useState(false)
  const footerMenuRef = useRef<HTMLDivElement>(null)
  // Hover-open submenu for the footer's 配色 row, and the right-side drawer
  // (palette editor or background image settings) it can launch.
  const [schemeMenuOpen, setSchemeMenuOpen] = useState(false)
  // Theme options (texture + custom variables) opens as a sub-view of the same
  // panel; it is only offered when the selected theme has extra options.
  const [themeOptionsOpen, setThemeOptionsOpen] = useState(false)
  // Second-level flyout for the notification tone row, same shape as the
  // color-scheme submenu next to it.
  const [toneMenuOpen, setToneMenuOpen] = useState(false)
  const [schemeQuery, setSchemeQuery] = useState('')
  const schemeSearchRef = useRef<HTMLInputElement>(null)
  const [themeDrawer, setThemeDrawer] = useState<null | { kind: 'scheme' } | { kind: 'background' } | { kind: 'manage' } | { kind: 'edit'; schemeId: string }>(null)
  // The merged "view" popover: selection mode + filter rules in one place.
  const [viewMenuAnchor, setViewMenuAnchor] = useState<DOMRect | null>(null)
  // The header's magnifier: the free-text filter lives on its own row under the
  // title, not inside the view popover.
  const [searchOpen, setSearchOpen] = useState(false)
  const searchRef = useRef<HTMLInputElement>(null)
  useEffect(() => { if (searchOpen) searchRef.current?.focus() }, [searchOpen])
  // Escape closes the search box even after focus has left it (clicking a row
  // or the list puts focus back on the body). It rides the shared Escape stack,
  // so an overlay opened on top (dialog, full-screen reader) takes the first
  // Escape and the search closes on the next one.
  useEffect(() => {
    if (!searchOpen) return
    return pushEscape(() => {
      setWorkerFilter((f) => ({ ...f, query: '' }))
      setSearchOpen(false)
    })
  }, [searchOpen])
  // The sidebar's "+" menu: the two create entry points, anchored at the click
  // point. `workspace` is set when the menu came from a workspace group's dots,
  // which then also offers that workspace's detail and pre-binds the new unit
  // to it.
  const [unitMenu, setUnitMenu] = useState<{ x: number; y: number; workspace?: string } | null>(null)
  // The narrow creator (workspace / name, advanced folded away). Its preset
  // is what the unit menu handed over: for a workspace group, the group's own
  // worker.
  const [createUnit, setCreateUnit] = useState<{ workspace?: string } | null>(null)
  // The workspace "+" opens a two-item dropdown first: normal create dialog,
  // or quick create (generate id, bind workspace, enter chat directly).
  const [createUnitMenu, setCreateUnitMenu] = useState<{ x: number; y: number; workspace: string } | null>(null)
  const [quickCreating, setQuickCreating] = useState(false)
  // The general creator, opened on the workspace kind from the "+" menu.
  const [showCreateWorkspace, setShowCreateWorkspace] = useState(false)
  // The desktop sidebar stays mounted while folded so revealing it needs no
  // remount. Drop transient popovers/drawers when it folds, matching what the
  // old unmount did: otherwise portaled menus would stay over the main view or
  // reappear when the rail returns.
  useEffect(() => {
    if (isMobile || !collapsed) return
    setFooterMenuOpen(false)
    setSchemeMenuOpen(false)
    setThemeOptionsOpen(false)
    setToneMenuOpen(false)
    setSchemeQuery('')
    setThemeDrawer(null)
    setViewMenuAnchor(null)
    setUnitMenu(null)
    setCreateUnit(null)
    setShowCreateWorkspace(false)
    setRowMenu(null)
    setRenaming(null)
  }, [collapsed, isMobile])
  // Folded groups in the selector's grouped view (workspace, tag, catch-all).
  // Persisted with the other selector preferences, so the fold survives a reload.
  const [collapsedWorkspaceGroups, setCollapsedWorkspaceGroups] = useState<Set<string>>(loadCollapsedWorkspaceGroups)
  // Workspace whose branch pill was just clicked: the icon briefly turns into
  // a check so the copy is visible without a separate toast.
  const [copiedBranchId, setCopiedBranchId] = useState<string | null>(null)
  const copiedBranchTimerRef = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(copiedBranchTimerRef.current), [])
  const copyWorkspaceBranch = (workspaceId: string, branch: string) => {
    void copyText(branch).then(() => {
      setCopiedBranchId(workspaceId)
      window.clearTimeout(copiedBranchTimerRef.current)
      copiedBranchTimerRef.current = window.setTimeout(() => setCopiedBranchId((cur) => (cur === workspaceId ? null : cur)), 1200)
    }).catch(() => {})
  }
  // Workspace whose primary mount directory was just clicked: mirrors the
  // branch copy feedback, tinting the path and showing a copied label in its
  // floating hint without changing the path's layout.
  const [copiedMountId, setCopiedMountId] = useState<string | null>(null)
  const copiedMountTimerRef = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(copiedMountTimerRef.current), [])
  const copyWorkspaceMount = (workspaceId: string, dir: string) => {
    void copyText(dir).then(() => {
      setCopiedMountId(workspaceId)
      window.clearTimeout(copiedMountTimerRef.current)
      copiedMountTimerRef.current = window.setTimeout(() => setCopiedMountId((cur) => (cur === workspaceId ? null : cur)), 1200)
    }).catch(() => {})
  }
  // Hover hint for the branch copy pill and the primary mount directory: same
  // floating tip surface as the avatar badge, portalled so the sidebar's
  // scroll clip cannot cut it off.
  const [headerTip, setHeaderTip] = useState<{
    kind: 'branch' | 'mount'
    id: string; branch?: string; repos?: WorkspaceBranchRepo[]; dir?: string
    left?: number; right?: number; top?: number; bottom?: number
  } | null>(null)
  const [headerTipMounted, setHeaderTipMounted] = useState(false)
  const [headerTipVisible, setHeaderTipVisible] = useState(false)
  useEffect(() => {
    if (headerTip) {
      setHeaderTipMounted(true)
      const raf = requestAnimationFrame(() => setHeaderTipVisible(true))
      return () => cancelAnimationFrame(raf)
    }
    setHeaderTipVisible(false)
    const timer = window.setTimeout(() => setHeaderTipMounted(false), 160)
    return () => window.clearTimeout(timer)
  }, [headerTip])
  useEffect(() => {
    if (!headerTip) return
    const close = () => setHeaderTip(null)
    // Only the sidebar's own scrolling (or the page moving) can detach the
    // tip; a talk-pane scroll leaves the header where it is.
    const onScroll = (e: Event) => {
      const target = e.target
      if (target === document || target === window || (target instanceof Element && target.closest('[data-sidebar-root]'))) close()
    }
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', close)
    }
  }, [headerTip])
  const showHeaderTip = (
    e: ReactMouseEvent<HTMLElement>,
    tip: { kind: 'branch'; id: string; branch?: string; repos?: WorkspaceBranchRepo[] } | { kind: 'mount'; id: string; dir: string },
  ) => {
    const r = e.currentTarget.getBoundingClientRect()
    const rightHalf = r.left + r.width / 2 > window.innerWidth / 2
    const tipHeight = tip.kind === 'branch' && tip.repos?.length ? tip.repos.length * 19 + 12 : 26
    const below = r.bottom + 6 + tipHeight <= window.innerHeight
    setHeaderTip({
      ...tip,
      ...(rightHalf ? { right: window.innerWidth - r.right } : { left: r.left }),
      ...(below ? { top: r.bottom + 6 } : { bottom: window.innerHeight - r.top + 6 }),
    })
  }
  const showBranchTip = (
    e: ReactMouseEvent<HTMLElement>,
    id: string,
    branch: string | undefined,
    repos: WorkspaceBranchRepo[] | undefined,
  ) => showHeaderTip(e, { kind: 'branch', id, branch, repos })
  const showMountTip = (e: ReactMouseEvent<HTMLElement>, id: string, dir: string) =>
    showHeaderTip(e, { kind: 'mount', id, dir })
  useEffect(() => { saveCollapsedWorkspaceGroups(collapsedWorkspaceGroups) }, [collapsedWorkspaceGroups])
  // The user's drag order for those groups; empty until the first drag, which
  // keeps the derived order as the baseline.
  const [groupOrder, setGroupOrder] = useState<string[]>(loadGroupOrder)
  // Group drag-and-drop: which header is being dragged. Rows use their own
  // pair, so a row drag can never be mistaken for a group drag. The list
  // reorders LIVE while dragging (below), so there is no separate drop target.
  const [dragGroupId, setDragGroupId] = useState<string | null>(null)
  // A group drag carries the whole group (header + rows) without folding it:
  // the wrapper itself translates under the pointer and swaps slots live.
  const endGroupDrag = () => {
    if (dragGroupId) {
      const wrap = document.querySelector(`[data-group-id="${CSS.escape(dragGroupId)}"]`)?.parentElement as HTMLElement | null
      if (wrap) {
        wrap.style.transition = ''
        wrap.style.transform = ''
        wrap.style.zIndex = ''
      }
    }
    dragGrabRef.current = null
    setDragGroupId(null)
  }
  // While one of our own reorders is in flight, pin the drag operation to
  // "move" for the whole window. WebKit (the Tauri webview) falls back to the
  // copy badge -- the green plus -- whenever the page answers dropEffect
  // "none": any element no handler covers (header, composer, gaps between
  // rows) flips it back as the pointer sweeps past, which is the plus that
  // flickers in during fast movement. A capture listener answers before those
  // targets, and cancelling keeps the drop legal, so the operation never
  // resets to none/copy. Only attached for our own drag: an external file drag
  // is never cancelled here.
  useEffect(() => {
    if (!dragPinId && !dragGroupId) return
    const pin = (e: DragEvent) => {
      if (!e.dataTransfer) return
      e.preventDefault()
      e.dataTransfer.dropEffect = 'move'
    }
    window.addEventListener('dragenter', pin, true)
    window.addEventListener('dragover', pin, true)
    return () => {
      window.removeEventListener('dragenter', pin, true)
      window.removeEventListener('dragover', pin, true)
    }
  }, [dragPinId, dragGroupId])
  // FLIP bookkeeping for that live reorder: group tops captured just before a
  // reorder, reconciled in the layout effect once React has moved the rows.
  const groupFlipRef = useRef<Map<string, number> | null>(null)
  const captureGroupTops = () => {
    const tops = new Map<string, number>()
    document.querySelectorAll('[data-group-id]').forEach((el) => {
      const id = el.getAttribute('data-group-id')
      const wrap = el.parentElement
      if (id && wrap) tops.set(id, wrap.getBoundingClientRect().top)
    })
    groupFlipRef.current = tops
  }
  // The dragged group is not part of the FLIP: it must track the pointer
  // continuously instead of hopping one slot per threshold. Its transform is
  // always "where the pointer is minus where the layout put it", recomputed
  // after every reorder and on every dragover.
  const dragGrabRef = useRef<{ offsetY: number } | null>(null)
  const dragPointerYRef = useRef(0)
  const translateYOf = (el: HTMLElement) => {
    const m = /translateY\((-?[\d.]+)px\)/.exec(el.style.transform)
    return m ? parseFloat(m[1]) : 0
  }
  const followDragged = (pointerY: number) => {
    if (!dragGroupId) return
    const wrap = document.querySelector(`[data-group-id="${CSS.escape(dragGroupId)}"]`)?.parentElement as HTMLElement | null
    const grab = dragGrabRef.current
    if (!wrap || !grab) return
    const layoutTop = wrap.getBoundingClientRect().top - translateYOf(wrap)
    // Never above the top of the list (the row would hang over the header) and
    // never below the last group's slot: the drag is a reorder, not a free float.
    const topBound = wrap.parentElement?.getBoundingClientRect().top ?? -Infinity
    const wraps = [...document.querySelectorAll('[data-group-id]')].map((el) => el.parentElement as HTMLElement)
    const lastWrap = wraps[wraps.length - 1]
    const bottomBound = lastWrap ? lastWrap.getBoundingClientRect().top - translateYOf(lastWrap) : Infinity
    const desired = Math.min(Math.max(topBound, pointerY - grab.offsetY), Math.max(topBound, bottomBound))
    const dy = desired - layoutTop
    wrap.style.transition = 'none'
    wrap.style.transform = `translateY(${dy}px)`
    wrap.style.zIndex = '3'
  }
  useLayoutEffect(() => {
    const prev = groupFlipRef.current
    if (!prev) return
    groupFlipRef.current = null
    document.querySelectorAll('[data-group-id]').forEach((el) => {
      const id = el.getAttribute('data-group-id')
      const wrap = el.parentElement as HTMLElement | null
      if (!id || !wrap) return
      if (id === dragGroupId) {
        // Its slot moved; keep the element under the pointer at the new spot.
        followDragged(dragPointerYRef.current)
        return
      }
      const before = prev.get(id)
      if (before === undefined) return
      const dy = before - wrap.getBoundingClientRect().top
      if (Math.abs(dy) < 1) return
      // Invert: put the row back where it was, then play it home.
      wrap.style.transition = 'none'
      wrap.style.transform = `translateY(${dy}px)`
      void wrap.offsetHeight
      requestAnimationFrame(() => {
        wrap.style.transition = 'transform 180ms cubic-bezier(0.2, 0, 0, 1)'
        wrap.style.transform = ''
      })
    })
  }, [groupOrder])
  // Untransformed midpoint of a group's header: the sticky header is the row
  // the reader actually drags and sees, and subtracting the FLIP transform keeps
  // the hit test on the final layout while the rows are still animating (a
  // transformed rect would make the decision flip back and forth).
  const groupHeaderMid = (id: string): number | null => {
    const header = document.querySelector(`[data-group-id="${CSS.escape(id)}"]`) as HTMLElement | null
    if (!header) return null
    const r = header.getBoundingClientRect()
    const wrap = header.parentElement
    return r.top - (wrap ? translateYOf(wrap) : 0) + r.height / 2
  }
  const toggleWorkspaceGroup = (id: string) => setCollapsedWorkspaceGroups(prev => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })
  // Worker-selector filter rules and select mode. Both persist in localStorage;
  // the expanded picker edits the same filter object the inline list renders.
  // The filter lives per project: keep the project it was loaded for in the
  // same state so a project switch renders the new project's filter in the
  // same commit (and never writes the old filter under the new project key).
  const [filterState, setFilterState] = useState<{ project?: string; filter: WorkerFilter }>(
    () => ({ project: projectScope, filter: loadWorkerFilter(projectScope) }),
  )
  const workerFilter = filterState.project === projectScope ? filterState.filter : loadWorkerFilter(projectScope)
  const setWorkerFilter = (updater: WorkerFilter | ((prev: WorkerFilter) => WorkerFilter)) => {
    setFilterState((prev) => {
      const base = prev.project === projectScope ? prev.filter : loadWorkerFilter(projectScope)
      return { project: projectScope, filter: typeof updater === 'function' ? updater(base) : updater }
    })
  }
  useEffect(() => {
    if (filterState.project === projectScope) return
    setFilterState({ project: projectScope, filter: loadWorkerFilter(projectScope) })
  }, [projectScope, filterState.project])
  useEffect(() => {
    if (filterState.project !== projectScope) return
    saveWorkerFilter(filterState.filter, projectScope)
  }, [filterState, projectScope])
  // A project switch also resets any saved-view/form selection and an open
  // sidebar search; those are views of one project's worker set.
  useEffect(() => {
    setSelectedSavedViewId(null)
    setSearchOpen(false)
  }, [projectScope])
  // The two pre-created views are seeded in the current language, then live in
  // the saved list like any user-made view: editable and removable.
  const defaultViews = () => defaultSavedWorkerViews({
    workspaceName: t('sidebar.workerSelector.big.workspace'),
    workspaceDescription: t('sidebar.workerSelector.big.workspaceHint'),
    residentName: t('sidebar.workerSelector.big.resident'),
    residentDescription: t('sidebar.workerSelector.big.residentHint'),
  })
  const [savedViews, setSavedViews] = useState<SavedWorkerView[]>(() => loadSavedWorkerViews(projectScope, defaultViews()))
  const [selectedSavedViewId, setSelectedSavedViewId] = useState<string | null>(null)
  const [savedViewsLoaded, setSavedViewsLoaded] = useState(false)
  const viewsStoragePath = workerViewsStoragePath(projectScope)
  useEffect(() => {
    let cancelled = false
    readWebUIStorage(viewsStoragePath)
      .then((text) => {
        if (cancelled) return
        if (text !== null) {
          const resolved = resolveSavedWorkerViews(text, defaultViews())
          setSavedViews(resolved)
          saveSavedWorkerViews(resolved, projectScope)
        } else {
          // No gateway copy yet: keep the local copy (seeding the defaults
          // when there is none); the persistence effect below publishes it.
          setSavedViews(loadSavedWorkerViews(projectScope, defaultViews()))
        }
        setSavedViewsLoaded(true)
      })
      .catch(() => {
        if (cancelled) return
        setSavedViews(loadSavedWorkerViews(projectScope, defaultViews()))
        setSavedViewsLoaded(true)
      })
    return () => { cancelled = true }
  }, [])
  useEffect(() => {
    if (!savedViewsLoaded) return
    saveSavedWorkerViews(savedViews, projectScope)
    void writeWebUIStorage(viewsStoragePath, encodeSavedWorkerViews(savedViews)).catch(() => {})
  }, [savedViews, savedViewsLoaded])
  const applyViewConfig = (filter: WorkerFilter, mode: WorkerSelectMode) => {
    setWorkerFilter(cloneWorkerFilter(filter))
    onWorkerSelectModeChange(mode)
    setSearchOpen(filter.query.trim() !== '')
  }
  const createSavedView = (name: string, description: string, filter: WorkerFilter, mode: WorkerSelectMode): string => {
    const trimmed = name.trim()
    if (!trimmed) return ''
    const snapshot = { description: description.trim(), filter: cloneWorkerFilter(filter), mode }
    const existing = savedViews.find((v) => v.name.trim().toLowerCase() === trimmed.toLowerCase())
    const id = existing?.id ?? 'view-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 6)
    if (existing) {
      setSavedViews((prev) => prev.map((v) => v.id === existing.id ? { ...v, name: trimmed, ...snapshot } : v))
    } else {
      setSavedViews((prev) => [...prev, { id, name: trimmed, ...snapshot }])
    }
    setSelectedSavedViewId(id)
    applyViewConfig(snapshot.filter, mode)
    return id
  }
  const editSavedView = (id: string, name: string, description: string, filter: WorkerFilter, mode: WorkerSelectMode) => {
    const trimmed = name.trim()
    if (!trimmed) return
    const snapshot = { description: description.trim(), filter: cloneWorkerFilter(filter), mode }
    setSavedViews((prev) => prev.map((v) => v.id === id ? { ...v, name: trimmed, ...snapshot } : v))
    setSelectedSavedViewId(id)
    applyViewConfig(snapshot.filter, mode)
  }
  const applySavedView = (v: SavedWorkerView) => {
    applyViewConfig(v.filter, v.mode)
    setSelectedSavedViewId(v.id)
  }
  const deleteSavedView = (id: string) => {
    setSavedViews((prev) => prev.filter((v) => v.id !== id))
    setSelectedSavedViewId((prev) => prev === id ? null : prev)
  }
  // Collapsible sections: clicking a section title hides its body so a long
  // sidebar can be folded down to the parts in use. The set persists across
  // reloads (see loadCollapsedSections).
  const [collapsedSections, setCollapsedSections] = useState<Set<string>>(loadCollapsedSections)
  const sectionOpen = (id: string) => !collapsedSections.has(id)
  // Any view switch that did not come from this sidebar itself (a trace click
  // lands on the events list, a deep link opens a panel) must not leave the
  // project nav folded: the way back to the conversation is one of its rows.
  // Reacting to the view alone means collapsing it by hand while staying on
  // that view still sticks.
  useEffect(() => {
    if (view === 'talk') return
    setCollapsedSections(prev => {
      if (!prev.has('projectViews')) return prev
      const next = new Set(prev)
      next.delete('projectViews')
      setProjectStorage(COLLAPSED_SECTIONS_KEY, JSON.stringify([...next]))
      return next
    })
  }, [view])
  const toggleSection = (id: string) => {
    setCollapsedSections(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      setProjectStorage(COLLAPSED_SECTIONS_KEY, JSON.stringify([...next]))
      return next
    })
  }
  // A click anywhere outside the footer menu closes it. The trigger and the
  // menu both stop propagation, so only genuine outside clicks reach here.
  useEffect(() => {
    if (!footerMenuOpen) return
    const close = (e: MouseEvent) => {
      if (!footerMenuRef.current?.contains(e.target as Node)) setFooterMenuOpen(false)
    }
    window.addEventListener('click', close)
    return () => window.removeEventListener('click', close)
  }, [footerMenuOpen])
  // Closing the footer menu tears down the hovering scheme preview/submenu,
  // unless a theme drawer is open: the drawer owns the preview while open
  // (e.g. previewing the scheme whose background is being edited).
  useEffect(() => {
    if (footerMenuOpen || themeDrawer) return
    setSchemeMenuOpen(false)
    setToneMenuOpen(false)
    setSchemeQuery('')
    setPreviewScheme(null)
  }, [footerMenuOpen, themeDrawer, setPreviewScheme])
  // Closing the scheme picker collapses the theme-options sub-view, so
  // reopening starts from the scheme list again.
  useEffect(() => {
    if (schemeMenuOpen) return
    setThemeOptionsOpen(false)
  }, [schemeMenuOpen])
  // Opening the scheme picker focuses its search box so typing immediately
  // filters the list instead of going nowhere.
  useEffect(() => {
    if (!schemeMenuOpen) return
    const id = window.setTimeout(() => schemeSearchRef.current?.focus({ preventScroll: true }), 0)
    return () => window.clearTimeout(id)
  }, [schemeMenuOpen])

  // The footer menu is right-aligned to its "⋯" trigger, which sits near the
  // window's left edge whenever the sidebar is narrow. Any menu wider than the
  // distance from the trigger to that edge would then hang off-screen (the
  // theme row's three pills made that easy to hit). Shift the panel right by
  // just enough to clear the edge; measure against the unshifted box so the
  // resize echo does not oscillate back.
  const footerMenuPanelRef = useRef<HTMLDivElement>(null)
  const footerMenuShiftRef = useRef(0)
  const [footerMenuShift, setFooterMenuShift] = useState(0)
  useLayoutEffect(() => {
    if (!footerMenuOpen) {
      footerMenuShiftRef.current = 0
      setFooterMenuShift(0)
      return
    }
    const el = footerMenuPanelRef.current
    if (!el) return
    const fit = () => {
      // `right: -shift` moves the panel right by `shift`, so subtract it to
      // recover the box the layout would have without the shift.
      const left = el.getBoundingClientRect().left - footerMenuShiftRef.current
      const shift = Math.max(0, Math.round(8 - left))
      if (shift !== footerMenuShiftRef.current) {
        footerMenuShiftRef.current = shift
        setFooterMenuShift(shift)
      }
    }
    fit()
    const ro = new ResizeObserver(fit)
    ro.observe(el)
    return () => ro.disconnect()
  }, [footerMenuOpen])

  // One section title, shared by every collapsible block so the affordance
  // cannot drift between sections. marginTop keeps the previous spacing (the
  // header after a divider sits flush, so it passes 0); marginBottom is the gap
  // to the rows under the title, which the block that opens the sidebar widens
  // so it matches its own top inset.
  const sectionHeader = (id: string, label: string, marginTop = 16, right?: React.ReactNode, marginBottom = 8, overrides?: { collapsed?: boolean; onToggle?: () => void; disabled?: boolean; keepMargin?: boolean; highlighted?: boolean; onLongPress?: () => void }) => (
    <SectionHeader
      label={label}
      sectionId={id}
      collapsed={overrides?.collapsed ?? !sectionOpen(id)}
      onToggle={overrides?.onToggle ?? (() => toggleSection(id))}
      onLongPress={overrides?.onLongPress}
      disabled={overrides?.disabled}
      keepMargin={overrides?.keepMargin}
      highlighted={overrides?.highlighted}
      colors={colors}
      size={headerSize}
      marginTop={marginTop}
      marginBottom={marginBottom}
      right={right}
    />
  )

  // The project nav's two sections collapse as a pair: one button in the block's
  // top-right corner (shown while the pointer is over the block) mirrors clicking
  // both titles — collapse when anything is open, expand when both are shut.
  // Each toggle flips only its own id, so calling it twice is safe.
  const PROJECT_NAV_SECTIONS = ['projectViews', 'projectResources']
  const projectNavAnyOpen = PROJECT_NAV_SECTIONS.some(id => sectionOpen(id))
  const toggleAllProjectSections = () => {
    setProjectHover(false)
    for (const id of PROJECT_NAV_SECTIONS) {
      if (sectionOpen(id) === projectNavAnyOpen) toggleSection(id)
    }
  }
  const hoverStyle = (id: string): CSSProperties => ({
    background: hoverId === id ? colors.bgLight : 'transparent',
    // Full-width row highlight that bleeds to the sidebar edges. The options
    // list sits at gap:0 (flush rows), so neighbouring hovered rows form one
    // continuous strip with no gap between their backgrounds. The vertical
    // padding gives the text breathing room and makes the highlight taller
    // (larger inner padding) without any overlap.
    margin: '0 -' + contentPadX + 'px',
    padding: workerRowPadY + 'px ' + contentPadX + 'px',
    borderRadius: 4,
    transition: 'background 0.12s',
  })

  // One text color for every sidebar nav row, whichever surface it opens: the
  // agent views and the management panels (projects/templates/providers/vault)
  // must read at the same weight, so the resources group no longer looks paler
  // than a project's nav. The active row still takes the accent; the muted tone
  // stays for secondary text (ids, counts, hints).
  const navColor = (active: boolean) => (active ? colors.sidebarAccent : colors.text)

  // View labels must be computed inside the component (not module-level) so
  // they re-render when the language changes.
  const VIEW_LABELS: Record<ViewMode, string> = {
    talk: t('nav.talk'),
    approvals: t('nav.approvals'),
    events: t('nav.events'),
    workers: t('nav.workers'),
    mcp: t('nav.mcp'),
    programs: t('sidebar.programs'),
  }

  // The nav's first section is two groups: what you read (the agent's views) and
  // what the project is made of (its workers, MCP servers and programs), in that
  // reading order.
  const PROJECT_VIEW_MODES: ViewMode[] = ['talk', 'events', 'approvals']
  const PROJECT_RESOURCE_MODES: ViewMode[] = ['workers', 'mcp', 'programs']

  // The management panels, in sidebar order. Labels are computed in the
  // component so they follow the language switch.
  const PANELS: Panel[] = ['projects', 'templates', 'providers', 'vault', 'onboarding']
  const PANEL_LABELS: Record<Panel, string> = {
    projects: t('sidebar.projects'),
    onboarding: t('sidebar.onboarding'),
    templates: t('sidebar.templates'),
    providers: t('sidebar.providers'),
    vault: t('sidebar.vault'),
  }
  // Which row reads as active. In control mode an unset panel still shows the
  // projects list, so 项目 is the current surface even before it is clicked;
  // inside a project an unset panel means a project view, so no panel is active.
  const activePanel: Panel | null = panel ?? (mode !== 'project' ? 'projects' : null)

  // One navigable view row. Shared by both groups so they cannot drift apart.
  // The last row keeps its full padding (so its hover band is the same height
  // as every other row) and cancels it with a negative bottom margin: the
  // section's gap to the next divider is then the divider's own margin, the
  // same distance the module starts below the divider above it.
  const navRow = (v: ViewMode, last = false) => (
    <div
      key={v}
      onClick={() => { setView(v); onNavigate() }}
      onMouseEnter={() => setHoverId('view:' + v)}
      onMouseLeave={() => setHoverId(null)}
      style={{ ...hoverStyle('view:' + v), ...(last ? { marginBottom: 0 } : { marginBottom: workerRowGapY }), cursor: 'pointer', color: navColor(view === v), fontSize: optSize, lineHeight: optLine, display: 'flex', alignItems: 'center' }}
    >
      <span style={{ flex: 1 }}>{VIEW_LABELS[v]}{view === v ? ' \u25C9' : ''}</span>
      {v === 'approvals' && pendingApprovals > 0 && (
        <span style={{ border: '1px solid ' + colors.sidebarAccent, color: colors.sidebarAccent, borderRadius: 4, minWidth: 14, textAlign: 'center', padding: '0 3px', fontSize: 10, lineHeight: '13px', userSelect: 'none' }}>{pendingApprovals}</span>
      )}
    </div>
  )

  // ── Logo drag: the logo can be dragged sideways and springs back. Dragging
  // it all the way right flips it (mirror) on release, and the flip plays out
  // together with the spring-back.
  const [dragX, setDragX] = useState(0)
  const [dragging, setDragging] = useState(false)
  // Which face the mark shows: "niq" at 0°, its mirror ("pin") at 180°.
  const [flipped, setFlipped] = useState(false)
  const [hittingEdge, setHittingEdge] = useState(false)
  // 0 = at rest, 1 = dragged fully right. Drives the pin-icon's fade/shrink so
  // the text logo can reach the far right without overlapping it.
  const [iconProgress, setIconProgress] = useState(0)

  // Desktop sidebar width is user-draggable (like the detail panels) and
  // persists across reloads; double-clicking the handle resets it. Mobile
  // keeps the 80% drawer.
  const [sidebarWidth, setSidebarWidth] = useState(loadSidebarWidth)
  useLayoutEffect(() => { onWidthChange?.(sidebarWidth) }, [sidebarWidth, onWidthChange])
  // Section order (worker selector above the project nav, or below it — the
  // divider between them swaps them) and the hover state of its grip.
  const [workersFirst, setWorkersFirst] = useState<boolean>(loadWorkersFirst)
  const [projectHover, setProjectHover] = useState(false)
  const toggleSectionOrder = () => setWorkersFirst(v => {
    const next = !v
    setProjectStorage(SECTION_ORDER_KEY, next ? 'workers-first' : 'projects-first')
    return next
  })
  const sidebarWidthRef = useRef(sidebarWidth)
  const handleResizeStart = (e: ReactMouseEvent) => {
    e.preventDefault()
    onResizingChange?.(true)
    const startX = e.clientX
    const startW = sidebarWidthRef.current
    const onMove = (ev: MouseEvent) => {
      const next = startW + (ev.clientX - startX)
      const clamped = Math.min(Math.max(next, MIN_SIDEBAR_WIDTH), Math.round((typeof window !== 'undefined' ? window.innerWidth : 1280) * 0.5))
      sidebarWidthRef.current = clamped
      setSidebarWidth(clamped)
      setProjectStorage('niq-sidebar-width', String(clamped))
    }
    const onUp = () => {
      window.removeEventListener('mousemove', onMove)
      window.removeEventListener('mouseup', onUp)
      document.body.style.cursor = ''
      onResizingChange?.(false)
    }
    document.body.style.cursor = 'col-resize'
    window.addEventListener('mousemove', onMove)
    window.addEventListener('mouseup', onUp)
  }
  const handleResizeReset = () => {
    sidebarWidthRef.current = DEFAULT_SIDEBAR_WIDTH
    setSidebarWidth(DEFAULT_SIDEBAR_WIDTH)
    setProjectStorage('niq-sidebar-width', String(DEFAULT_SIDEBAR_WIDTH))
  }
  // Logo motion. Two separate timings:
  //  - durFor: the single-click round trip (out to the apex and back), which
  //    plays as one continuous move and keeps its slower, distance-scaled
  //    duration so the perceived speed stays even across platforms.
  //  - returnDurFor: the spring-back released at the end of a manual drag. That
  //    one is deliberately quick — the finger already did the work, so the logo
  //    should come home promptly instead of lingering at the rightmost apex.
  const [moveDur, setMoveDur] = useState('0.5s')
  const lastDragX = useRef(0)
  const durFor = (px: number) => Math.max(140, Math.round((px / 300) * 1000)) + 'ms'
  // Spring-back: roughly half of durFor, still scaled by distance.
  const returnDurFor = (px: number) => Math.max(110, Math.round((px / 300) * 1000)) + 'ms'
  // Decelerating bezier (fast off the apex, slow into rest) so the return reads
  // as fast-then-slow rather than the old slow-fast-slow ease-in-out.
  const logoEasing = 'cubic-bezier(0.2, 1, 0.7, 1)'
  const draggingRef = useRef(false)
  const dragStartX = useRef(0)
  const dragMoved = useRef(false)
  const armedRef = useRef(false)
  const logoWrapRef = useRef<HTMLHeadingElement>(null)
  const logoRef = useRef<HTMLSpanElement>(null)
  // Single click plays the complete back-and-forth in ONE continuous motion:
  // slow start, fastest at the rightmost apex, slow return — the Web Animations
  // API applies ease-in on the way out (peaking at the apex) and ease-out on
  // the way back, with one mirror flip (180°, so "niq" ⇄ "pin") through the
  // apex. Manual drag stays on the CSS transition.
  const playFullCycle = () => {
    const el = logoRef.current
    if (!el) return
    const dist = el.offsetWidth > 0 ? el.offsetWidth : 60 // one logo width
    const dur = parseInt(durFor(dist * 2)) // round trip at the baseline speed
    const cur = flipped ? 180 : 0
    const persp = 'perspective(200px) '
    // Commit the end state first so the CSS transform matches the animation's
    // final frame (fill: forwards holds it; a drag cancels it).
    setFlipped(f => !f)
    el.getAnimations().forEach(a => a.cancel())
    el.animate([
      { transform: persp + `translateX(0) rotateY(${cur}deg)`, easing: 'cubic-bezier(0.7, 0, 1, 1)' },
      { transform: persp + `translateX(${dist}px) rotateY(${cur + 90}deg)`, offset: 0.5, easing: 'cubic-bezier(0, 0, 0.3, 1)' },
      { transform: persp + `translateX(0) rotateY(${cur + 180}deg)` },
    ], { duration: dur, fill: 'forwards' })
  }
  // Pending reveal timer for the pattern icon on the logo's spring-back.
  const iconRevealRef = useRef(0)
  useEffect(() => () => {
    window.clearTimeout(iconRevealRef.current)
  }, [])

  const onLogoPointerDown = (e: ReactPointerEvent) => {
    // Only the primary button drags the logo.
    if (e.button !== 0) return
    // A click cycle may be holding its end frame via the Web Animations API;
    // cancel it so the CSS transform fully owns the drag.
    logoRef.current?.getAnimations().forEach(a => a.cancel())
    draggingRef.current = true
    dragMoved.current = false
    dragStartX.current = e.clientX
    setDragging(true)
    setHittingEdge(false)
    setDragX(0)
    window.clearTimeout(iconRevealRef.current)
    setIconProgress(0)
    e.currentTarget.setPointerCapture?.(e.pointerId)
  }
  const onLogoPointerMove = (e: ReactPointerEvent) => {
    if (!draggingRef.current) return
    const dx = e.clientX - dragStartX.current
    // Drag range = the padded content area, plus a small allowance past the
    // right divider (so the logo visibly "hits" it); the divider glows while
    // the logo is against it.
    const padX = contentPadX
    const wrap = logoWrapRef.current
    const span = logoRef.current
    const maxRight = wrap && span ? Math.max(0, wrap.clientWidth - span.offsetWidth + padX + 8) : padX + 40
    const clamped = Math.max(-padX, Math.min(maxRight, dx))
    const atEdge = clamped >= maxRight - 20
    setHittingEdge(atEdge)
    if (atEdge) armedRef.current = true
    if (Math.abs(clamped) > 5) dragMoved.current = true
    lastDragX.current = clamped
    setDragX(clamped)
    // Pin icon fades/shrinks with drag progress (reaches invisible at the far
    // right) so the text logo doesn't collide with it.
    const prog = maxRight > 0 ? Math.max(0, Math.min(1, clamped / maxRight)) : 0
    setIconProgress(prog)
  }
  const onLogoPointerUp = (e: ReactPointerEvent) => {
    if (!draggingRef.current) return
    draggingRef.current = false
    setDragging(false)
    setHittingEdge(false)
    // Reaching the divider arms the flip: the mirror swap animates together
    // with the spring-back (the CSS transition on the transform). The click
    // that ends the drag is still swallowed by dragMoved.
    if (armedRef.current) {
      armedRef.current = false
      setFlipped(f => !f)
    }
    setMoveDur(returnDurFor(Math.abs(lastDragX.current))) // quick, decelerating return
    setDragX(0) // spring back to the resting position
    // Pattern icon stays hidden through the whole spring-back — an icon fading
    // back in while the logo is still visibly on its way home splits the
    // viewer's focus. It reveals only as the logo nears its resting position
    // (late in the return), then fades in quickly.
    window.clearTimeout(iconRevealRef.current)
    const retMs = Math.max(110, Math.round((Math.abs(lastDragX.current) / 300) * 1000))
    iconRevealRef.current = window.setTimeout(() => setIconProgress(0), Math.round(retMs * 0.7))
    e.currentTarget.releasePointerCapture?.(e.pointerId)
  }

  // The wordmark's click plays the full flip cycle; a drag that reaches the
  // divider flips it in place on release. Hiding the sidebar is the pattern
  // logo's job, so the two marks no longer share one overloaded click.
  const onLogoClick = () => {
    if (dragMoved.current) {
      dragMoved.current = false // consume the click that ends a drag
      return
    }
    playFullCycle()
  }

  const macChrome = isMacOS() && !isMobile
  const headerHeight = macChrome ? sidebarHeaderHeight() : VIEW_HEADER_HEIGHT
  // In the browser WebUI the compact top-left keeps the small wordmark; in the
  // macOS desktop shell the native window controls overlay that spot instead.
  const showCompactLogo = macChrome && !isMacDesktopApp()

  const pickWorker = (id: string, navigate: boolean) => {
    onClearWorkerUnread?.(id)
    const single = workerSelectMode === 'single'
    const active = (view === 'talk' ? talkWorkers : filterWorkers).has(id)
    if (view === 'talk' && activeDetailId) {
      if (activeDetailId !== id) onSelectDetailWorker?.(id)
      if (navigate) { onNavigate(); focusPane(targetPane) }
      return
    }
    if (view === 'talk') {
      // Single mode: pick another → replace; click the one already selected
      // again → clear it, which empties the set and shows "all". A multi toggle
      // is already add/remove.
      if (single) (active ? onToggleWorker(id) : onSelectOnlyWorker(id))
      else onToggleWorker(id)
    } else {
      if (single) (active ? onToggleFilterWorker(id) : onSelectOnlyFilterWorker(id))
      else onToggleFilterWorker(id)
    }
    if (navigate) {
      onNavigate()
      // Opening a worker hands keyboard focus back to the talk view (NERDTree
      // o/Enter focuses the opened window), into the pane the user came from.
      if (view === 'talk') focusPane(targetPane)
    }
  }
  const handleWorkerClick = (id: string) => pickWorker(id, true)
  // Keyboard "open" (o/Enter/h): unlike a row click, opening a worker that is
  // already selected must not toggle it off -- it just focuses its talk view.
  const openWorker = (id: string) => {
    onClearWorkerUnread?.(id)
    if (view === 'talk' && activeDetailId) {
      if (activeDetailId !== id) onSelectDetailWorker?.(id)
      onNavigate()
      focusPane(targetPane)
      return
    }
    const single = workerSelectMode === 'single'
    const active = (view === 'talk' ? talkWorkers : filterWorkers).has(id)
    if (view === 'talk') {
      if (single) { if (!active) onSelectOnlyWorker(id) }
      else if (!active) onToggleWorker(id)
    } else {
      if (single) { if (!active) onSelectOnlyFilterWorker(id) }
      else if (!active) onToggleFilterWorker(id)
    }
    onNavigate()
    if (view === 'talk') focusPane(targetPane)
  }

  // The worker-selector rows shown inline and in the expanded picker: talk
  // partners (reason / niq) when choosing whom to talk to, all
  // workers when filtering events, archived ones always hidden.
  const selectorWorkers = workers.filter(w => (view !== 'talk' || isTalkVisibleType(w.type)) && !archived.has(w.id))
  const selectorSelected = view === 'talk' ? talkWorkers : filterWorkers
  // The tag vocabulary offered by the view menu: tags that exist in the
  // currently selectable set, so a filter can never point at nothing.
  const selectorTags = Array.from(new Set(selectorWorkers.flatMap(w => w.tags || []))).sort()

  // The inline list applies the same persistent filter rules as the expanded
  // picker: tag match (OR), then bus connection, then free text. The default
  // (online only, no query/tags) preserves the old at-a-glance behaviour.
  const filterQuery = workerFilter.query.trim().toLowerCase()
  const tagMatched = workerFilter.tags.length === 0
    ? selectorWorkers
    : selectorWorkers.filter(w => (w.tags || []).some(tag => workerFilter.tags.includes(tag)))
  const onlineMatched = workerFilter.online === ''
    ? tagMatched
    : tagMatched.filter(w => workerFilter.online === 'online' ? w.online !== false : w.online === false)
  const shownSelectorWorkers = filterQuery === ''
    ? onlineMatched
    : onlineMatched.filter(w =>
        w.id.toLowerCase().includes(filterQuery) ||
        (w.label || '').toLowerCase().includes(filterQuery) ||
        (w.type || '').toLowerCase().includes(filterQuery) ||
        (w.description || '').toLowerCase().includes(filterQuery) ||
        (w.tags || []).some(tag => tag.toLowerCase().includes(filterQuery)))
  const filterOn = workerFilterActive(workerFilter)
  // Pinned workers sort to the top; the currently selected (watched / filtered)
  // workers then pin ABOVE everything else — the whole point of the toggle is to
  // say "show me this conversation", so its members must be visible at a glance
  // without scrolling. A stable sort keeps the pinned order within each group.
  // Nothing here filters by sleep state: a hibernated worker is simply offline,
  // so whether it lists is the online filter's (the reader's) call.
  const sortBy = workerFilter.sortBy === 'active' ? 'active' : 'manual'
  const canDragRows = sortBy === 'manual'
  const selectorList = (() => {
    const visible = shownSelectorWorkers
    if (sortBy === 'active') {
      // Most recently used first, directly from the server's stamp. Workers
      // without a stamp sink to the bottom; ties fall back to the saved manual
      // order so the list stays deterministic between polls.
      const manual = orderBySaved(visible, w => w.id)
      const rank = new Map(manual.map((w, i) => [w.id, i]))
      const activeAt = (w: WorkerInfo) => {
        const ms = w.last_active_at ? Date.parse(w.last_active_at) : NaN
        return Number.isFinite(ms) ? ms : Number.NEGATIVE_INFINITY
      }
      return visible.slice().sort((a, b) => {
        const ta = activeAt(a)
        const tb = activeAt(b)
        if (ta !== tb) return tb - ta
        return (rank.get(a.id) ?? 0) - (rank.get(b.id) ?? 0)
      })
    }
    const ordered = orderBySaved(visible, w => w.id)
    // Selection does NOT reorder rows: the pinned group keeps its persisted
    // (drag-reorderable) order, and checking a worker must not make it jump.
    return ordered
  })()

  // Grouped view (the view menu's display option): flat, one group per linked
  // workspace, or one group per top-level tag. Groups keep the selector's own
  // order unless the user dragged them into a new one, which is persisted.
  //  · workspace — a worker appears under every workspace it is bound to
  //    (one or several ids in its declaration params; see workerWorkspaceIds);
  //    in manual mode the workspace worker leads its group. Units bound to
  //    nothing collect in a trailing catch-all group instead of disappearing.
  //  · tag — a unit sits under its first tag's top-level segment; untagged ones
  //    collect in the same trailing slot.
  // Both are readings of the project, not filters.
  const selectorGroups = (() => {
    const kind = workerFilter.groupBy ?? 'none'
    if (kind === 'none') return null
    const out: {
      id: string
      label: string
      rows: WorkerInfo[]
      // Whether the header can open the workspace worker's detail dialog (only
      // a real workspace has one).
      detail: boolean
      // The primary mount's git branch, shown beside the git icon.
      branch?: string
      // Child directories that are git repos when the primary mount is not;
      // listed in the single icon's hover layer.
      subBranches?: WorkspaceBranchRepo[]
      // The workspace's primary mount directory, shown on the branch line.
      mountDir?: string
    }[] = []

    if (kind === 'workspace') {
      const groups = new Map<string, WorkerInfo[]>()
      const unbound: WorkerInfo[] = []
      for (const w of selectorList) {
        const wsIds = workerWorkspaceIds(w)
        if (wsIds.length === 0) {
          if (w.type !== 'workspace') unbound.push(w)
          continue
        }
        // A worker bound to several workspaces shows a row under each one.
        for (const ws of wsIds) {
          let rows = groups.get(ws)
          if (!rows) { rows = []; groups.set(ws, rows) }
          // In manual mode the workspace worker leads its group; in active mode
          // every row (including the workspace's own worker) follows last_active_at.
          if (w.type === 'workspace' && sortBy !== 'active') rows.unshift(w)
          else rows.push(w)
        }
      }
      for (const [id, rows] of groups) {
        // The header reads the workspace worker even in the talk view, where the
        // workspace itself is not a selectable row; label wins over the id.
        const head = workers.find(r => r.type === 'workspace' && r.id === id) ?? rows.find(r => r.type === 'workspace')
        const repos = head && workerFilter.showWorkspaceBranch !== false ? (workspaceBranches[head.id] ?? []) : []
        const primary = repos.find(r => r.dir === '')
        const subBranches = primary ? [] : repos.filter(r => r.dir !== '')
        out.push({
          id, label: head?.label || id, rows, detail: !!head && !!onOpenDetail,
          branch: primary?.branch,
          subBranches: subBranches.length ? subBranches : undefined,
          mountDir: primaryMountDir(head),
        })
      }
      if (unbound.length > 0) {
        out.push({ id: UNBOUND_GROUP_ID, label: t('sidebar.workerSelector.groupBy.unbound'), rows: unbound, detail: false })
      }
    } else {
      const groups = new Map<string, WorkerInfo[]>()
      const untagged: WorkerInfo[] = []
      for (const w of selectorList) {
        // The WebUI's own bookkeeping tags (the resident/temporary filing)
        // are not part of the worker's taxonomy, so they never name a group.
        const tag = groupingTags(w)[0]?.split('/')[0]
        if (!tag) { untagged.push(w); continue }
        const rows = groups.get(tag)
        if (rows) rows.push(w)
        else groups.set(tag, [w])
      }
      const tagGroups = [...groups]
      // Active mode keeps the insertion order (groups first seen by their most
      // recently active member); manual mode keeps the alphabetical default.
      if (sortBy !== 'active') tagGroups.sort((a, b) => a[0].localeCompare(b[0]))
      for (const [tag, rows] of tagGroups) {
        out.push({ id: 'tag:' + tag, label: tag, rows, detail: false })
      }
      if (untagged.length > 0) {
        out.push({ id: UNTAGGED_GROUP_ID, label: t('picker.group.untagged'), rows: untagged, detail: false })
      }
    }

    // The user's drag order wins, for the groups it knows; the rest keep the
    // order they were built in (so a newly created workspace lands at the end
    // until it is dragged somewhere). Active sorting ignores it: groups follow
    // their most recently active row instead.
    if (sortBy === 'active' || groupOrder.length === 0) return out
    const rank = new Map(groupOrder.map((id, i) => [id, i]))
    return out
      .map((g, i) => ({ g, i }))
      .sort((a, b) => {
        const ra = rank.get(a.g.id)
        const rb = rank.get(b.g.id)
        if (ra !== undefined && rb !== undefined) return ra - rb
        if (ra !== undefined) return -1
        if (rb !== undefined) return 1
        return a.i - b.i
      })
      .map((x) => x.g)
  })()
  // Group reorder listens on the window, not only the worker list: starting a
  // drag folds every group for a compact list, which can shrink the list above
  // the pointer so a lower group's drag would otherwise leave the list and
  // stop receiving dragover events. The window listener keeps following the
  // pointer anywhere and commits swaps against the group header midpoints.
  useEffect(() => {
    if (!dragGroupId || !selectorGroups) return
    const onOver = (e: DragEvent) => {
      e.preventDefault()
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
      dragPointerYRef.current = e.clientY
      followDragged(e.clientY)
      const visible = selectorGroups.map((x) => x.id)
      const idx = visible.indexOf(dragGroupId)
      if (idx < 0) return
      const y = e.clientY
      let next: string[] | null = null
      if (idx < visible.length - 1) {
        const mid = groupHeaderMid(visible[idx + 1])
        if (mid !== null && y > mid) {
          next = [...visible.slice(0, idx), visible[idx + 1], visible[idx], ...visible.slice(idx + 2)]
        }
      }
      if (!next && idx > 0) {
        const mid = groupHeaderMid(visible[idx - 1])
        if (mid !== null && y < mid) {
          next = [...visible.slice(0, idx - 1), visible[idx], visible[idx - 1], ...visible.slice(idx + 1)]
        }
      }
      if (!next) return
      captureGroupTops()
      setGroupOrder(next)
      saveGroupOrder(next)
    }
    const onDrop = (e: DragEvent) => {
      e.preventDefault()
      endGroupDrag()
    }
    window.addEventListener('dragover', onOver)
    window.addEventListener('drop', onDrop)
    return () => {
      window.removeEventListener('dragover', onOver)
      window.removeEventListener('drop', onDrop)
    }
  }, [dragGroupId, selectorGroups, groupOrder])

  // The section is the reason-worker picker in the conversation view, and the
  // other views keep the same title around their "back to Talk" link. Only the
  // events view swaps in the project's full unit list, so only it is "workers".
  const selectorTitle = view === 'events'
    ? t('sidebar.workerSelector.all')
    : t('sidebar.workerSelector')
  // While a query is active every group opens: a folded group would hide the
  // very rows the search matched.
  const searchActive = workerFilter.query.trim() !== ''
  // Resident mode is the flat list: the ordinary workers stay at the top with
  // no header of their own, and the ones filed as "less used" fold into a
  // collapsible group below (drag a row across the edge to move it either way).
  const residentMode = (workerFilter.groupBy ?? 'none') === 'none'
  const temporaryList = residentMode ? selectorList.filter((w) => !isResident(w.id)) : []
  const residentList = residentMode ? selectorList.filter((w) => isResident(w.id)) : selectorList
  // Both folds are always shown in resident mode (once there is a list to
  // file), even empty: a fold that only appears mid-drag would be
  // undiscoverable.
  const residentShown = residentMode && (selectorList.length > 0 || !!dragPinId || !!dragRowKey)
  const residentCollapsed = collapsedWorkspaceGroups.has(RESIDENT_GROUP_ID) && !searchActive
  const temporaryCollapsed = collapsedWorkspaceGroups.has(TEMPORARY_GROUP_ID) && !searchActive
  // A drag does NOT unfold anything: a collapsed fold is a wall, so a row can
  // only be filed into a fold that is open. (The general slot walk in rowDragAt
  // is what crosses fold headers; with more than two folds it keeps working.)
  const residentOpen = !residentCollapsed
  const temporaryOpen = !temporaryCollapsed
  const selectorRowCount = selectorGroups === null
    ? selectorList.length
    : selectorGroups.reduce((n, g) => n + g.rows.length, 0)

  // Desktop: a fixed left column. Mobile: an off-canvas drawer (fixed,
  // translated off-screen when closed) that overlays the main area.
  // The right divider turns accent-colored and glows while the logo is dragged
  // against it, then fades when the logo leaves.
  const accent = colors.sidebarAccent
  const accentDim = withAlphaColor(accent, 0.6)
  const dividerColor = hittingEdge ? accent : colors.border
  const dividerGlow = hittingEdge ? 'inset -2px 0 8px ' + accentDim : 'none'
  const glowTransition = 'border-color 0.2s ease, box-shadow 0.2s ease'
  // Pin-icon fade/shrink vs drag progress. Reaches half-scale AND fully
  // transparent by the MIDDLE of the drag range (p=0.5) and holds there — so
  // it hides well before the text logo gets to the far right, shrinking at most
  // to half.
  const iconScale = Math.max(0.5, 1 - iconProgress)
  const iconOpacity = Math.max(0, 1 - 2 * iconProgress)
  // Sidebar background transparency only applies when an app-wide background
  // image sits behind the sidebar; talk-only backgrounds stay behind the main
  // column and leave the sidebar opaque.
  const sidebarBg = background.enabled !== false && background.image && background.scope === 'app'
    ? withAlphaColor(colors.inputBg, background.sidebarOpacity)
    : colors.inputBg

  const rootStyle = {
    ...(isMobile ? {
    position: 'fixed',
    top: 0,
    left: 0,
    bottom: 0,
    width: '80%',
    minWidth: 240,
    maxWidth: 340,
    zIndex: 30,
    transform: open ? 'translateX(0)' : 'translateX(-100%)',
    transition: 'transform 0.2s ease, ' + glowTransition,
    boxShadow: open
      ? '2px 0 10px rgba(0,0,0,0.2)' + (hittingEdge ? ', ' + dividerGlow : '')
      : dividerGlow,
    background: sidebarBg,
    borderRight: '1px solid ' + dividerColor,
    // Immersive status bar / home indicator: the drawer runs edge to edge, so
    // its content pads itself clear of the notch and the gesture bar.
    padding: 'env(safe-area-inset-top, 0px) 24px calc(16px + env(safe-area-inset-bottom, 0px))',
    display: 'flex',
    flexDirection: 'column',
    gap: 0,
  } : {
    width: sidebarWidth,
    minWidth: MIN_SIDEBAR_WIDTH,
    flexShrink: 0,
    position: 'relative',
    background: sidebarBg,
    borderRight: '1px solid ' + dividerColor,
    boxShadow: dividerGlow,
    // Hide and reveal slide the whole panel out of the layout by its own width
    // (negative margin) instead of shrinking it: the content keeps its width,
    // so nothing rewraps, no child reflows and the column vacates the flex row
    // exactly. Width itself is never animated — a width drag stays 1:1 with the
    // pointer. The opacity rides the same timing so the panel fades as it
    // moves instead of staying fully solid until it clears the edge. The panel
    // stays mounted while folded so there is no remount hitch on reveal;
    // inert/pointer-events keep the off-screen rail out of focus and input.
    marginLeft: collapsed ? -sidebarWidth : 0,
    opacity: collapsed ? 0 : 1,
    transition: `margin-left ${SIDEBAR_SLIDE_MS}ms ${SIDEBAR_SLIDE_EASE}, opacity ${SIDEBAR_SLIDE_MS}ms ${SIDEBAR_SLIDE_EASE}, ` + glowTransition,
    pointerEvents: collapsed ? 'none' : undefined,
    padding: '0 16px 16px',
    display: 'flex',
    flexDirection: 'column',
    gap: 0,
    }),
    // Sidebar text actions (row hints, footer links) hover in the rail's own
    // highlight colour even when it differs from the content accent.
    ['--niq-accent' as string]: colors.sidebarAccent,
  } as React.CSSProperties

  // Mobile touch: bigger text and taller hit areas so the options are easy to
  // tap on a phone. Desktop keeps the compact sizes, nudged up one pixel from
  // the shared md scale at the user's request (sidebar text slightly larger).
  const optSize = isMobile ? fontSizes.xl + 1 : fontSizes.lg
  // Section titles sit one step below the content they label.
  const headerSize = isMobile ? fontSizes.xl : fontSizes.md + 1
  // The worker title folds the groups, not the whole section: with grouped rows
  // on screen a click closes every group or opens every one. Without groups
  // there is nothing to fold, so the title stays inert (the section itself is
  // never hidden this way).
  const groupIds = selectorGroups?.map(g => g.id) ?? []
  const allGroupsCollapsed = groupIds.length > 0 && !searchActive && groupIds.every(id => collapsedWorkspaceGroups.has(id))
  const toggleAllGroups = () => {
    if (groupIds.length === 0) return
    setCollapsedWorkspaceGroups(prev => (groupIds.every(id => prev.has(id)) ? new Set() : new Set(groupIds)))
  }
  const optLineNum = isMobile ? 40 : 20
  const optLine = optLineNum + 'px'
  // Shared row metrics for the nav/panel rows: the vertical padding that gives
  // the hover band its height, and the gap between rows.
  const workerRowPadY = isMobile ? 4 : 6
  // The worker selector's own rows get a little more room than the nav rows.
  const workerItemPadY = isMobile ? 4 : 10
  const workerRowGapY = 4
  // Horizontal content inset; mobile gets more breathing room on both sides.
  // The section dividers use a matching negative horizontal margin so they
  // stay edge-to-edge.
  // Two horizontal paddings: edgePadX = the root's horizontal padding, used
  // only by direct children (the logo band) so its border reaches the vertical
  // divider; contentPadX = the text inset inside the scroll area — elements in
  // there (hrs, hover rows) bleed by contentPadX to reach the container edge.
  const edgePadX = isMobile ? 24 : 16
  const contentPadX = isMobile ? 24 : 20
  const hrX = -contentPadX

  // The swap grip between the project nav and the worker selector (see
  // SwapDivider for why its hover state lives inside the component).
  const swapDivider = <SwapDivider onSwap={toggleSectionOrder} colors={colors} label={t('sidebar.swapOrder')} x={hrX} />

  // The selector slot is a permanent part of the project sidebar: it only
  // disappears on a management panel, where there is no project to pick from.
  // Talk and events keep the real picker; the other views collapse it to a
  // single "switch to talk" line so the slot (and its swap grip) stays put.
  const selectorShown = !panel
  const selectorIsPicker = view === 'talk' || view === 'events'
  // The swap only means something when both blocks exist: without the worker
  // selector there is no divider to flip, and the project nav stays first.
  const swapped = workersFirst && selectorShown

  // ── Keyboard focus on the worker selector ──
  // Only the rows actually on screen participate: collapsed folds and filtered
  // workers are skipped so j/k walks exactly what the eye sees.
  const keyboardRows: { key: string; w: WorkerInfo }[] = (() => {
    if (!selectorIsPicker) return []
    if (selectorGroups === null) {
      const out: { key: string; w: WorkerInfo }[] = []
      if (residentShown && residentOpen) {
        out.push(...residentList.map(w => ({ key: rowKeyOf(RESIDENT_GROUP_ID, w.id), w })))
      }
      if (residentShown && temporaryOpen) {
        out.push(...temporaryList.map(w => ({ key: rowKeyOf(TEMPORARY_GROUP_ID, w.id), w })))
      }
      return out
    }
    return selectorGroups.flatMap(g => ((!collapsedWorkspaceGroups.has(g.id) || searchActive)
      ? g.rows.map(w => ({ key: rowKeyOf(g.id, w.id), w }))
      : []))
  })()
  const keyboardKeys = keyboardRows.map(r => r.key).join('\u0000')
  const keyboardSelectedKey = [...selectorSelected].sort().join('\u0000')
  const focusedKeyboardRow = keyboardRowKey ? keyboardRows.find(r => r.key === keyboardRowKey) : undefined
  const focusedWorkerId = focusedKeyboardRow?.w.id ?? null

  // Entering the selector lands on the currently selected worker when it is
  // visible, otherwise on the first row. A shrinking list keeps the cursor on
  // a real row.
  useEffect(() => {
    if (!keyboardFocused) {
      setKeyboardRowKey(null)
      return
    }
    setKeyboardRowKey(prev => {
      if (prev && keyboardRows.some(r => r.key === prev)) return prev
      const selected = keyboardRows.find(r => selectorSelected.has(r.w.id))
      return (selected ?? keyboardRows[0])?.key ?? null
    })
    // keyboardKeys stands in for the row list; selected only chooses the
    // initial row when focus is entered.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keyboardFocused, keyboardKeys, keyboardSelectedKey])

  useEffect(() => {
    onKeyboardFocusWorker?.(keyboardFocused ? focusedWorkerId : null)
  }, [keyboardFocused, focusedWorkerId, onKeyboardFocusWorker])
  useEffect(() => () => onKeyboardFocusWorker?.(null), [onKeyboardFocusWorker])

  // Keep the keyboard row visible while moving through a long list (layout
  // phase so the scroll and highlight land in the same frame).
  useLayoutEffect(() => {
    if (!keyboardFocused || !keyboardRowKey) return
    document.querySelector(`[data-row-key="${CSS.escape(keyboardRowKey)}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [keyboardFocused, keyboardRowKey])

  // Vim-style g prefix: g h / g l (and g o / g Enter) open the focused worker
  // but keep keyboard focus in the tree so further navigation can continue.
  const gPendingRef = useRef(false)
  const gTimerRef = useRef(0)
  useEffect(() => () => window.clearTimeout(gTimerRef.current), [])

  // j/k (or ↑/↓) move the row cursor, o/Enter opens the worker, m opens its
  // row menu (the menu then owns arrows/j/k/Enter), Esc leaves selector focus.
  useEffect(() => {
    if (!keyboardFocused) return
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.altKey) return
      const keyLower = e.key.toLowerCase()
      const delta = menuMoveDelta(e, { letters: true })
      const scrollDelta = menuScrollDelta(e)
      // Ctrl+N/P move the selection; Ctrl+E/Y scroll the viewport without
      // moving it; any other Ctrl chord (Ctrl+W etc.) goes to the global handler.
      if (e.ctrlKey && delta === 0 && scrollDelta === 0) return
      if (rowMenu || renaming) return
      if (isEditableTarget(e.target) || document.querySelector('[role="dialog"]')) return
      const k = keyLower
      const focusedRow = keyboardRowKey ? keyboardRows.find(r => r.key === keyboardRowKey) : undefined
      const openFromTree = (action: 'o' | 'h' | 'l', keepTree: boolean) => {
        const id = focusedRow?.w.id
        if (!id) return
        if (action === 'h' || action === 'l') {
          if (view !== 'talk') return
          onClearWorkerUnread?.(id)
          if (splitShown && onOpenInPane) {
            onOpenInPane(id, action === 'h' ? 0 : 1)
          } else if (action === 'l' && onOpenInSplit) {
            onOpenInSplit(id)
          } else {
            openWorker(id)
          }
        } else {
          openWorker(id)
        }
        if (keepTree) focusSidebar()
      }
      // A pending 'g' consumes the next h/l/o/Enter (go/gi/gs analogue) and
      // leaves focus in the tree; any other key cancels the prefix and runs
      // normally.
      if (gPendingRef.current) {
        gPendingRef.current = false
        window.clearTimeout(gTimerRef.current)
        if (((k === 'h' || k === 'l') && view === 'talk') || k === 'o' || e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          openFromTree(k === 'o' || e.key === 'Enter' ? 'o' : (k as 'h' | 'l'), true)
          return
        }
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          return
        }
      }
      if (e.key === 'g' && !e.ctrlKey && !e.shiftKey) {
        e.preventDefault()
        e.stopPropagation()
        gPendingRef.current = true
        window.clearTimeout(gTimerRef.current)
        gTimerRef.current = window.setTimeout(() => { gPendingRef.current = false }, 1200)
        return
      }
      const move = (dir: number) => {
        if (keyboardRows.length === 0) return
        const cur = keyboardRowKey ? keyboardRows.findIndex(r => r.key === keyboardRowKey) : -1
        const next = cur < 0 ? 0 : (cur + dir + keyboardRows.length) % keyboardRows.length
        setKeyboardRowKey(keyboardRows[next].key)
      }
      if (scrollDelta !== 0) {
        e.preventDefault()
        e.stopPropagation()
        scrollMenuViewport(document.querySelector('[data-worker-list]') as HTMLElement | null, scrollDelta, {
          current: keyboardRowKey ? keyboardRows.findIndex((r) => r.key === keyboardRowKey) : -1,
          count: keyboardRows.length,
          getRow: (i) => {
            const r = keyboardRows[i]
            return r ? document.querySelector<HTMLElement>(`[data-row-key="${CSS.escape(r.key)}"]`) : null
          },
          setCurrent: (i) => { const r = keyboardRows[i]; if (r) setKeyboardRowKey(r.key) },
        })
        return
      }
      if (delta !== 0) {
        e.preventDefault()
        e.stopPropagation()
        move(delta)
        return
      }
      if (e.key === 'Enter' || k === 'o') {
        e.preventDefault()
        e.stopPropagation()
        openFromTree('o', false)
        return
      }
      if ((k === 'h' || k === 'l') && view === 'talk') {
        e.preventDefault()
        e.stopPropagation()
        openFromTree(k as 'h' | 'l', false)
        return
      }
      if (k === 'm') {
        e.preventDefault()
        e.stopPropagation()
        if (!focusedRow) return
        const rowEl = document.querySelector(`[data-row-key="${CSS.escape(focusedRow.key)}"]`) as HTMLElement | null
        if (!rowEl) return
        const r = rowEl.getBoundingClientRect()
        openRowMenu({ x: r.right - 14, y: r.bottom }, focusedRow.w.id, focusedRow.key, true)
        return
      }
      if (e.key === '/') {
        e.preventDefault()
        e.stopPropagation()
        setSearchOpen(true)
        // If the box is already open, the effect won't re-run; focus + select
        // the existing query so typing replaces it.
        requestAnimationFrame(() => {
          searchRef.current?.focus()
          searchRef.current?.select()
        })
        return
      }
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        if (searchOpen) {
          setWorkerFilter((f) => ({ ...f, query: '' }))
          setSearchOpen(false)
          return
        }
        // Escape leaves the tree for the first split pane, not whichever pane
        // was last active: the sidebar focus is a temporary mode, and the left
        // pane is the predictable place to resume reading/typing.
        focusPane(0)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
    // keyboardKeys covers reordering of the visible rows.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keyboardFocused, keyboardRowKey, keyboardKeys, rowMenu, renaming, focusPane, focusSidebar, targetPane, searchOpen, view, splitShown, onOpenInPane, onOpenInSplit, onClearWorkerUnread, talkWorkers, filterWorkers, workerSelectMode, onSelectOnlyWorker, onToggleWorker, onToggleFilterWorker, onSelectOnlyFilterWorker, onNavigate, activeDetailId, onSelectDetailWorker])

  // The footer band that closes the sidebar: the resource link and the theme /
  // language / notification toggles. It keeps its natural height.
  const footerStyle: CSSProperties = {
    flexShrink: 0,
    margin: `16px -${edgePadX}px 0`,
    padding: `16px ${contentPadX}px 0`,
    borderTop: '1px solid ' + colors.border,
    display: 'flex',
    alignItems: 'center',
    gap: 12,
  }
  // A row in the footer's "⋯" menu: the same rhythm as the input actions menu.
  // Every row is two columns: the label on the left, its value (or control) on
  // the right edge, so the three rows line up as one list.
  const footerMenuRow: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center', gap: 12,
    justifyContent: 'space-between',
    padding: '8px 12px', fontSize: fontSizes.sm, color: colors.text,
    lineHeight: 1.4, whiteSpace: 'normal',
  }
  // Each row reads "label: state" — the label stays quiet, the state carries
  // the emphasis (accent when on, muted when off or blocked).
  const footerMenuLabel: CSSProperties = {
    color: colors.textMuted, flexShrink: 0,
  }
  const footerMenuState: CSSProperties = {
    color: colors.text, minWidth: 0, overflow: 'hidden',
    textOverflow: 'ellipsis', whiteSpace: 'nowrap',
  }
  const schemeLabel = (sc: ColorScheme) => (sc.labelKey ? t(sc.labelKey as any) : sc.name)
  const schemeSearch = schemeQuery.trim().toLowerCase()
  const hiddenSchemeSet = new Set(hiddenSchemes)
  // Only schemes checked in the theme manager are listed in the first-level
  // picker; hidden ones stay available in the manager itself.
  const visibleSchemeCount = schemes.filter((sc) => !hiddenSchemeSet.has(sc.id)).length
  const schemeGroupsShown = ([true, false] as const).map((groupDark) => {
    const groupLabel = t(groupDark ? 'theme.scheme.darkGroup' : 'theme.scheme.lightGroup')
    const items = schemes.filter((sc) => {
      if (sc.dark !== groupDark || hiddenSchemeSet.has(sc.id)) return false
      if (!schemeSearch) return true
      return schemeLabel(sc).toLowerCase().includes(schemeSearch) ||
        sc.name.toLowerCase().includes(schemeSearch) ||
        groupLabel.toLowerCase().includes(schemeSearch)
    })
    return { groupDark, groupLabel, items }
  }).filter((g) => g.items.length > 0)
  const schemeSubmenuRow: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center', gap: 8,
    padding: '6px 12px', fontSize: fontSizes.sm, color: colors.text, lineHeight: 1.4,
  }
  // Only themes that declare a texture or adjustable variables get a Theme
  // options entry; the rest keep the original three-row actions block.
  const activeHasThemeOptions = !!(activeScheme.textureCss || (activeScheme.varsSchema && activeScheme.varsSchema.length > 0))

  // The swapped project nav is bottom-anchored above the footer. Its collapsed
  // geometry is intentionally fixed: swap divider 17 + 8/8 margins, section
  // headers 20 (views, marginTop 0) and 20 + 16 marginTop (resources), footer
  // 41 + 16 top margin and root padding 16 place its divider line 146px above
  // the window bottom. TalkInput's desktop default/min panel height is the
  // matching constant in layoutMetrics.ts (146px = 103px editor + 43px chrome),
  // so the collapsed sidebar line and the composer's top border align without
  // measuring the sidebar at runtime. Keep these metrics in sync if either
  // the band/footer spacing or the composer chrome changes.

  // A project-nav body stays mounted and animates its height between 0 and
  // its natural size (grid 0fr ↔ 1fr), so both an individual section toggle
  // and the block-wide collapse-all glide instead of snapping. The outer
  // wrapper bleeds to the sidebar edges and the inner one pads back in, so the
  // rows' full-width hover bands are not clipped by the overflow guard.
  const projectNavSectionBody = (id: string, content: ReactNode) => {
    const open = sectionOpen(id)
    return (
      <div
        className="sidebar-section-collapse"
        data-section-body={id}
        data-open={open ? 'true' : 'false'}
        aria-hidden={!open ? true : undefined}
        inert={!open ? true : undefined}
        style={{ margin: `0 -${contentPadX}px` }}
      >
        <div
          className="sidebar-section-collapse-inner"
          style={{ boxSizing: 'border-box', minHeight: 0, overflow: 'hidden', padding: `0 ${contentPadX}px` }}
        >
          {content}
        </div>
      </div>
    )
  }

  // The project nav (views + resources) as one block: it is rendered either
  // above or below the worker selector, and it carries the collapse-all control
  // in its top-right corner while the pointer is inside it.
  const projectNav = (
    <div
      onMouseEnter={() => setProjectHover(true)}
      onMouseLeave={() => setProjectHover(false)}
      style={{ display: 'flex', flexDirection: 'column', minHeight: 0 }}
    >
      {sectionHeader(
        'projectViews',
        t('sidebar.projectViews'),
        swapped ? 0 : 16,
        projectHover && !isMobile ? (
          <span
            onClick={(e) => { e.stopPropagation(); toggleAllProjectSections() }}
            title={projectNavAnyOpen ? t('sidebar.section.collapseAll') : t('sidebar.section.expandAll')}
            className="btn-hover"
            style={{
              // A text button, not a glyph: it shares the header's line box, so
              // the label sits on the same baseline as the section title and the
              // collapsed caret beside it.
              flexShrink: 0, cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
              display: 'inline-flex', alignItems: 'center',
              fontSize: fontSizes.sm, lineHeight: '20px',
              // Same larger hover band as the view control. The negative
              // margins cancel the extra padding so the header does not shift
              // when this hover-only button appears.
              padding: '2px 8px', margin: '-2px -4px',
              borderRadius: 4, color: colors.textDim,
            }}
          >
            {projectNavAnyOpen ? t('sidebar.section.collapseShort') : t('sidebar.section.expandShort')}
          </span>
        ) : undefined,
        8,
        isMobile ? { onLongPress: toggleAllProjectSections } : undefined,
      )}
      {projectNavSectionBody('projectViews', PROJECT_VIEW_MODES.map((v, i, all) => navRow(v, i === all.length - 1)))}
      {sectionHeader('projectResources', t('sidebar.projectResources'), 16, undefined, 8, isMobile ? { onLongPress: toggleAllProjectSections } : undefined)}
      {projectNavSectionBody('projectResources', PROJECT_RESOURCE_MODES.map((v, i, all) => navRow(v, i === all.length - 1)))}
    </div>
  )

  // Inter-row gap for the options list. Kept at 0 so the rows sit flush: with
  // the hover background bleeding full-width, neighbouring hovered rows read as
  // one continuous strip with no gap between their backgrounds. Vertical spacing
  // between text comes from each row's own padding instead.
  const optGap = 0
  // Checkbox size: a bit bigger on mobile for easier tapping.
  const checkSize = isMobile ? 16 : 13
  // Worker-selector rows: the same full-width hover band as the view/resource
  // rows above (colors.bgLight, bled to the sidebar edges), but the row carries
  // its own horizontal padding instead of a negative margin — the list wrapper
  // below is already bled full-width, so the band, the text inset and the
  // list's scrollbar all line up with the rest of the sidebar.
  // A row stays "live" while its own menu is open: the pointer has left the row
  // for the panel, but the row (and the dots that opened it) must keep looking
  // active until the menu closes.
  const dragActive = !!(dragGroupId || dragPinId || dragRowKey)
  const rowLive = (rowKey: string) => !dragActive && (hoverId === 'row:' + rowKey || rowMenu?.rowKey === rowKey)
  // The row whose hover band is showing: an open row menu keeps its row live
  // while the pointer is in the panel, otherwise the pointer's hovered row.
  const hoverRowKey = dragActive
    ? null
    : rowMenu?.rowKey
      ?? (unitMenu?.workspace
        ? 'ws:' + unitMenu.workspace
        : (createUnitMenu?.workspace ? 'ws:' + createUnitMenu.workspace : null))
      ?? (hoverId?.startsWith('row:')
        ? hoverId.slice(4)
        : (hoverId?.startsWith('ws:') || hoverId?.startsWith('fold:')) ? hoverId : null)

  const workerRowStyle = (rowKey: string, last = false, active = false): CSSProperties => {
    const kbFocused = keyboardFocused && keyboardRowKey === rowKey
    return {
    // The selected / hovered fills are sliding bands painted behind the rows
    // (SlidingRowHighlight in the worker list); rows themselves only paint the
    // keyboard-focus band, which is a transient cursor rather than a selection.
    background: kbFocused ? colors.bgLight : 'transparent',
    boxShadow: kbFocused ? 'inset 2px 0 0 ' + colors.sidebarAccent : undefined,
    // Rows sit flush: a gap between them would show as a dark seam between a
    // hovered row and its selected neighbour, since their backgrounds are
    // painted per row. The padding above/below is what spaces them.
    // The last row keeps its full padding (hover band height) and cancels it
    // with a negative margin, for the same reason as navRow.
    padding: `${workerItemPadY}px ${contentPadX}px`,
    marginBottom: last ? -workerItemPadY : 0,
    transition: 'background 0.12s',
    cursor: 'pointer',
    display: 'flex',
    alignItems: 'center',
    gap: 6,
    minWidth: 0,
    }
  }

  // One selector row, shared by the flat list and the workspace groups so the
  // two modes cannot drift apart. The talk view lists talk partners only (all
  // reason-family when grouped), so the type is redundant; the events view
  // adds it in brackets. Grouped rows drag-reorder within their group too.
  // One "more" control everywhere in the sidebar: the worker rows, the
  // workspace group header and the footer menu all draw the same three dots in
  // the same 24×24 hover band — the footprint of the worker header's "+".
  const DOTS_BTN = 24
  // Worker-row dots sit on a 20px line box like the row label, so their hover
  // square matches the text height (kept square) instead of standing taller.
  const ROW_DOTS_BTN = 20
  const dotsGlyph = (
    <>
      {[0, 1, 2].map((i) => (
        <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
      ))}
    </>
  )

  // The row's trailing dots. Hover-revealed, and clicking them opens the same
  // context menu as a right-click, so 查看详情 / 备注名 / 置顶 / 休眠 are
  // discoverable without knowing the gesture. The menu is anchored at the click
  // point, like a real right-click.
  const rowDots = (id: string, rowKey: string) => (
    <span
      role="button"
      aria-label={t('sidebar.rowMenu.open')}
      title={t('sidebar.rowMenu.open')}
      data-context-menu-trigger=""
      draggable={false}
      onMouseDown={(e) => e.stopPropagation()}
      onClick={(e) => {
        e.stopPropagation()
        if (rowMenu?.rowKey === rowKey) { setRowMenu(null); return }
        const r = e.currentTarget.getBoundingClientRect()
        openRowMenu({ x: r.left + r.width / 2, y: r.bottom }, id, rowKey, true)
      }}
      className={rowMenu?.rowKey === rowKey ? 'btn-hover is-active' : 'btn-hover'}
      style={{
        flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        gap: 1.5, width: ROW_DOTS_BTN, height: ROW_DOTS_BTN, borderRadius: 4, cursor: 'pointer',
        color: colors.textDimmed,
      }}
    >
      {dotsGlyph}
    </span>
  )

  const selectorRowNode = (w: WorkerInfo, last: boolean, draggable = true, scope = '') => {
    const rowKey = rowKeyOf(scope, w.id)
    const allowDrag = draggable && canDragRows
    const isActive = view === 'talk'
      ? talkWorkers.has(w.id)
      : filterWorkers.has(w.id)
    // Modifier held over a hovered row: the trailing controls give way to a
    // hint and the click goes straight to that action. Already split, the hint
    // is two buttons (open left / right); from the single view it is the one
    // split action; otherwise the detail dialog.
    const modHint = modDown && rowLive(rowKey)
    const sidesHint = modHint && splitShown && !!onOpenInPane
    const splitHint = modHint && !splitShown && !!onOpenInSplit
    const showDetailHint = modHint && !sidesHint && !splitHint && !!onOpenDetail
    const hintKind: RowHint = sidesHint ? 'sides' : splitHint ? 'split' : showDetailHint ? 'detail' : null
    // Match the row's own active/hover fill so the hint's fade-out backdrop
    // blends into the row rather than painting a different shade behind it.
    const hintBg = keyboardFocused && keyboardRowKey === rowKey
      ? colors.bgLight
      : isActive && workerSelectMode === 'single'
        ? colors.bg
        : colors.bgLight
    const doubleLine = workerFilter.rowLayout !== 'single'
    const [auxLeft, auxRight] = doubleLine ? workerDoubleAux(w) : ['', '']
    const splitAux = (workerFilter.rowAuxAlign ?? 'ends') !== 'left'
    // The trailing dots slot is width 0 when the row has meta content (or a
    // status pill) and is not hovered. In a two-line row that empty flex item
    // still gets the line's 6px gap, which pulled the right-hand auxiliary /
    // status pill 6px shy of the second line's right edge. Collapse that gap
    // when the slot has no width so both lines end on the same edge.
    const hasStatus = !!workerActivityLabel(w)
    // Hovering any part of the row (not just the status pill) opens its
    // activity overview to the right of the sidebar, so the row menu dots
    // keep their normal hover reveal even while a status pill is shown.
    const dotsShown = isMobile || rowLive(rowKey)
    // The live activity pill already says work is in flight; an unread
    // completion dot beside it would contradict it (and is hidden in
    // rowTrailing). Keep this width calculation in step with that rule.
    const unreadShown = !!unreadWorkers?.has(w.id) && !hasStatus
    const trailingWidth = dotsShown
      ? ROW_DOTS_BTN
      : (unreadShown ? 6 : (workerHasMeta(w) ? 0 : 18))
    const rowEndCollapsed = doubleLine && trailingWidth === 0
    const checkbox = workerSelectMode !== 'single' ? (
      <CheckBox active={isActive} accent={colors.sidebarAccent} border={colors.border} size={checkSize} style={{ marginTop: doubleLine ? 0 : 2 }} />
    ) : null
    const rowMain = view === 'talk' ? (
      <>
        {nameNode(w, isActive, hintKind !== null, rowKey, doubleLine)}
        {renaming?.rowKey !== rowKey && rowEnd(w, hintKind, rowKey, hintBg, rowEndCollapsed, !doubleLine)}
      </>
    ) : (
      <>
        <span style={{ display: 'flex', alignItems: 'baseline', gap: 12, flex: 1, minWidth: 0 }}>
          <span style={{ display: 'inline-flex', alignItems: 'baseline', gap: 4, flex: '1 1 auto', minWidth: 0 }}>
            {nameNode(w, isActive, hintKind !== null, rowKey, doubleLine)}
          </span>
          {renaming?.rowKey !== rowKey && w.type ? (
            <span
              style={{
                color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0, whiteSpace: 'nowrap',
                opacity: showDetailHint ? 0 : 1,
                transform: showDetailHint ? 'translateX(4px)' : 'none',
                transition: 'opacity 0.16s ease, transform 0.18s ease',
              }}
            >
              [{w.type}]
            </span>
          ) : null}
        </span>
        {renaming?.rowKey !== rowKey && rowEnd(w, hintKind, rowKey, hintBg, rowEndCollapsed, !doubleLine)}
      </>
    )
    return (
      <ContextMenuSurface
        key={rowKey}
        onClick={() => {
          if (sidesHint) return // the hint's own buttons take the click
          if (splitHint) { onClearWorkerUnread?.(w.id); onOpenInSplit?.(w.id); return }
          if (showDetailHint) { onClearWorkerUnread?.(w.id); onOpenDetail?.(w.id); return }
          handleWorkerClick(w.id)
        }}
        onMouseEnter={() => setHoverId('row:' + rowKey)}
        onMouseLeave={(e) => {
          // Moving straight onto another row keeps the old hover target until
          // the next row's mouseenter updates it, so the hover band can glide
          // across instead of blinking out and back in.
          const next = e.relatedTarget as Element | null
          if (next && next.closest?.('[data-worker-list] [data-worker-row]')) return
          setHoverId((cur) => (cur === 'row:' + rowKey ? null : cur))
        }}
        onOpenMenu={(pos) => openRowMenu(pos, w.id, rowKey)}
        {...(allowDrag ? dragPropsFor(w.id, rowKey) : {})}
        rowId={w.id}
        rowKey={rowKey}
        style={{
          ...workerRowStyle(rowKey, last, isActive),
          ...(doubleLine ? { flexDirection: 'column', alignItems: 'stretch', gap: 4, position: 'relative' } : null),
        }}
      >
        {doubleLine ? (
          <>
            <span style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
              {checkbox}
              {rowMain}
            </span>
            {(auxLeft || auxRight) && (
              <span
                data-worker-aux-row=""
                style={{
                  display: 'flex', alignItems: 'center', gap: 8, minWidth: 0,
                  paddingLeft: checkbox ? checkSize + 6 : 0,
                  color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: '16px',
                }}
              >
                <ClippedText text={auxLeft} style={{ flex: splitAux ? '1 1 auto' : '0 1 auto' }} />
                {/* While the Cmd/Ctrl actions are shown they take over the
                    right side vertically; the bottom-right auxiliary text is
                    hidden outright instead of sitting under a fade mask.
                    Keep this fixed-width text unshrinkable: a long left id
                    must ellipsize rather than eat into the last-active time. */}
                {hintKind === null && (
                  <span style={{ flex: '0 0 auto', whiteSpace: 'nowrap', marginLeft: splitAux ? 'auto' : undefined, textAlign: splitAux ? 'right' : 'left' }}>{auxRight}</span>
                )}
              </span>
            )}
            {hintKind !== null && (
              <span
                data-worker-hint-overlay=""
                style={{
                  position: 'absolute', right: contentPadX, top: 0, bottom: 0, zIndex: 2,
                  display: 'inline-flex', alignItems: 'center', whiteSpace: 'nowrap',
                  color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none',
                }}
              >
                <span
                  aria-hidden="true"
                  style={{
                    position: 'absolute', right: 0, top: 0, bottom: 0, left: -28,
                    background: `linear-gradient(to right, transparent 0, ${hintBg} 28px, ${hintBg} 100%)`,
                    pointerEvents: 'none', zIndex: 0,
                  }}
                />
                <span style={{ position: 'relative', zIndex: 1, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                  {rowHintButtons(w, hintKind)}
                </span>
              </span>
            )}
          </>
        ) : (
          <>
            {checkbox}
            {rowMain}
          </>
        )}
      </ContextMenuSurface>
    )
  }

  // The row's trailing dots slot. When the row carries the meta block (id /
  // activity wording), the hidden slot collapses to zero and cancels the row
  // gap with a negative margin; on hover it expands to DOTS_BTN, pushing the
  // meta block left by 30px with a horizontal transition instead of jumping.
  // Full ROW_DOTS_BTN height keeps the 20px button's rounded hover background
  // unclipped while the slot animates.
  const rowTrailing = (w: WorkerInfo, rowKey: string) => {
    const id = w.id
    // Hovering the row reveals the dots alongside any live activity pill:
    // the pill's overview now triggers from anywhere on the row and opens to
    // the right of the sidebar, so the pill no longer owns the trailing slot.
    // Phones have no hover, so the dots stay visible/tappable there.
    const hasStatus = !!workerActivityLabel(w)
    const live = isMobile || rowLive(rowKey)
    const hasMeta = workerHasMeta(w)
    // A live activity pill (工作中 / 压缩中 / 限流重试中 …) replaces the unread
    // dot: the worker is evidently still working, so an "unread completion"
    // marker next to the status would read as a contradiction. The unread
    // state itself is kept and shows once the status pill clears.
    const unread = !hasStatus && !!unreadWorkers?.has(id)
    return (
      <span
        style={{
          position: 'relative', flexShrink: 0, height: 18,
          display: 'inline-flex', alignItems: 'center', justifyContent: 'flex-end',
        }}
      >
        {unread && (
          <>
            {/* In-flow spacer reserves the dot's 6px. The dot itself is
                positioned from the row's right edge so it glides left as the
                dots slot expands, without animating the slot's layout width
                (which would make the meta block chase a moving target). */}
            <span aria-hidden="true" style={{ width: 6, height: 6, flexShrink: 0 }} />
            <span
              className="worker-unread-dot"
              data-worker-unread=""
              title={t('sidebar.unread')}
              style={{
                position: 'absolute', top: '50%',
                right: live ? 26 : 0,
                transform: 'translateY(-50%)',
                transition: 'right 0.18s ease',
              }}
            />
          </>
        )}
        <span
          aria-hidden={!live}
          style={{
            display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
            height: ROW_DOTS_BTN, flexShrink: 0, overflow: 'hidden',
            width: live ? ROW_DOTS_BTN : (hasMeta ? 0 : (unread ? 0 : 18)),
            marginLeft: live ? (unread ? 6 : 0) : (hasMeta && !unread ? -6 : 0),
            opacity: live ? 1 : 0,
            // Only the fade: the width change itself is what the meta block's
            // own width transition follows. Animating both made the block
            // chase a moving target and visibly spring back.
            transition: 'opacity 0.16s ease',
            pointerEvents: live ? 'auto' : 'none',
          }}
        >
          {rowDots(id, rowKey)}
        </span>
      </span>
    )
  }

  // The Cmd/Ctrl-held row actions, shared by the single-line inline hint and
  // the double-line full-row overlay.
  const rowHintButtons = (w: WorkerInfo, hint: RowHint) => {
    if (hint === 'sides') {
      // Short text actions rather than full sentences: the hint floats over
      // the row's right end, and long labels would cover the whole name.
      // View details sits to the left of the split-side choices. Plain text
      // (no frame), accenting on hover so each reads as its own click.
      return (
        <>
          {onOpenDetail && (
            <span
              role="button"
              className="text-action"
              title={t('badge.menu.detail')}
              onClick={(e) => {
                e.stopPropagation()
                onClearWorkerUnread?.(w.id)
                onOpenDetail(w.id)
              }}
              style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
            >
              {t('badge.menu.detail')}
            </span>
          )}
          {([0, 1] as const).map((pi) => (
            <span
              key={pi}
              role="button"
              className="text-action"
              title={t(pi === 0 ? 'badge.menu.openLeft' : 'badge.menu.openRight')}
              onClick={(e) => { e.stopPropagation(); onOpenInPane?.(w.id, pi) }}
              style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
            >
              {t(pi === 0 ? 'sidebar.pane.left' : 'sidebar.pane.right')}
            </span>
          ))}
        </>
      )
    }
    if (hint === 'split') {
      return (
        <>
          {onOpenDetail && (
            <span
              role="button"
              className="text-action"
              title={t('badge.menu.detail')}
              onClick={(e) => {
                e.stopPropagation()
                onClearWorkerUnread?.(w.id)
                onOpenDetail(w.id)
              }}
              style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
            >
              {t('badge.menu.detail')}
            </span>
          )}
          <span
            role="button"
            className="text-action"
            title={t('sidebar.openSplitHint')}
            onClick={(e) => {
              e.stopPropagation()
              onClearWorkerUnread?.(w.id)
              onOpenInSplit?.(w.id)
            }}
            style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
          >
            {t('sidebar.openSplitHint')}
          </span>
        </>
      )
    }
    if (hint === 'detail') {
      return (
        <span
          role="button"
          className="text-action"
          title={t('badge.menu.detail')}
          onClick={(e) => {
            e.stopPropagation()
            onClearWorkerUnread?.(w.id)
            onOpenDetail?.(w.id)
          }}
          style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
        >
          {t('badge.menu.detail')}
        </span>
      )
    }
    return null
  }

  // The row's right end in both modes: the hover dots (rowTrailing) and the
  // Cmd/Ctrl-held hint layered in the same slot. Switching between them
  // crossfades instead of snapping: the dots fade out while the hint fades in,
  // with no sideways movement. A gradient backdrop fades the underlying row
  // text out before the actions begin, so a long worker name never shows
  // through between or behind the hint labels. Double-line rows draw the
  // hint as a full-row overlay instead (see selectorRowNode), so showHint is
  // false there and only the dots fade/collapse here.
  const rowEnd = (w: WorkerInfo, hint: RowHint, rowKey: string, hintBg: string, collapseGap = false, showHint = true) => (
    <span
      style={{
        position: 'relative', flexShrink: 0, marginLeft: collapseGap ? -6 : 'auto', height: 18,
        display: 'inline-flex', alignItems: 'center', justifyContent: 'flex-end',
      }}
    >
      <span
        style={{
          display: 'inline-flex', alignItems: 'center',
          opacity: hint ? 0 : 1,
          transition: 'opacity 0.16s ease',
          pointerEvents: hint ? 'none' : 'auto',
        }}
      >
        {rowTrailing(w, rowKey)}
      </span>
      {showHint && (
        <span
          aria-hidden={!hint}
          style={{
            position: 'absolute', right: 0, top: 0, height: 18,
            display: 'inline-flex', alignItems: 'center', whiteSpace: 'nowrap',
            color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none',
            opacity: hint ? 1 : 0,
            transition: 'opacity 0.16s ease',
            // The hint is the row's own action (detail / split) or its own
            // actions (sides): let it take the pointer while shown so it can
            // accent on hover; hidden, it must not sit over the dots.
            pointerEvents: hint ? 'auto' : 'none',
          }}
        >
          {hint && (
            <span
              aria-hidden="true"
              style={{
                position: 'absolute', right: 0, top: -11, bottom: -11, left: -28,
                background: `linear-gradient(to right, transparent 0, ${hintBg} 28px, ${hintBg} 100%)`,
                pointerEvents: 'none', zIndex: 0,
              }}
            />
          )}
          <span style={{
            // The hint text is a step smaller than the row label (13px vs 16px).
            // Centring both line boxes left the smaller glyphs ~1px higher on
            // the shared row; nudging them down 1px puts both on the same
            // baseline, so the row's left name and right actions line up.
            position: 'relative', top: 1, zIndex: 1,
            display: 'inline-flex', alignItems: 'center', gap: 4,
          }}>
          {rowHintButtons(w, hint)}
          </span>
        </span>
      )}
    </span>
  )

  // A group header (workspace or tag). It renders as an ordinary selector row —
  // same padding and row height — so the grouped list keeps one rhythm, with
  // the group's display name as the title. Clicking it folds the group; drag it
  // onto another header to reorder the groups (persisted). Hovering paints the
  // usual row band and reveals an outlined chevron after the title, plus the
  // dots at the right, which open the group's own menu (a workspace also has
  // its detail dialog there).
  // Quick create asks the host to create a reason unit with a generated id,
  // bound to the workspace the "+" belongs to. The first user message in that
  // worker carries the label-update reminder (armed in App).
  const quickCreateUnit = async (workspaceId: string) => {
    if (quickCreating) return
    setQuickCreating(true)
    setCreateUnitMenu(null)
    try {
      const id = generateWorkerId(workers.map(w => w.id))
      await createWorker({
        type: 'reason',
        id,
        label: t('unit.quick.defaultLabel'),
        placement: 'in-process',
        params: { allow_label_update: true, workspaces: [workspaceId] },
      })
      await onRefreshWorkers?.()
      onQuickCreateWorker?.(id)
    } catch (error) {
      console.error('[sidebar] quick create failed', error)
    } finally {
      setQuickCreating(false)
    }
  }

  const workspaceGroupHeader = (g: { id: string; label: string; rows: WorkerInfo[]; detail: boolean; branch?: string; subBranches?: WorkspaceBranchRepo[]; mountDir?: string }) => {
    // The menu can outlive the pointer leaving the row: keep the row looking
    // active (band + dots / +) while either group menu is open.
    const plusMenuOpen = createUnitMenu?.workspace === g.id
    const hovered = !dragActive && (hoverId === 'ws:' + g.id || unitMenu?.workspace === g.id || plusMenuOpen)
    const collapsed = collapsedWorkspaceGroups.has(g.id) && !searchActive
    const showDetailHint = g.detail && hovered && modDown
    // Branch placement follows the worker row layout: single-line keeps only
    // the copy icon so the workspace name keeps priority; double-line gives the
    // git summary its own second line instead of competing with the title. A
    // workspace whose primary mount is not a repo but whose subdirectories are
    // shows a compact "multiple dirs" label there instead of a branch name, and
    // lists the child repos in its hover popover. Single-line still keeps that
    // multi-repo placeholder as one icon beside the title.
    const doubleLine = workerFilter.rowLayout !== 'single'
    const subBranches = g.subBranches ?? []
    const multiRepo = !g.branch && subBranches.length > 0
    const hasBranch = !!g.branch || multiRepo
    const secondLineBranch = doubleLine && hasBranch
    const branchLabel = g.branch ?? (multiRepo ? t('sidebar.workerSelector.workspaceBranch.multi') : '')
    const mountDir = g.mountDir
    const branchPayload = g.branch ?? subBranches.map((repo) => `${repo.dir}\t${repo.branch}`).join('\n')
    const branchAria = g.branch
      ? t('sidebar.workerSelector.workspaceBranch.copy', { branch: g.branch })
      : t('sidebar.workerSelector.workspaceBranch.copyList')
    const branchButton = (secondLine: boolean) => (
      <span
        role="button"
        className="workspace-branch-copy"
        aria-label={branchAria}
        data-workspace-branch={secondLine ? 'line' : (multiRepo ? 'multi' : 'icon')}
        onMouseEnter={(e) => showBranchTip(e, g.id, g.branch, g.subBranches)}
        onMouseLeave={() => setHeaderTip((cur) => (cur?.kind === 'branch' && cur.id === g.id ? null : cur))}
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation()
          copyWorkspaceBranch(g.id, branchPayload)
        }}
        style={{
          minWidth: 0,
          ...(secondLine
            ? { display: 'flex', alignItems: 'flex-start', gap: 4, maxWidth: '100%', flexShrink: 1 }
            : { padding: 2, margin: -2, display: 'inline-flex', alignItems: 'center', gap: 3, flexShrink: 0 }),
          color: withAlphaColor(colors.textDimmed, 0.65), fontSize: fontSizes.xs,
          lineHeight: '16px', cursor: 'pointer', whiteSpace: 'nowrap',
        }}
      >
        <svg width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" style={{ flexShrink: 0, display: 'block', marginTop: secondLine ? 2.5 : 0, transform: secondLine ? undefined : 'translateY(1px)' }}>
          {copiedBranchId === g.id ? (
            <path d="M3 8.5l3.2 3.2L13 4.8" />
          ) : (
            <>
              <circle cx="4" cy="3" r="1.5" />
              <circle cx="12" cy="3" r="1.5" />
              <circle cx="4" cy="13" r="1.5" />
              <path d="M4 4.5v7M12 4.5c0 3-8 2-8 5" />
            </>
          )}
        </svg>
        {secondLine && branchLabel && (
          <WorkspaceBranchLabel text={branchLabel} />
        )}
        {headerTip?.kind === 'branch' && headerTip.id === g.id && headerTipMounted && createPortal(
          <span
            aria-hidden
            style={{
              position: 'fixed',
              ...(headerTip.left != null ? { left: headerTip.left } : { right: headerTip.right }),
              ...(headerTip.top != null ? { top: headerTip.top } : { bottom: headerTip.bottom }),
              zIndex: 500,
              padding: headerTip.repos?.length ? '5px 9px' : '3px 8px',
              borderRadius: 4, pointerEvents: 'none',
              ...(headerTip.repos?.length
                ? { display: 'flex', flexDirection: 'column', gap: 3 }
                : { whiteSpace: 'nowrap' }),
              background: colors.overlayBg, border: '1px solid ' + colors.border,
              boxShadow: 'var(--niq-popup-shadow)',
              color: colors.textDim, fontSize: fontSizes.xs, fontWeight: 'normal',
              fontFamily: "system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif",
              opacity: headerTipVisible ? 1 : 0,
              transition: 'opacity 0.15s ease',
            }}
          >
            {headerTip.repos?.length ? headerTip.repos.map(repo => (
              <span key={repo.dir} style={{ display: 'flex', gap: 12, justifyContent: 'space-between', alignItems: 'baseline', whiteSpace: 'nowrap' }}>
                <span style={{ color: colors.textDimmed }}>{middleEllipsis(repo.dir, 240)}</span>
                <span style={{ flexShrink: 0, maxWidth: 140, overflow: 'hidden', textOverflow: 'ellipsis' }}>{repo.branch}</span>
              </span>
            )) : (copiedBranchId === g.id
              ? t('sidebar.workerSelector.workspaceBranch.copied')
              : t('sidebar.workerSelector.workspaceBranch.copy', { branch: g.branch ?? '' }))}
          </span>,
          document.body,
        )}
      </span>
    )
    return (
      <ContextMenuSurface
        key={'grp:' + g.id}
        groupId={g.id}
        hoverKey={'ws:' + g.id}
        // A right-click / long-press on the group header opens the same menu as
        // its dots: the workspace's own actions, not the rows below it.
        onOpenMenu={(pos) => setUnitMenu({ x: pos.x, y: pos.y, workspace: g.id })}
        draggable={canDragRows}
        onDragStart={(e) => {
          if (!canDragRows) return
          setDragGroupId(g.id)
          // Remember where inside the row the pointer grabbed, so the moved
          // group can be pinned under the cursor exactly.
          const r = e.currentTarget.parentElement?.getBoundingClientRect()
          dragGrabRef.current = { offsetY: r ? e.clientY - r.top : 0 }
          dragPointerYRef.current = e.clientY
          // Keep every group as-is: the whole wrapper (header + its rows)
          // travels with the pointer, and the reader's fold state is untouched.
          e.dataTransfer.effectAllowed = 'move'
          // Name the operation before the first dragover answers (see the pin
          // listener above): otherwise WebKit paints the copy badge first.
          e.dataTransfer.dropEffect = 'move'
          // No drag image: it hovered over the rows below the pointer and hid
          // exactly the content the reorder is trying to show. A transparent
          // 1x1 pixel is the only cross-browser way to suppress it.
          try { e.dataTransfer.setDragImage(BLANK_DRAG_IMAGE, 0, 0) } catch { /* noop */ }
          try { e.dataTransfer.setData('text/plain', g.id) } catch { /* noop */ }
        }}
        onDragEnd={endGroupDrag}
        onClick={() => { if (showDetailHint) { onOpenDetail?.(g.id); return } toggleWorkspaceGroup(g.id) }}
        onMouseEnter={() => setHoverId('ws:' + g.id)}
        onMouseLeave={() => setHoverId(null)}
        // While the branch pill is hovered, its own portalled hint is the
        // only tooltip: drop the native title so the browser's bubble cannot
        // overlap it.
        title={headerTip?.id === g.id ? undefined : (g.detail ? g.id : g.label)}
        style={{
          display: 'flex', flexDirection: 'column', alignItems: 'stretch',
          ...(secondLineBranch ? { gap: 4 } : null),
          padding: `${workerItemPadY}px ${contentPadX}px`,
          // Sticks to the top of the worker list while its group scrolls, then
          // is pushed out by the next group's header (the group wrapper bounds
          // it) — the same behaviour as a folded run's chip. Opaque: rows pass
          // underneath it.
          position: 'sticky', top: 0, zIndex: 1,
          // Sticky headers must stay opaque so rows scrolling underneath never
          // bleed through. While hovered, paint the same band colour directly on
          // the header instead of turning it transparent over the shared band.
          background: hovered ? colors.bgLight : colors.inputBg,
          transition: 'background-color 180ms cubic-bezier(0.2, 0, 0, 1)',
          // A caption, not a row label: smaller and dimmer than the items it
          // introduces, while the shared padding keeps the row height identical.
          color: colors.textDimmed,
          fontSize: fontSizes.sm, lineHeight: optLine,
          userSelect: 'none', minWidth: 0, cursor: 'pointer',
        }}
      >
        <span style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, flex: '0 1 auto' }}>
            <ClippedText className="workspace-group-title" text={g.label} style={{ fontWeight: 600 }} />
            {hasBranch && !secondLineBranch && branchButton(false)}
            {/* An outlined chevron, not a solid triangle: down while open, right
                while folded. A folded group keeps its arrow on screen — it is the
                only remaining sign that rows are hidden there — while an open one
                reveals it on hover, matching the dots at the far right. */}
            <span
              style={{
                width: 16, height: 16, flexShrink: 0,
                display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                opacity: hovered || collapsed || isMobile ? 1 : 0,
                transition: 'opacity 0.12s',
              }}
            >
              <span
                style={{
                  width: 6, height: 6,
                  borderRight: '1.5px solid ' + colors.textDimmed,
                  borderBottom: '1.5px solid ' + colors.textDimmed,
                  transform: collapsed ? 'rotate(-45deg)' : 'rotate(45deg)',
                  transition: 'transform 0.12s',
                }}
              />
            </span>
          </span>
          <span style={{ flex: 1, minWidth: 0 }} />
          {g.detail && (
            // A unit can be created straight from the workspace's row. The plus
            // follows the same reveal as the dots: the row is a caption, and the
            // controls stay out of the way until the pointer is on it. Its slot
            // is kept either way, so the title does not shift on hover.
            <span
              data-context-menu-trigger=""
              data-workspace-add=""
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation()
                const r = e.currentTarget.getBoundingClientRect()
                setUnitMenu(null)
                if (createUnitMenu?.workspace === g.id) {
                  setCreateUnitMenu(null)
                  return
                }
                setCreateUnitMenu({ x: r.left + r.width / 2, y: r.bottom + 2, workspace: g.id })
              }}
              title={t('sidebar.createMenu.unit')}
              aria-label={t('sidebar.createMenu.unit')}
              aria-expanded={plusMenuOpen}
              aria-hidden={(showDetailHint && !plusMenuOpen) || undefined}
              className={plusMenuOpen ? 'btn-hover is-active' : 'btn-hover'}
              style={{
                flexShrink: 0, cursor: 'pointer', userSelect: 'none', position: 'relative',
                display: 'inline-block', width: DOTS_BTN, height: DOTS_BTN, borderRadius: 4,
                // Stay visible and active while the dropdown is open even when
                // the pointer leaves the row for the popup (same as the header +).
                opacity: plusMenuOpen ? 1 : (showDetailHint ? 0 : (hovered || isMobile ? 1 : 0)),
                pointerEvents: plusMenuOpen ? 'auto' : (showDetailHint ? 'none' : (hovered || isMobile ? 'auto' : 'none')),
                transition: 'opacity 0.12s',
              }}
            >
              <div style={{ position: 'absolute', left: '50%', top: '50%', width: 10, height: 1.5, background: colors.textDim, transform: 'translate(-50%, -50%)' }} />
              <div style={{ position: 'absolute', left: '50%', top: '50%', width: 1.5, height: 10, background: colors.textDim, transform: 'translate(-50%, -50%)' }} />
            </span>
          )}
          {g.detail && (
            <span
              data-context-menu-trigger=""
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation()
                const r = e.currentTarget.getBoundingClientRect()
                setCreateUnitMenu(null)
                setUnitMenu(prev => prev ? null : { x: r.left + r.width / 2, y: r.bottom + 2, workspace: g.id })
              }}
              title={t('sidebar.rowMenu.open')}
              aria-hidden={showDetailHint || undefined}
              className={unitMenu?.workspace === g.id ? 'btn-hover is-active' : 'btn-hover'}
              style={{
                flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                gap: 1.5, width: DOTS_BTN, height: DOTS_BTN, borderRadius: 4, cursor: 'pointer',
                color: colors.textDimmed,
                // Revealed by hovering the row; it keeps its slot either way, so
                // the title does not shift when it appears. Phones have no hover,
                // so keep it visible there for direct tapping.
                opacity: showDetailHint ? 0 : (hovered || isMobile ? 1 : 0),
                pointerEvents: showDetailHint ? 'none' : (hovered || isMobile ? 'auto' : 'none'),
                transition: 'opacity 0.12s',
              }}
            >
              {dotsGlyph}
            </span>
          )}
        </span>
        {secondLineBranch && (
          <span data-workspace-branch-line="" style={{ display: 'flex', alignItems: 'flex-start', gap: 8, minWidth: 0 }}>
            <span style={{ display: 'flex', minWidth: 0, flex: '1 1 auto' }}>
              {branchButton(true)}
            </span>
            {mountDir && (
              <>
                <WorkspaceMountDir
                  dir={mountDir}
                  copied={copiedMountId === g.id}
                  color={copiedMountId === g.id ? colors.accent : withAlphaColor(colors.textDimmed, 0.65)}
                  onMouseEnter={(e) => showMountTip(e, g.id, mountDir)}
                  onMouseLeave={() => setHeaderTip((cur) => (cur?.kind === 'mount' && cur.id === g.id ? null : cur))}
                  onMouseDown={(e) => e.stopPropagation()}
                  onClick={(e) => {
                    e.stopPropagation()
                    copyWorkspaceMount(g.id, mountDir)
                  }}
                />
                {headerTip?.kind === 'mount' && headerTip.id === g.id && headerTipMounted && createPortal(
                  <span
                    data-workspace-mount-tip=""
                    aria-hidden
                    style={{
                      position: 'fixed',
                      ...(headerTip.left != null ? { left: headerTip.left } : { right: headerTip.right }),
                      ...(headerTip.top != null ? { top: headerTip.top } : { bottom: headerTip.bottom }),
                      zIndex: 500,
                      padding: '3px 8px', borderRadius: 4, pointerEvents: 'none',
                      maxWidth: 'min(480px, calc(100vw - 16px))',
                      whiteSpace: 'normal', overflowWrap: 'anywhere',
                      background: colors.overlayBg, border: '1px solid ' + colors.border,
                      boxShadow: 'var(--niq-popup-shadow)',
                      color: colors.textDim, fontSize: fontSizes.xs, fontWeight: 'normal',
                      fontFamily: "system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif",
                      opacity: headerTipVisible ? 1 : 0,
                      transition: 'opacity 0.15s ease',
                    }}
                  >
                    {copiedMountId === g.id
                      ? t('sidebar.workerSelector.workspaceBranch.copied')
                      : headerTip.dir}
                  </span>,
                  document.body,
                )}
              </>
            )}
          </span>
        )}
        {showDetailHint && (
          // Cmd/Ctrl action hint: absolutely positioned inside the fixed-height
          // header so showing it never changes the row height, matching the
          // selector rows' overlay hint.
          <span
            style={{
              position: 'absolute', right: contentPadX, top: 0, bottom: 0, zIndex: 2,
              display: 'inline-flex', alignItems: 'center', whiteSpace: 'nowrap',
              color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none',
            }}
          >
            <span
              aria-hidden="true"
              style={{
                position: 'absolute', right: 0, top: 0, bottom: 0, left: -28,
                background: `linear-gradient(to right, transparent 0, ${colors.bgLight} 28px, ${colors.bgLight} 100%)`,
                pointerEvents: 'none', zIndex: 0,
              }}
            />
            <span style={{ position: 'relative', top: 1, zIndex: 1, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
              {onOpenDetail && (
                <span
                  role="button"
                  className="text-action"
                  title={t('badge.menu.detail')}
                  onClick={(e) => { e.stopPropagation(); onOpenDetail(g.id) }}
                  style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
                >
                  {t('badge.menu.detail')}
                </span>
              )}
              {!splitShown && onOpenDetailInSplit && (
                <span
                  role="button"
                  className="text-action"
                  title={t('sidebar.openSplitHint')}
                  onClick={(e) => { e.stopPropagation(); onOpenDetailInSplit(g.id) }}
                  style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
                >
                  {t('sidebar.openSplitHint')}
                </span>
              )}
              {splitShown && onOpenDetailInPane && ([0, 1] as const).map((pi) => (
                <span
                  key={pi}
                  role="button"
                  className="text-action"
                  title={t(pi === 0 ? 'badge.menu.openLeft' : 'badge.menu.openRight')}
                  onClick={(e) => { e.stopPropagation(); onOpenDetailInPane(g.id, pi) }}
                  style={{ fontSize: fontSizes.sm, lineHeight: '18px', padding: '0 4px' }}
                >
                  {t(pi === 0 ? 'sidebar.pane.left' : 'sidebar.pane.right')}
                </span>
              ))}
            </span>
          </span>
        )}
      </ContextMenuSurface>
    )
  }

  // A faint inset line separates adjacent groups without competing with the
  // section dividers. It stays outside the group wrapper so group drag / FLIP
  // geometry is untouched.
  const groupSeparator = (key: string) => (
    <div
      key={key}
      data-group-separator=""
      aria-hidden
      style={{
        height: 1,
        flexShrink: 0,
        // Sit flush on the boundary between the two group blocks so the line
        // touches the selected row/header background edge instead of leaving
        // a few pixels of sidebar canvas around it.
        margin: 0,
        // Full-width line with a wider inset fade on each side: the solid
        // stretch recedes further toward the middle so the line melts into
        // the sidebar edges instead of starting at the text column.
        background: `linear-gradient(to right, transparent 0, ${withAlphaColor(colors.border, 0.55)} 40px, ${withAlphaColor(colors.border, 0.55)} calc(100% - 40px), transparent 100%)`,
        pointerEvents: 'none',
      }}
    />
  )

  // One fold header of the flat list: same row metrics as every other selector
  // row, with the workspace headers' chevron and hover band.
  const residentGroupHeader = (groupId: string, label: string, open: boolean) => {
    const hovered = !dragActive && hoverId === 'fold:' + groupId
    return (
      <div
        data-resident-header={groupId}
        data-hover-key={'fold:' + groupId}
        onClick={() => setCollapsedWorkspaceGroups((prev) => {
          const next = new Set(prev)
          if (next.has(groupId)) next.delete(groupId)
          else next.add(groupId)
          return next
        })}
        onMouseEnter={() => setHoverId('fold:' + groupId)}
        onMouseLeave={() => setHoverId(null)}
        style={{
          display: 'flex', alignItems: 'center', gap: 6,
          padding: `${workerItemPadY}px ${contentPadX}px`,
          position: 'sticky', top: 0, zIndex: 1,
          // Stay opaque while hovered (same band colour) so rows scrolling
          // under the sticky header cannot show through.
          background: hovered ? colors.bgLight : colors.inputBg,
          transition: 'background-color 180ms cubic-bezier(0.2, 0, 0, 1)',
          color: colors.textDimmed,
          fontSize: fontSizes.sm, lineHeight: optLine,
          userSelect: 'none', minWidth: 0, cursor: 'pointer',
        }}
      >
        <ClippedText text={label} />
        {/* The chevron sits right after the name, as on the workspace group
            headers, not at the row's far edge. */}
        <span
          style={{
            width: 16, height: 16, flexShrink: 0,
            display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
            opacity: hovered || !open || isMobile ? 1 : 0,
            transition: 'opacity 0.12s',
          }}
        >
          <span
            style={{
              width: 6, height: 6,
              borderRight: '1.5px solid ' + colors.textDimmed,
              borderBottom: '1.5px solid ' + colors.textDimmed,
              transform: open ? 'rotate(45deg)' : 'rotate(-45deg)',
              transition: 'transform 0.12s',
            }}
          />
        </span>
        <span style={{ flex: 1 }} />
      </div>
    )
  }

  // One step of a row drag: follow the pointer and swap the row with a
  // neighbour once the pointer passes that neighbour's midpoint. Called from
  // dragover and from the auto-scroll loop.
  //
  // The resident list's two folds are not a wall: a swap across their boundary
  // is allowed and simply records which fold the row now belongs to, so the
  // drag flows like one list (with the same make-room animation) instead of
  // stopping at a header. Other group boundaries (workspaces, tags) stay
  // uncrossable, as a move there would mean something else.
  const rowDragAt = (sc: HTMLElement, y: number) => {
    if (!dragPinId || !dragRowKey || !canDragRows) return
    workerPointerYRef.current = y
    followDraggedWorker(y)
    const rows = [...sc.querySelectorAll('[data-worker-row]')] as HTMLElement[]
    const row = rows.find((r) => r.getAttribute('data-row-key') === dragRowKey)
    if (!row) return
    const mid = (el: HTMLElement) => layoutTopOf(el) + el.offsetHeight / 2
    const groupOf = (el: HTMLElement) => el.closest('[data-group-wrapper]')?.getAttribute('data-group-wrapper') ?? ''
    const foldOf = (g: string) => (g === RESIDENT_GROUP_ID || g === TEMPORARY_GROUP_ID ? g : '')
    // Slots in visual order: the rows, and in the resident list the fold
    // headers too. A header is then just another neighbour to pass (its
    // midpoint is the boundary), not a separate special case.
    const slots = residentMode
      ? [...sc.querySelectorAll<HTMLElement>('[data-worker-row], [data-resident-header]')]
      : rows
    const slotIdx = slots.indexOf(row)
    if (slotIdx < 0) return
    const visible = rows.map((r) => r.getAttribute('data-worker-row')!).filter(Boolean)
    // Walk every neighbour the pointer has passed in this event, not just one:
    // the row lands where the pointer is and all the slots it displaced animate
    // with FLIP, so crossing a boundary is one smooth step rather than a
    // several-event crawl (dragover repeats slowly while the pointer is still).
    // After the move the pointer sits between two midpoints, so the next event
    // asks for nothing: no oscillation.
    let fold = foldOf(groupOf(row))
    let target: string | null = null
    let before = false
    const down = y > mid(row)
    const step = down ? 1 : -1
    for (let k = slotIdx; k + step >= 0 && k + step < slots.length; k += step) {
      const n = slots[k + step]
      if (down ? y <= mid(n) : y >= mid(n)) break
      if (n.hasAttribute('data-resident-header')) {
        // Headers are slots like rows: passing one flips the row's fold. The
        // top header is the start of the list, not a boundary, and a collapsed
        // fold is a wall (its rows are hidden, so there is nothing to drop
        // into). Only two folds exist today; the loop itself is what would
        // carry a third one.
        const hid = n.getAttribute('data-resident-header') ?? ''
        if (!residentMode || !fold || hid === RESIDENT_GROUP_ID) break
        if (collapsedWorkspaceGroups.has(hid) && !searchActive) break
        fold = fold === RESIDENT_GROUP_ID ? TEMPORARY_GROUP_ID : RESIDENT_GROUP_ID
        continue
      }
      const ng = groupOf(n)
      // Workspace/tag groups stay walls; the resident folds are one list.
      if (ng !== groupOf(row) && !(residentMode && fold && foldOf(ng))) break
      target = n.getAttribute('data-worker-row')
      before = !down
    }
    const sourceFold = foldOf(groupOf(row))
    if (fold !== sourceFold) {
      captureWorkerTops()
      setTemporary(dragPinId, fold === TEMPORARY_GROUP_ID)
      // The fold id is part of the occurrence key; follow the row into its
      // new fold so it stays the dragged row after the re-render.
      setDragRowKey(rowKeyOf(fold, dragPinId))
      if (target) moveWorkerOrder(dragPinId, target, before, visible)
      setPrefTick((x) => x + 1)
      return
    }
    if (!target) return
    captureWorkerTops()
    moveWorkerOrder(dragPinId, target, before, visible)
    setPrefTick((x) => x + 1)
  }
  rowDragAtRef.current = rowDragAt

  return (
    <>
      {isMobile && open && (
        <div
          onClick={onNavigate}
          style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)', zIndex: 29 }}
        />
      )}
      <div
        data-sidebar-root=""
        style={rootStyle}
        inert={!isMobile && collapsed ? true : undefined}
        aria-hidden={!isMobile && collapsed ? true : undefined}
      >
      {/* Desktop only: the right-edge strip resizes the sidebar (drag; the grip
          is invisible). Hiding the sidebar lives in the header toggle. */}
      {!isMobile && (
        <div
          onMouseDown={handleResizeStart}
          onDoubleClick={handleResizeReset}
          title={t('sidebar.resize.tooltip')}
          style={{ position: 'absolute', top: 0, bottom: 0, right: 0, width: 12, cursor: 'col-resize', zIndex: 5, userSelect: 'none' }}
        />
      )}
      {/* Fixed header (close + logo + project) — never scrolls.
          Bleeds to the sidebar's edges (negating the root padding) so its
          overflow clips the logo exactly at the right divider instead of
          letting it paint over the main content area. */}
      <div
        {...(isMacDesktopApp() ? { 'data-tauri-drag-region': '' } : {})}
        style={{
          flexShrink: 0, overflow: 'hidden', position: 'relative', margin: `0 -${edgePadX}px`,
          padding: macChrome ? `0 ${Math.max(0, contentPadX - 10)}px 0 ${contentPadX}px` : `0 ${contentPadX}px`,
          borderBottom: macChrome ? 'none' : '1px solid ' + colors.border,
          height: headerHeight,
          display: 'flex', alignItems: 'center',
          ...contextMenuElementStyle,
        }}
      >
      {macChrome ? (
        <div style={{ flex: 1, minWidth: 0, display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
          {showCompactLogo && (
            <span
              style={{
                display: 'inline-flex', alignItems: 'center', flexShrink: 0,
                marginLeft: 0, color: colors.sidebarAccent,
                fontSize: 20, lineHeight: 1,
                fontFamily: "'SomeType Mono', 'Fira Mono', 'PT Mono', monospace", fontWeight: 'bold',
                userSelect: 'none', WebkitUserSelect: 'none',
              }}
            >
              <LogoWordmark />
            </span>
          )}
        </div>
      ) : (<>
      {/* Logo band — the wordmark alone is a control: clicking it (or dragging
          it to the divider) plays its flip. The band's empty space is inert, so
          a stray click in the header no longer hides the sidebar. */}
      <div style={{ flex: 1, minWidth: 0 }}>
        <h2 ref={logoWrapRef} style={{ position: 'relative', margin: '0 0 0 -3px', lineHeight: 1, color: colors.sidebarAccent, fontSize: 36, fontFamily: "'SomeType Mono', 'Fira Mono', 'PT Mono', monospace", fontWeight: 'bold', transition: 'color 0.2s ease' }}>
          <span
            ref={logoRef}
            onClick={onLogoClick}
            title={t('sidebar.logo.tooltip')}
            onPointerDown={onLogoPointerDown}
            onPointerMove={onLogoPointerMove}
            onPointerUp={onLogoPointerUp}
            onPointerCancel={onLogoPointerUp}
            style={{
              cursor: dragging ? 'grabbing' : 'grab',
              display: 'inline-block',
              transform: `perspective(200px) translateX(${dragX}px) rotateY(${flipped ? 180 : 0}deg)`,
              // The transform spring has its own timing (and is off while
              // dragging; the flip is a WAAPI animation layered on top).
              transition: dragging ? 'none' : `transform ${moveDur} ${logoEasing}`,
              // Swallow touch gestures on the logo so the drag wins over page
              // scrolling on any touch device.
              touchAction: 'none',
              // Dragging must not select the logo text.
              userSelect: 'none',
              WebkitUserSelect: 'none',
            }}
          >
            <LogoWordmark />
          </span>
        </h2>
      </div>
      {/* Pin pattern logo — right-aligned in the logo band. It picks the
          version whose background matches the current page theme (light →
          pinw, dark → pin), so it blends into the backdrop. Clicking it is the
          one way the header hides the sidebar; it is absolutely positioned so it
          doesn't take layout space from the draggable text logo, and
          fades+shrinks as the logo is dragged toward it (invisible at the far
          right) so the two never overlap. */}
      <svg
        viewBox="0 0 3500 3500"
        role="button"
        aria-label={t('sidebar.logo.pattern.tooltip')}
        onClick={() => { if (!isMobile) onHideSidebar?.() }}
        onContextMenu={(e) => e.preventDefault()}
        style={{
          position: 'absolute', right: contentPadX, top: '50%',
          transform: `translateY(-50%) scale(${iconScale})`,
          opacity: iconOpacity,
          // Reveal is quick (not tied to the logo's return duration): the logo
          // is already hidden--then-revealed at the tail of the spring-back, so
          // the icon just needs a short fade/grow, not a full-duration match.
          transition: dragging ? 'none' : 'opacity 0.12s ease, transform 0.12s ease, fill 0.2s ease',
          width: 28, height: 28, display: 'block', cursor: 'pointer',
          userSelect: 'none', WebkitUserSelect: 'none', color: colors.sidebarAccent, fill: colors.sidebarAccent,
        }}
      >
        <title>{t('sidebar.logo.pattern.tooltip')}</title>
        {/* Same three-block pin mark as the decorative SVG, tinted by the
            active color scheme's accent. */}
        <rect x="1250" y="500" width="1000" height="1000" />
        <rect x="2000" y="2000" width="1000" height="1000" />
        <rect x="500" y="2000" width="1000" height="1000" />
      </svg>
      </>)}
      </div>

      {/* Options between the fixed header and footer. NOT scrollable: the
          sidebar is a fixed frame whose two regions divide the height (the worker
          selector grows into whatever the project nav leaves, and only its list
          scrolls internally). Overflow is hidden so a short window never adds a
          scrollbar to the whole sidebar. The negative horizontal margin lets the
          section dividers span edge-to-edge (into the sidebar's padding), while
          the padding keeps the text inset. */}
      <div style={{ flex: 1, minHeight: 0, overflow: 'hidden', margin: `0 -${edgePadX}px`, padding: `0 ${contentPadX}px`, display: 'flex', flexDirection: 'column', gap: optGap }}>

      {/* View selector — two groups: the agent views, then the project's own
          resources. Absent in control mode (no project is attached, so talk /
          events / workers are unavailable). */}
      {mode === 'project' && (<>
      {/* Project nav first unless the order was swapped (see swapDivider). */}
      {!swapped && projectNav}

      {/* Worker selector slot — present in every project view. The header stays
          the same everywhere; talk / events render the real worker list, while
          the other views swap just that list for a plain text link back to the
          conversation. Management panels still omit the whole slot. */}
      {selectorShown && (
        <div style={{
          // Fill the remaining sidebar height: the list is the flexible part,
          // so it grows into the space instead of stopping at a fixed row cap.
          flex: 1,
          minHeight: 0,
          display: 'flex',
          flexDirection: 'column',
        }}>
          {!swapped && swapDivider}
          {sectionHeader('workerSelector', selectorTitle, swapped ? (macChrome ? 6 : 16) : 0, (
            <span
              onClick={e => e.stopPropagation()}
              style={{ display: 'flex', alignItems: 'center', gap: 4, fontWeight: 400 }}
            >
              {/* Search: opens a one-line filter under the title, where the
                  list can grow with it. Not a popover control. */}
              <span
                onClick={(e) => {
                  e.stopPropagation()
                  setSearchOpen((v) => {
                    // Closing the box clears the filter: the box is the only
                    // place the query is visible, so leaving it applied would
                    // hide rows with nothing on screen explaining why.
                    if (v) setWorkerFilter((f) => ({ ...f, query: '' }))
                    return !v
                  })
                }}
                title={t('sidebar.workerSelector.search.open')}
                className={(searchOpen || workerFilter.query !== '') ? 'btn-hover is-active' : 'btn-hover'}
                style={{
                  flexShrink: 0, cursor: 'pointer', userSelect: 'none',
                  display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                  width: DOTS_BTN, height: DOTS_BTN, borderRadius: 4,
                  color: (searchOpen || workerFilter.query !== '') ? colors.sidebarAccent : colors.textDim,
                }}
              >
                {/* A drawn magnifier: a ring plus a handle, crisp at this size. */}
                <svg width="13" height="13" viewBox="0 0 14 14" aria-hidden="true" style={{ display: 'block' }}>
                  <circle cx="6" cy="6" r="4.2" fill="none" stroke="currentColor" strokeWidth="1.4" />
                  <path d="M9.3 9.3 12.4 12.4" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                </svg>
              </span>
              {/* A drawn plus, not a text glyph: the glyph's baseline never
                  centres in the line box. No idle frame either — same as the
                  view control; hover paints the shared band. */}
              <span
                data-context-menu-trigger=""
                onMouseDown={(e) => e.stopPropagation()}
                onClick={(e) => {
                  e.stopPropagation()
                  // Resident mode has one thing to create, so the plus acts
                  // directly; the menu only exists where there is a choice.
                  if ((workerFilter.groupBy ?? 'none') === 'none') {
                    setUnitMenu(null)
                    setCreateUnit({})
                    return
                  }
                  const r = e.currentTarget.getBoundingClientRect()
                  setUnitMenu(prev => prev ? null : { x: r.left + r.width / 2, y: r.bottom + 2 })
                }}
                title={t('sidebar.workerSelector.create')}
                className={unitMenu && !unitMenu.workspace ? 'btn-hover is-active' : 'btn-hover'}
                style={{
                  flexShrink: 0, cursor: 'pointer', userSelect: 'none', position: 'relative',
                  display: 'inline-block', width: DOTS_BTN, height: DOTS_BTN, borderRadius: 4,
                }}
              >
                <div style={{ position: 'absolute', left: '50%', top: '50%', width: 10, height: 1.5, background: colors.textDim, transform: 'translate(-50%, -50%)' }} />
                <div style={{ position: 'absolute', left: '50%', top: '50%', width: 1.5, height: 10, background: colors.textDim, transform: 'translate(-50%, -50%)' }} />
              </span>
              {/* Rightmost, and flush to the content edge so its right side
                  lines up with the pin mark at the right of the rows below. */}
              <span
                data-worker-view-trigger
                onClick={(e) => {
                  const rect = e.currentTarget.getBoundingClientRect()
                  setViewMenuAnchor(prev => prev ? null : rect)
                }}
                title={filterOn
                  ? t('sidebar.workerSelector.filter.active')
                  : t('sidebar.workerSelector.view.tooltip')}
                className="btn-hover"
                style={{
                  flexShrink: 0, cursor: 'pointer', userSelect: 'none',
                  display: 'inline-flex', alignItems: 'center', whiteSpace: 'nowrap',
                  color: colors.textDim,
                  borderRadius: 4, fontSize: fontSizes.sm, lineHeight: '20px',
                  // Symmetric padding paints a full hover band; the negative
                  // right margin lets that band spill past the content edge while
                  // keeping the idle label right-aligned with the row pins.
                  padding: '2px 8px',
                  margin: '-2px -8px -2px 0',
                }}
              >
                {t('sidebar.workerSelector.view')}
              </span>
            </span>
          ),
          // Opening the sidebar, the title's top inset doubles as the frame's
          // top padding. Mirror it below the title: the list starts flush, so
          // the default 8px reads as a lopsided header.
          swapped ? 16 : 8,
          { collapsed: allGroupsCollapsed, onToggle: toggleAllGroups, disabled: groupIds.length === 0, keepMargin: true, highlighted: keyboardFocused })}
          {/* Free-text filter: one full-width line under the title. Closing it
              (the magnifier again, or Escape) clears the query. */}
          {searchOpen && selectorIsPicker && (
            <div style={{ flexShrink: 0, margin: `0 -${contentPadX}px 8px` }}>
              <input
                ref={searchRef}
                data-search-input=""
                value={workerFilter.query}
                onChange={(e) => setWorkerFilter({ ...workerFilter, query: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    // Confirm the query and hand keys back to the selector so
                    // j/k picks through the filtered results (NERDTree's / search).
                    e.preventDefault()
                    e.stopPropagation()
                    searchRef.current?.blur()
                  }
                }}
                placeholder={t('workerPicker.search')}
                className="niq-input niq-search-input"
                style={searchFieldStyle(colors, { padding: `8px ${contentPadX}px` })}
              />
            </div>
          )}
          <div style={{ flex: 1, minHeight: 0, position: 'relative', display: 'flex', flexDirection: 'column' }}>
          {selectorIsPicker && (<>
          {/* Worker list, height-capped to ~10 rows; the rest scrolls so a long
              list doesn't sprawl down the sidebar. overflowY:auto makes the
              flex automatic min-height 0, so it must not shrink (flexShrink:0)
              or it collapses to a sliver in a tight column (mobile drawer) and
              no worker is visible. The negative horizontal margin bleeds the
              wrapper to the sidebar edges so the rows' hover bands (painted on
              the rows themselves, see workerRowStyle) run edge-to-edge like
              the view rows above instead of stopping at the scroll container's
              padding. */}
          <div
            ref={workerListRef}
            data-worker-list=""
            // overflowAnchor off: scroll anchoring would nudge the scroll offset
            // when a dragged row changes the list's height above the viewport,
            // which reads as the list jumping mid-drag (and skews the FLIP).
            style={{ flex: 1, minHeight: 0, position: 'relative', overflowY: 'auto', overflowX: 'hidden', overflowAnchor: 'none', margin: '0 -' + contentPadX + 'px' }}
            // Live reorder, one neighbour step per event, for both the group
            // headers and the worker rows. The dragged item swaps with its
            // next/previous neighbour only after the pointer is past that
            // neighbour's midpoint. After a swap the neighbour lands on the
            // other side of the pointer by the dragged height, so the same
            // midpoint cannot ask for the swap back: no oscillation.
            onDragOver={(e) => {
              if (!dragPinId) return
              e.preventDefault()
              e.dataTransfer.dropEffect = 'move'
              const sc = e.currentTarget as HTMLElement
              rowDragAtRef.current(sc, e.clientY)
              // Near either edge of the list, scroll it while the pointer stays
              // put, so a long list can be crossed in one drag.
              const r = sc.getBoundingClientRect()
              const edge = 36
              const dy = e.clientY < r.top + edge ? -14 : e.clientY > r.bottom - edge ? 14 : 0
              if (dy) startAutoScroll(sc, dy)
              else stopAutoScroll()
            }}
            onDrop={(e) => {
              if (dragPinId) {
                e.preventDefault()
                endWorkerDrag()
              }
            }}
          >
          {/* Sliding bands behind the rows: hover below, selected above so a
              hovered selected row still reads as selected. */}
          <SlidingRowHighlight listRef={workerListRef} kind="hover" color={colors.bgLight} rowKey={hoverRowKey} />
          <SlidingRowHighlight
            listRef={workerListRef}
            kind="selected"
            color={colors.bg}
            matchIds={workerSelectMode === 'single' ? selectorSelected : null}
          />
          {selectorGroups === null
            ? (
              <>
                {residentShown && (
                  <div key={'grp:' + RESIDENT_GROUP_ID} data-group-wrapper={RESIDENT_GROUP_ID} style={{ position: 'relative' }}>
                    {residentGroupHeader(RESIDENT_GROUP_ID, t('sidebar.workerSelector.resident'), residentOpen)}
                    {residentOpen && residentList.map((w) => selectorRowNode(w, false, true, RESIDENT_GROUP_ID))}
                  </div>
                )}
                {residentShown && groupSeparator('sep:resident-temporary')}
                {residentShown && (
                  <div key={'grp:' + TEMPORARY_GROUP_ID} data-group-wrapper={TEMPORARY_GROUP_ID} style={{ position: 'relative' }}>
                    {residentGroupHeader(TEMPORARY_GROUP_ID, t('sidebar.workerSelector.temporary'), temporaryOpen)}
                    {temporaryOpen && temporaryList.map((w, ri) => selectorRowNode(
                      w,
                      ri === temporaryList.length - 1,
                      true,
                      TEMPORARY_GROUP_ID,
                    ))}
                  </div>
                )}
              </>
            )
            : selectorGroups.map((g, gi) => (
              // Grouped rows. Reordering is handled once on the scroller above;
              // the wrapper only exists to key the group and host the FLIP
              // transform.
              <Fragment key={'grp:' + g.id}>
                {gi > 0 && groupSeparator('sep:' + g.id)}
                <div data-group-wrapper={g.id} style={{ position: 'relative' }}>
                  {workspaceGroupHeader(g)}
                  {(!collapsedWorkspaceGroups.has(g.id) || searchActive) && g.rows.map((w, ri) => selectorRowNode(
                    w,
                    gi === selectorGroups.length - 1 && ri === g.rows.length - 1,
                    true,
                    g.id,
                  ))}
                </div>
              </Fragment>
            ))}
          {/* Nothing to show: every worker is offline, nothing matches the
              search, or workspace grouping found no linked units. Say which
              instead of leaving a blank stretch under the header. */}
          {selectorRowCount === 0 && (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, padding: '2px ' + contentPadX + 'px' }}>
              {filterOn
                ? t('sidebar.workerSelector.noMatch')
                : selectorGroups !== null
                  ? t('sidebar.workerSelector.groupBy.empty')
                  : t('sidebar.workerSelector.noOnline')}
            </div>
          )}
          </div>
          {keyboardFocused && (
            <div
              data-sidebar-key-hint=""
              style={{
                // The divider below carries its own 8px margin + 8px half
                // height, so the text's bottom padding is 0 here and the top
                // inset matches that 16px gap: equal whitespace above/below.
                flexShrink: 0, padding: '16px 0 0', fontSize: fontSizes.xs,
                color: colors.textDimmed, lineHeight: 1.5,
                display: 'flex', flexDirection: 'column', gap: 2,
              }}
            >
              <div>{t('sidebar.keyboard.hint.left')}</div>
              <div>{t('sidebar.keyboard.hint.open')}</div>
              <div>{t('sidebar.keyboard.hint.menu')}</div>
            </div>
          )}
          </>)}
          {(!selectorIsPicker || leavingTalkLink) && (
            // No worker list here — just a plain text link, styled like the
            // footer's resource link: no hover background, only a tint to the
            // accent. Clicking it does exactly what clicking the talk view does.
            // The whole empty area is the target (and the hover surface), not
            // just the words: with nothing else to click there, a dead region
            // around the only control only makes it harder to hit.
            <div
              className={'back-to-talk-link' + (leavingTalkLink ? ' is-leaving' : '')}
              aria-hidden={selectorIsPicker || undefined}
              style={{
                ...(leavingTalkLink
                  ? { position: 'absolute', inset: 0, zIndex: 2, background: sidebarBg }
                  : { flex: '1 1 auto', minHeight: 0 }),
                display: 'flex', alignItems: 'center', justifyContent: 'center',
                '--link-idle': colors.textDimmed, '--link-hover': colors.sidebarAccent,
                fontSize: optSize, lineHeight: optLine,
              } as unknown as CSSProperties}
              onClick={selectorIsPicker ? undefined : leaveForTalk}
              title={t('sidebar.backToTalk')}
            >
              {t('sidebar.backToTalk')}
            </div>
          )}
          </div>

        </div>
      )}

      {/* Swapped order: the project nav sits below the worker selector, and the
          divider between them closes the worker block (flush, like it opens the
          nav otherwise). The band is pinned to the bottom of the options area
          at its natural height; its collapsed metrics match TALK_COMPOSER_PANEL_H
          in layoutMetrics.ts, so its divider aligns with the composer's minimum
          without reacting to the composer's dragged height. */}
      {swapped && (
        <div style={{ flexShrink: 0, marginTop: 'auto', display: 'flex', flexDirection: 'column' }}>
          {swapDivider}
          {projectNav}
        </div>
      )}
      </>)}

      {/* Resources — the control/root route's only section. Inside a project
          it is deliberately hidden: the footer's project block is the explicit
          jump to the root route's resource-management surface instead. */}
      {mode !== 'project' && (
        <>
          {sectionHeader('resources', t('sidebar.resources'), 16)}
          {sectionOpen('resources') && PANELS.map((p, i, all) => (
            <div
              key={p}
              onClick={() => { onSelectPanel(p); onNavigate() }}
              onMouseEnter={() => setHoverId(p)}
              onMouseLeave={() => setHoverId(null)}
              style={{ ...hoverStyle(p), ...(i === all.length - 1 ? { marginBottom: 0 } : { marginBottom: workerRowGapY }), cursor: 'pointer', color: navColor(activePanel === p), fontSize: optSize, lineHeight: optLine, display: 'flex', alignItems: 'center' }}
            >
              <span style={{ flex: 1 }}>{PANEL_LABELS[p]}{activePanel === p ? ' \u25C9' : ''}</span>
            </div>
          ))}
        </>
      )}

      </div>

      {/* Fixed footer: the bottom-left navigation link (resource management, or
          back to the project we came from) and one "⋯" menu holding the theme /
          language / notification controls. Its top border is the line that
          splits the sidebar's two regions (see footerStyle). */}
      <div style={footerStyle}>
        {mode === 'project' && project ? (
          // The link is only as wide as its text: the hover band of the
          // sidebar's other controls, with no colour change and no fill across
          // the empty part of the footer row. The "⋯" menu is a separate
          // sibling, so hovering it leaves this block idle.
          <div
            onClick={onOpenResources}
            title={t('sidebar.resourceManagement')}
            className="btn-hover"
            style={{ flex: '0 1 auto', minWidth: 0, maxWidth: '100%', height: 24, marginLeft: -8, padding: '2px 8px', boxSizing: 'border-box', display: 'flex', alignItems: 'center', color: colors.textMuted, fontSize: fontSizes.sm + 1, lineHeight: '20px', cursor: 'pointer', userSelect: 'none', overflow: 'hidden', whiteSpace: 'nowrap', textOverflow: 'ellipsis', borderRadius: 4 }}
          >
            <ClippedText text={t('sidebar.resourceManagement')} />
          </div>
        ) : mode !== 'project' && fromProject ? (
          <div
            onClick={onReturnToProject}
            title={t('sidebar.backToProject', { name: fromProject })}
            className="btn-hover"
            style={{ flex: '0 1 auto', minWidth: 0, maxWidth: '100%', height: 24, marginLeft: -8, padding: '2px 8px', boxSizing: 'border-box', display: 'flex', alignItems: 'center', color: colors.textMuted, fontSize: fontSizes.sm + 1, lineHeight: '20px', cursor: 'pointer', userSelect: 'none', overflow: 'hidden', whiteSpace: 'nowrap', textOverflow: 'ellipsis', borderRadius: 4 }}
          >
            <ClippedText text={t('sidebar.backToProject', { name: fromProject })} />
          </div>
        ) : null}

        {/* The three toggles (notification / theme / language) live in one
            upward-opening menu, keeping the footer to a single quiet control. */}
        <div ref={footerMenuRef} style={{ position: 'relative', marginLeft: 'auto', display: 'flex', alignItems: 'center' }}>
          <span
            onClick={(e) => { e.stopPropagation(); setFooterMenuOpen(v => !v) }}
            title={t('sidebar.more')}
            aria-label={t('sidebar.more')}
            aria-expanded={footerMenuOpen}
            className={footerMenuOpen ? 'btn-hover is-active' : 'btn-hover'}
            style={{
              width: DOTS_BTN, height: DOTS_BTN, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
              gap: 1.5, borderRadius: 4, cursor: 'pointer', userSelect: 'none',
              color: colors.textDimmed,
            }}
          >
            {dotsGlyph}
          </span>
          {footerMenuOpen && (
            <div
              ref={footerMenuPanelRef}
              onClick={(e) => e.stopPropagation()}
              style={{
                position: 'absolute', right: -footerMenuShift, bottom: '100%', marginBottom: 8, zIndex: 60,
                minWidth: 250, maxWidth: 360,
                background: colors.overlayBg,
                border: '1px solid ' + colors.border,
                borderRadius: POPUP_RADIUS,
                boxShadow: 'var(--niq-popup-shadow)',
                // No vertical padding: the first and last rows' hover bands
                // reach the panel's own edges. The 配色 submenu sits outside
                // this panel's right edge, so it must not be clipped.
                padding: 0,
                overflow: 'visible',
              }}
            >
              {/* Theme is a three-way choice, not a switch: 自动 follows the OS,
                  the other two pin a palette. Picking a mode closes the menu. */}
              <div style={{ ...footerMenuRow, cursor: 'default' }}>
                <span style={footerMenuLabel}>{t('theme.label')}</span>
                <ChoicePills
                  value={themeMode}
                  options={[
                    { value: 'auto', label: t('theme.state.auto'), title: t('theme.hint.auto') },
                    { value: 'dark', label: t('theme.state.dark') },
                    { value: 'light', label: t('theme.state.light') },
                  ]}
                  onChange={(v) => {
                    setThemeMode(v)
                    setPreviewScheme(null)
                    setSchemeQuery('')
                    setSchemeMenuOpen(false)
                    setFooterMenuOpen(false)
                  }}
                />
              </div>
              {/* Color scheme row: clicking a scheme confirms/previews it and
                  keeps the flyout open so its options can be adjusted below. */}
              <div style={{ position: 'relative' }}>
                <div
                  style={{ ...footerMenuRow, cursor: 'pointer' }}
                  aria-expanded={schemeMenuOpen}
                  onClick={(e) => {
                    e.stopPropagation()
                    setToneMenuOpen(false)
                    if (schemeMenuOpen) {
                      setPreviewScheme(null)
                      setSchemeQuery('')
                      setThemeOptionsOpen(false)
                    }
                    setSchemeMenuOpen(v => !v)
                  }}
                >
                  <span style={footerMenuLabel}>{t('theme.scheme.label')}</span>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, color: colors.text }}>
                    <ClippedText text={schemeLabel(activeScheme)} />
                    <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{'›'}</span>
                  </span>
                </div>
                {schemeMenuOpen && (
                  <div
                    className="theme-scheme-submenu"
                    style={{ position: 'absolute', left: '100%', bottom: 0, paddingLeft: 6, zIndex: 70 }}
                  >
                    <div style={{
                      width: 252, background: colors.overlayBg, border: '1px solid ' + colors.border,
                      borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
                      display: 'flex', flexDirection: 'column',
                      maxHeight: 'min(520px, calc(100vh - 140px))',
                      overflow: 'hidden',
                    }}>
                      {themeOptionsOpen ? (
                        <div
                          data-theme-options=""
                          style={{ overflowY: 'auto', flex: '1 1 auto', minHeight: 0, display: 'flex', flexDirection: 'column' }}
                        >
                          <div
                            className="btn-hover"
                            role="button"
                            aria-label={t('theme.options.back')}
                            onClick={(e) => { e.stopPropagation(); setThemeOptionsOpen(false) }}
                            style={{ ...schemeSubmenuRow, borderBottom: '1px solid ' + colors.border, padding: '8px 12px' }}
                          >
                            <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{'‹'}</span>
                            <span style={{ flex: 1 }}>{t('theme.options.title')}</span>
                          </div>
                          <div style={{ padding: '8px 12px 2px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                            {t('theme.options.texture')}
                          </div>
                          <div
                            className="btn-hover"
                            role="switch"
                            aria-checked={!!activeScheme.textureCss && textureEnabled}
                            aria-disabled={!activeScheme.textureCss || undefined}
                            aria-label={t('theme.texture.label')}
                            title={activeScheme.textureCss ? undefined : t('theme.texture.unavailable')}
                            onClick={(e) => {
                              e.stopPropagation()
                              if (!activeScheme.textureCss) return
                              setTextureEnabled(!textureEnabled)
                            }}
                            style={{
                              ...schemeSubmenuRow,
                              opacity: activeScheme.textureCss ? 1 : 0.45,
                              padding: '6px 12px',
                            }}
                          >
                            <span style={{ flex: 1 }}>{t('theme.texture.label')}</span>
                            <span
                              aria-hidden="true"
                              style={{
                                position: 'relative', width: 34, height: 20, borderRadius: 10, flexShrink: 0,
                                cursor: activeScheme.textureCss ? 'pointer' : 'default',
                                background: activeScheme.textureCss && textureEnabled ? colors.sidebarAccent : colors.border,
                                transition: 'background 0.15s ease',
                              }}
                            >
                              <span style={{
                                position: 'absolute', top: 3, left: activeScheme.textureCss && textureEnabled ? 17 : 3,
                                width: 14, height: 14, borderRadius: '50%',
                                background: activeScheme.textureCss && textureEnabled ? colors.onAccent : colors.bg,
                                transition: 'left 0.15s ease',
                              }} />
                            </span>
                          </div>
                          <ThemeVarsControls />
                        </div>
                      ) : (
                        <>
                          {/* Search across every scheme; the list scrolls inside
                              the popup so many presets stay reachable. */}
                          <div style={{ flexShrink: 0 }}>
                            <input
                              ref={schemeSearchRef}
                              autoFocus
                              data-search-input=""
                              value={schemeQuery}
                              onChange={(e) => { setPreviewScheme(null); setSchemeQuery(e.target.value) }}
                              onClick={(e) => e.stopPropagation()}
                              placeholder={t('theme.scheme.search')}
                              aria-label={t('theme.scheme.search')}
                              className="niq-input niq-search-input"
                              style={searchFieldStyle(colors, { padding: '8px 12px' })}
                            />
                          </div>
                          <div style={{ overflowY: 'auto', flex: '1 1 auto', minHeight: 0, padding: '4px 0' }}>
                            {schemeGroupsShown.length === 0 ? (
                              <div style={{ padding: '20px 12px', textAlign: 'center', color: colors.textDimmed, fontSize: fontSizes.sm }}>
                                {visibleSchemeCount === 0 ? t('theme.scheme.none') : t('theme.scheme.noMatch')}
                              </div>
                            ) : schemeGroupsShown.map(({ groupDark, groupLabel, items }, gi) => (
                              <div key={groupDark ? 'dark' : 'light'} style={gi ? { borderTop: '1px solid ' + colors.border, marginTop: 4, paddingTop: 4 } : undefined}>
                                <div style={{ padding: '4px 12px 2px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                                  {groupLabel}
                                </div>
                                {items.map((sc) => {
                                  const selected = selectedByGroup[groupDark ? 'dark' : 'light'] === sc.id
                                  return (
                                    <div
                                      key={sc.id}
                                      className="btn-hover"
                                      onMouseDown={(e) => e.preventDefault()}
                                      onClick={(e) => {
                                        e.stopPropagation()
                                        confirmScheme(sc.id)
                                        setPreviewScheme(null)
                                      }}
                                      style={{ ...schemeSubmenuRow }}
                                    >
                                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
                                        <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.accent, border: '1px solid ' + colors.border }} />
                                        <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.bg, border: '1px solid ' + colors.border }} />
                                        <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.inputBg, border: '1px solid ' + colors.border }} />
                                      </span>
                                      <ClippedText text={schemeLabel(sc)} style={{ flex: 1 }} />
                                      {selected && <span style={{ color: colors.sidebarAccent, flexShrink: 0 }}>{'✓'}</span>}
                                    </div>
                                  )
                                })}
                              </div>
                            ))}
                          </div>
                          <div
                            data-scheme-actions=""
                            style={{ borderTop: '1px solid ' + colors.border, flexShrink: 0, padding: '4px 0 2px' }}
                          >
                              <div
                                className="btn-hover"
                                style={{ ...schemeSubmenuRow }}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  setPreviewScheme(null)
                                  setSchemeQuery('')
                                  setSchemeMenuOpen(false)
                                  setFooterMenuOpen(false)
                                  setThemeDrawer({ kind: 'manage' })
                                }}
                              >
                                <span style={{ flex: 1 }}>{t('theme.scheme.manage')}</span>
                                {visibleSchemeCount < schemes.length && <span style={{ width: 6, height: 6, borderRadius: '50%', background: colors.sidebarAccent, flexShrink: 0 }} />}
                              </div>
                              <div
                                className="btn-hover"
                                style={{ ...schemeSubmenuRow }}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  setPreviewScheme(null)
                                  setSchemeQuery('')
                                  setSchemeMenuOpen(false)
                                  setFooterMenuOpen(false)
                                  setThemeDrawer({ kind: 'scheme' })
                                }}
                              >
                                <span>{t('theme.scheme.add')}</span>
                              </div>
                              {activeHasThemeOptions && (
                                <div
                                  className="btn-hover"
                                  data-theme-options-entry=""
                                  style={{ ...schemeSubmenuRow }}
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    setThemeOptionsOpen(true)
                                  }}
                                >
                                  <span style={{ flex: 1 }}>{t('theme.options.title')}</span>
                                  <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{'›'}</span>
                                </div>
                              )}
                              {/* Background management is a separate drawer;
                                  this row just opens it. */}
                              <div
                                className="btn-hover"
                                style={{ ...schemeSubmenuRow }}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  setSchemeQuery('')
                                  setSchemeMenuOpen(false)
                                  setFooterMenuOpen(false)
                                  setThemeDrawer({ kind: 'background' })
                                }}
                              >
                                <span style={{ flex: 1 }}>{t('theme.scheme.background')}</span>
                              </div>
                            </div>
                        </>
                      )}
                    </div>
                  </div>
                )}
              </div>
              {notifyPermission !== 'unsupported' && (
                <div
                  style={{ ...footerMenuRow, cursor: 'default' }}
                  title={notifyPermission === 'denied' ? t('sidebar.notify.denied') : undefined}
                >
                  <span style={footerMenuLabel}>{t('sidebar.notify.label')}</span>
                  {/* A blocked site cannot be turned back on from here: the
                      browser refuses to ask again. The switch still takes a
                      click, which re-reads the permission — so once the site is
                      allowed in the browser's own settings, one click here
                      turns notifications on. */}
                  <span style={{ display: 'inline-flex', ...(notifyPermission === 'denied' ? { opacity: 0.75 } : null) }}>
                    <ChoicePills
                      value={notifyOn ? 'on' : 'off'}
                      options={[
                        // A blocked site has no "off" to turn back on: the left
                        // segment names the real state instead.
                        { value: 'off', label: notifyPermission === 'denied' ? t('sidebar.notify.switch.blocked') : t('sidebar.notify.switch.off') },
                        { value: 'on', label: t('sidebar.notify.switch.on') },
                      ]}
                      onChange={(v) => {
                        // Blocked: the value cannot move, but the click still
                        // re-checks the permission (the hook re-reads it).
                        if (v === 'off') setToneMenuOpen(false)
                        if (notifyPermission === 'denied') { onToggleNotify?.(); return }
                        if ((v === 'on') !== notifyOn) onToggleNotify?.()
                      }}
                    />
                  </span>
                </div>
              )}
              {notifyPermission !== 'unsupported' && notifyOn && (
                <div
                  style={{ ...footerMenuRow, cursor: 'default' }}
                  title={t('sidebar.notify.sound.hint')}
                >
                  <span style={footerMenuLabel}>{t('sidebar.notify.sound.label')}</span>
                  <ChoicePills
                    value={notifySound ? 'on' : 'off'}
                    options={[
                      { value: 'off', label: t('sidebar.notify.switch.off') },
                      { value: 'on', label: t('sidebar.notify.switch.on') },
                    ]}
                    onChange={(v) => {
                      if (v === 'off') setToneMenuOpen(false)
                      onSetNotifySound?.(v === 'on')
                    }}
                  />
                </div>
              )}
              {notifyPermission !== 'unsupported' && notifyOn && notifySound && (
                <div style={{ position: 'relative' }}>
                  <div
                    style={{ ...footerMenuRow, cursor: 'pointer' }}
                    aria-expanded={toneMenuOpen}
                    title={t('sidebar.notify.tone.hint')}
                    onClick={(e) => {
                      e.stopPropagation()
                      setSchemeMenuOpen(false)
                      setPreviewScheme(null)
                      setSchemeQuery('')
                      setToneMenuOpen(v => !v)
                    }}
                  >
                    <span style={footerMenuLabel}>{t('sidebar.notify.tone.label')}</span>
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, color: colors.text }}>
                      <ClippedText text={t(`sidebar.notify.tone.${notifyTone}`)} />
                      <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{'›'}</span>
                    </span>
                  </div>
                  {toneMenuOpen && (
                    <div
                      className="notify-tone-submenu"
                      style={{ position: 'absolute', left: '100%', bottom: 0, paddingLeft: 6, zIndex: 70 }}
                      onClick={(e) => e.stopPropagation()}
                    >
                      <div style={{
                        width: 172, background: colors.overlayBg, border: '1px solid ' + colors.border,
                        borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
                        padding: '4px 0',
                        maxHeight: 'min(520px, calc(100vh - 140px))', overflowY: 'auto',
                      }}>
                        {NOTIFICATION_TONE_GROUPS.map((group, gi) => (
                          <div key={group.key} style={gi ? { borderTop: '1px solid ' + colors.border, marginTop: 4, paddingTop: 4 } : undefined}>
                            <div style={{ padding: '4px 12px 2px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                              {t(`sidebar.notify.tone.group.${group.key}`)}
                            </div>
                            {group.tones.map((id) => {
                              const selected = id === notifyTone
                              return (
                                <div
                                  key={id}
                                  className={selected ? 'btn-hover is-active' : 'btn-hover'}
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    onSetNotifyTone?.(id)
                                  }}
                                  style={{ ...schemeSubmenuRow }}
                                >
                                  <span style={{ flex: 1 }}>{t(`sidebar.notify.tone.${id}`)}</span>
                                  {selected && <span style={{ color: colors.sidebarAccent, flexShrink: 0 }}>{'✓'}</span>}
                                </div>
                              )
                            })}
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                </div>
              )}
              <div style={{ ...footerMenuRow, cursor: 'default' }}>
                <span style={footerMenuLabel}>{t('lang.label')}</span>
                <ChoicePills
                  value={lang}
                  options={[
                    { value: 'zh', label: t('lang.state.zh') },
                    { value: 'en', label: t('lang.state.en') },
                  ]}
                  onChange={(v) => setLang(v === 'en' ? 'en' : 'zh')}
                />
              </div>
            </div>
          )}
        </div>
      </div>
      </div>

      {/* Merged view popover: selection mode + the filter rules the inline list
          applies live. It also keeps the door to the full picker. */}
      {viewMenuAnchor && (
        <WorkerViewMenu
          anchor={viewMenuAnchor}
          filter={workerFilter}
          onFilterChange={setWorkerFilter}
          mode={workerSelectMode}
          onModeChange={onWorkerSelectModeChange}
          tags={selectorTags}
          savedViews={savedViews}
          selectedSavedViewId={selectedSavedViewId}
          onCreateSavedView={createSavedView}
          onEditSavedView={editSavedView}
          onApplyView={applySavedView}
          onDeleteView={deleteSavedView}
          onClose={() => setViewMenuAnchor(null)}
        />
      )}

      {/* The sidebar's unit menu: from the header's "+" it offers both create
          shapes, from a workspace group's dots it offers that workspace's
          detail plus a unit bound to it. */}
      {unitMenu && (
        <PopupMenu
          x={unitMenu.x}
          y={unitMenu.y}
          items={unitMenu.workspace ? [
            ...(onOpenDetail ? [{ label: t('badge.menu.detail'), onSelect: () => onOpenDetail(unitMenu.workspace!) }] : []),
            ...(!splitShown && onOpenDetailInSplit
              ? [{ label: t('badge.menu.openSplit'), onSelect: () => onOpenDetailInSplit(unitMenu.workspace!) }]
              : []),
            ...(splitShown && onOpenDetailInPane
              ? [
                  { label: t('badge.menu.openLeft'), onSelect: () => onOpenDetailInPane(unitMenu.workspace!, 0) },
                  { label: t('badge.menu.openRight'), onSelect: () => onOpenDetailInPane(unitMenu.workspace!, 1) },
                ]
              : []),
            ...(onOpenFilePreview
              ? [{ label: t('filePreview.menu.open'), onSelect: onOpenFilePreview }]
              : []),
            {
              label: t('sidebar.createMenu.unit'),
              // The dialog opens with this workspace group's worker ticked.
              onSelect: () => setCreateUnit({ workspace: unitMenu.workspace }),
            },
            {
              // Fold everything else away, keeping this group open: the list
              // becomes the one workspace's units instead of a long scroll.
              label: t('sidebar.groupMenu.collapseOthers'),
              onSelect: () => {
                const keep = unitMenu.workspace
                setCollapsedWorkspaceGroups(new Set(
                  (selectorGroups ?? []).filter((g) => g.id !== keep).map((g) => g.id),
                ))
              },
            },
          ] : [
            // Resident mode is the standing-worker view: workspaces are not part
            // of it, so the create menu offers only a unit there. Workspace
            // creation stays on the menu in the task/workspace views.
            ...((workerFilter.groupBy ?? 'none') !== 'none'
              ? [{
                  label: t('sidebar.createMenu.workspace'),
                  onSelect: () => setShowCreateWorkspace(true),
                }]
              : []),
            {
              label: t('sidebar.createMenu.unit'),
              onSelect: () => setCreateUnit({}),
            },
          ]}
          onClose={() => setUnitMenu(null)}
        />
      )}

      {/* Workspace "+" dropdown: choose between the full creation dialog and
          quick create (generated id, workspace bound, enter the conversation). */}
      {createUnitMenu && (
        <PopupMenu
          x={createUnitMenu.x}
          y={createUnitMenu.y}
          items={[
            {
              label: t('sidebar.createMenu.unit'),
              onSelect: () => setCreateUnit({ workspace: createUnitMenu.workspace }),
            },
            {
              label: t('sidebar.createMenu.quickUnit'),
              onSelect: () => { void quickCreateUnit(createUnitMenu.workspace) },
            },
          ]}
          onClose={() => setCreateUnitMenu(null)}
        />
      )}

      {/* Sidebar "+": the narrow creator for reason units, opened from a
          workspace group with that workspace pre-bound. */}
      <CreateUnitDialog
        open={createUnit !== null}
        initialWorkspaceId={createUnit?.workspace}
        onClose={() => setCreateUnit(null)}
        onCreated={() => {
          setCreateUnit(null)
          onRefreshWorkers?.()
        }}
        workers={workers}
        archived={archived}
      />

      {/* Workspace creator: its own compact form (id + the directories it
          owns), the peer of the unit creator above. */}
      <CreateWorkspaceDialog
        open={showCreateWorkspace}
        onClose={() => setShowCreateWorkspace(false)}
        workers={workers}
        onCreated={() => {
          setShowCreateWorkspace(false)
          onRefreshWorkers?.()
        }}
      />

      {rowMenu && (
        <WorkerRowMenu
          x={rowMenu.x}
          y={rowMenu.y}
          title={(() => { const w = workers.find(x => x.id === rowMenu.id); return w?.label || w?.id || rowMenu.id })()}
          anchor={rowMenu.viaDots ? 'center' : 'point'}
          asleep={rowMenuAsleep}
          mentionable={rowMenuMentionable}
          onMention={() => onMention?.(rowMenu.id)}
          onDetail={onOpenDetail ? () => onOpenDetail(rowMenu.id) : undefined}
          onOpenSplit={!splitShown && onOpenInSplit ? () => onOpenInSplit(rowMenu.id) : undefined}
          onOpenLeft={splitShown && onOpenInPane ? () => onOpenInPane(rowMenu.id, 0) : undefined}
          onOpenRight={splitShown && onOpenInPane ? () => onOpenInPane(rowMenu.id, 1) : undefined}
          onReadme={onOpenDetail ? () => onOpenDetail(rowMenu.id, 'readme') : undefined}
          onContext={onOpenDetail && rowMenuHasContext ? () => onOpenDetail(rowMenu.id, 'context') : undefined}
          onRename={() => startRename(rowMenu.id, rowMenu.rowKey)}
          {...(residentMode ? {
            temporary: !isResident(rowMenu.id),
            onToggleTemporary: () => setTemporary(rowMenu.id, isResident(rowMenu.id)),
          } : {})}
          {...(canDragRows ? { onMoveTop: () => moveWorkerToTop(rowMenu.id) } : {})}
          {...(rowMenuCanSleep ? { onToggleSleep: () => { void toggleSleep(rowMenu.id) } } : {})}
          onClose={() => setRowMenu(null)}
        />
      )}
      {themeDrawer?.kind === 'scheme' && (
        <ThemeSchemeDrawer initialDark={dark} onClose={() => { setPreviewScheme(null); setThemeDrawer(null) }} />
      )}
      {themeDrawer?.kind === 'background' && (
        <ThemeBackgroundDrawer onClose={() => setThemeDrawer(null)} />
      )}
      {themeDrawer?.kind === 'manage' && (
        <ThemeManagerDrawer
          onClose={() => setThemeDrawer(null)}
          onEdit={(schemeId) => setThemeDrawer({ kind: 'edit', schemeId })}
        />
      )}
      {themeDrawer?.kind === 'edit' && (() => {
        const editScheme = schemes.find((sc) => sc.id === themeDrawer.schemeId)
        if (!editScheme) return null
        return (
          <ThemeSchemeDrawer
            key={editScheme.id}
            scheme={editScheme}
            onClose={() => { setPreviewScheme(null); setThemeDrawer({ kind: 'manage' }) }}
          />
        )
      })()}
    </>
  )
}

// The niq wordmark: three glyphs individually mirrored so the bundled
// Sometype Mono subset (n/i/p) renders the brand's q. Shared by the sidebar
// logo and the footer wordmark that replaces the project name when the logo is
// switched.
function LogoWordmark() {
  return (
    <>
      <span style={{ display: 'inline-block', transform: 'scaleX(-1)' }}>n</span>
      <span style={{ display: 'inline-block', transform: 'scaleX(-1)' }}>i</span>
      <span style={{ display: 'inline-block', transform: 'scaleX(-1)' }}>p</span>
    </>
  )
}

// A small "i" affordance for the worker selector: hovering a row reveals it,
// and clicking opens that worker's readme directly (the same destination as the
// row menu's Readme entry).

// A collapsible section title. Collapsed sections get a trailing expand icon
// at the end of the row; open ones carry no icon, so the title reads exactly
// like the plain heading it was before. A collapsed header keeps its top
// margin (so the title does not jump when folded) and drops its bottom one:
// the 16px divider that closes every section supplies the other half, which
// leaves the lone title centred in its strip.
function SectionHeader({ label, collapsed, onToggle, onLongPress, disabled, keepMargin, highlighted, colors, size, marginTop, marginBottom = 8, right, sectionId }: { label: string; collapsed: boolean; onToggle: () => void; onLongPress?: () => void; disabled?: boolean; keepMargin?: boolean; highlighted?: boolean; colors: Palette; size: number; marginTop: number; marginBottom?: number; right?: React.ReactNode; sectionId?: string }) {
  const { t } = useI18n()
  const lpTimer = useRef<number | null>(null)
  const lpStart = useRef<{ x: number; y: number } | null>(null)
  const lpHit = useRef(false)
  const clearLp = () => {
    if (lpTimer.current != null) {
      window.clearTimeout(lpTimer.current)
      lpTimer.current = null
    }
    lpStart.current = null
  }
  useEffect(() => () => clearLp(), [])
  return (
    <strong
      role={disabled ? undefined : 'button'}
      data-section={sectionId}
      aria-expanded={disabled ? undefined : !collapsed}
      title={disabled ? undefined : collapsed ? t('sidebar.section.expand') : t('sidebar.section.collapse')}
      onClick={disabled ? undefined : () => {
        // A long-press on the project section header toggles both project
        // sections (the desktop hover button's action); suppress the tap that
        // ends the same gesture.
        if (lpHit.current) { lpHit.current = false; return }
        onToggle()
      }}
      onTouchStart={onLongPress ? (e) => {
        if (disabled || e.touches.length !== 1) return
        const t0 = e.touches[0]
        lpHit.current = false
        clearLp()
        lpStart.current = { x: t0.clientX, y: t0.clientY }
        lpTimer.current = window.setTimeout(() => {
          lpTimer.current = null
          lpHit.current = true
          onLongPress()
        }, 500)
      } : undefined}
      onTouchMove={onLongPress ? (e) => {
        const t0 = e.touches[0]
        const st = lpStart.current
        if (!t0 || !st) return
        if (Math.hypot(t0.clientX - st.x, t0.clientY - st.y) > 12) clearLp()
      } : undefined}
      onTouchEnd={onLongPress ? clearLp : undefined}
      onTouchCancel={onLongPress ? clearLp : undefined}
      className="section-header"
      style={{
        '--section-arrow': colors.textDim,
        '--section-arrow-hover': colors.sidebarAccent,
        display: 'flex', alignItems: 'center', gap: 8,
        marginTop,
        // A collapsed section has no body, so its bottom margin would read as
        // dead space. A header that folds something else (the worker title's
        // groups) keeps its margin: only the content inside folds.
        marginBottom: collapsed && !keepMargin ? 0 : marginBottom,
        color: highlighted ? colors.sidebarAccent : colors.textDim, fontSize: size, fontWeight: 400,
        // A fixed line box: CJK and Latin faces set their own default leading,
        // so an unpinned line height makes every section a few pixels taller in
        // one language than the other (and the sidebar's bottom line move).
        lineHeight: '20px',
        cursor: disabled ? 'default' : 'pointer', userSelect: 'none',
        WebkitTouchCallout: 'none',
      } as CSSProperties}
    >
      <ClippedText text={label} style={{ flex: 1 }} />
      {right}
      {collapsed && (
        <svg
          width="10" height="10" viewBox="0 0 10 10" aria-hidden="true"
          className="section-arrow"
          style={{ flexShrink: 0 }}
        >
          <path
            d="M3.4 2 6.6 5 3.4 8" fill="none"
            stroke="currentColor"
            strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round"
          />
        </svg>
      )}
    </strong>
  )
}

// WorkerRowHead renders a row's identity as two independent blocks: the name
// block (label or id) on the left and the meta block (id + activity wording)
// on the right. The hovered block takes priority and keeps its whole natural
// width; the other takes the remaining room and fades at its clipped edge with
// a gradient mask. With no hover the name block wins by default, except when
// there is an activity status pill (e.g. 工作中): then the meta block wins so
// the pill stays whole and the left-hand text gives way. Once the pointer is
// on the row, priority follows the pointer instead.
const WorkerRowHead = memo(function WorkerRowHead({ name, rowHovered = true, hideMeta = false, aux, status, statusTitle, statusNode, title, active, colors, fontSize, lineHeight, idFontSize }: {
  name: string
  // The row under the pointer. Leaving it returns the blocks to the default
  // priority (meta when a status pill is present, name otherwise); moving
  // between them keeps the pointer's choice.
  rowHovered?: boolean
  // Cmd/Ctrl-held detail mode shows only the leftmost remark/ID (the caller
  // adds the 查看详情 hint on the right): the meta block fades out in place.
  hideMeta?: boolean
  // The view menu's chosen auxiliary info for the trailing slot (id or a
  // relative last-active age).
  aux?: string
  status: string
  statusTitle: string
  // Optional interactive status node (e.g. the async-task hover label). When
  // absent the plain activity pill is rendered with status/statusTitle.
  statusNode?: ReactNode
  title: string
  active: boolean
  colors: Palette
  fontSize: number
  lineHeight: number | string
  idFontSize: number
}) {
  // null = the pointer has not chosen (or the row is not hovered): fall back
  // to the status-pill default below. While hovered, the pointer position
  // sets an explicit preference.
  const [preferMeta, setPreferMeta] = useState<boolean | null>(null)
  useEffect(() => { if (!rowHovered) setPreferMeta(null) }, [rowHovered])
  // Priority follows the POINTER, measured against the blocks' natural widths
  // and the row's box -- not against their current (animated) widths. Deciding
  // from the rendered layout fed back into itself: changing a width moved the
  // gap under the pointer, which switched the preference again, and the id
  // visibly jittered when the pointer entered the middle from above/below.
  // In the gap between the two blocks the current side is kept (hysteresis).
  const decideFromPointer = (clientX: number) => {
    const row = rowRef.current
    const ni = nameInnerRef.current
    const mi = metaInnerRef.current
    if (!row || !ni || !mi) return
    const rect = row.getBoundingClientRect()
    const x = clientX - rect.left
    const nameEnd = ni.offsetWidth
    const metaStart = rect.width - mi.offsetWidth
    if (x >= metaStart) setPreferMeta(true)
    else if (x <= nameEnd) setPreferMeta(false)
  }
  const [cut, setCut] = useState({ name: false, meta: false })
  // Full-text hover cards for a side that *stays* clipped: hovering a side
  // already gives it priority, so this only fires when even its natural width
  // cannot fit the row (e.g. a very long label or meta string).
  const [nameTip, setNameTip] = useState<DOMRect | null>(null)
  const [metaTip, setMetaTip] = useState<DOMRect | null>(null)
  useEffect(() => { if (!cut.name) setNameTip(null) }, [cut.name])
  useEffect(() => { if (!cut.meta) setMetaTip(null) }, [cut.meta])
  // Natural widths and the room the row has, measured from the DOM. The two
  // blocks' widths are then set explicitly, so switching priority is a width
  // transition instead of an instant flex jump.
  const [dims, setDims] = useState({ row: 0, name: 0, meta: 0 })
  const rowRef = useRef<HTMLSpanElement>(null)
  const nameBlockRef = useRef<HTMLSpanElement>(null)
  const nameInnerRef = useRef<HTMLSpanElement>(null)
  const metaBlockRef = useRef<HTMLSpanElement>(null)
  const metaInnerRef = useRef<HTMLSpanElement>(null)
  const hasMetaContent = !!aux || !!status
  const hasMeta = !hideMeta && hasMetaContent
  // An activity pill (工作中 / 限流重试中 / 压缩中) outranks the left text by
  // default; without one the name keeps its normal default priority.
  const metaWins = !hideMeta && (preferMeta ?? !!status)

  const measure = () => {
    const nb = nameBlockRef.current
    const ni = nameInnerRef.current
    const mb = metaBlockRef.current
    const mi = metaInnerRef.current
    const nameCut = !!nb && !!ni && ni.offsetWidth > nb.clientWidth + 1
    const metaCut = !!mb && !!mi && mi.offsetWidth > mb.clientWidth + 1
    setCut((prev) => (prev.name === nameCut && prev.meta === metaCut ? prev : { name: nameCut, meta: metaCut }))
    const row = rowRef.current?.clientWidth ?? 0
    const nameW = ni?.offsetWidth ?? 0
    const metaW = mi?.offsetWidth ?? 0
    setDims((prev) => (prev.row === row && prev.name === nameW && prev.meta === metaW ? prev : { row, name: nameW, meta: metaW }))
  }
  useLayoutEffect(() => {
    measure()
    const els = [rowRef.current, nameBlockRef.current, nameInnerRef.current, metaBlockRef.current, metaInnerRef.current].filter(Boolean) as HTMLElement[]
    if (typeof ResizeObserver === 'undefined' || els.length === 0) return
    const ro = new ResizeObserver(measure)
    els.forEach((el) => ro.observe(el))
    return () => ro.disconnect()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [name, aux, status, preferMeta])

  // Explicit widths: the preferred block keeps its natural width (capped at
  // the row), the other takes the remainder. Hover priority, the trailing
  // dots slot and text changes glide via a width transition; the one exception
  // is an activity pill appearing/changing (工作中 / 压缩中 / 限流重试中): those
  // switches land in one commit so the labels do not slide left and right,
  // while the pill itself still fades quietly via CSS.
  const GAP = 6
  const avail = Math.max(0, dims.row - (hasMeta ? GAP : 0))
  const prefW = dims.row > 0 ? Math.min(metaWins ? dims.meta : dims.name, avail) : undefined
  const otherW = prefW !== undefined ? Math.max(0, avail - prefW) : undefined
  const nameW = metaWins ? otherW : prefW
  const metaW = metaWins ? prefW : otherW
  // Suppress the width transition for the status-change commit and its
  // follow-up measure commit (new pill width arrives via setDims), then restore
  // it for ordinary hover/row-width transitions.
  const suppressWidthRef = useRef(false)
  const prevStatusRef = useRef(status)
  if (prevStatusRef.current !== status) {
    prevStatusRef.current = status
    suppressWidthRef.current = true
  }
  const widthTransition = suppressWidthRef.current ? 'none' : 'width 0.18s ease'
  useLayoutEffect(() => {
    if (!suppressWidthRef.current) return
    let inner = 0
    const outer = requestAnimationFrame(() => {
      inner = requestAnimationFrame(() => { suppressWidthRef.current = false })
    })
    return () => {
      cancelAnimationFrame(outer)
      cancelAnimationFrame(inner)
    }
  }, [status, dims])

  // The preferred block may take the full row minus the 6px gap to the other
  // block; the other block shrinks to whatever is left.
  const maxBlock: CSSProperties = {
    maxWidth: hasMeta ? 'calc(100% - 6px)' : '100%', minWidth: 0, overflow: 'hidden',
    whiteSpace: 'nowrap', display: 'inline-flex', alignItems: 'center',
  }
  const fadeRight: CSSProperties = {
    WebkitMaskImage: 'linear-gradient(to right, #000 calc(100% - 16px), transparent)',
    maskImage: 'linear-gradient(to right, #000 calc(100% - 16px), transparent)',
  }
  const fadeLeft: CSSProperties = {
    WebkitMaskImage: 'linear-gradient(to left, #000 calc(100% - 16px), transparent)',
    maskImage: 'linear-gradient(to left, #000 calc(100% - 16px), transparent)',
  }
  return (
    <span
      ref={rowRef}
      title={title}
      onMouseEnter={(e) => decideFromPointer(e.clientX)}
      onMouseMove={(e) => decideFromPointer(e.clientX)}
      style={{
        display: 'flex', alignItems: 'center', gap: GAP,
        color: active ? colors.sidebarAccent : colors.textMuted, fontSize, lineHeight,
        flex: '1 1 auto', minWidth: 0, transition: 'color 0.12s',
      }}
    >
      {/* Name block: default priority. Hovering it keeps the name in charge. */}
      <span
        ref={nameBlockRef}
        data-worker-block="name"
        onMouseEnter={(e) => { if (cut.name) setNameTip(e.currentTarget.getBoundingClientRect()) }}
        onMouseLeave={() => setNameTip(null)}
        style={{
          ...maxBlock,
          ...(nameW !== undefined ? { width: nameW } : null),
          flex: nameW !== undefined ? '0 0 auto' : (metaWins ? '1 1 0%' : '0 0 auto'),
          transition: widthTransition,
          ...(cut.name ? fadeRight : null),
        }}
      >
        <span ref={nameInnerRef} style={{ display: 'inline-block', whiteSpace: 'nowrap', flexShrink: 0 }}>{name}</span>
      </span>
      {hasMetaContent && (
        <span
          ref={metaBlockRef}
          data-worker-block="meta"
          aria-hidden={hideMeta || undefined}
          onMouseEnter={(e) => { if (cut.meta) setMetaTip(e.currentTarget.getBoundingClientRect()) }}
          onMouseLeave={() => setMetaTip(null)}
          style={{
            ...maxBlock,
            ...(metaW !== undefined ? { width: metaW } : null),
            flex: metaW !== undefined ? '0 0 auto' : (metaWins ? '0 0 auto' : '1 1 0%'),
            justifyContent: 'flex-end',
            opacity: hideMeta ? 0 : 1,
            transform: hideMeta ? 'translateX(6px)' : 'none',
            transition: 'opacity 0.16s ease, transform 0.18s ease, ' + widthTransition,
            pointerEvents: hideMeta ? 'none' : 'auto',
            ...(cut.meta ? fadeLeft : null),
          }}
        >
          {/* Height pinned to the row's line box (20px on desktop, 40px on
              mobile) so the meta block's overflow clip leaves room for the
              activity pill's 1px optical-centre nudge; without it the clip
              box was the pill's own 18px and trimmed its bottom edge. */}
          <span ref={metaInnerRef} style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexShrink: 0, whiteSpace: 'nowrap', height: lineHeight }}>
            {aux && (
              <span style={{ color: colors.textDimmed, fontSize: idFontSize, whiteSpace: 'nowrap', flexShrink: 0 }}>{aux}</span>
            )}
            {status && (statusNode ?? (
              <span
                className="worker-activity-label"
                data-worker-activity-label=""
                title={statusTitle}
                style={{
                  // Marker pill: the active theme colour is its background,
                  // with the theme's on-accent ink for contrast.
                  background: colors.sidebarAccent,
                  color: colors.onAccent,
                  padding: '0 6px',
                  borderRadius: 4,
                  fontWeight: 500,
                }}
              >
                {status}
              </span>
            ))}
          </span>
        </span>
      )}
      {nameTip && <HoverCard anchor={nameTip}>{name}</HoverCard>}
      {metaTip && [aux, status].filter(Boolean).join(' · ') && (
        <HoverCard anchor={metaTip}>{[aux, status].filter(Boolean).join(' · ')}</HoverCard>
      )}
    </span>
  )
})

// The sidebar does not depend on the conversation's live events: every prop
// App hands it is a state value or a stable callback, so memoizing it keeps
// streaming deltas (which re-render App's timeline state) from re-rendering
// the whole worker list on every chunk.
export default memo(Sidebar)
