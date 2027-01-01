// File preview view: a peer pane view (alongside talk, worker detail and the
// empty chooser) with multi-file tabs. Tabs are global (see filePreviewStore)
// and each tab renders its content as plain text, Markdown, or HTML. Sources
// can be file:// (client machine) or workspace:// (workspace worker `read`).
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import ViewHeader from '../components/shell/ViewHeader'
import PaneViewTitle, { type PaneViewSwitch } from '../components/shell/PaneViewTitle'
import LoadingDots from '../components/ui/LoadingDots'
import ImageLightbox from '../components/media/ImageLightbox'
import FullscreenReader from '../components/ui/FullscreenReader'
import TextButton from '../components/ui/TextButton'
import { CONTROL_H, TextInput, controlButtonStyles } from '../components/ui/Form'
import FontSizePopover from '../components/theme/FontSizePopover'
import { FONT_SCALE_MAX, FONT_SCALE_MIN } from '../components/theme/FontSizeChoices'
import { useTheme, fontSizes, READING_FONT_SIZE } from '../theme'
import { useI18n } from '../i18n'
import { makeMdComponents, filePreviewUrlTransform } from '../components/talk/MarkdownComponents'
import { FilePreviewOpenContext } from '../components/talk/filePreviewContext'
import remarkFilePaths from '../components/talk/remarkFilePaths'
import MenuButton from '../components/talk/MenuButton'
import { fullscreenClickMode, useFullscreenPlacement, useOtherPaneFullscreenControl, useSplitShown, type FullscreenMode } from '../components/talk/fullscreen'
import { useFullscreenProfiles, type FullscreenProfileKind } from '../fullscreenProfiles'
import { useIsMobile } from '../hooks/useIsMobile'
import {
  closeFilePreviewTab, filePreviewTabTitle, newFilePreviewTab, openFilePreviewTab, reorderFilePreviewTab,
  setActiveFilePreviewTab, setFilePreviewRenderType, useFilePreviewState, type FilePreviewTab,
} from '../filePreviewStore'
import {
  normalizeFilePreviewUrl, readFilePreview, readFilePreviewImage, type FilePreviewRenderType,
} from '../services/filePreview'

interface FilePreviewViewProps {
  paneIndex: 0 | 1
  onClose: () => void
  /** Per-pane history buttons, placed after the header title. */
  nav?: ReactNode
  /** Whether this pane is the focused split pane (highlights the title). */
  focused?: boolean
  /** View-switch menu shown when the header title is clicked. */
  viewSwitch?: PaneViewSwitch
}

interface LoadedFile {
  status: 'loading' | 'ready' | 'error'
  url: string
  nonce: number
  renderType?: FilePreviewRenderType
  content?: string
  image?: { src: string; mime: string }
  error?: string
}

const RENDER_TYPES: FilePreviewRenderType[] = ['text', 'markdown', 'html', 'image']
const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
// Inline Markdown preview size (not fullscreen). Fullscreen width/size come
// from the shared narrow/wide fullscreen reader suites.
const MD_FONT_SCALE_KEY = 'niq-file-preview-md-preview-font-scale'

function loadMdFontScale(): number {
  try {
    const raw = globalThis.localStorage?.getItem(MD_FONT_SCALE_KEY)
    const n = raw ? Number(raw) : 1
    if (!Number.isFinite(n)) return 1
    return Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, n))
  } catch {
    return 1
  }
}

