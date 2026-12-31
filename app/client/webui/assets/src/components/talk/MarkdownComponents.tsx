import { Children, isValidElement, useMemo, useState, type CSSProperties } from 'react'
import { defaultUrlTransform } from 'react-markdown'
import SyntaxHighlighter from '../ui/LazySyntaxHighlighter'
import MermaidBlock from './MermaidBlock'
import MarkdownTable from './MarkdownTable'
import { syntaxTheme } from '../theme/syntaxTheme'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { filePreviewUrlFromText } from '../../services/filePreview'
import { useOpenFilePreview } from './filePreviewContext'
import { usePaneIndex } from './fullscreen'

// The markdown component overrides are module-level constants that read the
// active palette from Theme context. Their identities therefore never change
// when the theme changes (or while the theme picker hover-previews a scheme):
// React updates the rendered elements in place instead of remounting the whole
// markdown subtree. Remounting was especially costly here: every Mermaid block
// tore down Pele and asynchronously rendered again on each preview step, which
// made theme previewing on a page with diagrams extremely sluggish.
function MdCode({ className, children, ...props }: any) {
  const { dark, colors } = useTheme()
  const openFilePreview = useOpenFilePreview()
  const pane = usePaneIndex()
  const hlStyle = useMemo(() => syntaxTheme(colors), [colors])
  const match = /language-(\w+)/.exec(className || '')
  if (match && match[1] === 'mermaid') {
    return <MermaidBlock code={String(children).replace(/\n$/, '')} dark={dark} colors={colors} />
  }
  if (!match) {
    const text = String(children)
    const previewUrl = text.includes('\n') ? null : filePreviewUrlFromText(text)
    if (previewUrl && openFilePreview) {
      const sourcePane = pane === 0 || pane === 1 ? pane : undefined
      return (
        <code
          className={className}
          {...props}
          role="button"
          title={previewUrl}
          onClick={(e: any) => {
            e.stopPropagation()
            openFilePreview(previewUrl, { sourcePane })
          }}
          style={{
            cursor: 'pointer', color: colors.accent,
            textDecoration: 'underline', textDecorationStyle: 'dotted', textUnderlineOffset: 3,
          }}
        >
          {children}
        </code>
      )
    }
    return <code className={className} {...props}>{children}</code>
  }
  return (
    <SyntaxHighlighter
      style={hlStyle}
      language={match[1]}
      PreTag="div"
      codeTagProps={{ style: { whiteSpace: 'pre-wrap', wordBreak: 'break-word' } }}
      customStyle={{ background: 'transparent', whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}
    >
      {String(children).replace(/\n$/, '')}
    </SyntaxHighlighter>
  )
}

// A fenced ```mermaid block arrives as <pre><code className="language-mermaid">.
// The diagram is its own block, not preformatted text, so strip the <pre>
// wrapper for it (the raw source is read off the code element directly).
function MdPre({ children }: any) {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const [wrap, setWrap] = useState(true)
  const kids = Children.toArray(children)
  const codeEl: any = kids.find(
    k => isValidElement(k) && /language-mermaid/.test(((k as any).props?.className as string) || ''),
  )
  if (codeEl) {
    const src = String((codeEl.props as any)?.children ?? '').replace(/\n$/, '')
    return <MermaidBlock code={src} dark={dark} colors={colors} />
  }
  const toggleStyle: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs,
    color: wrap ? colors.accent : colors.textDim,
    // Sit on a solid panel matching the code surface so the code beneath never
    // shows through; the active tint is layered as a gradient over it.
    backgroundColor: 'var(--niq-md-code-bg, #1f1f1f)',
    backgroundImage: wrap ? `linear-gradient(${colors.accentBg}, ${colors.accentBg})` : undefined,
    border: '1px solid ' + (wrap ? colors.accent : colors.border),
    borderRadius: 'var(--niq-control-radius)',
    boxSizing: 'border-box', height: 24, padding: '0 8px', lineHeight: 1,
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    whiteSpace: 'nowrap', flexShrink: 0,
  }
  return (
    <div className="md-code-block" data-wrap={wrap ? 'true' : 'false'}>
      <div className="md-code-toolbar">
        <button
          type="button"
          className="seg-tint md-code-wrap-toggle"
          data-code-wrap-toggle=""
          aria-pressed={wrap}
          title={t('talk.wrap.tooltip')}
          style={toggleStyle}
          onClick={(e) => { e.stopPropagation(); setWrap(v => !v) }}
        >
          {t(wrap ? 'markdown.wrap.on' : 'markdown.wrap.off')}
        </button>
      </div>
      <pre>{children}</pre>
    </div>
  )
}

function MdHr() {
  const { colors } = useTheme()
  return <hr style={{ border: 'none', borderTop: '1px solid ' + colors.border, margin: '12px 0', opacity: 0.4 }} />
}

// Links use the theme accent instead of the browser-default blue, which is
// hard to read on the dark theme.
function MdA({ href, children, onClick, ...props }: any) {
  const { colors } = useTheme()
  const openFilePreview = useOpenFilePreview()
  const pane = usePaneIndex()
  const previewUrl = typeof href === 'string' ? filePreviewUrlFromText(href) : null
  const sourcePane = pane === 0 || pane === 1 ? pane : undefined
  return (
    <a
      href={href}
      {...props}
      onClick={(e: any) => {
        if (previewUrl && openFilePreview) {
          e.preventDefault()
          e.stopPropagation()
          openFilePreview(previewUrl, { sourcePane })
          return
        }
        onClick?.(e)
      }}
      style={{
        color: colors.accent,
        textDecoration: 'underline',
        textDecorationStyle: 'dotted',
        textUnderlineOffset: 3,
        ...(previewUrl && openFilePreview ? { cursor: 'pointer' } : null),
      }}
    >
      {children}
    </a>
  )
}

const MD_COMPONENTS = {
  table: MarkdownTable,
  code: MdCode,
  pre: MdPre,
  hr: MdHr,
  a: MdA,
}

type MdComponents = typeof MD_COMPONENTS

// ReactMarkdown strips unknown URL schemes (including file:// and
// workspace://) before rendering; keep those previewable targets intact so
// MdA/MdCode can intercept them, while every other link still goes through the
// default sanitizer.
export function filePreviewUrlTransform(url: string): string | null | undefined {
  return filePreviewUrlFromText(url) ? url : defaultUrlTransform(url)
}

// Kept as a function for the existing call sites; the returned object is a
// stable singleton, so theme changes never remount markdown children.
export function makeMdComponents(_dark?: boolean, _colors?: any): MdComponents {
  return MD_COMPONENTS
}
