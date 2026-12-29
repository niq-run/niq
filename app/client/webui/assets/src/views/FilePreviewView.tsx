// File preview view: a peer pane view (alongside talk, worker detail and the
// empty chooser) with multi-file tabs. Tabs are global (see filePreviewStore)
// and each tab renders its content as plain text, Markdown, or HTML. Sources
// can be file:// (client machine) or workspace:// (workspace worker `read`).
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import ViewHeader from '../components/shell/ViewHeader'
import PaneViewTitle, { type PaneViewSwitch } from '../components/shell/PaneViewTitle'
import LoadingDots from '../components/ui/LoadingDots'
import { pushEscape } from '../components/ui/escapeStack'
import { CONTROL_H, TextInput, controlButtonStyles } from '../components/ui/Form'
import FontSizePopover from '../components/theme/FontSizePopover'
import FontSizeChoices, { FONT_SCALE_MAX, FONT_SCALE_MIN } from '../components/theme/FontSizeChoices'
import WidthChoices from '../components/theme/WidthChoices'
import { FULLSCREEN_WIDTH_DEFAULT, POPUP_RADIUS, useTheme, fontSizes, withAlphaColor } from '../theme'
import { isMacDesktopApp } from '../services/desktop'
import { useI18n } from '../i18n'
import { makeMdComponents, filePreviewUrlTransform } from '../components/talk/MarkdownComponents'
import { FilePreviewOpenContext } from '../components/talk/filePreviewContext'
import remarkFilePaths from '../components/talk/remarkFilePaths'
import {
  closeFilePreviewTab, filePreviewTabTitle, newFilePreviewTab, openFilePreviewTab,
  setActiveFilePreviewTab, setFilePreviewRenderType, useFilePreviewState, type FilePreviewTab,
} from '../filePreviewStore'
import {
  normalizeFilePreviewUrl, readFilePreview, type FilePreviewRenderType,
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
  content?: string
  error?: string
}

const RENDER_TYPES: FilePreviewRenderType[] = ['text', 'markdown', 'html']
const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
const MD_FONT_SCALE_KEY = 'niq-file-preview-md-font-scale'
const MD_FULLSCREEN_WIDTH_KEY = 'niq-file-preview-md-fullscreen-width'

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

function loadMdFullscreenWidth(): number {
  try {
    const raw = globalThis.localStorage?.getItem(MD_FULLSCREEN_WIDTH_KEY)
    const n = raw ? Number(raw) : FULLSCREEN_WIDTH_DEFAULT
    if (!Number.isFinite(n)) return FULLSCREEN_WIDTH_DEFAULT
    return Math.min(100, Math.max(30, n))
  } catch {
    return FULLSCREEN_WIDTH_DEFAULT
  }
}

