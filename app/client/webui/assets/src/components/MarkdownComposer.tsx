import { forwardRef, useEffect, useImperativeHandle, useRef, type CSSProperties } from 'react'
import { Compartment, EditorState, Prec, RangeSetBuilder, type Extension } from '@codemirror/state'
import {
  Decoration, EditorView, keymap, placeholder as cmPlaceholder,
  ViewPlugin, type DecorationSet, type ViewUpdate,
} from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, insertNewlineAndIndent } from '@codemirror/commands'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { insertNewlineContinueMarkup, markdownLanguage } from '@codemirror/lang-markdown'
import { tags } from '@lezer/highlight'
import type { Palette } from '../theme'

// MarkdownComposer is the talk view's input: a CodeMirror 6 editor configured
// as a light markdown editor rather than a full IDE. It keeps the surrounding
// talk-view conventions (Enter sends, Shift+Enter inserts a newline) while
// giving the draft inline markdown styling and list continuation, so typing
// "1. foo" then Shift+Enter opens the next item at "2. ".
//
// Only the pieces we need are installed: history, the default keymap, the
// markdown language and a small highlight style. No search, completion or
// gutter extensions.

export interface MarkdownComposerHandle {
  focus: () => void
  getCaret: () => number
  setCaret: (pos: number) => void
  getHeight: () => number
  // Viewport-space rect of the caret (or of an explicit document position),
  // used to anchor popups such as the slash command menu beside the text.
  getCaretRect: (pos?: number) => { left: number; right: number; top: number; bottom: number } | null
  // Inserts text at the caret (replacing a selection) and leaves the caret
  // after it. The composer's own change listener reports the new draft.
  insertText: (text: string) => void
}

interface MarkdownComposerProps {
  value: string
  onChange: (value: string, caret: number) => void
  // Returns true when the key was consumed. Called before CodeMirror's own
  // handlers, so Enter can send without the editor inserting a newline.
  onKeyDown: (e: KeyboardEvent) => boolean
  onPaste?: (e: ClipboardEvent) => void
  onFocus?: () => void
  placeholder: string
  // Explicit pixel height from the resize grip; null means grow with content.
  height: number | null
  // Body text size, matching the sidebar's items.
  fontSize: number
  // Height of the short/default box (3 lines plus padding).
  minHeight: number
  // Growth cap in auto mode; past this the scroller takes over.
  maxHeight: number
  // Space kept clear at the right edge for the floating resize/expand
  // controls, so the first line never runs underneath them.
  rightInset?: number
  colors: Palette
}

// Inline image references in the draft look like "[Image #1]" (localized
// noun): the pasted picture itself is staged as an attachment, and the token
// only marks where in the sentence it belongs. The mark gives it the accent
// tint so it reads as a reference, not as ordinary words.
const IMAGE_TOKEN_RE = /\[(?:图片|Image) #\d+\]/g
const imageTokenMark = Decoration.mark({ class: 'cm-image-token' })

function scanImageTokens(view: EditorView): DecorationSet {
  const builder = new RangeSetBuilder<Decoration>()
  for (const { from, to } of view.visibleRanges) {
    const text = view.state.doc.sliceString(from, to)
    IMAGE_TOKEN_RE.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = IMAGE_TOKEN_RE.exec(text)) !== null) {
      builder.add(from + m.index, from + m.index + m[0].length, imageTokenMark)
    }
  }
  return builder.finish()
}

const imageTokenPlugin = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet
    constructor(view: EditorView) { this.decorations = scanImageTokens(view) }
    update(u: ViewUpdate) {
      if (u.docChanged || u.viewportChanged) this.decorations = scanImageTokens(u.view)
    }
  },
  { decorations: (v) => v.decorations },
)

// Vertical padding inside the editor: half a line of breathing room above the
// first line and the same below the last. It lives on the editor (outside the
// scroller), so it stays visible once the content scrolls.
const CONTENT_PAD_TOP = 12
const CONTENT_PAD_BOTTOM = 12