export default function FilePreviewView({ paneIndex, onClose, nav, focused = false, viewSwitch }: FilePreviewViewProps) {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const { tabs, activeId } = useFilePreviewState()
  const active = tabs.find((tab) => tab.id === activeId) ?? tabs[0]
  const [draft, setDraft] = useState('')
  const [addError, setAddError] = useState('')
  const [nonces, setNonces] = useState<Record<string, number>>({})
  const [loaded, setLoaded] = useState<Record<string, LoadedFile>>({})
  const splitShown = useSplitShown()
  const { profiles: fullscreenProfiles, updateProfile: updateFullscreenProfile } = useFullscreenProfiles()
  const [mdFontScale, setMdFontScale] = useState<number>(loadMdFontScale)
  const [fullscreen, setFullscreen] = useState<FullscreenMode | null>(null)
  const [imageFullscreen, setImageFullscreen] = useState(false)
  const fullscreenPlacement = useFullscreenPlacement(fullscreen ?? 'app')
  const fullscreenProfileKind: FullscreenProfileKind = splitShown && !!fullscreenPlacement
    && fullscreenPlacement.contained && !fullscreenPlacement.windowLevel
    ? 'narrow'
    : 'wide'
  const fullscreenProfile = fullscreenProfiles[fullscreenProfileKind]
  // The active tab id is stable across the single -> split remount, so an
  // other-pane fullscreen opened from a single pane finds the same tab again.
  const previewFullscreenKey = active && active.url && active.renderType === 'markdown' ? 'file:' + active.id : null
  const { canOtherPane, openOtherPaneFullscreen } = useOtherPaneFullscreenControl({
    key: previewFullscreenKey,
    full: fullscreen,
    setFull: setFullscreen,
  })
  const [dragTabId, setDragTabId] = useState<string | null>(null)
  const [dropTarget, setDropTarget] = useState<{ id: string; side: 'before' | 'after' } | null>(null)
  const [hoveredCloseTab, setHoveredCloseTab] = useState<string | null>(null)
  const tabScrollRef = useRef<HTMLDivElement>(null)
  const loadedRef = useRef(loaded)
  loadedRef.current = loaded

  const activeNonce = active?.url ? (nonces[active.id] ?? 0) : 0
  const activeLoaded = active?.url ? loaded[active.id] : undefined

  useEffect(() => {
    try {
      globalThis.localStorage?.setItem(MD_FONT_SCALE_KEY, String(mdFontScale))
    } catch { /* storage unavailable: in-memory scale still works */ }
  }, [mdFontScale])

  // Switching tabs/types closes an open image lightbox.
  useEffect(() => {
    setImageFullscreen(false)
  }, [active?.id, active?.renderType])

  // Leaving the Markdown view (or its file becoming unavailable) exits the
  // full-screen reader instead of stranding it over another tab.
  useEffect(() => {
    if (!fullscreen) return
    // Loading is allowed to finish (an other-pane request remounts this view
    // and re-reads the file); an unavailable/error/other-kind tab exits.
    if (!active || !active.url || active.renderType !== 'markdown' || activeLoaded?.status === 'error') {
      setFullscreen(null)
    }
  }, [fullscreen, active?.id, active?.url, active?.renderType, activeLoaded?.status])

  // Vertical wheels over an overflowing tab strip scroll it sideways. The
  // listener is non-passive so the wheel can be consumed by the strip.
  useEffect(() => {
    const el = tabScrollRef.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      if (e.deltaY === 0) return
      if (el.scrollWidth <= el.clientWidth) return
      const before = el.scrollLeft
      el.scrollLeft += e.deltaY
      if (el.scrollLeft !== before) e.preventDefault()
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [])

  // Keep the active tab visible after opening/switching tabs in a long strip.
  useEffect(() => {
    if (!activeId) return
    const el = tabScrollRef.current?.querySelector<HTMLElement>(`[data-file-preview-tab="${CSS.escape(activeId)}"]`)
    el?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [activeId, tabs.length])

  // Each tab gets a fresh address draft/error; switching away from a blank tab
  // must not carry its half-typed path into the next one.
  useEffect(() => {
    setDraft('')
    setAddError('')
  }, [active?.id])

  useEffect(() => {
    if (!active || !active.url) return
    const current = loadedRef.current[active.id]
    if (
      current && current.url === active.url && current.nonce === activeNonce
      && current.renderType === active.renderType && current.status !== 'loading'
    ) return
    let cancelled = false
    const base = { url: active.url, nonce: activeNonce, renderType: active.renderType }
    setLoaded((prev) => ({ ...prev, [active.id]: { status: 'loading', ...base } }))
    const fail = (error: unknown) => {
      if (cancelled) return
      setLoaded((prev) => ({
        ...prev,
        [active.id]: {
          status: 'error', ...base,
          error: (error as Error)?.message || String(error),
        },
      }))
    }
    if (active.renderType === 'image') {
      readFilePreviewImage(active.url)
        .then((image) => {
          if (cancelled) return
          setLoaded((prev) => ({ ...prev, [active.id]: { status: 'ready', ...base, image } }))
        })
        .catch(fail)
    } else {
      readFilePreview(active.url)
        .then((content) => {
          if (cancelled) return
          setLoaded((prev) => ({ ...prev, [active.id]: { status: 'ready', ...base, content } }))
        })
        .catch(fail)
    }
    return () => { cancelled = true }
  }, [active?.id, active?.url, activeNonce, active?.renderType])

  // Markdown links inside a preview open in the same global tab strip instead
  // of navigating away from the WebUI.
  const openFromPreview = useMemo(() => (raw: string) => {
    const url = normalizeFilePreviewUrl(raw)
    if (url) openFilePreviewTab(url)
  }, [])

  const submitAddress = () => {
    const url = normalizeFilePreviewUrl(draft)
    if (!url) {
      setAddError(t('filePreview.add.invalid'))
      return
    }
    const tab = openFilePreviewTab(url)
    if (!tab) {
      setAddError(t('filePreview.add.invalid'))
      return
    }
    setDraft('')
    setAddError('')
  }

  const reload = () => {
    if (!active || !active.url) return
    setLoaded((prev) => {
      const next = { ...prev }
      delete next[active.id]
      return next
    })
    setNonces((prev) => ({ ...prev, [active.id]: (prev[active.id] ?? 0) + 1 }))
  }

  const renderAddressPrompt = () => {
    const isBlankTab = !!active && !active.url
    return (
      <div
        key={active?.id ?? 'empty'}
        style={{
          position: 'absolute', inset: 0, display: 'flex', alignItems: 'center',
          justifyContent: 'center', padding: 24, overflow: 'auto',
        }}
      >
        <div style={{
          width: 'min(560px, 100%)', boxSizing: 'border-box', padding: '18px 20px',
          display: 'flex', flexDirection: 'column', gap: 10,
          background: colors.panelBg, border: '1px solid ' + colors.border, borderRadius: 8,
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true" style={{ flexShrink: 0, color: colors.accent }}>
              <path d="M4 1.5h5l3 3v10H4z" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
              <path d="M9 1.5v3h3" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
            </svg>
            <div style={{ fontSize: fontSizes.lg, fontWeight: 600, color: colors.text }}>
              {isBlankTab ? t('filePreview.tab.new') : t('filePreview.empty.title')}
            </div>
          </div>
          <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.5 }}>
            {t('filePreview.empty.hint')}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 2 }}>
            <TextInput
              autoFocus
              value={draft}
              onChange={(e) => { setDraft(e.target.value); setAddError('') }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') { e.preventDefault(); submitAddress() }
                else if (e.key === 'Escape') {
                  e.stopPropagation()
                  if (active && !active.url && tabs.length > 1) closeFilePreviewTab(active.id)
                  else { setDraft(''); setAddError('') }
                }
              }}
              placeholder={t('filePreview.add.placeholder')}
              spellCheck={false}
              className="file-preview-url-input"
              style={{
                flex: 1, minWidth: 0, width: 'auto',
                height: CONTROL_H, minHeight: CONTROL_H, padding: '0 10px',
                fontSize: fontSizes.sm,
              }}
            />
            <span
              role="button"
              className="btn-hover"
              onClick={submitAddress}
              style={{
                ...controlButtonStyles(colors).accent,
                height: CONTROL_H, padding: '0 16px', fontSize: fontSizes.sm, flexShrink: 0,
              }}
            >
              {t('filePreview.add.confirm')}
            </span>
          </div>
          {addError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{addError}</div>}
        </div>
      </div>
    )
  }

  const renderContent = (tab: FilePreviewTab, state: LoadedFile | undefined) => {
    if (!state || state.status === 'loading') {
      return (
        <div style={{
          position: 'absolute', inset: 0, display: 'flex', alignItems: 'center',
          justifyContent: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm,
        }}>
          <LoadingDots />
          <span>{t('filePreview.loading')}</span>
        </div>
      )
    }
    if (state.status === 'error') {
      return (
        <div style={{
          padding: '18px 20px', color: colors.toolFailed, fontSize: fontSizes.sm,
          display: 'flex', flexDirection: 'column', gap: 10, alignItems: 'flex-start', lineHeight: 1.6,
        }}>
          <span>{t('filePreview.error', { error: state.error || '' })}</span>
          <span
            role="button"
            className="btn-hover"
            onClick={reload}
            style={{ ...controlButtonStyles(colors).base, height: 28, padding: '0 12px', fontSize: fontSizes.xs }}
          >
            {t('filePreview.refresh')}
          </span>
        </div>
      )
    }
    if (tab.renderType === 'image') {
      if (!state.image) {
        return (
          <div style={{ padding: '18px 20px', color: colors.toolFailed, fontSize: fontSizes.sm }}>
            {t('filePreview.error', { error: 'image data unavailable' })}
          </div>
        )
      }
      return (
        <div style={{
          position: 'absolute', inset: 0, display: 'flex', alignItems: 'center',
          justifyContent: 'center', padding: 16, overflow: 'auto',
        }}>
          <img
            src={state.image.src}
            alt={filePreviewTabTitle(tab) || t('filePreview.title')}
            title={t('filePreview.fullscreen')}
            onClick={() => setImageFullscreen(true)}
            style={{
              maxWidth: '100%', maxHeight: '100%', width: 'auto', height: 'auto',
              objectFit: 'contain', display: 'block', borderRadius: 4, cursor: 'zoom-in',
            }}
          />
        </div>
      )
    }
    const content = state.content ?? ''
    if (tab.renderType === 'html') {
      return (
        <iframe
          key={tab.id + '-html'}
          title={filePreviewTabTitle(tab) || t('filePreview.title')}
          sandbox="allow-scripts"
          srcDoc={content}
          style={{ width: '100%', height: '100%', border: 0, display: 'block', background: '#fff' }}
        />
      )
    }
    if (tab.renderType === 'markdown') {
      return (
        <div className="md-content" style={{
          padding: '16px 20px 24px', color: colors.text,
          fontSize: Math.round(READING_FONT_SIZE * mdFontScale), lineHeight: 1.65,
        }}>
          <FilePreviewOpenContext.Provider value={openFromPreview}>
            <Markdown remarkPlugins={[remarkGfm, remarkFilePaths]} urlTransform={filePreviewUrlTransform} components={makeMdComponents(dark, colors)}>
              {content}
            </Markdown>
          </FilePreviewOpenContext.Provider>
        </div>
      )
    }
    return (
      <pre style={{
        margin: 0, padding: '14px 18px', whiteSpace: 'pre-wrap', wordBreak: 'break-word',
        fontFamily: MONO, fontSize: fontSizes.sm, lineHeight: 1.55, color: colors.text,
      }}>
        {content}
      </pre>
    )
  }

  const fullscreenContent = fullscreen && active && active.url && active.renderType === 'markdown'
    && activeLoaded?.status === 'ready'
    ? activeLoaded.content ?? ''
    : null

  return (
    <div
      data-file-preview=""
      data-pane-index={paneIndex}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
        overflow: 'hidden', background: colors.bg, color: colors.text,
      }}
    >
      <ViewHeader
        title={(
          <PaneViewTitle current="files" viewSwitch={viewSwitch} accent={focused}>
            {t('filePreview.title')}
          </PaneViewTitle>
        )}
        after={nav}
        hideSidebarReveal={paneIndex === 1}
        right={(
          <span
            role="button"
            aria-label={t('filePreview.close')}
            title={t('filePreview.close')}
            className="btn-hover"
            onClick={onClose}
            style={{
              cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
              justifyContent: 'center', height: 24, padding: '0 9px', borderRadius: 4, color: colors.textMuted,
            }}
          >
            <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
              <path d="M1.5 1.5l7 7M8.5 1.5l-7 7" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
            </svg>
          </span>
        )}
      />

      <div
        role="tablist"
        style={{
          display: 'flex', alignItems: 'stretch', gap: 2, flexShrink: 0,
          height: 36, boxSizing: 'border-box',
          padding: '0 8px 0 0', boxShadow: 'inset 0 -1px 0 ' + colors.border, background: colors.bg,
        }}
      >
        <div
          ref={tabScrollRef}
          className="tab-scroll"
          style={{
            display: 'flex', alignItems: 'stretch', gap: 2, minWidth: 0, height: '100%',
            flex: '0 1 auto', overflowX: 'auto', overflowY: 'hidden',
            scrollbarWidth: 'none', overscrollBehaviorX: 'contain',
          }}
        >
          {tabs.map((tab) => {
            const on = tab.id === active?.id
            const label = filePreviewTabTitle(tab) || t('filePreview.tab.new')
            const dragging = dragTabId === tab.id
            const drop = dropTarget?.id === tab.id ? dropTarget.side : null
            return (
              <div
                key={tab.id}
                role="tab"
                aria-selected={on}
                data-file-preview-tab={tab.id}
                title={tab.url || label}
                draggable
                onClick={() => setActiveFilePreviewTab(tab.id)}
                onDragStart={(e) => {
                  if ((e.target as Element | null)?.closest?.('[data-tab-close]')) {
                    e.preventDefault()
                    return
                  }
                  setDragTabId(tab.id)
                  e.dataTransfer.effectAllowed = 'move'
                  try { e.dataTransfer.setData('text/plain', tab.id) } catch { /* some webviews restrict dataTransfer */ }
                }}
                onDragEnd={() => { setDragTabId(null); setDropTarget(null) }}
                onDragOver={(e) => {
                  if (!dragTabId || dragTabId === tab.id) return
                  e.preventDefault()
                  e.dataTransfer.dropEffect = 'move'
                  const rect = e.currentTarget.getBoundingClientRect()
                  const side: 'before' | 'after' = e.clientX < rect.left + rect.width / 2 ? 'before' : 'after'
                  if (dropTarget?.id !== tab.id || dropTarget.side !== side) setDropTarget({ id: tab.id, side })
                }}
                onDragLeave={(e) => {
                  if (e.currentTarget.contains(e.relatedTarget as Node)) return
                  setDropTarget((prev) => (prev?.id === tab.id ? null : prev))
                }}
                onDrop={(e) => {
                  e.preventDefault()
                  if (dragTabId && dragTabId !== tab.id) {
                    reorderFilePreviewTab(dragTabId, tab.id, dropTarget?.id === tab.id ? dropTarget.side : 'before')
                  }
                  setDragTabId(null)
                  setDropTarget(null)
                }}
                className="btn-hover"
                style={{
                  display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, maxWidth: 220,
                  flexShrink: 0, height: '100%', boxSizing: 'border-box', padding: '0 10px',
                  cursor: dragging ? 'grabbing' : 'default', userSelect: 'none',
                  opacity: dragging ? 0.45 : 1,
                  color: on ? colors.text : colors.textDim,
                  borderBottom: '2px solid ' + (on ? colors.accent : 'transparent'),
                  boxShadow: drop === 'before'
                    ? `inset 2px 0 0 ${colors.accent}`
                    : drop === 'after'
                      ? `inset -2px 0 0 ${colors.accent}`
                      : undefined,
                  fontSize: fontSizes.sm, lineHeight: '18px',
                }}
              >
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0, pointerEvents: 'none' }}>
                  {label}
                </span>
                <span
                  role="button"
                  aria-label={t('filePreview.tab.close')}
                  title={t('filePreview.tab.close')}
                  data-tab-close=""
                  onMouseEnter={() => setHoveredCloseTab(tab.id)}
                  onMouseLeave={() => setHoveredCloseTab((prev) => (prev === tab.id ? null : prev))}
                  onClick={(e) => { e.stopPropagation(); closeFilePreviewTab(tab.id) }}
                  style={{
                    flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                    width: 16, height: 16, borderRadius: 3, cursor: 'pointer',
                    color: hoveredCloseTab === tab.id ? colors.text : colors.textDimmed,
                    background: hoveredCloseTab === tab.id
                      ? (dark ? 'rgba(255,255,255,0.12)' : 'rgba(0,0,0,0.08)')
                      : 'transparent',
                    transition: 'background 0.12s ease, color 0.12s ease',
                  }}
                >
                  <svg width="8" height="8" viewBox="0 0 8 8" fill="none" aria-hidden="true">
                    <path d="M1.5 1.5l5 5M6.5 1.5l-5 5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" />
                  </svg>
                </span>
              </div>
            )
          })}
        </div>
        <span
          role="button"
          aria-label={t('filePreview.tab.new')}
          title={t('filePreview.tab.new')}
          className="btn-hover"
          onClick={() => { setDraft(''); setAddError(''); newFilePreviewTab() }}
          style={{
            alignSelf: 'center', flexShrink: 0, display: 'inline-flex', alignItems: 'center',
            justifyContent: 'center', width: 24, height: 24, marginLeft: 2, borderRadius: 4,
            cursor: 'pointer', color: colors.textDim,
          }}
        >
          <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
            <path d="M5 1v8M1 5h8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
          </svg>
        </span>
      </div>

      {active && active.url && (
        <div style={{
          display: 'flex', alignItems: 'center', gap: 10, height: 32, boxSizing: 'border-box',
          padding: '0 10px', borderBottom: '1px solid ' + colors.border, background: colors.bg,
          color: colors.textDim, flexShrink: 0, minWidth: 0,
        }}>
          <span
            title={active.url}
            style={{
              flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis',
              whiteSpace: 'nowrap', fontFamily: MONO, fontSize: fontSizes.xs, color: colors.textDimmed,
            }}
          >
            {active.url}
          </span>
          {active.renderType === 'markdown' && activeLoaded?.status === 'ready' && (
            <span
              data-file-preview-fullscreen=""
              style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center' }}
            >
              {isMobile ? (
                <TextButton
                  size="xs"
                  tone="dim"
                  title={t('filePreview.fullscreen')}
                  onClick={(e) => { e.stopPropagation(); setFullscreen(fullscreenClickMode(e)) }}
                >
                  {t('filePreview.fullscreen')}
                </TextButton>
              ) : (
                <MenuButton
                  colors={colors}
                  variant="split"
                  textStyle
                  label={t('filePreview.fullscreen')}
                  title={t('filePreview.fullscreen')}
                  menuTitle={t('fullscreen.menu')}
                  items={[
                    { label: t('fullscreen.pane'), onSelect: () => setFullscreen('pane') },
                    ...(canOtherPane ? [{ label: t('fullscreen.otherPane'), onSelect: openOtherPaneFullscreen }] : []),
                  ]}
                  menuDataAttr="data-file-preview-fullscreen-menu"
                  onPrimary={(e) => setFullscreen(fullscreenClickMode(e))}
                />
              )}
            </span>
          )}
          {active.renderType === 'image' && activeLoaded?.status === 'ready' && activeLoaded.image && (
            <span style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center' }}>
              <TextButton
                size="xs"
                tone="dim"
                title={t('filePreview.fullscreen')}
                onClick={(e) => { e.stopPropagation(); setImageFullscreen(true) }}
              >
                {t('filePreview.fullscreen')}
              </TextButton>
            </span>
          )}
          {active.renderType === 'markdown' && (
            <FontSizePopover value={mdFontScale} onChange={setMdFontScale} />
          )}
          <select
            value={active.renderType}
            aria-label={t('filePreview.render')}
            title={t('filePreview.render')}
            className="file-preview-render-select"
            onChange={(e) => setFilePreviewRenderType(active.id, e.target.value as FilePreviewRenderType)}
            style={{
              height: 24, boxSizing: 'border-box', flexShrink: 0, fontSize: fontSizes.xs,
              padding: '0 4px', background: colors.panelBg, color: colors.text,
              border: '1px solid ' + colors.border, borderRadius: 4, outline: 'none',
              cursor: 'pointer', colorScheme: dark ? 'dark' : 'light',
            }}
          >
            {RENDER_TYPES.map((type) => (
              <option key={type} value={type}>{t(('filePreview.render.' + type) as Parameters<typeof t>[0])}</option>
            ))}
          </select>
          <span
            role="button"
            className="text-action"
            onClick={reload}
            style={{ flexShrink: 0, fontSize: fontSizes.xs }}
          >
            {t('filePreview.refresh')}
          </span>
        </div>
      )}

      <div style={{ flex: 1, minHeight: 0, overflow: 'auto', position: 'relative', background: colors.bg }}>
        {active && active.url ? renderContent(active, activeLoaded) : renderAddressPrompt()}
      </div>

      {imageFullscreen && active && active.renderType === 'image'
        && activeLoaded?.status === 'ready' && activeLoaded.image && (
        <ImageLightbox
          images={[{ src: activeLoaded.image.src, alt: filePreviewTabTitle(active) || t('filePreview.title') }]}
          index={0}
          onClose={() => setImageFullscreen(false)}
        />
      )}

      {fullscreenContent !== null && active && fullscreenPlacement && (
        <FullscreenReader
          placement={fullscreenPlacement}
          width={fullscreenProfile.width}
          scale={fullscreenProfile.fontScale}
          onScaleChange={(n) => updateFullscreenProfile(fullscreenProfileKind, { fontScale: n })}
          onWidthChange={(n) => updateFullscreenProfile(fullscreenProfileKind, { width: n })}
          fontSizeHint={t('filePreview.fontSize.hint')}
          exitTitle={t('filePreview.fullscreen.exit')}
          onClose={() => setFullscreen(null)}
          fullscreenMode={fullscreen ?? 'app'}
          pane={paneIndex}
          profileKind={fullscreenProfileKind}
        >
          {({ className, style }) => (
            <div data-file-preview-fullscreen-content="" className={className} style={style}>
              <FilePreviewOpenContext.Provider value={openFromPreview}>
                <Markdown remarkPlugins={[remarkGfm, remarkFilePaths]} urlTransform={filePreviewUrlTransform} components={makeMdComponents(dark, colors)}>
                  {fullscreenContent}
                </Markdown>
              </FilePreviewOpenContext.Provider>
            </div>
          )}
        </FullscreenReader>
      )}
    </div>
  )
}
