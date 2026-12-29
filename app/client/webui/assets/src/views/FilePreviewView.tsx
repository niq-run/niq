// File preview view: a peer pane view (alongside talk, worker detail and the
// empty chooser) with multi-file tabs. Tabs are global (see filePreviewStore)
// and each tab renders its content as plain text, Markdown, or HTML. Sources
// can be file:// (client machine) or workspace:// (workspace worker `read`).
import { useEffect, useMemo, useRef, useState } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { makeMdComponents, filePreviewUrlTransform } from '../components/talk/MarkdownComponents'
import { FilePreviewOpenContext } from '../components/talk/filePreviewContext'
import remarkFilePaths from '../components/talk/remarkFilePaths'
import {
  closeFilePreviewTab, filePreviewTabTitle, openFilePreviewTab, setActiveFilePreviewTab,
  setFilePreviewRenderType, useFilePreviewState, type FilePreviewTab,
} from '../filePreviewStore'
import {
  normalizeFilePreviewUrl, readFilePreview, type FilePreviewRenderType,
} from '../services/filePreview'

interface FilePreviewViewProps {
  paneIndex: 0 | 1
  onClose: () => void
}

interface LoadedFile {
  status: 'loading' | 'ready' | 'error'
  url: string
  nonce: number
  content?: string
  error?: string
}

const RENDER_TYPES: FilePreviewRenderType[] = ['text', 'markdown', 'html']

