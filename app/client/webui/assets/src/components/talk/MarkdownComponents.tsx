import { Children, isValidElement, useMemo } from 'react'
import SyntaxHighlighter from '../ui/LazySyntaxHighlighter'
import MermaidBlock from './MermaidBlock'
import MarkdownTable from './MarkdownTable'
import { syntaxTheme } from '../theme/syntaxTheme'
import { useTheme } from '../../theme'

// The markdown component overrides are module-level constants that read the
// active palette from Theme context. Their identities therefore never change
// when the theme changes (or while the theme picker hover-previews a scheme):
// React updates the rendered elements in place instead of remounting the whole
// markdown subtree. Remounting was especially costly here: every Mermaid block
// tore down Pele and asynchronously rendered again on each preview step, which
// made theme previewing on a page with diagrams extremely sluggish.
function MdCode({ className, children, ...props }: any) {
  const { dark, colors } = useTheme()
  const hlStyle = useMemo(() => syntaxTheme(colors), [colors])
  const match = /language-(\w+)/.exec(className || '')
  if (match && match[1] === 'mermaid') {
    return <MermaidBlock code={String(children).replace(/\n$/, '')} dark={dark} colors={colors} />
  }
  if (!match) {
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
  const kids = Children.toArray(children)
  const codeEl: any = kids.find(
    k => isValidElement(k) && /language-mermaid/.test(((k as any).props?.className as string) || ''),
  )
  if (codeEl) {
    const src = String((codeEl.props as any)?.children ?? '').replace(/\n$/, '')
    return <MermaidBlock code={src} dark={dark} colors={colors} />
  }
  return <pre>{children}</pre>
}

function MdHr() {
  const { colors } = useTheme()
  return <hr style={{ border: 'none', borderTop: '1px solid ' + colors.border, margin: '12px 0', opacity: 0.4 }} />
}

// Links use the theme accent instead of the browser-default blue, which is
// hard to read on the dark theme.
function MdA({ href, children, ...props }: any) {
  const { colors } = useTheme()
  return (
    <a
      href={href}
      {...props}
      style={{
        color: colors.accent,
        textDecoration: 'underline',
        textDecorationStyle: 'dotted',
        textUnderlineOffset: 3,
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

// Kept as a function for the existing call sites; the returned object is a
// stable singleton, so theme changes never remount markdown children.
export function makeMdComponents(_dark?: boolean, _colors?: any): MdComponents {
  return MD_COMPONENTS
}