export default function FilePreviewView({ paneIndex, onClose, nav, focused = false, viewSwitch }: FilePreviewViewProps) {
  const { dark, colors, background } = useTheme()
  const { t } = useI18n()
  const { tabs, activeId } = useFilePreviewState()
  const active = tabs.find((tab) => tab.id === activeId) ?? tabs[0]
  const [draft, setDraft] = useState('')
  const [addError, setAddError] = useState('')
  const [nonces, setNonces] = useState<Record<string, number>>({})
  const [loaded, setLoaded] = useState<Record<string, LoadedFile>>({})
  const [mdFontScale, setMdFontScale] = useState<number>(loadMdFontScale)
  const [fullscreen, setFullscreen] = useState(false)
  const [mdFullWidth, setMdFullWidth] = useState<number>(loadMdFullscreenWidth)
  const [fullSizeOpen, setFullSizeOpen] = useState(false)
  const fullSizeRef = useRef<HTMLDivElement>(null)
  const loadedRef = useRef(loaded)
  loadedRef.current = loaded

  const activeNonce = active?.url ? (nonces[active.id] ?? 0) : 0
  const activeLoaded = active?.url ? loaded[active.id] : undefined

  useEffect(() => {
    try {
      globalThis.localStorage?.setItem(MD_FONT_SCALE_KEY, String(mdFontScale))
    } catch { /* storage unavailable: in-memory scale still works */ }
  }, [mdFontScale])

  useEffect(() => {
    try {
      globalThis.localStorage?.setItem(MD_FULLSCREEN_WIDTH_KEY, String(mdFullWidth))
    } catch { /* storage unavailable: in-memory width still works */ }
  }, [mdFullWidth])

  useEffect(() => {
    if (!fullscreen) return
    return pushEscape(() => setFullscreen(false))
  }, [fullscreen])

  // Leaving the Markdown view (or its file becoming unavailable) exits the
  // full-screen reader instead of stranding it over another tab.
  useEffect(() => {
    if (!fullscreen) return
    if (!active || !active.url || active.renderType !== 'markdown' || activeLoaded?.status !== 'ready') {
      setFullscreen(false)
    }
  }, [fullscreen, active?.id, active?.url, active?.renderType, activeLoaded?.status])

  useEffect(() => {
    if (!fullscreen) setFullSizeOpen(false)
  }, [fullscreen])

  useEffect(() => {
    if (!fullSizeOpen) return
    const onDown = (e: MouseEvent) => {
      if (fullSizeRef.current && !fullSizeRef.current.contains(e.target as Node)) setFullSizeOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [fullSizeOpen])

  // A popover opened inside the reader closes on the first Escape; the second
  // leaves full screen, matching the reply reader's layered Escape behavior.
  useEffect(() => {
    if (!fullSizeOpen) return
    return pushEscape(() => setFullSizeOpen(false))
  }, [fullSizeOpen])

  // Each tab gets a fresh address draft/error; switching away from a blank tab
  // must not carry its half-typed path into the next one.
  useEffect(() => {
    setDraft('')
    setAddError('')
  }, [active?.id])

  useEffect(() => {
    if (!active || !active.url) return
    const current = loadedRef.current[active.id]
    if (current && current.url === active.url && current.nonce === activeNonce && current.status !== 'loading') return
    let cancelled = false
    setLoaded((prev) => ({ ...prev, [active.id]: { status: 'loading', url: active.url, nonce: activeNonce } }))
    readFilePreview(active.url)
      .then((content) => {
        if (cancelled) return
        setLoaded((prev) => ({ ...prev, [active.id]: { status: 'ready', url: active.url, nonce: activeNonce, content } }))
      })
      .catch((error) => {
        if (cancelled) return
        setLoaded((prev) => ({
          ...prev,
          [active.id]: {
            status: 'error', url: active.url, nonce: activeNonce,
            error: (error as Error)?.message || String(error),
          },
        }))
      })
    return () => { cancelled = true }
  }, [active?.id, active?.url, activeNonce])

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
          fontSize: Math.round(fontSizes.md * mdFontScale), lineHeight: 1.65,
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
          padding: '0 8px', borderBottom: '1px solid ' + colors.border, background: colors.bg,
        }}
      >
        <div
          className="tab-scroll"
          style={{
            display: 'flex', alignItems: 'stretch', gap: 2, minWidth: 0,
            flex: '0 1 auto', overflowX: 'auto', overflowY: 'hidden',
          }}
        >
          {tabs.map((tab) => {
            const on = tab.id === active?.id
            const label = filePreviewTabTitle(tab) || t('filePreview.tab.new')
            return (
              <div
                key={tab.id}
                role="tab"
                aria-selected={on}
                title={tab.url || label}
                onClick={() => setActiveFilePreviewTab(tab.id)}
                className="btn-hover"
                style={{
                  display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, maxWidth: 220,
                  flexShrink: 0, padding: '8px 10px', cursor: 'pointer', userSelect: 'none',
                  color: on ? colors.text : colors.textDim,
                  borderBottom: '2px solid ' + (on ? colors.accent : 'transparent'),
                  marginBottom: -1, fontSize: fontSizes.sm, lineHeight: '18px',
                  borderTopLeftRadius: 4, borderTopRightRadius: 4,
                }}
              >
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
                  {label}
                </span>
                <span
                  role="button"
                  aria-label={t('filePreview.tab.close')}
                  title={t('filePreview.tab.close')}
                  className="btn-hover"
                  onClick={(e) => { e.stopPropagation(); closeFilePreviewTab(tab.id) }}
                  style={{
                    flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                    width: 16, height: 16, borderRadius: 3, color: colors.textDimmed,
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
              role="button"
              className="text-action"
              aria-label={t('filePreview.fullscreen')}
              title={t('filePreview.fullscreen')}
              data-file-preview-fullscreen=""
              onClick={() => setFullscreen(true)}
              style={{ flexShrink: 0, fontSize: fontSizes.xs }}
            >
              {t('filePreview.fullscreen')}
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

      {fullscreenContent !== null && active && createPortal(
        <div
          data-file-preview-fullscreen-layer=""
          role="dialog"
          aria-modal="true"
          className="fade-in"
          data-fullscreen-mode="app"
          data-niq-sharp=""
          style={{
            position: 'fixed', inset: 0, zIndex: 600,
            // Same opaque reading canvas as the reply full-screen reader.
            background: colors.bg,
            overflow: 'hidden',
          }}
        >
          {background.enabled !== false && background.image && (
            <div aria-hidden="true" style={{ position: 'absolute', inset: 0, zIndex: 0, pointerEvents: 'none' }}>
              <div style={{
                position: 'absolute', inset: 0,
                backgroundImage: `url("${background.image.replace(/"/g, '\\"')}")`,
                backgroundSize: 'cover', backgroundPosition: 'center center', backgroundRepeat: 'no-repeat',
                opacity: Math.min(1, Math.max(0.05, background.imageOpacity)),
              }} />
              <div style={{ position: 'absolute', inset: 0, background: withAlphaColor(colors.bg, background.fullscreenOpacity) }} />
            </div>
          )}
          {isMacDesktopApp() && (
            <div
              data-tauri-drag-region="deep"
              style={{ position: 'absolute', top: 0, left: 0, right: 0, height: 48, zIndex: 600 }}
            />
          )}
          <div style={{
            position: 'absolute', inset: 0, zIndex: 1, overflowY: 'auto',
            WebkitOverflowScrolling: 'touch', overscrollBehavior: 'contain',
          }}>
            <div style={{ display: 'flex', justifyContent: 'center', padding: '56px 32px 96px' }}>
              <div
                data-file-preview-fullscreen-content=""
                className="md-content md-fullscreen"
                style={{
                  width: '100%', maxWidth: mdFullWidth + '%',
                  fontSize: Math.round(fontSizes.md * mdFontScale), lineHeight: 1.75,
                  color: colors.replyText,
                }}
              >
                <FilePreviewOpenContext.Provider value={openFromPreview}>
                  <Markdown remarkPlugins={[remarkGfm, remarkFilePaths]} urlTransform={filePreviewUrlTransform} components={makeMdComponents(dark, colors)}>
                    {fullscreenContent}
                  </Markdown>
                </FilePreviewOpenContext.Provider>
              </div>
            </div>
          </div>
          {/* Same top-right controls as the reply full-screen reader: the
              text-size/width popover and the bordered close mark, no toolbar. */}
          <div
            data-tauri-drag-region="false"
            style={{
              position: 'absolute', top: 14, right: 18, zIndex: 601,
              display: 'flex', alignItems: 'center', gap: 10,
            }}
          >
            <div ref={fullSizeRef} style={{ position: 'relative', display: 'inline-flex' }}>
              <span
                onClick={() => setFullSizeOpen(v => !v)}
                title={t('view.fontSize.hint')}
                className="btn-hover"
                style={{
                  cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm,
                  padding: '1px 8px', borderRadius: 0, userSelect: 'none', whiteSpace: 'nowrap',
                  lineHeight: '20px', display: 'inline-flex', alignItems: 'center',
                  background: colors.bg, border: '1px solid ' + colors.border,
                }}
              >
                {t('view.fontSize')}
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>
                  {Math.round(mdFontScale * 100)}%
                </span>
              </span>
              {fullSizeOpen && (
                <div
                  data-file-preview-fullscreen-size-popover=""
                  style={{
                    position: 'absolute', top: '100%', right: 0, marginTop: 6, zIndex: 601,
                    background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
                    boxShadow: 'var(--niq-popup-shadow)', padding: '10px 12px',
                    display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 8,
                  }}
                >
                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
                    <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{t('view.fontSize.hint')}</span>
                    <FontSizeChoices value={mdFontScale} onChange={setMdFontScale} hint={t('filePreview.fontSize.hint')} />
                  </div>
                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
                    <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{t('view.width.hint')}</span>
                    <WidthChoices value={mdFullWidth} onChange={setMdFullWidth} />
                  </div>
                </div>
              )}
            </div>
            <span
              role="button"
              aria-label={t('filePreview.fullscreen.exit')}
              title={t('filePreview.fullscreen.exit')}
              data-file-preview-fullscreen-exit=""
              onClick={() => setFullscreen(false)}
              className="btn-hover"
              style={{
                cursor: 'pointer', userSelect: 'none',
                border: '1px solid ' + colors.border, borderRadius: 0,
                padding: '1px 8px', lineHeight: '20px',
                fontSize: fontSizes.sm, color: colors.textDim,
                background: colors.bg,
              }}
            >
              {'\u2715'}
            </span>
          </div>
        </div>,
        document.body,
      )}
    </div>
  )
}