export default function FilePreviewView({ paneIndex, onClose }: FilePreviewViewProps) {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const { tabs, activeId } = useFilePreviewState()
  const active = tabs.find((tab) => tab.id === activeId) ?? tabs[0]
  const [adding, setAdding] = useState(tabs.length === 0)
  const [draft, setDraft] = useState('')
  const [addError, setAddError] = useState('')
  const [nonces, setNonces] = useState<Record<string, number>>({})
  const [loaded, setLoaded] = useState<Record<string, LoadedFile>>({})
  const loadedRef = useRef(loaded)
  loadedRef.current = loaded

  const activeNonce = active ? (nonces[active.id] ?? 0) : 0
  const activeLoaded = active ? loaded[active.id] : undefined

  useEffect(() => {
    if (tabs.length === 0) setAdding(true)
  }, [tabs.length])

  useEffect(() => {
    if (!active) return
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
    setAdding(false)
  }

  const reload = () => {
    if (!active) return
    setLoaded((prev) => {
      const next = { ...prev }
      delete next[active.id]
      return next
    })
    setNonces((prev) => ({ ...prev, [active.id]: (prev[active.id] ?? 0) + 1 }))
  }

  const tabStyle = (tab: FilePreviewTab, on: boolean) => ({
    display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, maxWidth: 220,
    padding: '6px 8px', cursor: 'pointer', userSelect: 'none' as const,
    color: on ? colors.text : colors.textDimmed,
    borderBottom: '2px solid ' + (on ? colors.accent : 'transparent'),
    marginBottom: -1,
    background: on ? colors.inputBg : 'transparent',
    borderRadius: '4px 4px 0 0',
    fontSize: fontSizes.sm,
  })

  const renderContent = (tab: FilePreviewTab, state: LoadedFile | undefined) => {
    if (!state || state.status === 'loading') {
      return <div style={{ padding: 18, color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('filePreview.loading')}</div>
    }
    if (state.status === 'error') {
      return (
        <div style={{ padding: 18, color: colors.toolFailed, fontSize: fontSizes.sm, display: 'flex', flexDirection: 'column', gap: 10, alignItems: 'flex-start' }}>
          <span>{t('filePreview.error', { error: state.error || '' })}</span>
          <span role="button" className="text-action" onClick={reload} style={{ cursor: 'pointer' }}>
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
          title={filePreviewTabTitle(tab)}
          sandbox="allow-scripts"
          srcDoc={content}
          style={{ width: '100%', height: '100%', border: 0, display: 'block', background: '#fff' }}
        />
      )
    }
    if (tab.renderType === 'markdown') {
      return (
        <div className="md-content" style={{ padding: 16, color: colors.text, fontSize: fontSizes.md, lineHeight: 1.65 }}>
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
        margin: 0, padding: 14, whiteSpace: 'pre-wrap', wordBreak: 'break-word',
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
        fontSize: fontSizes.sm, lineHeight: 1.55, color: colors.text,
      }}>
        {content}
      </pre>
    )
  }

  return (
    <div
      data-file-preview=""
      data-pane-index={paneIndex}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
        overflow: 'hidden', background: colors.panelBg, color: colors.text,
      }}
    >
      <div style={{
        display: 'flex', alignItems: 'stretch', gap: 2, flexShrink: 0,
        padding: '6px 8px 0', borderBottom: '1px solid ' + colors.border,
        overflowX: 'auto', overflowY: 'hidden',
      }}>
        {tabs.map((tab) => {
          const on = tab.id === active?.id
          return (
            <div
              key={tab.id}
              role="tab"
              aria-selected={on}
              title={tab.url}
              onClick={() => setActiveFilePreviewTab(tab.id)}
              style={tabStyle(tab, on)}
            >
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
                {filePreviewTabTitle(tab)}
              </span>
              <span
                role="button"
                aria-label={t('filePreview.tab.close')}
                title={t('filePreview.tab.close')}
                className="btn-hover"
                onClick={(e) => { e.stopPropagation(); closeFilePreviewTab(tab.id) }}
                style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', width: 16, height: 16, borderRadius: 3 }}
              >
                {'\u2715'}
              </span>
            </div>
          )
        })}
        <span
          role="button"
          aria-label={t('filePreview.add')}
          title={t('filePreview.add')}
          className="btn-hover"
          onClick={() => { setAdding((v) => !v); setAddError('') }}
          style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', width: 24, height: 24, marginTop: 1, borderRadius: 4, cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.lg, lineHeight: 1 }}
        >
          +
        </span>
        <span style={{ flex: 1, minWidth: 8 }} />
        <span
          role="button"
          aria-label={t('filePreview.close')}
          title={t('filePreview.close')}
          className="btn-hover"
          onClick={onClose}
          style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', width: 24, height: 24, marginTop: 1, borderRadius: 4, cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.md }}
        >
          {'\u2715'}
        </span>
      </div>

      {adding && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, padding: '8px 10px', borderBottom: '1px solid ' + colors.border, flexShrink: 0 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
            <input
              autoFocus
              value={draft}
              onChange={(e) => { setDraft(e.target.value); setAddError('') }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') { e.preventDefault(); submitAddress() }
                else if (e.key === 'Escape') { e.stopPropagation(); setAdding(false); setDraft(''); setAddError('') }
              }}
              placeholder={t('filePreview.add.placeholder')}
              className="niq-input"
              style={{ flex: 1, minWidth: 0, fontSize: fontSizes.sm, padding: '5px 8px' }}
            />
            <span role="button" className="text-action" onClick={submitAddress} style={{ cursor: 'pointer', padding: '0 4px', fontSize: fontSizes.sm }}>
              {t('filePreview.add.confirm')}
            </span>
            <span role="button" className="text-action" onClick={() => { setAdding(false); setDraft(''); setAddError('') }} style={{ cursor: 'pointer', padding: '0 4px', fontSize: fontSizes.sm }}>
              {t('filePreview.add.cancel')}
            </span>
          </div>
          {addError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{addError}</div>}
        </div>
      )}

      {active && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '5px 10px', borderBottom: '1px solid ' + colors.border, flexShrink: 0, minWidth: 0 }}>
          <span title={active.url} style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontSize: fontSizes.xs, color: colors.textDimmed, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>
            {active.url}
          </span>
          <select
            value={active.renderType}
            aria-label={t('filePreview.render')}
            title={t('filePreview.render')}
            onChange={(e) => setFilePreviewRenderType(active.id, e.target.value as FilePreviewRenderType)}
            style={{ fontSize: fontSizes.xs, padding: '2px 4px', background: colors.inputBg, color: colors.text, border: '1px solid ' + colors.border, borderRadius: 4, outline: 'none' }}
          >
            {RENDER_TYPES.map((type) => (
              <option key={type} value={type}>{t(('filePreview.render.' + type) as Parameters<typeof t>[0])}</option>
            ))}
          </select>
          <span role="button" className="text-action" onClick={reload} style={{ cursor: 'pointer', fontSize: fontSizes.xs, padding: '0 4px', flexShrink: 0 }}>
            {t('filePreview.refresh')}
          </span>
        </div>
      )}

      <div style={{ flex: 1, minHeight: 0, overflow: 'auto', position: 'relative' }}>
        {active ? renderContent(active, activeLoaded) : (
          <div style={{ position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: 8, padding: 24, textAlign: 'center' }}>
            <div style={{ fontSize: fontSizes.md, color: colors.text }}>{t('filePreview.empty.title')}</div>
            <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed }}>{t('filePreview.empty.hint')}</div>
          </div>
        )}
      </div>
    </div>
  )
}
