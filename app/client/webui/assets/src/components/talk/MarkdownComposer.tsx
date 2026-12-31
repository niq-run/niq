import { forwardRef, useEffect, useImperativeHandle, useRef, type CSSProperties } from 'react'
import { Compartment, EditorState, Prec, RangeSetBuilder, type Extension } from '@codemirror/state'
import {
  Decoration, EditorView, keymap, WidgetType,
  ViewPlugin, type DecorationSet, type ViewUpdate,
} from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, insertNewlineAndIndent } from '@codemirror/commands'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { insertNewlineContinueMarkup, markdownLanguage } from '@codemirror/lang-markdown'
import { tags } from '@lezer/highlight'
import type { Palette } from '../../theme'
import {
  placeholderHits, referenceBySentence, resolveReferenceInfo, type ReferenceInfo, type WorkerChipInfo,
} from '../../services/references'
import {
  createChipElement, chipNameStyle, chipNameLiftStyle, showChipHover, hideChipHover,
  referenceHoverContent, imageHoverContent, fileHoverContent, workerHoverContent,
  type ChipParts, type HoverCardContent, type Translate,
} from './placeholderChipStyle'
import type { MentionSpelling } from './talk-utils'
import type { ComposerEdit } from './composerTriggers'
import type { StagedAttachment } from '../../types'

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
  blur: () => void
  getCaret: () => number
  setCaret: (pos: number) => void
  getHeight: () => number
  // Live height update used by the composer's resize drag: writes the host
  // style directly so dragging does not need a React render per pointermove.
  setHeight: (height: number) => void
  // Viewport-space rect of the caret (or of an explicit document position),
  // used to anchor popups such as the slash command menu beside the text.
  getCaretRect: (pos?: number) => { left: number; right: number; top: number; bottom: number } | null
  // Inserts text at the caret (replacing a selection) and leaves the caret
  // after it. The composer's own change listener reports the new draft.
  insertText: (text: string) => void
}

interface MarkdownComposerProps {
  value: string
  onChange: (value: string, caret: number, edit: ComposerEdit) => void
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
  // Placeholder support: @-mention spellings, staged images for hover cards,
  // and the translator for chip labels / hover field names.
  mentions?: MentionSpelling[]
  attachments?: StagedAttachment[]
  t: Translate
}

// Every compact placeholder in the draft (a skill/program reference sentence,
// an @-mention, an image/file "[图片 #N]" / "[文件 #N]" token) lives in the
// document as its real text but is displayed through one shared chip widget.
// The scan uses the same grammar as the transcript parser, so composer and
// echoed message render the same chip; atomic ranges make each chip a single
// cursor/Backspace unit.
interface ComposerRuntime {
  colors: Palette
  t: Translate
  mentions: MentionSpelling[]
  attachments: StagedAttachment[]
}
type RuntimeRef = { current: ComposerRuntime }

type WidgetKind = 'ref' | 'mention' | 'image' | 'file'

interface AttachmentWidgetData {
  noun: string
  n: number
  raw: string
}

class PlaceholderWidget extends WidgetType {
  constructor(
    readonly kind: WidgetKind,
    readonly parts: ChipParts,
    readonly sentence: string,
    readonly refInfo: ReferenceInfo | null,
    readonly attachment: AttachmentWidgetData | null,
    readonly worker: WorkerChipInfo | null,
    readonly runtimeRef: RuntimeRef,
  ) { super() }

  eq(other: PlaceholderWidget) {
    return other.kind === this.kind &&
      other.sentence === this.sentence &&
      other.parts.kindLabel === this.parts.kindLabel &&
      other.parts.name === this.parts.name &&
      other.parts.meta === this.parts.meta &&
      other.worker?.id === this.worker?.id &&
      other.worker?.description === this.worker?.description
  }

