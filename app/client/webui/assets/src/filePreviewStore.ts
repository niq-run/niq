// Global file-preview tab memory.
//
// The preview view can appear in any split pane, and the set of open files is
// remembered globally in localStorage (not per project): reopening the preview
// restores the same tabs. Readers subscribe through useFilePreviewState().
import { useSyncExternalStore } from 'react'
import {
  filePreviewTitleFromPath, inferFilePreviewRenderType, normalizeFilePreviewUrl,
  parseFilePreviewSource, type FilePreviewRenderType,
} from './services/filePreview'

export interface FilePreviewTab {
  id: string
  /** Canonical file:// or workspace:// address. */
  url: string
  renderType: FilePreviewRenderType
}

export interface FilePreviewState {
  tabs: FilePreviewTab[]
  activeId: string | null
}

const STORAGE_KEY = 'niq-file-preview'
const RENDER_TYPES: FilePreviewRenderType[] = ['text', 'markdown', 'html', 'image']
let nextId = 0
const listeners = new Set<() => void>()

function isRenderType(v: unknown): v is FilePreviewRenderType {
  return typeof v === 'string' && (RENDER_TYPES as string[]).includes(v)
}

function normalizeState(raw: unknown): FilePreviewState {
  if (!raw || typeof raw !== 'object') return { tabs: [], activeId: null }
  const obj = raw as { tabs?: unknown; activeId?: unknown }
  const rawTabs = Array.isArray(obj.tabs) ? obj.tabs : []
  const tabs: FilePreviewTab[] = []
  const seen = new Set<string>()
  for (const item of rawTabs) {
    if (!item || typeof item !== 'object') continue
    const t = item as { id?: unknown; url?: unknown; renderType?: unknown }
    const rawUrl = typeof t.url === 'string' ? t.url.trim() : ''
    // Blank tabs are real tabs ("New tab"): the plus button creates one and
    // its address prompt fills it in place, so keep them across reloads.
    if (!rawUrl) {
      const id = typeof t.id === 'string' && t.id ? t.id : newFileTabId()
      if (tabs.some((tab) => tab.id === id)) continue
      tabs.push({ id, url: '', renderType: 'text' })
      continue
    }
    const url = normalizeFilePreviewUrl(rawUrl)
    if (!url || seen.has(url)) continue
    seen.add(url)
    const id = typeof t.id === 'string' && t.id ? t.id : newFileTabId()
    tabs.push({ id, url, renderType: isRenderType(t.renderType) ? t.renderType : inferFilePreviewRenderType(url) })
  }
  const active = typeof obj.activeId === 'string' && tabs.some((t) => t.id === obj.activeId)
    ? obj.activeId
    : (tabs[0]?.id ?? null)
  return { tabs, activeId: active }
}

function loadState(): FilePreviewState {
  try {
    const raw = globalThis.localStorage?.getItem(STORAGE_KEY)
    if (!raw) return { tabs: [], activeId: null }
    return normalizeState(JSON.parse(raw))
  } catch {
    return { tabs: [], activeId: null }
  }
}

function saveState(state: FilePreviewState): void {
  try {
    globalThis.localStorage?.setItem(STORAGE_KEY, JSON.stringify({ tabs: state.tabs, activeId: state.activeId }))
  } catch { /* storage unavailable: in-memory state still works */ }
}

let state: FilePreviewState = loadState()

