// CascadePicker: a searchable, multi-level picker shared by the composer's
// '@' reference menu and future nested menus.
//
// The main panel lists one level of a path. Moving the highlight (hover or
// keyboard) opens the active row's next level — or its detail card for a leaf
// — in floating panels beside it. The previous levels stay visible while the
// cursor drills outward.
//
// Keyboard:
//   ↑/↓ · Ctrl+P/N   move in the focused level
//   Enter            commit the row (a branch opens in the main panel)
//   Tab / Shift+Tab  move the cursor into the next side menu / back out
//   Esc              back one level, then close
//   Backspace        on an empty query: back one level, then close/remove
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type React from 'react'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'
import PickerDropdown, { type PickerOption } from './PickerDropdown'
import MenuSearchInput from './MenuSearchInput'
import MenuListScroller from './MenuListScroller'
import { scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'
import { lastInputModality } from '../../services/inputModality'

export type CascadeOption = PickerOption

export interface CascadeSelectContext {
  path: string[]
  query: string
  source: 'click' | 'enter' | 'side'
}

export interface CascadePickerProps {
  // Viewport coordinates the main panel hangs from. `above` anchors its
  // bottom edge to `top` (the control above the composer row).
  anchor: { left: number; top: number; bottom: number; above: boolean }
  // Resolve one level of the tree.
  getItems: (path: string[], query: string) => CascadeOption[]
  // The next level an option opens, or null for a leaf.
  getChildPath?: (item: CascadeOption, basePath: string[]) => string[] | null
  // Optional title for a side list panel (defaults to the parent's label).
  getLevelTitle?: (path: string[], parent?: CascadeOption) => string
  // Optional selected checkmarks (multi-select style consumers).
  isSelected?: (item: CascadeOption) => boolean
  initialPath?: string[]
  initialQuery?: string
  onSelect: (item: CascadeOption, ctx: CascadeSelectContext) => void
  onClose: () => void
  // Click on blank space outside the picker. Defaults to onClose; callers can
  // use a plain close (without returning focus to the composer) so a touch on
  // the backdrop does not pop the keyboard back up.
  onDismiss?: () => void
  // Backspace on an empty root query. When omitted the picker closes.
  onBackspaceAtRoot?: () => void
  // Clickable header/breadcrumb; receives the current path and a setter that
  // resets query, highlight and side panels.
  renderHeader?: (args: { path: string[]; setPath: (path: string[]) => void }) => React.ReactNode
  // Custom leaf-detail card; the default renders label/sublabel/group/
  // description/hint from the option fields.
  renderDetail?: (item: CascadeOption, ctx: { path: string[] }) => React.ReactNode
  searchPlaceholder?: string
  // Whether a level offers search. `true`/`false` sets the default for every
  // level and the main (current) level respectively; a predicate decides per
  // path, e.g. `(path) => path.length > 0` to keep only the root category
  // list search-free. A disabled level hides its search box, ignores its
  // query, and keeps keyboard navigation on the level's panel itself.
  searchable?: boolean | ((path: string[]) => boolean)
  emptyMessage?: string
  width?: number
  mobileWidth?: number
}

interface SideHover {
  basePath: string[]
  opt: CascadeOption
  anchorTop: number
}

interface SidePanelList {
  kind: 'list'
  path: string[]
  entries: CascadeOption[]
  title: string
  anchorTop: number
}

interface SidePanelDetail {
  kind: 'detail'
  opt: CascadeOption
  anchorTop: number
  basePath: string[]
}

type SidePanel = SidePanelList | SidePanelDetail

const samePath = (a: string[], b: string[]) =>
  a.length === b.length && a.every((x, i) => x === b[i])

export default function CascadePicker({
  anchor,
  getItems,
  getChildPath,
  getLevelTitle,
  isSelected,
  initialPath,
  initialQuery,
  onSelect,
  onClose,
  onDismiss,
  onBackspaceAtRoot,
  renderHeader,
  renderDetail,
  searchPlaceholder,
  searchable = true,
  emptyMessage,
  width = 280,
  mobileWidth = 480,
}: CascadePickerProps) {
  const { colors } = useTheme()
  const isMobile = useIsMobile()
  const [path, setPathState] = useState<string[]>(initialPath ?? [])
  // One query per focused level: [0] main list, [1] first side list, ...
  const [levelQueries, setLevelQueries] = useState<string[]>([initialQuery ?? ''])
  const mainQuery = levelQueries[0] ?? ''
  const levelSearchable = (p: string[]) =>
    typeof searchable === 'function' ? searchable(p) : searchable
  const effectiveQuery = (p: string[], depth: number) =>
    levelSearchable(p) ? (levelQueries[depth] ?? '') : ''
  // -1 means no row is focused yet. A keyboard-opened picker (typing "@" or
  // activating its trigger with the keyboard) starts on the first row; a
  // pointer-opened one stays unhighlighted until hover or keyboard movement.
  const [activeIndex, setActiveIndex] = useState(() => lastInputModality() === 'keyboard' ? 0 : -1)
  // Hover/keyboard navigation opens the side panels; opening alone keeps them
  // closed even when a row later gets focus.
  const [sideEngaged, setSideEngaged] = useState(false)
  const [sideHover, setSideHover] = useState<SideHover[]>([])
  // 0 = main list; 1 = first side list; 2 = second side list, ...
  const [focusDepth, setFocusDepth] = useState(0)
  const wrapRef = useRef<HTMLDivElement>(null)
  const [box, setBox] = useState<{
    left: number; right: number; top: number; bottom: number
    rowTop: number; rowBottom: number
  } | null>(null)
  const [tick, setTick] = useState(0)
  // Safe-triangle state for crossing main-list rows on the way to the side.
  const intentRef = useRef<{
    origin: { x: number; y: number } | null
    pending: number
    timer: number
    lastX: number
    lastY: number
  }>({ origin: null, pending: -1, timer: 0, lastX: 0, lastY: 0 })

  const childOf = (opt: CascadeOption | undefined, basePath: string[]) =>
    opt && getChildPath ? getChildPath(opt, basePath) : null

  const mainSearchable = levelSearchable(path)
  const mainEffectiveQuery = mainSearchable ? mainQuery : ''
  const items = getItems(path, mainEffectiveQuery)
  const activeIndexClamped = items.length > 0 && activeIndex >= 0
    ? Math.min(activeIndex, items.length - 1)
    : -1
  const activeItem = activeIndexClamped >= 0 ? items[activeIndexClamped] : undefined
  const mainChild = activeItem ? childOf(activeItem, path) : null

  // Build the side panel chain: the active main row's next level (or detail),
  // then one more panel per hovered/selected row in the previous side list.
  const sidePanels: SidePanel[] = []
  if (!isMobile && activeItem && sideEngaged) {
    if (mainChild) {
      sidePanels.push({
        kind: 'list',
        path: mainChild,
        entries: getItems(mainChild, effectiveQuery(mainChild, 1)),
        title: getLevelTitle ? getLevelTitle(mainChild, activeItem) : activeItem.label,
        anchorTop: box?.rowTop ?? 0,
      })
    } else {
      sidePanels.push({
        kind: 'detail',
        opt: activeItem,
        anchorTop: box?.rowTop ?? 0,
        basePath: path,
      })
    }
    let sideDepth = 2
    for (const h of sideHover) {
      const last = sidePanels[sidePanels.length - 1]
      if (!last || last.kind !== 'list' || !samePath(h.basePath, last.path)) break
      const child = childOf(h.opt, last.path)
      if (child) {
        sidePanels.push({
          kind: 'list',
          path: child,
          entries: getItems(child, effectiveQuery(child, sideDepth)),
          title: getLevelTitle ? getLevelTitle(child, h.opt) : h.opt.label,
          anchorTop: h.anchorTop,
        })
        sideDepth++
      } else {
        sidePanels.push({ kind: 'detail', opt: h.opt, anchorTop: h.anchorTop, basePath: last.path })
        break
      }
    }
  }
  const sideLists = sidePanels.filter((p): p is SidePanelList => p.kind === 'list')

  const cancelMainPending = useCallback(() => {
    const st = intentRef.current
    window.clearTimeout(st.timer)
    st.timer = 0
    st.pending = -1
  }, [])

  // Measure the main panel and its active row after layout.
  useLayoutEffect(() => {
    const root = wrapRef.current
    const panel = root?.querySelector('.picker-dropdown') as HTMLElement | null
    if (!panel) return
    const row = activeIndexClamped >= 0
      ? panel.querySelector(`[data-picker-idx="${activeIndexClamped}"]`) as HTMLElement | null
      : null
    const pr = panel.getBoundingClientRect()
    const rr = row?.getBoundingClientRect()
    setBox({
      left: pr.left, right: pr.right, top: pr.top, bottom: pr.bottom,
      rowTop: rr ? rr.top : pr.top + 40,
      rowBottom: rr ? rr.bottom : pr.top + 68,
    })
  }, [path, mainQuery, activeIndexClamped, items.length, tick])

  useEffect(() => {
    const bump = () => setTick((v) => v + 1)
    window.addEventListener('resize', bump)
    return () => window.removeEventListener('resize', bump)
  }, [])

  // Keep the keyboard-highlighted side row inside its scrolled panel when
  // moving past its visible bottom/top edge (layout phase: scroll and
  // highlight commit in the same frame).
  useLayoutEffect(() => {
    if (focusDepth === 0) return
    const activeId = sideHover[focusDepth - 1]?.opt.id
    if (!activeId) return
    const scroller = wrapRef.current?.querySelector(`[data-side-scroll="${focusDepth - 1}"]`) as HTMLElement | null
    const row = wrapRef.current?.querySelector(
      `[data-side-list="${focusDepth - 1}"] [data-side-id="${CSS.escape(activeId)}"]`,
    ) as HTMLElement | null
    scrollMenuRow(scroller, row, 'nearest')
  }, [focusDepth, sideHover])

  // Move DOM focus to the search box of the focused level, so typing edits
  // that level's own query. A level with search disabled focuses its panel
  // instead, keeping the keyboard contract (arrows/Enter/Escape/Backspace).
  useEffect(() => {
    if (isMobile) return
    const root = wrapRef.current
    if (!root) return
    const target = (focusDepth === 0
      ? (root.querySelector('.picker-dropdown input') ?? root.querySelector('.picker-dropdown'))
      : (root.querySelector(`[data-side-search="${focusDepth}"]`) ?? root.querySelector(`[data-side-list="${focusDepth - 1}"]`))) as HTMLElement | null
    if (target && document.activeElement !== target) target.focus({ preventScroll: true })
  }, [focusDepth, isMobile, path, mainSearchable])

  // A different main row (or a path/main-query change) starts a fresh side
  // stack and clears the lower-level queries.
  useEffect(() => {
    setSideHover([])
    setFocusDepth(0)
    setLevelQueries((prev) => (prev.length > 1 ? [prev[0] ?? ''] : prev))
    cancelMainPending()
  }, [activeIndex, path, mainQuery, cancelMainPending])
  useEffect(() => () => window.clearTimeout(intentRef.current.timer), [])

  // Side panel placement: to the right of the main panel when the space fits,
  // otherwise mirrored to the left; each deeper panel goes one width outward.
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800
  const sideNeedW = getChildPath ? 564 : 260
  const sideOnRight = box
    ? (box.right + 4 + sideNeedW <= vw - 8 ? true
      : box.left - 4 - sideNeedW >= 8 ? false
        : (vw - box.right) >= box.left)
    : true
  const placedSide = (() => {
    if (!box) return []
    let prevLeft = box.left
    let prevRight = box.right
    return sidePanels.map((panel) => {
      const panelWidth = panel.kind === 'list' ? 280 : 260
      let left: number
      if (sideOnRight) {
        left = prevRight + 4
        if (left + panelWidth > vw - 8) left = Math.max(8, vw - 8 - panelWidth)
      } else {
        left = prevLeft - 4 - panelWidth
        if (left < 8) left = 8
      }
      prevLeft = left
      prevRight = left + panelWidth
      const estH = panel.kind === 'list'
        ? Math.max(84, Math.min(320, panel.entries.length * 31 + (panel.title ? 26 : 0) + 36 + 10))
        : 132
      const top = Math.max(8, Math.min(panel.anchorTop - 6, vh - estH - 8))
      const maxHeight = panel.kind === 'list'
        ? Math.max(80, Math.min(320, vh - top - 8))
        : undefined
      return { panel, left, top, width: panelWidth, height: estH, maxHeight }
    })
  })()

  const sideAim = () => {
    const el = wrapRef.current?.querySelector('[data-side-level="0"]') as HTMLElement | null
    if (el) {
      const r = el.getBoundingClientRect()
      return { x: sideOnRight ? r.left : r.right, top: r.top, bottom: r.bottom }
    }
    const first = placedSide[0]
    if (!first) return null
    return { x: sideOnRight ? first.left : first.left + first.width, top: first.top, bottom: first.top + first.height }
  }
  const headingToSide = (origin: { x: number; y: number }, pt: { x: number; y: number }) => {
    const aim = sideAim()
    if (!aim) return false
    const dir = sideOnRight ? 1 : -1
    if ((pt.x - origin.x) * dir <= 0) return false
    const cross = (a: { x: number; y: number }, b: { x: number; y: number }, c: { x: number; y: number }) =>
      (a.x - c.x) * (b.y - c.y) - (b.x - c.x) * (a.y - c.y)
    const e1 = { x: aim.x, y: aim.top }
    const e2 = { x: aim.x, y: aim.bottom }
    const d1 = cross(pt, origin, e1)
    const d2 = cross(pt, e1, e2)
    const d3 = cross(pt, e2, origin)
    const hasNeg = d1 < 0 || d2 < 0 || d3 < 0
    const hasPos = d1 > 0 || d2 > 0 || d3 > 0
    return !(hasNeg && hasPos)
  }
  const mainRowAt = (x: number, y: number): number => {
    const el = document.elementFromPoint(x, y) as Element | null
    const row = el?.closest?.('[data-picker-idx]') as HTMLElement | null
    if (!row || !wrapRef.current?.contains(row)) return -1
    const n = Number(row.dataset.pickerIdx)
    return Number.isFinite(n) ? n : -1
  }
  const acceptMain = (idx: number, pt?: { x: number; y: number }) => {
    const st = intentRef.current
    cancelMainPending()
    st.origin = pt ?? null
    setActiveIndex(idx)
  }
  const scheduleMainPending = () => {
    const st = intentRef.current
    window.clearTimeout(st.timer)
    st.timer = window.setTimeout(() => {
      const cur = intentRef.current
      const idx = cur.pending
      cur.pending = -1
      cur.timer = 0
      if (idx < 0) return
      const over = mainRowAt(cur.lastX, cur.lastY)
      if (over >= 0) acceptMain(over, { x: cur.lastX, y: cur.lastY })
    }, 220)
  }
  const activateMainRow = (i: number, e?: React.MouseEvent) => {
    if (e && !isMobile) setSideEngaged(true)
    if (i === activeIndexClamped) return
    const st = intentRef.current
    if (!e || isMobile || !box) {
      cancelMainPending()
      st.origin = null
      setActiveIndex(i)
      return
    }
    const pt = { x: e.clientX, y: e.clientY }
    st.lastX = pt.x
    st.lastY = pt.y
    const o = st.origin
    if (o && headingToSide(o, pt)) {
      st.pending = i
      scheduleMainPending()
      return
    }
    acceptMain(i, pt)
  }
  const handlePickerMouseMove = (e: React.MouseEvent) => {
    const st = intentRef.current
    st.lastX = e.clientX
    st.lastY = e.clientY
    if (st.pending < 0) return
    const target = e.target as Element | null
    if (target?.closest?.('[data-picker-side]')) {
      cancelMainPending()
      st.origin = null
      return
    }
    const o = st.origin
    if (o && headingToSide(o, { x: e.clientX, y: e.clientY })) {
      scheduleMainPending()
      return
    }
    const idx = mainRowAt(e.clientX, e.clientY)
    if (idx >= 0) acceptMain(idx, { x: e.clientX, y: e.clientY })
    else cancelMainPending()
  }
  const handleMainLeave = () => {
    cancelMainPending()
    intentRef.current.origin = null
  }
  const handleMainEnter = () => {
    setSideHover([])
    setFocusDepth(0)
  }

  const navigateTo = (next: string[], keepQuery = false) => {
    cancelMainPending()
    intentRef.current.origin = null
    setPathState(next)
    setLevelQueries((prev) => (keepQuery ? [prev[0] ?? ''] : ['']))
    setActiveIndex(-1)
    setSideHover([])
    setSideEngaged(false)
    setFocusDepth(0)
  }
  const goUp = () => {
    if (focusDepth > 0) {
      const nextDepth = focusDepth - 1
      setFocusDepth(nextDepth)
      setSideHover((prev) => prev.slice(0, nextDepth))
      return
    }
    if (path.length > 0) {
      navigateTo(path.slice(0, -1), true)
      return
    }
    onClose()
  }

  const commitMain = (item: CascadeOption, source: 'click' | 'enter') => {
    const child = childOf(item, path)
    if (child) {
      navigateTo(child)
      return
    }
    onSelect(item, { path, query: mainEffectiveQuery, source })
  }
  const commitSide = (item: CascadeOption, basePath: string[], source: 'click' | 'enter' | 'side') => {
    const child = childOf(item, basePath)
    if (child) {
      navigateTo(child)
      return
    }
    const sideDepth = basePath.length === 1 ? 1 : 2
    const query = levelSearchable(basePath) ? (levelQueries[sideDepth] ?? mainQuery) : ''
    onSelect(item, { path: basePath, query, source })
  }

  const measureSideRowTop = (panelIndex: number, rowIndex: number, panelAnchorTop: number, title: string) => {
    const panel = wrapRef.current?.querySelector(`[data-side-list="${panelIndex}"]`) as HTMLElement | null
    const row = panel?.querySelector(`[data-side-idx="${rowIndex}"]`) as HTMLElement | null
    if (row) return row.getBoundingClientRect().top
    const panelTop = Math.max(8, Math.min(panelAnchorTop - 6, vh - 100 - 8))
    return panelTop + (title ? 30 : 4) + rowIndex * 34
  }
  const setSideRow = (listIndex: number, basePath: string[], opt: CascadeOption, anchorTop: number) => {
    setSideHover((prev) => {
      const same = prev.length === listIndex + 1
        && prev[listIndex]?.opt.id === opt.id
        && samePath(prev[listIndex].basePath, basePath)
        && Math.abs(prev[listIndex].anchorTop - anchorTop) < 1
      if (same) return prev
      const next = prev.slice(0, listIndex)
      next.push({ basePath, opt, anchorTop })
      return next
    })
  }
  const hoverSideRow = (listIndex: number, basePath: string[], item: CascadeOption, el: HTMLElement) => {
    const rect = el.getBoundingClientRect()
    setSideEngaged(true)
    setFocusDepth(listIndex + 1)
    setSideRow(listIndex, basePath, item, rect.top)
  }

  const focusNext = (): boolean => {
    // Tab is an explicit drill-in: focus the first option of the next level
    // (unlike hovering/opening a list, which starts with no focused row).
    if (focusDepth === 0) {
      if (!mainChild || !activeItem) return false
      const entries = sideLists[0]?.entries ?? getItems(mainChild, effectiveQuery(mainChild, 1))
      if (entries.length === 0) return false
      const title = getLevelTitle ? getLevelTitle(mainChild, activeItem) : (activeItem.label ?? '')
      const top = measureSideRowTop(0, 0, box?.rowTop ?? 0, title)
      setSideEngaged(true)
      setSideRow(0, mainChild, entries[0], top)
      setFocusDepth(1)
      return true
    }
    const list = sideLists[focusDepth - 1]
    if (!list) return false
    const current = sideHover[focusDepth - 1]?.opt ?? list.entries[0]
    if (!current) return false
    const child = childOf(current, list.path)
    if (!child) return false
    const nextDepth = focusDepth + 1
    const entries = getItems(child, effectiveQuery(child, nextDepth))
    if (entries.length === 0) return false
    const panelAnchorTop = sideHover[focusDepth - 1]?.anchorTop ?? box?.rowTop ?? 0
    const title = getLevelTitle ? getLevelTitle(child, current) : current.label
    const top = measureSideRowTop(focusDepth, 0, panelAnchorTop, title)
    setSideHover((prev) => {
      const next = prev.slice(0, focusDepth)
      if (next.length < focusDepth) next.push({ basePath: list.path, opt: current, anchorTop: panelAnchorTop })
      next.push({ basePath: child, opt: entries[0], anchorTop: top })
      return next
    })
    setFocusDepth(nextDepth)
    setSideEngaged(true)
    return true
  }
  const focusPrev = () => {
    if (focusDepth <= 0) return
    const nextDepth = focusDepth - 1
    setFocusDepth(nextDepth)
    setSideHover((prev) => prev.slice(0, nextDepth))
  }

  // Typing edits the focused level's own query. Main search filters the main
  // list; a side panel's search filters that side list only.
  const setLevelQuery = (depth: number, value: string) => {
    if (depth === 0) {
      cancelMainPending()
      intentRef.current.origin = null
      setLevelQueries([value])
      setActiveIndex(value.trim() ? 0 : -1)
      setSideHover([])
      setSideEngaged(false)
      setFocusDepth(0)
      return
    }
    const listIndex = depth - 1
    const list = sideLists[listIndex]
    setLevelQueries((prev) => {
      const next = [...prev]
      next[depth] = value
      return next
    })
    if (!list) return
    const entries = getItems(list.path, value)
    setSideEngaged(true)
    setSideHover((prev) => {
      const cur = prev[listIndex]
      const kept = cur && entries.some((e) => e.id === cur.opt.id) ? cur : undefined
      const next = prev.slice(0, listIndex)
      if (!kept) return next
      next.push(kept)
      return next
    })
  }

  const focusedSideList = focusDepth > 0 ? sideLists[focusDepth - 1] : undefined
  const focusedSideId = focusDepth > 0 ? sideHover[focusDepth - 1]?.opt.id : undefined
  const focusedSideIdx = focusedSideList && focusedSideId
    ? focusedSideList.entries.findIndex((e) => e.id === focusedSideId)
    : -1
  // The main list's navigation is owned by PickerDropdown's shared hook; a
  // focused side list uses the same menuListKeyAction contract here so page
  // keys, line-scroll, and centre-locked movement match level-for-level.
  const handleSideNavKey = useMenuNavigation({
    count: focusedSideList?.entries.length ?? 0,
    current: focusedSideIdx,
    onCurrentChange: (i) => {
      const list = focusedSideList
      const opt = list?.entries[i]
      if (!list || !opt) return
      const scroller = wrapRef.current?.querySelector(`[data-side-scroll="${focusDepth - 1}"]`) as HTMLElement | null
      const row = scroller?.querySelector<HTMLElement>(`[data-side-idx="${i}"]`)
      const anchorTop = row?.getBoundingClientRect().top
        ?? Math.max(8, (sideHover[focusDepth - 1]?.anchorTop ?? box?.rowTop ?? 0) - 6) + 30
      setSideEngaged(true)
      setSideRow(focusDepth - 1, list.path, opt, anchorTop)
    },
    onMove: () => setSideEngaged(true),
    getScroller: () => wrapRef.current?.querySelector(`[data-side-scroll="${focusDepth - 1}"]`) as HTMLElement | null,
    getRow: (i) => wrapRef.current?.querySelector<HTMLElement>(`[data-side-list="${focusDepth - 1}"] [data-side-idx="${i}"]`),
  })

  const handleKey = (e: React.KeyboardEvent<HTMLElement>): boolean => {
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return false
    const key = e.key
    const lower = key.toLowerCase()
    if (focusDepth > 0 && handleSideNavKey(e)) return true

    if (key === 'Tab') {
      if (isMobile) {
        // No side panels on mobile: preserve the old Tab = commit behavior.
        const it = activeIndexClamped >= 0 ? items[activeIndexClamped] : undefined
        if (it) commitMain(it, 'enter')
        return true
      }
      if (e.shiftKey) focusPrev()
      else focusNext()
      return true
    }

    if (key === 'Enter') {
      if (focusDepth === 0) {
        const it = activeIndexClamped >= 0 ? items[activeIndexClamped] : undefined
        if (it) commitMain(it, 'enter')
        return true
      }
      const list = sideLists[focusDepth - 1]
      const it = sideHover[focusDepth - 1]?.opt
      if (it && list) commitSide(it, list.path, 'enter')
      return true
    }

    if (key === 'Escape') {
      goUp()
      return true
    }

    const focusedPath = focusDepth === 0
      ? path
      : (sideLists[focusDepth - 1]?.path ?? path)
    if (key === 'Backspace' && effectiveQuery(focusedPath, focusDepth) === '') {
      if (path.length > 0) {
        navigateTo(path.slice(0, -1), true)
        return true
      }
      if (onBackspaceAtRoot) onBackspaceAtRoot()
      else onClose()
      return true
    }
    return false
  }

  const header = renderHeader ? renderHeader({ path, setPath: (p) => navigateTo(p) }) : ''
  const selectedIds = isSelected ? items.filter(isSelected).map((i) => i.id) : undefined

  return (
    <div
      ref={wrapRef}
      onMouseMove={handlePickerMouseMove}
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed',
        // Above the split divider (zIndex 800) so the divider line never cuts
        // across the @-mention reference picker in a split view.
        zIndex: 900,
        left: Math.max(8, Math.min(anchor.left, (window.innerWidth || 320) - (isMobile ? 300 : 300))),
        ...(anchor.above
          ? { bottom: Math.max(8, window.innerHeight - anchor.top + 4) }
          : { top: anchor.bottom + 4 }),
      }}
    >
      <div onMouseEnter={handleMainEnter} onMouseLeave={handleMainLeave}>
        <PickerDropdown
          header={header}
          options={items}
          selectedIds={selectedIds}
          // The main row stays highlighted while a side level owns focus,
          // so the user can still see which branch the side panel belongs to.
          activeIndex={activeIndexClamped}
          onSelect={(id) => {
            const it = items.find((x) => x.id === id)
            if (it) commitMain(it, 'click')
          }}
          width={isMobile ? mobileWidth : width}
          onActivate={activateMainRow}
          onActiveIndexChange={(i) => { setSideEngaged(true); if (i !== activeIndexClamped) setActiveIndex(i) }}
          hideHint={!isMobile}
          searchable={mainSearchable}
          searchValue={mainEffectiveQuery}
          onSearchValueChange={(v) => setLevelQuery(0, v)}
          onSearchFocus={() => { if (focusDepth !== 0) setFocusDepth(0) }}
          onSearchKeyDown={(e) => { if (handleKey(e)) e.preventDefault() }}
          searchPlaceholder={searchPlaceholder}
          emptyMessage={emptyMessage}
          onDismiss={onDismiss ?? onClose}
          // The wrapper owns the main panel, the side levels and the mobile
          // backdrop; the mention trigger is excluded so its own toggle runs.
          outsideIgnore={(target) => !!wrapRef.current?.contains(target) || !!target.closest('[data-picker-trigger="mention"]')}
        />
      </div>
      {placedSide.map((pos, cardIdx) => {
        const panel = pos.panel
        if (panel.kind === 'detail') {
          return (
            <div
              key={'detail-' + panel.opt.id + cardIdx}
              data-picker-side
              data-side-level={cardIdx}
              style={{
                position: 'fixed', zIndex: 102 + cardIdx, left: pos.left, top: pos.top, width: pos.width,
                padding: '9px 11px',
                background: colors.overlayBg, border: '1px solid ' + colors.border,
                borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
                display: 'flex', flexDirection: 'column', gap: 3,
                fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.5,
                pointerEvents: 'none',
              }}
            >
              {renderDetail ? renderDetail(panel.opt, { path: panel.basePath }) : (
                <>
                  <span style={{ color: colors.text, fontSize: fontSizes.sm, fontWeight: 600 }}>{panel.opt.label}</span>
                  {panel.opt.sublabel && (
                    <span style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{panel.opt.sublabel}</span>
                  )}
                  {panel.opt.group && <span>{panel.opt.group}</span>}
                  {panel.opt.description && <span style={{ color: colors.textMuted }}>{panel.opt.description}</span>}
                  {panel.opt.hint && panel.opt.hint !== panel.opt.description && <span>{panel.opt.hint}</span>}
                </>
              )}
            </div>
          )
        }
        const listIndex = placedSide.slice(0, cardIdx).filter((p) => p.panel.kind === 'list').length
        const hoveredRow = sideHover[listIndex]
        const listSearchable = levelSearchable(panel.path)
        return (
          <div
            key={'list-' + panel.path.join('/')}
            data-picker-side
            data-side-level={cardIdx}
            data-side-list={listIndex}
            tabIndex={listSearchable ? undefined : -1}
            onKeyDown={listSearchable ? undefined : (e) => { if (handleKey(e)) e.preventDefault() }}
            style={{
              position: 'fixed', zIndex: 101 + cardIdx, left: pos.left, top: pos.top, width: pos.width,
              maxHeight: pos.maxHeight, display: 'flex', flexDirection: 'column',
              background: colors.overlayBg, border: '1px solid ' + colors.border,
              borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
              overflow: 'hidden',
              ...(listSearchable ? null : { outline: 'none' }),
            }}
          >
            {panel.title && (
              <div style={{
                flexShrink: 0, padding: '8px 12px 2px',
                fontSize: fontSizes.xs, color: colors.textDimmed,
                overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
              }}>
                {panel.title}
              </div>
            )}
            {listSearchable && (
              <MenuSearchInput
                data-side-search={listIndex + 1}
                value={levelQueries[listIndex + 1] ?? ''}
                onChange={(v) => setLevelQuery(listIndex + 1, v)}
                onFocus={() => { if (focusDepth !== listIndex + 1) setFocusDepth(listIndex + 1) }}
                onMouseDown={(e) => e.stopPropagation()}
                onKeyDown={(e) => { if (handleKey(e)) e.preventDefault() }}
                placeholder={searchPlaceholder ?? ''}
                style={{ flexShrink: 0, padding: '8px 12px' }}
              />
            )}
            <MenuListScroller
              data-side-scroll={listIndex}
              rowSelector='[data-side-idx]'
              refreshKey={`${panel.entries.length}|${effectiveQuery(panel.path, listIndex + 1)}|${panel.path.join('/')}`}
              style={{ padding: '4px 0' }}
            >
              {panel.entries.length === 0 && (
                <div style={{ padding: '8px 12px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                  {(levelQueries[listIndex + 1] ?? '').trim() ? (emptyMessage ?? '—') : '—'}
                </div>
              )}
              {panel.entries.map((it, rowIdx) => {
                const branch = childOf(it, panel.path)
                const selected = !!isSelected?.(it)
                const hovered = !!hoveredRow
                  && hoveredRow.opt.id === it.id
                  && samePath(hoveredRow.basePath, panel.path)
                return (
                  <div
                    key={it.id}
                    data-side-idx={rowIdx}
                    data-side-id={it.id}
                    className="dd-row"
                    onMouseDown={(e) => e.preventDefault()}
                    onMouseEnter={(e) => hoverSideRow(listIndex, panel.path, it, e.currentTarget)}
                    onClick={(e) => {
                      e.stopPropagation()
                      commitSide(it, panel.path, 'side')
                    }}
                    style={{
                      padding: '7px 12px', cursor: 'pointer', userSelect: 'none',
                      display: 'flex', alignItems: 'center', gap: 8,
                      fontSize: fontSizes.base,
                      color: selected ? colors.accent : colors.text,
                      background: hovered ? 'rgba(128,128,128,0.15)' : undefined,
                    }}
                  >
                    <span style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', alignItems: 'baseline', gap: 6 }}>
                      <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{it.label}</span>
                      {it.sublabel && (
                        <span style={{ flexShrink: 1, minWidth: 0, color: colors.textDimmed, fontSize: fontSizes.xs, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{it.sublabel}</span>
                      )}
                    </span>
                    <span style={{
                      flexShrink: 0, width: 16, textAlign: 'right', lineHeight: 1,
                      color: selected ? colors.accent : colors.textDim,
                    }}>
                      {selected ? '✓' : branch ? '\u203a' : ''}
                    </span>
                  </div>
                )
              })}
            </MenuListScroller>
          </div>
        )
      })}
    </div>
  )
}