  toDOM(): HTMLElement {
    const rt = this.runtimeRef.current
    const cls = this.kind === 'ref'
      ? 'cm-reference-token cm-placeholder-token'
      : this.kind === 'image' || this.kind === 'file'
        ? `cm-${this.kind}-token cm-placeholder-token`
        : 'cm-mention-token cm-placeholder-token'
    const chip = createChipElement(
      rt.colors, this.parts, cls,
      this.kind === 'ref' ? chipNameLiftStyle : chipNameStyle,
    )
    // The composer's line box is 1.5em tall. Top-aligning the chip lets it span
    // that line exactly; `middle` sat 1.8px low and stretched the line to
    // 25.8px, which lifted the caret off-centre from the glyphs beside it.
    chip.style.verticalAlign = 'top'
    chip.dataset.refKind = this.kind
    chip.setAttribute('aria-label', this.sentence)

    if (this.kind === 'ref') {
      const show = () => {
        const cur = this.runtimeRef.current
        const info = resolveReferenceInfo(this.refInfo!)
        const kindLabel = info.kind === 'skill' ? cur.t('talk.skill') : cur.t('talk.program')
        showChipHover(chip, referenceHoverContent({ ...info, kindLabel }, cur.t), cur.colors)
      }
      const hide = () => hideChipHover(chip)
      chip.addEventListener('mouseenter', show)
      chip.addEventListener('mouseleave', hide)
    } else if (this.kind === 'mention') {
      const show = () => {
        const cur = this.runtimeRef.current
        const raw = this.sentence.startsWith('@') ? this.sentence.slice(1) : this.sentence
        const found = cur.mentions.find(m => m.spell === raw && m.name === this.parts.name)
          ?? cur.mentions.find(m => m.name === this.parts.name)
        const worker = found?.worker ?? this.worker
        if (!worker) return
        const kindLabel = '@' + cur.t('talk.worker')
        showChipHover(chip, workerHoverContent(worker, kindLabel, cur.t), cur.colors)
      }
      const hide = () => hideChipHover(chip)
      chip.addEventListener('mouseenter', show)
      chip.addEventListener('mouseleave', hide)
    } else if (this.kind === 'image') {
      const show = () => {
        const cur = this.runtimeRef.current
        const n = this.attachment!.n
        const att = cur.attachments.find(a => a.kind === 'image' && a.n === n)
        const img = att && att.kind === 'image' ? att : undefined
        const content: HoverCardContent = imageHoverContent({
          noun: cur.t('talk.image.kind'),
          n,
          raw: this.attachment!.raw,
          src: img?.data ? `data:${img.mime};base64,${img.data}` : undefined,
          name: img?.name,
          size: img?.size,
        }, cur.t)
        showChipHover(chip, content, cur.colors)
      }
      const hide = () => hideChipHover(chip)
      chip.addEventListener('mouseenter', show)
      chip.addEventListener('mouseleave', hide)
    } else if (this.kind === 'file') {
      const show = () => {
        const cur = this.runtimeRef.current
        const n = this.attachment!.n
        const att = cur.attachments.find(a => a.kind === 'file' && a.n === n)
        const file = att && att.kind === 'file' ? att : undefined
        const content: HoverCardContent = fileHoverContent({
          n,
          raw: this.attachment!.raw,
          name: file?.name,
          path: file?.path,
          size: file?.size,
        }, cur.t)
        showChipHover(chip, content, cur.colors)
      }
      const hide = () => hideChipHover(chip)
      chip.addEventListener('mouseenter', show)
      chip.addEventListener('mouseleave', hide)
    }
    return chip
  }

  destroy(dom: HTMLElement) {
    hideChipHover(dom, true)
  }
}