function emit(next: FilePreviewState): void {
  state = next
  saveState(state)
  for (const listener of listeners) listener()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

if (typeof window !== 'undefined') {
  window.addEventListener('storage', (e) => {
    if (e.key !== STORAGE_KEY) return
    state = loadState()
    for (const listener of listeners) listener()
  })
}

function newFileTabId(): string {
  nextId += 1
  return 'fp-' + Date.now().toString(36) + '-' + nextId.toString(36)
}

export function getFilePreviewState(): FilePreviewState {
  return state
}

export function useFilePreviewState(): FilePreviewState {
  return useSyncExternalStore(subscribe, getFilePreviewState, getFilePreviewState)
}

export function filePreviewTabTitle(tab: FilePreviewTab): string {
  if (!tab.url) return ''
  try {
    const source = parseFilePreviewSource(tab.url)
    return filePreviewTitleFromPath(source.path)
  } catch {
    return tab.url
  }
}

/** Open a fresh blank tab (the plus button) and focus it. */
export function newFilePreviewTab(): FilePreviewTab {
  const tab: FilePreviewTab = { id: newFileTabId(), url: '', renderType: 'text' }
  emit({ tabs: [...state.tabs, tab], activeId: tab.id })
  return tab
}

/** Open (or focus) a file tab and persist the new tab set. */
export function openFilePreviewTab(rawUrl: string, renderType?: FilePreviewRenderType): FilePreviewTab | null {
  const url = normalizeFilePreviewUrl(rawUrl)
  if (!url) return null
  const existing = state.tabs.find((tab) => tab.url === url)
  if (existing) {
    const nextType = renderType && renderType !== existing.renderType ? renderType : existing.renderType
    emit({
      tabs: nextType === existing.renderType ? state.tabs : state.tabs.map((tab) => tab.id === existing.id ? { ...tab, renderType: nextType } : tab),
      activeId: existing.id,
    })
    return { ...existing, renderType: nextType }
  }
  // A blank tab is where a typed or clicked address lands: reuse it instead of
  // leaving an empty tab beside the freshly opened file.
  const activeBlank = state.tabs.find((tab) => tab.id === state.activeId && !tab.url)
  if (activeBlank) {
    const tab: FilePreviewTab = {
      ...activeBlank,
      url,
      renderType: renderType ?? inferFilePreviewRenderType(url),
    }
    emit({ tabs: state.tabs.map((item) => item.id === activeBlank.id ? tab : item), activeId: tab.id })
    return tab
  }
  const tab: FilePreviewTab = {
    id: newFileTabId(),
    url,
    renderType: renderType ?? inferFilePreviewRenderType(url),
  }
  emit({ tabs: [...state.tabs, tab], activeId: tab.id })
  return tab
}

export function setActiveFilePreviewTab(id: string): void {
  if (!state.tabs.some((tab) => tab.id === id) || state.activeId === id) return
  emit({ ...state, activeId: id })
}

export function setFilePreviewRenderType(id: string, renderType: FilePreviewRenderType): void {
  if (!isRenderType(renderType)) return
  const tab = state.tabs.find((item) => item.id === id)
  if (!tab || tab.renderType === renderType) return
  emit({
    ...state,
    tabs: state.tabs.map((item) => item.id === id ? { ...item, renderType } : item),
  })
}

export function closeFilePreviewTab(id: string): void {
  const index = state.tabs.findIndex((tab) => tab.id === id)
  if (index < 0) return
  const tabs = state.tabs.filter((tab) => tab.id !== id)
  let activeId = state.activeId
  if (activeId === id) activeId = (tabs[Math.min(index, tabs.length - 1)] ?? tabs[0])?.id ?? null
  emit({ tabs, activeId })
}

/** Move one tab before/after another, keeping the active tab focused and the
 *  new order persisted. */
export function reorderFilePreviewTab(sourceId: string, targetId: string, side: 'before' | 'after'): void {
  if (sourceId === targetId) return
  const source = state.tabs.find((tab) => tab.id === sourceId)
  const target = state.tabs.find((tab) => tab.id === targetId)
  if (!source || !target) return
  const tabs = state.tabs.filter((tab) => tab.id !== sourceId)
  const targetIndex = tabs.findIndex((tab) => tab.id === targetId)
  if (targetIndex < 0) return
  tabs.splice(side === 'before' ? targetIndex : targetIndex + 1, 0, source)
  if (tabs.every((tab, i) => tab.id === state.tabs[i]?.id)) return
  emit({ ...state, tabs })
}