const MarkdownComposer = forwardRef<MarkdownComposerHandle, MarkdownComposerProps>(
  function MarkdownComposer({ value, onChange, onKeyDown, onPaste, onFocus, placeholder, height, fontSize, minHeight, maxHeight, rightInset = 0, colors }, ref) {
    const hostRef = useRef<HTMLDivElement>(null)
    const viewRef = useRef<EditorView | null>(null)
    // Latest callbacks without rebuilding the editor (which would drop undo
    // history and the caret): the state is created once.
    const onChangeRef = useRef(onChange)
    const onKeyDownRef = useRef(onKeyDown)
    const onPasteRef = useRef(onPaste)
    const onFocusRef = useRef(onFocus)
    onChangeRef.current = onChange
    onKeyDownRef.current = onKeyDown
    onPasteRef.current = onPaste
    onFocusRef.current = onFocus

    const themeSlot = useRef(new Compartment()).current
    const placeholderSlot = useRef(new Compartment()).current

    useImperativeHandle(ref, () => ({
      focus: () => viewRef.current?.focus(),
      getCaret: () => viewRef.current?.state.selection.main.head ?? 0,
      setCaret: (pos) => {
        const view = viewRef.current
        if (!view) return
        view.dispatch({ selection: { anchor: pos } })
        view.focus()
      },
      getHeight: () => hostRef.current?.offsetHeight ?? 0,
      getCaretRect: (pos?: number) => {
        const view = viewRef.current
        if (!view) return null
        const at = Math.max(0, Math.min(pos ?? view.state.selection.main.head, view.state.doc.length))
        const c = view.coordsAtPos(at)
        return c ? { left: c.left, right: c.right, top: c.top, bottom: c.bottom } : null
      },
      insertText: (text: string) => {
        const view = viewRef.current
        if (!view) return
        const { from, to } = view.state.selection.main
        view.dispatch({
          changes: { from, to, insert: text },
          selection: { anchor: from + text.length },
        })
        view.focus()
      },
    }), [])

    useEffect(() => {
      const host = hostRef.current
      if (!host) return
      const view = new EditorView({
        parent: host,
        state: EditorState.create({
          doc: value,
          extensions: [
            history(),
            // Shift+Enter is the composer's newline: continue a list/quote when
            // the caret is inside one, otherwise insert a plain line break
            // (the continuation command declines outside those constructs).
            // Plain Enter never reaches CodeMirror — the capture listener below
            // sends instead.
            Prec.high(keymap.of([{
              key: 'Shift-Enter',
              run: (view) => insertNewlineContinueMarkup(view) || insertNewlineAndIndent(view),
            }])),
            keymap.of([...historyKeymap, ...defaultKeymap]),
            // GFM (tables, task lists, strikethrough) to match how messages
            // render. Used directly instead of markdown(): the support wrapper
            // would also pull in the HTML language and its autocomplete.
            markdownLanguage,
            EditorView.lineWrapping,
            placeholderSlot.of(cmPlaceholder(placeholder)),
            imageTokenPlugin,
            themeSlot.of(composerTheme(colors, rightInset, fontSize)),
            EditorView.updateListener.of((update) => {
              if (update.docChanged) {
                onChangeRef.current(
                  update.state.doc.toString(),
                  update.state.selection.main.head,
                )
              }
              if (update.focusChanged && update.view.hasFocus) onFocusRef.current?.()
            }),
          ],
        }),
      })
      viewRef.current = view

      // A capture-phase listener on the host runs before CodeMirror's own
      // contentDOM handlers, so keys the composer consumes (Enter, picker
      // navigation) never reach the editor.
      const onKey = (e: KeyboardEvent) => {
        if (onKeyDownRef.current(e)) {
          e.preventDefault()
          e.stopPropagation()
        }
      }
      const onPasteEvent = (e: ClipboardEvent) => onPasteRef.current?.(e)
      host.addEventListener('keydown', onKey, true)
      host.addEventListener('paste', onPasteEvent, true)
      return () => {
        host.removeEventListener('keydown', onKey, true)
        host.removeEventListener('paste', onPasteEvent, true)
        view.destroy()
        viewRef.current = null
      }
      // The editor is created once; props flow through refs/compartments.
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [])

    // Keep the document in sync when the parent rewrites the draft (mention
    // insertion, mention removal, send clearing it). Skipped when the change
    // originated in this editor, so typing never round-trips.
    useEffect(() => {
      const view = viewRef.current
      if (!view) return
      if (view.state.doc.toString() === value) return
      const head = Math.min(view.state.selection.main.head, value.length)
      view.dispatch({
        changes: { from: 0, to: view.state.doc.length, insert: value },
        selection: { anchor: head },
      })
    }, [value])

    useEffect(() => {
      viewRef.current?.dispatch({
        effects: themeSlot.reconfigure(composerTheme(colors, rightInset, fontSize)),
      })
    }, [colors, rightInset, fontSize, themeSlot])

    useEffect(() => {
      viewRef.current?.dispatch({
        effects: placeholderSlot.reconfigure(cmPlaceholder(placeholder)),
      })
    }, [placeholder, placeholderSlot])

    // In auto mode the editor grows with the draft up to maxHeight; the CSS
    // variables below carry that cap and the default content height into the
    // CodeMirror theme. Once the grip sets an explicit height, the box is
    // fixed and the content minimum becomes 100% so clicks anywhere focus it.
    const auto = height === null
    return (
      <div
        ref={hostRef}
        style={{
          width: '100%',
          height: auto ? undefined : height,
          overflow: 'hidden',
          ['--niq-composer-max' as string]: auto ? `${maxHeight}px` : 'none',
          ['--niq-composer-content-min' as string]: auto
            ? `${Math.max(0, minHeight - CONTENT_PAD_TOP - CONTENT_PAD_BOTTOM)}px`
            : '100%',
        } as CSSProperties}
      />
    )
  },
)

export default MarkdownComposer

// ── Styling ──
// The theme mirrors the old textarea: no chrome, 14px body text, 8px vertical
// padding and the inherited font. The editor itself fills the host box; with
// no explicit height the host grows and the scroller never clips.
function composerTheme(colors: Palette, rightInset: number, fontSize: number): Extension {
  return [
    EditorView.theme({
      '&': {
        height: '100%',
        padding: `${CONTENT_PAD_TOP}px 0 ${CONTENT_PAD_BOTTOM}px`,
        // Auto mode caps the whole editor (padding included); explicit
        // heights leave it at none.
        maxHeight: 'var(--niq-composer-max, none)',
        backgroundColor: 'transparent',
        color: colors.text,
        fontSize: fontSize + 'px',
      },
      '&.cm-focused': { outline: 'none' },
      '.cm-scroller': {
        fontFamily: 'inherit',
        lineHeight: '1.5',
        overflowX: 'hidden',
        overflowY: 'auto',
      },
      '.cm-content': {
        padding: `0 ${rightInset}px 0 0`,
        minHeight: 'var(--niq-composer-content-min, 100%)',
        caretColor: colors.text,
      },
      '.cm-line': { padding: '0' },
      '.cm-placeholder': { color: colors.textDimmed },
      // An image pasted at the caret leaves its reference token here; the chip
      // above the box carries the same number.
      '.cm-image-token': {
        color: colors.accent,
        backgroundColor: colors.accentBg,
        borderRadius: '4px',
        padding: '0 3px',
      },
      '.cm-cursor, .cm-dropCursor': { borderLeftColor: colors.text },
      '.cm-selectionBackground, ::selection': { backgroundColor: colors.accentBorder },
      '&.cm-focused .cm-selectionBackground': { backgroundColor: colors.accentBorder },
      '.cm-panels, .cm-tooltip': { backgroundColor: colors.overlayBg, color: colors.text },
    }),
    syntaxHighlighting(markdownHighlight(colors)),
  ]
}

function markdownHighlight(colors: Palette): HighlightStyle {
  return HighlightStyle.define([
    // Same palette as the rendered response (styles.css): headings sit at the
    // body text colour with weight, and list markers inherit the item text
    // instead of the editor's old accent blue. The size steps stay modest: this
    // is a draft box, not a document.
    { tag: tags.heading1, color: colors.text, fontWeight: '600', fontSize: '1.3em' },
    { tag: tags.heading2, color: colors.text, fontWeight: '600', fontSize: '1.2em' },
    { tag: tags.heading3, color: colors.text, fontWeight: '600', fontSize: '1.1em' },
    { tag: tags.heading4, color: colors.text, fontWeight: '600' },
    { tag: tags.heading5, color: colors.text, fontWeight: '600' },
    { tag: tags.heading6, color: colors.text, fontWeight: '600' },
    { tag: tags.strong, fontWeight: '700' },
    { tag: tags.emphasis, fontStyle: 'italic' },
    { tag: tags.strikethrough, textDecoration: 'line-through' },
    { tag: tags.link, color: colors.accent, textDecoration: 'underline' },
    { tag: tags.url, color: colors.accent },
    {
      tag: tags.monospace,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
      backgroundColor: colors.bgChip,
      borderRadius: 4,
    },
    { tag: tags.quote, color: colors.textDim, fontStyle: 'italic' },
    { tag: tags.list, color: colors.text },
    { tag: tags.contentSeparator, color: colors.textDimmed },
    { tag: tags.meta, color: colors.textDimmed },
  ])
}