function scanPlaceholders(view: EditorView, runtimeRef: RuntimeRef): DecorationSet {
  const rt = runtimeRef.current
  const builder = new RangeSetBuilder<Decoration>()
  for (const { from, to } of view.visibleRanges) {
    const text = view.state.doc.sliceString(from, to)
    for (const hit of placeholderHits(text, rt.mentions)) {
      const seg = hit.seg
      let widget: PlaceholderWidget
      if (seg.type === 'ref') {
        const kindLabel = seg.kind === 'skill' ? rt.t('talk.skill') : rt.t('talk.program')
        const info = resolveReferenceInfo({
          ...(referenceBySentence(seg.sentence) ?? {}),
          kind: seg.kind,
          kindLabel,
          name: seg.name,
          meta: seg.meta,
          worker: seg.worker,
          sentence: seg.sentence,
        })
        widget = new PlaceholderWidget('ref', { kindLabel, name: seg.name, meta: seg.meta }, seg.sentence, info, null, null, runtimeRef)
      } else if (seg.type === 'mention') {
        const kindLabel = '@' + rt.t('talk.worker')
        widget = new PlaceholderWidget('mention', { kindLabel, name: seg.name }, seg.raw, null, null, seg.worker ?? null, runtimeRef)
      } else {
        const kindLabel = seg.type === 'image' ? rt.t('talk.image.kind') : rt.t('talk.file.kind')
        widget = new PlaceholderWidget(
          seg.type,
          { kindLabel, name: `#${seg.n}` },
          seg.raw,
          null,
          { noun: seg.noun, n: seg.n, raw: seg.raw },
          null,
          runtimeRef,
        )
      }
      builder.add(from + hit.start, from + hit.end, Decoration.replace({ widget }))
    }
  }
  return builder.finish()
}

function placeholderPlugin(runtimeRef: RuntimeRef) {
  return ViewPlugin.fromClass(
    class {
      decorations: DecorationSet
      constructor(view: EditorView) { this.decorations = scanPlaceholders(view, runtimeRef) }
      update(u: ViewUpdate) {
        if (u.docChanged || u.viewportChanged) this.decorations = scanPlaceholders(u.view, runtimeRef)
      }
    },
    { decorations: (v) => v.decorations },
  )
}

function placeholderExtensions(runtimeRef: RuntimeRef): Extension[] {
  const plugin = placeholderPlugin(runtimeRef)
  return [
    plugin,
    // A placeholder chip is one unit: arrows step over it and Backspace removes
    // the whole token instead of editing its hidden text.
    EditorView.atomicRanges.of((view) => view.plugin(plugin)?.decorations ?? Decoration.none),
  ]
}

// Vertical padding inside the editor: half a line of breathing room above the
// first line and the same below the last. It lives on the editor (outside the
// scroller), so it stays visible once the content scrolls.
const CONTENT_PAD_TOP = 12
const CONTENT_PAD_BOTTOM = 12

