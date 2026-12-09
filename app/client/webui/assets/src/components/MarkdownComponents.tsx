import { Children, isValidElement } from 'react'
import { Prism as SyntaxHighlighter } from 'react-syntax-highlighter'
import { vscDarkPlus } from 'react-syntax-highlighter/dist/esm/styles/prism'
import { oneLight } from 'react-syntax-highlighter/dist/esm/styles/prism'
import MermaidBlock from './MermaidBlock'

// buildMdComponents creates the component-override set for one theme. Callers
// must go through makeMdComponents (below), which caches the result: the
// override functions are React component TYPES, so a fresh set on every render
// (e.g. a parent state change like opening the right-click menu) changes their
// identity and remounts the whole markdown subtree — which made an async
// MermaidBlock blank and re-render on every right-click.
function buildMdComponents(dark: boolean, colors: any) {
  const hlStyle = dark ? vscDarkPlus : oneLight
  return {
    code({ className, children, ...props }: any) {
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
    },
    // A fenced ```mermaid block arrives as <pre><code className="language-mermaid">.
    // The diagram is its own block, not preformatted text, so strip the <pre>
    // wrapper for it (the raw source is read off the code element directly).
    pre({ children }: any) {
      const kids = Children.toArray(children)
      const codeEl: any = kids.find(
        k => isValidElement(k) && /language-mermaid/.test(((k as any).props?.className as string) || ''),
      )
      if (codeEl) {
        const src = String((codeEl.props as any)?.children ?? '').replace(/\n$/, '')
        return <MermaidBlock code={src} dark={dark} colors={colors} />
      }
      return <pre>{children}</pre>
    },
    hr() {
      return <hr style={{ border: 'none', borderTop: '1px solid ' + colors.border, margin: '12px 0', opacity: 0.4 }} />
    },
    // Links use the theme accent instead of the browser-default blue, which is
    // hard to read on the dark background.
    a({ href, children, ...props }: any) {
      // An inline image reference ("[图片 #1]") is a link to #img-N: it marks
      // where the attached picture belongs in the sentence, so it renders as a
      // chip instead of a navigable link.
      if (typeof href === 'string' && href.startsWith('#img-')) {
        return (
          <span
            style={{
              color: colors.accent,
              background: colors.accentBg,
              borderRadius: 4,
              padding: '0 4px',
              whiteSpace: 'nowrap',
            }}
          >
            {children}
          </span>
        )
      }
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
    },
  }
}

type MdComponents = ReturnType<typeof buildMdComponents>

// Cache one override set per (colors, dark). `colors` is the stable palette
// object from the theme, so this keeps the component identities stable across
// re-renders and prevents needless remounts of the markdown subtree.
const cache = new WeakMap<object, { dark?: MdComponents; light?: MdComponents }>()

export function makeMdComponents(dark: boolean, colors: any): MdComponents {
  let entry = cache.get(colors)
  if (!entry) {
    entry = {}
    cache.set(colors, entry)
  }
  const key = dark ? 'dark' : 'light'
  let comps = entry[key]
  if (!comps) {
    comps = buildMdComponents(dark, colors)
    entry[key] = comps
  }
  return comps
}
