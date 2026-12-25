// react-syntax-highlighter's Prism build bundles every refractor language
// (roughly a megabyte before minification) into whatever chunk imports it.
// Load it as its own async chunk so first paint and the base app bundle don't
// pay for code highlighting until a code block (or an idle moment) needs it.
// All languages stay registered exactly as before; only the load timing
// changes. While the chunk is in flight, code renders as plain text in the same
// box styles, so layout is stable and the swap is purely the token colors.
import { lazy, Suspense, type ComponentType } from 'react'
import type { SyntaxHighlighterProps } from 'react-syntax-highlighter'

// Import the Prism entry directly instead of the package barrel: the barrel
// also re-exports the highlight.js build, which would be pulled into the
// async chunk even though this app only renders Prism tokens.
const LazyPrism = lazy(() =>
  import('react-syntax-highlighter/dist/esm/prism').then((m) => ({
    default: m.default as unknown as ComponentType<SyntaxHighlighterProps>,
  }))
)

let preloadPromise: Promise<unknown> | null = null
export function preloadSyntaxHighlighter(): Promise<unknown> {
  return (preloadPromise ??= import('react-syntax-highlighter/dist/esm/prism'))
}

// Warm the chunk once the shell is idle. A code block arriving earlier still
// triggers the same import through the lazy component and shows the plain
// fallback for the few frames until it resolves.
if (typeof window !== 'undefined') {
  const kick = () => { void preloadSyntaxHighlighter() }
  const idle = (window as Window & {
    requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number
  }).requestIdleCallback
  if (idle) idle(kick, { timeout: 2500 })
  else window.setTimeout(kick, 1500)
}

function PlainCode({ children, language, customStyle, codeTagProps }: SyntaxHighlighterProps) {
  return (
    <div style={customStyle}>
      <code
        className={language ? `language-${language}` : undefined}
        style={codeTagProps?.style as React.CSSProperties | undefined}
      >
        {Array.isArray(children) ? children.join('') : children}
      </code>
    </div>
  )
}

export default function SyntaxHighlighter(props: SyntaxHighlighterProps) {
  return (
    <Suspense fallback={<PlainCode {...props} />}>
      <LazyPrism {...props} />
    </Suspense>
  )
}