const MarkdownComposer = forwardRef<MarkdownComposerHandle, MarkdownComposerProps>(
  function MarkdownComposer({ value, onChange, onKeyDown, onPaste, onFocus, placeholder, height, fontSize, minHeight, maxHeight, rightInset = 0, colors, mentions = [], attachments = [], t }, ref) {
    const hostRef = useRef<HTMLDivElement>(null)
    // Non-editable focus sink for normal mode. It must be a SIBLING of the
    // CodeMirror editor, not an ancestor: WebKit routes a printable key typed
    // on an ancestor of a contenteditable into that editable, which yanked
    // focus back into the composer on the first normal-mode key.
    const sinkRef = useRef<HTMLDivElement>(null)
    const viewRef = useRef<EditorView | null>(null)
    // Set while the parent's draft rewrite is being applied to the editor.
    // That dispatch is not user typing, so it must not round-trip through
    // onChange (which would re-detect a just-inserted @ or / token and reopen
    // the picker that the commit just closed).
    const syncingRef = useRef(false)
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

    const runtimeRef = useRef<ComposerRuntime>({ colors, t, mentions, attachments })
    runtimeRef.current = { colors, t, mentions, attachments }

    const themeSlot = useRef(new Compartment()).current
    const placeholderSlot = useRef(new Compartment()).current

    useImperativeHandle(ref, () => ({
      focus: () => viewRef.current?.focus(),
      blur: () => {
        const view = viewRef.current
        if (!view) return
        // Blur the contenteditable AND park DOM focus on a non-editable
        // sibling sink outside the editor subtree. WKWebView can keep native
        // editing focus on `.blur()` falling back to document.body; focusing a
        // sibling (tabIndex -1) makes WebKit actually surrender editing focus
        // without forwarding the next printable key back into the editor.
        view.contentDOM.blur()
        // WebKit follows the DOM selection when routing the next printable
        // key: leaving a range inside the contenteditable lets WKWebView pull
        // focus straight back into the composer on the first normal-mode key
        // (CodeMirror keeps its own selection state and restores it on focus).
        window.getSelection()?.removeAllRanges()
        sinkRef.current?.focus({ preventScroll: true })
      },
      getCaret: () => viewRef.current?.state.selection.main.head ?? 0,
      setCaret: (pos) => {
        const view = viewRef.current
        if (!view) return
        // A deferred (rAF) caret move can arrive after the draft changed or
        // cleared; clamp so CodeMirror never rejects an out-of-range selection.
        const at = Math.max(0, Math.min(pos, view.state.doc.length))
        view.dispatch({ selection: { anchor: at } })
        view.focus()
      },
      getHeight: () => hostRef.current?.offsetHeight ?? 0,
      setHeight: (height) => {
        const host = hostRef.current
        if (host) host.style.height = `${height}px`
      },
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
            placeholderSlot.of(placeholderExtensions(runtimeRef)),
            themeSlot.of(composerTheme(colors, rightInset, fontSize)),
            EditorView.updateListener.of((update) => {
              if (update.docChanged && !syncingRef.current) {
                let insertedText = ''
                update.changes.iterChanges((_fromA, _toA, _fromB, _toB, inserted) => {
                  insertedText += inserted.toString()
                })
                onChangeRef.current(
                  update.state.doc.toString(),
                  update.state.selection.main.head,
                  { insertedText },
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
      syncingRef.current = true
      try {
        view.dispatch({
          changes: { from: 0, to: view.state.doc.length, insert: value },
          selection: { anchor: head },
        })
      } finally {
        syncingRef.current = false
      }
    }, [value])

    useEffect(() => {
      viewRef.current?.dispatch({
        effects: themeSlot.reconfigure(composerTheme(colors, rightInset, fontSize)),
      })
    }, [colors, rightInset, fontSize, themeSlot])

    const mentionKey = mentions.map(m => m.spell + '\u0000' + m.name).join('\u0001')
    useEffect(() => {
      viewRef.current?.dispatch({
        effects: placeholderSlot.reconfigure(placeholderExtensions(runtimeRef)),
      })
    }, [colors, t, mentionKey, placeholderSlot])

    // In auto mode the editor grows with the draft up to maxHeight; the CSS
    // variables below carry that cap and the default content height into the
    // CodeMirror theme. Once the grip sets an explicit height, the box is
    // fixed and the content minimum becomes 100% so clicks anywhere focus it.
    const auto = height === null
    return (
      <div style={{ position: 'relative', width: '100%', overflow: 'hidden' }}>
        <div
          ref={sinkRef}
          tabIndex={-1}
          className="niq-composer-sink"
          aria-hidden="true"
          style={{
            position: 'absolute', left: 0, top: 0, width: 1, height: 1,
            opacity: 0, pointerEvents: 'none', outline: 'none',
          }}
        />
        <div
          ref={hostRef}
          style={{
            width: '100%',
            height: auto ? undefined : height,
            outline: 'none',
            overflow: 'hidden',
            ['--niq-composer-max' as string]: auto ? `${maxHeight}px` : 'none',
            ['--niq-composer-content-min' as string]: auto
              ? `${Math.max(0, minHeight - CONTENT_PAD_TOP - CONTENT_PAD_BOTTOM)}px`
              : '100%',
          } as CSSProperties}
        />
        {/* Painted beside the editor, not as a CodeMirror inline widget: a
            wrapped placeholder inside the empty line expands that line box,
            which made the native caret as tall as every wrapped placeholder
            line. This overlay wraps normally without touching the caret. */}
        {value.length === 0 && (
          <div
            aria-hidden="true"
            style={{
              position: 'absolute',
              top: CONTENT_PAD_TOP,
              left: 0,
              right: rightInset,
              pointerEvents: 'none',
              userSelect: 'none',
              color: colors.textDimmed,
              fontSize,
              lineHeight: 1.5,
              overflowWrap: 'break-word',
            }}
          >
            {placeholder}
          </div>
        )}
      </div>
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
      // Placeholder chips carry their own shared inline style (see
      // placeholderChipStyle.ts); only cursor affordance lives in the theme.
      '.cm-placeholder-token': { cursor: 'default' },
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
