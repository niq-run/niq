import { useState, useRef, useEffect, useMemo, useCallback, type CSSProperties } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import PickerDropdown, { type PickerOption } from './PickerDropdown'
import WorkerPickerModal from './WorkerPickerModal'
import ChevronButton from './ChevronButton'
import MarkdownComposer, { type MarkdownComposerHandle } from './MarkdownComposer'
import { uploadFile } from '../services/api'
import { isDesktopShell, readDesktopPaste } from '../services/desktop'
import { isTalkPartnerType, type StagedAttachment, type WorkerInfo } from '../types'
import { mentionsIn, leadingMentions, mergeTargets, mentionName } from './talk-utils'

// Attachment limits: images ride inline as base64, files go through
// /api/upload and only their path enters the input.
const MAX_ATTACHMENTS = 4
const MAX_IMAGE_BYTES = 5 * 1024 * 1024
// Images above this edge length are downscaled before embedding — the
// useful resolution ceiling of mainstream vision models, and a large win
// for event/snapshot size.
const IMAGE_MAX_DIM = 1568
const IMAGE_JPEG_QUALITY = 0.85

// ── Input box size ──
// Where the user's chosen input-box height is kept, so it survives reloads
// and the conversation switches that remount the talk view's input.
const BOX_HEIGHT_KEY = 'niq-talk-input-height'
// The input box's size: the height the user settled on (null = the
// textarea's natural 3-row size) and whether the tall expand preset is on.
interface BoxState {
  h: number | null
  expanded: boolean
}
// The shortest the box may get — about two lines of text.
const MIN_BOX_H = 56
// The room the layout needs besides the input box: the page header, the
// panel's own chrome (grip strip, action row, padding) and a usable slice
// of the conversation above.
const RESERVED_H = 240
// The tallest the box may get, so the conversation never disappears.
function maxBoxHeight(): number {
  const h = typeof window !== 'undefined' ? window.innerHeight : 800
  return Math.max(MIN_BOX_H, h - RESERVED_H)
}
// The expand preset: a fairly tall box, but never more than the room the
// layout can spare.
function expandedBoxHeight(): number {
  const h = typeof window !== 'undefined' ? window.innerHeight : 800
  return Math.round(Math.min(maxBoxHeight(), h * 0.45))
}

// Recursively read a directory entry into a flat list of File objects. A
// dropped/pasted folder shows up as a directory entry, not a File, so we walk
// it with the File System API (webkitGetAsEntry) and collect every file inside
// (preserving each file's own name; nested paths are flattened — the upload
// endpoint stores files flat in the project's upload dir anyway).
async function filesFromEntry(entry: FileSystemEntry, out: File[] = []): Promise<File[]> {
  if (entry.isFile) {
    const fe = entry as FileSystemFileEntry
    try {
      const f = await new Promise<File>((res, rej) => fe.file(res, rej))
      out.push(f)
    } catch { /* unreadable file: skip */ }
    return out
  }
  if (entry.isDirectory) {
    const reader = (entry as FileSystemDirectoryEntry).createReader()
    // readEntries returns in batches; loop until it reports none left.
    for (;;) {
      const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej))
      if (batch.length === 0) break
      for (const child of batch) await filesFromEntry(child, out)
    }
  }
  return out
}

// Collect every File from a drop or paste payload, expanding folder items via
// their directory entries. Falls back to the plain file list when the modern
// entry API is unavailable — and also when it yields nothing, because a webview
// may hand a pasted file over as a "file promise" that getAsFile() cannot
// resolve while `files` still holds it.
async function filesFromTransfer(items: DataTransferItemList | undefined, files: FileList | null): Promise<File[]> {
  const out: File[] = []
  if (items && items.length) {
    for (const item of Array.from(items)) {
      if (item.kind !== 'file') continue
      if (typeof (item as any).webkitGetAsEntry === 'function') {
        const entry = (item as any).webkitGetAsEntry() as FileSystemEntry | null
        if (entry) { await filesFromEntry(entry, out); continue }
      }
      const f = item.getAsFile()
      if (f) out.push(f)
    }
    if (out.length) return out
  }
  return files ? Array.from(files) : out
}

// The async clipboard, for pastes whose DataTransfer carries no usable file:
// macOS WKWebView (the desktop shell) hands a pasted picture over as a file
// promise, so `clipboardData` has the type but no File. Reading it back is the
// only way to get the bytes. Anything non-text counts: images stage inline,
// other kinds upload like a dropped file. Failures are silent — an unavailable
// API or a denied permission just means the paste does nothing, as before.
async function readClipboardFiles(): Promise<File[]> {
  const clip = globalThis.navigator?.clipboard as (Clipboard & { read?: () => Promise<ClipboardItem[]> }) | undefined
  if (!clip || typeof clip.read !== 'function') return []
  try {
    const items = await clip.read()
    const out: File[] = []
    for (const item of items) {
      for (const type of item.types) {
        if (type.startsWith('text/')) continue
        const blob = await item.getType(type)
        const ext = (type.split('/')[1] || 'bin').replace(/\+.*$/, '')
        out.push(new File([blob], 'pasted.' + ext, { type }))
      }
    }
    return out
  } catch {
    return []
  }
}

interface TalkInputProps {
  talkPartner: string
  input: string
  inputMode: string
  onInputChange: (v: string) => void
  onSend: () => void
  onAbort: () => void
  onModeChange: (m: string) => void
  workers: WorkerInfo[]
  archived: Set<string>
  mentionKey: number
  // The message's target set (its own state, owned by App): the worker selector
  // seeds it, the recipient picker edits it. Never written into the draft.
  targets: string[]
  onTargetsChange: (next: string[]) => void
  isMobile: boolean
  // Attachments staged for the next send: pasted/picked images (inline
  // base64) and uploaded files (referenced by path).
  attachments: StagedAttachment[]
  // Accepts either a full list or an updater fn (the parent's setAttachments)
  // so TalkInput can append atomically without a stale-closure read of the
  // current list.
  onAttachmentsChange: (a: StagedAttachment[] | ((prev: StagedAttachment[]) => StagedAttachment[])) => void
  // Called when the input box gains focus — App trims the list so typing is
  // crisp even if it had grown large while following.
  onFocus?: () => void
  // Keep the composer's text and controls inside the same column as the
  // messages above (the talk view's column cap, centred mode included).
  contentWidth?: string
  // The panel height that puts the composer's top border on the sidebar's
  // divider, reported by the sidebar. Used as the default box height (and the
  // height a double-click resets to); undefined when there is no such divider.
  defaultPanelHeight?: number
}

export default function TalkInput({ talkPartner, input, inputMode, onInputChange, onSend, onAbort, onModeChange, workers, archived, mentionKey, targets, onTargetsChange, isMobile, attachments, onAttachmentsChange, onFocus, contentWidth, defaultPanelHeight }: TalkInputProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const composerRef = useRef<MarkdownComposerHandle>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  // The @mention picker is the only picker the input opens: it addresses the
  // message to one or more workers. There is no "target"/broadcast mode — a
  // send always needs at least one recipient.
  // Which list the open picker edits:
  //   'text'   — the @token being typed; a pick rewrites the draft (that is how
  //              a typed mention is completed).
  //   'target' — opened from the recipient chip; a pick edits the recipient set
  //              (the same set the sidebar checkboxes drive) and leaves the
  //              draft alone, so choosing who to address never puts text in the
  //              box.
  const [pickerFor, setPickerFor] = useState<'text' | 'target'>('text')
  const [pickerOpen, setPickerOpen] = useState(false)
  // Live query for the worker picker's search box (seeded from the @token being
  // typed); used to filter the dropdown.
  const [pickerQuery, setPickerQuery] = useState('')
  const [mentionIndex, setMentionIndex] = useState(0)
  const [modeOpen, setModeOpen] = useState(false)
  // The expanded recipient picker: the chip's dropdown is compact, so a long
  // fleet gets the same centered dialog shape as the sidebar's selector. Both
  // edit the same recipient set.
  const [targetModalOpen, setTargetModalOpen] = useState(false)
  const [uploading, setUploading] = useState(0)
  const [attachNote, setAttachNote] = useState('')
  // Drag-and-drop: tracks whether a file is being dragged over the input so
  // the drop target is visibly highlighted. dragDepth counts enter/leave to
  // survive drag events bubbling over child elements.
  const [dragging, setDragging] = useState(false)
  const dragDepth = useRef(0)
  // ── Input box height ──
  // The textarea starts at its default 3-row size (h === null). The user can
  // drag the panel's top edge to give it more room, or hit the expand button
  // to jump it to a tall preset.
  //
  // The user's adjustment is the default from then on: it is persisted, so
  // the box keeps the height they chose across reloads and across the
  // conversation switches that remount the talk view's input.
  const [boxState, setBoxState] = useState<BoxState>(() => {
    try {
      const raw = localStorage.getItem(BOX_HEIGHT_KEY)
      const s = raw ? JSON.parse(raw) as BoxState : null
      if (s && (s.h === null || (Number.isFinite(s.h) && s.h > 0))) {
        return { h: s.h, expanded: !!s.expanded }
      }
    } catch { /* ignore: unreadable or private-mode storage */ }
    return { h: null, expanded: false }
  })
  // Persist on every change but a drag: a drag writes to localStorage only
  // once, when the pointer is released.
  const saveBox = (s: BoxState, persist = true) => {
    setBoxState(s)
    if (!persist) return
    try { localStorage.setItem(BOX_HEIGHT_KEY, JSON.stringify(s)) } catch { /* ignore */ }
  }
  // Double-click collapses the composer to the sidebar-aligned default even
  // when the draft is long (the content then scrolls). The flag lasts until
  // the next edit, when auto-growth takes over again.
  const [collapsedToDefault, setCollapsedToDefault] = useState(false)
  // Live drag state: the pointer position the drag started at and the box
  // height at that moment (the new height is derived from the pointer delta).
  const resizeRef = useRef<{ startY: number; startH: number; h: number } | null>(null)
  // Highest image reference number handed out in this draft. Reset with the
  // attachment list (a send clears both).
  const imageSeqRef = useRef(0)
  // Running staged-attachment count (attachments.length is the prop, which
  // is stale inside an async addFiles loop — a folder drop must cap against
  // what's already committed, not the value at render time).
  const stagedCountRef = useRef(attachments.length)
  // Align the running count whenever the committed list moves independently
  // of stage/removeAttachment — e.g. a send clears attachments directly in
  // the parent.
  const lastPropCount = useRef(attachments.length)
  if (lastPropCount.current !== attachments.length) {
    lastPropCount.current = attachments.length
    stagedCountRef.current = attachments.length
    // A cleared list is a sent message: the next draft numbers from #1 again.
    if (attachments.length === 0) imageSeqRef.current = 0
  }

  // Talk partners: workers that consume worker.input — reason, and niq bridges. These are the mentionable / targetable workers in the
  // input.
  const partners = useMemo(() => workers.filter(w => isTalkPartnerType(w.type)), [workers])

  // ── Attachments ──
  const stage = (a: StagedAttachment) => {
    // Functional update: addFiles stages multiple files in one async pass,
    // and each call must append to the latest list — not the `attachments`
    // prop captured when this render's closure was created (which would
    // clobber earlier appends and show only the last file).
    onAttachmentsChange(prev => [...prev, a])
    stagedCountRef.current += 1
    setAttachNote('')
  }

  const readAsDataURL = (file: File | Blob) =>
    new Promise<string>((resolve, reject) => {
      const r = new FileReader()
      r.onload = () => resolve(r.result as string)
      r.onerror = () => reject(r.error)
      r.readAsDataURL(file)
    })

  const loadImage = (url: string) =>
    new Promise<HTMLImageElement>((resolve, reject) => {
      const img = new Image()
      img.onload = () => resolve(img)
      img.onerror = reject
      img.src = url
    })

  const canvasToDataURL = (canvas: HTMLCanvasElement, mime: string, quality?: number) =>
    new Promise<string>((resolve, reject) => {
      canvas.toBlob(
        (blob) => {
          if (!blob) { reject(new Error('canvas encode failed')); return }
          const r = new FileReader()
          r.onload = () => resolve(r.result as string)
          r.onerror = () => reject(r.error)
          r.readAsDataURL(blob)
        },
        mime,
        quality,
      )
    })

  // compressImage shrinks a picked/pasted image before it rides inline:
  // downscale past IMAGE_MAX_DIM, re-encode (JPEG q0.85 for non-PNG; PNG
  // keeps its alpha and only falls back to JPEG if still over the cap).
  // Already-small images pass through untouched.
  const compressImage = async (file: File): Promise<{ data: string; mime: string; bytes: number }> => {
    const url = await readAsDataURL(file)
    const img = await loadImage(url)
    const scale = Math.min(1, IMAGE_MAX_DIM / Math.max(img.naturalWidth, img.naturalHeight))
    if (scale === 1 && file.size <= MAX_IMAGE_BYTES) {
      return { data: url.split(',')[1] || '', mime: file.type, bytes: file.size }
    }

    const keepPng = file.type === 'image/png'
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(img.naturalWidth * scale))
    canvas.height = Math.max(1, Math.round(img.naturalHeight * scale))
    const ctx = canvas.getContext('2d')!
    if (!keepPng) {
      // JPEG has no alpha: fill white before drawing.
      ctx.fillStyle = '#fff'
      ctx.fillRect(0, 0, canvas.width, canvas.height)
    }
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height)

    if (keepPng) {
      const pngURL = await canvasToDataURL(canvas, 'image/png')
      const bytes = Math.round((pngURL.length - pngURL.indexOf(',')) * 0.75)
      if (bytes <= MAX_IMAGE_BYTES) {
        return { data: pngURL.split(',')[1] || '', mime: 'image/png', bytes }
      }
      // Still too big: flatten onto white and encode as JPEG.
      ctx.fillStyle = '#fff'
      ctx.fillRect(0, 0, canvas.width, canvas.height)
      ctx.drawImage(img, 0, 0, canvas.width, canvas.height)
    }
    const url2 = await canvasToDataURL(canvas, 'image/jpeg', IMAGE_JPEG_QUALITY)
    return { data: url2.split(',')[1] || '', mime: 'image/jpeg', bytes: Math.round((url2.length - url2.indexOf(',')) * 0.75) }
  }

  // Next reference number for a staged image. The draft keeps a "[图片 #n]"
  // token at the caret where the picture was pasted, and the chip above the box
  // carries the same number, so several pictures stay tellable apart.
  const nextImageNo = () => {
    let max = imageSeqRef.current
    for (const a of attachments) if (a.kind === 'image' && (a.n ?? 0) > max) max = a.n ?? 0
    imageSeqRef.current = max + 1
    return max + 1
  }

  // addFiles stages picked/pasted files: images inline as base64 (capped),
  // everything else via the upload endpoint (path reference).
  const addFiles = async (files: FileList | File[]) => {
    for (const f of Array.from(files)) {
      if (stagedCountRef.current >= MAX_ATTACHMENTS) {
        setAttachNote(t('talk.attach.tooMany'))
        return
      }
      if (f.type.startsWith('image/')) {
        try {
          const { data, mime, bytes } = await compressImage(f)
          if (bytes > MAX_IMAGE_BYTES) {
            setAttachNote(t('talk.attach.tooLarge'))
            continue
          }
          const n = nextImageNo()
          stage({ id: crypto.randomUUID(), kind: 'image', name: f.name, mime, data, size: bytes, n })
          // Leave the reference where the caret was: the picture itself lives in
          // the chip, the token marks its place in the sentence.
          composerRef.current?.insertText(t('talk.image.token', { n }) + ' ')
        } catch {
          setAttachNote(t('talk.attach.uploadFailed'))
        }
      } else {
        setUploading(n => n + 1)
        try {
          const res = await uploadFile(f)
          stage({ id: crypto.randomUUID(), kind: 'file', name: res.name, path: res.path, size: res.size })
        } catch (e) {
          setAttachNote((e as Error)?.message || t('talk.attach.uploadFailed'))
        } finally {
          setUploading(n => n - 1)
        }
      }
    }
  }

  const removeAttachment = (id: string) => {
    const gone = attachments.find(a => a.id === id)
    onAttachmentsChange(prev => prev.filter(a => a.id !== id))
    // Drop the draft's token with the chip, or the message would reference a
    // picture it no longer carries.
    if (gone?.kind === 'image' && gone.n) {
      const token = t('talk.image.token', { n: gone.n })
      if (input.includes(token)) {
        onInputChange(input.replace(token + ' ', '').replace(token, ''))
      }
    }
    setAttachNote('')
    stagedCountRef.current = Math.max(0, stagedCountRef.current - 1)
  }

  const handleChange = (val: string, cursorPos: number) => {
    if (collapsedToDefault) setCollapsedToDefault(false)
    onInputChange(val)

    // Detect if we're typing an @mention. The token runs to the next space
    // rather than over the id charset: a mention may be a display name (Chinese,
    // punctuation), and only the pick's own name list can tell how much of it is
    // the name.
    const beforeCursor = val.slice(0, cursorPos)
    const atMatch = beforeCursor.match(/@([^\s@]*)$/)
    if (atMatch) {
      setPickerFor('text')
      setPickerOpen(true)
      setPickerQuery(atMatch[1].toLowerCase())
      setMentionIndex(0)
    } else {
      setPickerOpen(false)
    }
  }

  // mentioned is the @-addressed workers present in the input, in
  // first-appearance order. They are the message's recipients, so the chip can
  // show exactly who will receive it and the picker can check them off.
  const mentioned = useMemo(() => mentionsIn(input, partners), [input, partners])

  // Recipients: the target set plus whatever the draft @-mentions. Typing an @
  // appends to the set (de-duplicated) instead of replacing it, so the chip
  // always shows the full set the message will go to.
  const typedTargets = mentioned
  const recipients = mergeTargets(targets, typedTargets)
  // What the picker's checkmarks reflect: a typed mention being completed, or
  // the recipient set the chip edits (target set plus typed mentions).
  const checkedTargets = pickerFor === 'target' ? recipients : typedTargets

  // A send with nobody addressed is refused, and saying why needs somewhere
  // visible: the Send button can carry a hover tooltip, but Enter has no hover,
  // so the refusal also flashes a strip next to the recipient chip.
  const [noTargetHint, setNoTargetHint] = useState(false)
  const noTargetTimer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(noTargetTimer.current), [])
  const flashNoTarget = useCallback(() => {
    setNoTargetHint(true)
    window.clearTimeout(noTargetTimer.current)
    noTargetTimer.current = window.setTimeout(() => setNoTargetHint(false), 2600)
  }, [])

  // insertMention puts "@name " at the caret — the display name when the worker
  // has one, so the draft reads with the name the reader knows. A trailing
  // "@query" being typed is replaced by the pick; otherwise (chip pick on an
  // already-complete token) it simply inserts at the caret, so picks accumulate
  // into a multi-mention.
  const insertMention = (id: string) => {
    const w = partners.find(p => p.id === id)
    const name = w ? mentionName(w) : id
    const cursorPos = composerRef.current?.getCaret() ?? input.length
    const beforeCursor = input.slice(0, cursorPos)
    const afterCursor = input.slice(cursorPos)
    const atMatch = beforeCursor.match(/^(.*)@[^\s@]*$/)
    const head = atMatch ? atMatch[1] : beforeCursor
    // Keep one space between existing text and the inserted mention.
    const sep = head && !/\s$/.test(head) ? ' ' : ''
    const prefix = head + sep + '@' + name + ' '
    onInputChange(prefix + afterCursor)
    requestAnimationFrame(() => composerRef.current?.setCaret(prefix.length))
  }

  // removeMention takes one addressee back out (the picker row toggles). The
  // draft may hold the display name, the id, or both across edits, so every
  // spelling is removed. A mention ends at whitespace or at sentence
  // punctuation — "@ops." is ops followed by a period.
  const removeMention = (id: string) => {
    const w = partners.find(p => p.id === id)
    const spellings = new Set([w ? mentionName(w) : id, id])
    let next = input
    for (const sp of spellings) {
      const token = sp.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
      next = next.replace(new RegExp('(^|\\s)@' + token + '(?=$|[\\s,.;:!?，。；：！？])', 'g'), '$1')
    }
    onInputChange(next.trimStart())
  }

  // Removing a recipient takes it out of every place it lives — the target set
  // and the draft — so one uncheck really drops it (a worker can be both in the
  // target set and @-typed into the draft).
  const removeTarget = (id: string) => {
    if (targets.includes(id)) onTargetsChange(targets.filter(x => x !== id))
    if (mentioned.includes(id)) removeMention(id)
  }

  // Adding one extends the target set only — it does not touch the sidebar
  // selector's range, which is a different thing (what you are watching).
  const addTarget = (id: string) => {
    if (!targets.includes(id)) onTargetsChange([...targets, id])
  }

  // Commit a picker selection. Completing a typed mention rewrites the draft;
  // picking a recipient edits the target set instead. Enter commits without
  // toggling, a click toggles.
  const commitPicker = (id: string, toggle = true) => {
    if (pickerFor === 'target') {
      if (checkedTargets.includes(id)) {
        if (toggle) removeTarget(id)
      } else {
        addTarget(id)
      }
    } else if (toggle && mentioned.includes(id)) {
      removeMention(id)
    } else if (!mentioned.includes(id)) {
      insertMention(id)
    }
    setPickerOpen(false)
    setPickerQuery('')
  }

  // Toggle one recipient in place, without closing anything: the expanded
  // dialog stays open while several workers are checked. Removing takes the id
  // out of both the target set and the draft (one uncheck really drops it);
  // adding extends the target set only.
  const toggleRecipient = (id: string) => {
    if (recipients.includes(id)) removeTarget(id)
    else addTarget(id)
  }

  // Called by the composer before CodeMirror's own key handling. Returning
  // true means the composer consumes the key (and prevents the editor's
  // default), so Enter can send while Shift+Enter still reaches markdown's
  // list-continuation command.
  const handleKeyDown = (e: KeyboardEvent): boolean => {
    // IME composition: keys (esp. Enter to confirm pinyin) must not trigger
    // send or mention navigation while composing.
    const composing = e.isComposing || e.keyCode === 229

    if (pickerOpen && !composing) {
      // Use the same pickable set the dropdown renders (archived/suspended
      // reason workers excluded), so Enter commits exactly the highlighted row.
      const list = pickerWorkers
      // Arrow/ctrl+n/p cycle through the options (wrapping at both ends).
      if (list.length > 0) {
        const n = list.length
        if ((e.ctrlKey && e.key.toLowerCase() === 'n') || e.key === 'ArrowDown') {
          setMentionIndex(i => (i + 1) % n)
          return true
        }
        if ((e.ctrlKey && e.key.toLowerCase() === 'p') || e.key === 'ArrowUp') {
          setMentionIndex(i => (i - 1 + n) % n)
          return true
        }
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        if (list.length > 0) {
          // Commit the highlighted row, clamped into the list: the options
          // narrow as the query grows, and a highlight left over from a longer
          // list must still land on a real row (that is why Enter used to look
          // like it did nothing).
          const idx = Math.min(Math.max(mentionIndex, 0), list.length - 1)
          commitPicker(list[idx].id, false)
          return true
        }
      }
      if (e.key === 'Escape') {
        setPickerOpen(false)
        return true
      }
    }
    // Backspace on an empty draft walks up into the staged attachments: the
    // chips sit above the editor, so once there is no text left the key goes on
    // into them (newest first), instead of doing nothing. A staged image's own
    // "[Image #n]" reference token does not count as text.
    const attachmentTokens = attachments.map(a => a.kind === 'image' && a.n ? t('talk.image.token', { n: a.n }) : '')
    const draftText = attachmentTokens.reduce((s, tok) => (tok ? s.split(tok).join('') : s), input).trim()
    if (e.key === 'Backspace' && !composing && draftText === '' && attachments.length > 0) {
      removeAttachment(attachments[attachments.length - 1].id)
      return true
    }
    if (e.key === 'Enter' && !e.shiftKey && !composing) {
      // Nothing addressed means nothing to send: say so instead of swallowing
      // the keystroke. (An addressed but empty draft is just a no-op.)
      if (recipients.length === 0) {
        flashNoTarget()
        return true
      }
      if (canSend) onSend()
      return true
    }
    return false
  }

  // Close the picker on a click outside.
  useEffect(() => {
    const handler = () => { setPickerOpen(false); setModeOpen(false) }
    window.addEventListener('click', handler)
    return () => window.removeEventListener('click', handler)
  }, [])

  // Focus the composer when a mention is triggered from outside, and park the
  // caret after the inserted token: the draft is appended at the end, but the
  // editor keeps its old selection when the value changes from outside.
  const lastMentionKey = useRef(0)
  useEffect(() => {
    if (mentionKey === lastMentionKey.current) return
    lastMentionKey.current = mentionKey
    if (mentionKey === 0) return
    composerRef.current?.focus()
    // Synchronous: the editor has already applied the new value by the time
    // this effect runs (child effects run first), so the caret can land at the
    // end of the appended token without waiting a frame.
    composerRef.current?.setCaret(input.length)
  }, [mentionKey, input])

  // Archived or suspended reason workers are not mentionable / targetable.
  const pickableWorkers = useMemo(
    () => partners.filter(w => !archived.has(w.id) && w.state !== 'suspended'),
    [partners, archived],
  )
  // The dropdown's search box matches the display name, the id, the
  // description and the tags; an empty query keeps everything.
  const pickableShown = useMemo(() => {
    const q = pickerQuery.trim().toLowerCase()
    if (!q) return pickableWorkers
    return pickableWorkers.filter(w =>
      w.id.toLowerCase().includes(q) ||
      mentionName(w).toLowerCase().includes(q) ||
      (w.description || '').toLowerCase().includes(q) ||
      (w.tags || []).some(tag => tag.toLowerCase().includes(q)))
  }, [pickableWorkers, pickerQuery])

  // The picker's option list: one flat list, no tag groups. While searching the
  // best hit comes first — exact name, then prefix, then substring — so
  // spelling what you want puts it where the default highlight (and Enter)
  // lands. With no query, the recipients already addressed lead (in the chip's
  // order, so the two line up), then everyone else by display name.
  const pickerWorkers = useMemo(() => {
    const q = pickerQuery.trim().toLowerCase()
    if (q) {
      const rank = (w: WorkerInfo) => {
        const name = mentionName(w).toLowerCase()
        const id = w.id.toLowerCase()
        if (name === q || id === q) return 0
        return name.startsWith(q) || id.startsWith(q) ? 1 : 2
      }
      return pickableShown.slice().sort((a, b) => rank(a) - rank(b))
    }
    const picked = pickerFor === 'target'
      ? checkedTargets.map(id => pickableShown.find(w => w.id === id)).filter((w): w is WorkerInfo => !!w)
      : []
    const pickedIds = new Set(picked.map(w => w.id))
    const rest = pickableShown
      .filter(w => !pickedIds.has(w.id))
      .slice()
      .sort((a, b) => mentionName(a).localeCompare(mentionName(b)))
    return [...picked, ...rest]
  }, [pickableShown, pickerQuery, pickerFor, checkedTargets])

  // Rows read by display name, with the original id right after it when the
  // two differ. No worker type in this list: it is identity metadata nobody
  // picks by, and it crowded the one thing the row is for.
  const pickList: PickerOption[] = pickerWorkers.map(w => ({
    id: w.id,
    label: mentionName(w),
    sublabel: w.label ? w.id : undefined,
    // One line per worker: name + id. The description stays in the tooltip (and
    // in the expanded picker), where it can be read without turning every row
    // into a two-line block.
    hint: w.description,
  }))
  const activeOptionIndex = pickerWorkers.length > 0
    ? Math.min(Math.max(mentionIndex, 0), pickerWorkers.length - 1)
    : -1

  // Recipients: the target set plus whatever the draft @-mentions.
  const body = leadingMentions(input, partners).rest.trim()
  const canSend = recipients.length > 0 && (body !== '' || attachments.length > 0)
  // Chip content: one token per recipient, capped so a big selection cannot
  // stretch the action row (the overflow becomes "+N"). The tooltip always
  // carries the full list.
  const maxTokens = isMobile ? 1 : 2
  const shownTargets = recipients.slice(0, maxTokens)
  const hiddenTargets = recipients.length - shownTargets.length
  // Recipients read by display name (备注名) everywhere: the chip's tokens and
  // its tooltip. The id stays the identity behind them.
  const nameOf = useCallback((id: string) => {
    const w = partners.find(p => p.id === id)
    return w ? mentionName(w) : id
  }, [partners])
  const targetsLabel = recipients.length > 0
    ? recipients.map(id => '@' + nameOf(id)).join(' · ')
    : t('talk.input.noTarget')
  // A recipient appearing (typed @, or a worker checked in the sidebar) answers
  // the refusal hint, so it goes away at once.
  useEffect(() => {
    if (recipients.length > 0) setNoTargetHint(false)
  }, [recipients.length])

  // Input-mode selector options. Descriptions condensed from pkg/reason:
  //   schedule  = level 1 (only when idle; least intrusive)
  //   append    = level 2 (no interrupt; respond promptly next round)
  //   interrupt = level 3 (cancel in-flight reasoning, handle now)
  const modeOptions: PickerOption[] = [
    { id: 'interrupt', label: t('mode.interrupt'), description: t('mode.interrupt.desc'), hint: t('mode.interrupt.hint') },
    { id: 'append', label: t('mode.append'), description: t('mode.append.desc'), hint: t('mode.append.hint') },
    { id: 'schedule', label: t('mode.schedule'), description: t('mode.schedule.desc'), hint: t('mode.schedule.hint') },
  ]
  const currentModeLabel = modeOptions.find(m => m.id === inputMode)?.label ?? inputMode
  // One size for the whole action cluster (attach/stop/mode/send) so they read
  // as one row; slightly larger on phones for a comfortable tap target.
  const actionFont = isMobile ? 15 : 13

  // The mode dropdown is 420px wide on desktop; on phones it must fit the
  // viewport (minus padding) or it overflows the screen.
  const modePickerWidth = Math.min(420, Math.max(280, (typeof window !== 'undefined' ? window.innerWidth : 420) - 24))

  // ── Input box resizing ──
  // The input panel is anchored to the bottom of the talk view, so its height
  // is taken from the conversation above: a taller box means a shorter
  // message list. Heights are the textarea's own pixel height.
  //
  // The draft matches the sidebar items (16px desktop, 19px on a phone).
  const editorFont = isMobile ? fontSizes.xl + 1 : fontSizes.lg
  // Default box height. The sidebar reports the panel height whose top border
  // lands on its divider; subtract the panel's non-editor chrome (action row
  // 30 + bottom padding 12 + top border 1). Without a sidebar divider (mobile,
  // or a non-swapped nav) fall back to the old 3-row box plus the resize band.
  const COMPOSER_CHROME_H = 43
  const editorDefaultH = defaultPanelHeight === undefined
    ? 79 + (isMobile ? 30 : 26)
    // Clamped to the window: an expanded sidebar can report a band taller than
    // the screen, and the reset must still leave the conversation usable.
    : Math.max(MIN_BOX_H, Math.min(maxBoxHeight(), Math.round(defaultPanelHeight - COMPOSER_CHROME_H)))
  // The sidebar line is also the drag floor: the box may grow above the
  // default but never be pulled below it.
  const minEditorH = defaultPanelHeight === undefined
    ? MIN_BOX_H
    : Math.max(MIN_BOX_H, editorDefaultH)
  // Content-driven growth stops at eight lines; the scroller takes over after
  // that. Never below the default, and the window's own cap still wins.
  const editorMaxH = Math.max(
    editorDefaultH,
    Math.min(
      Math.round(editorFont * 1.5 * 8 + 24),
      expandedBoxHeight(),
      maxBoxHeight(),
    ),
  )

  // boxState.h is the height the user settled on (null = auto-growth); the
  // expanded flag is the temporary tall preset. collapsedToDefault pins the
  // box to the default even when the draft is longer.
  // Clamped at render time too: a height saved on a big screen must not
  // overflow a smaller one.
  const boxH = collapsedToDefault
    ? editorDefaultH
    : boxState.expanded
      ? Math.max(minEditorH, expandedBoxHeight())
      : boxState.h === null
        ? null
        : Math.max(minEditorH, Math.min(boxState.h, maxBoxHeight()))
  // The expand button is pointless once the box is already at least as tall
  // as the preset — expanding would shrink it. It stays visible while the
  // preset is on, so the box can be collapsed back.
  const showExpand = boxState.expanded || boxH === null || boxH < expandedBoxHeight()

  // Drag the grip: the panel grows upward, so a pointer that moves up makes
  // the box taller. The start height is the textarea's measured height
  // (its natural 3-row size when no explicit height is set yet).
  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    // Capture the pointer so the drag survives leaving the grip (or the
    // window) and cannot be stolen by a scroll gesture.
    ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
    const startH = composerRef.current?.getHeight() || MIN_BOX_H
    resizeRef.current = { startY: e.clientY, startH, h: startH }
    document.body.style.cursor = 'ns-resize'
    document.body.style.userSelect = 'none'
    // A plain click on the line must not count as a resize (or switch the box
    // out of auto/collapsed mode); only actual movement commits a height.
    let moved = false
    const onMove = (ev: PointerEvent) => {
      if (!moved && Math.abs(ev.clientY - e.clientY) < 3) return
      moved = true
      // The first real movement leaves the collapsed state.
      setCollapsedToDefault(false)
      const st = resizeRef.current
      if (!st) return
      const next = st.startH - (ev.clientY - st.startY)
      const h = Math.round(Math.min(maxBoxHeight(), Math.max(minEditorH, next)))
      // The dragged height is kept in the ref, not read back from state:
      // the last pointermove's setState may not have flushed yet when the
      // pointer is released.
      st.h = h
      // A drag sets the user's own height and leaves the expanded preset.
      // Not persisted here — the drag writes to storage once, when the
      // pointer is released.
      saveBox({ h, expanded: false }, false)
    }
    const onUp = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      document.body.style.cursor = ''
      document.body.style.userSelect = ''
      // Persist the dragged height now that the drag is over.
      const st = resizeRef.current
      if (moved && st) saveBox({ h: st.h, expanded: false })
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }

  // The expand button toggles the tall preset; collapsing returns the box to
  // the height the user had settled on.
  const toggleExpand = () => {
    setCollapsedToDefault(false)
    saveBox({ h: boxState.h, expanded: !boxState.expanded })
  }

  // Double-clicking the line restores the sidebar-aligned default, even when
  // the draft is long — the content scrolls until the next edit re-enables
  // auto-growth.
  const resetBoxHeight = () => {
    setCollapsedToDefault(true)
    saveBox({ h: null, expanded: false })
  }

  const targetChip = (
    <div style={{ position: 'relative', display: 'flex', minWidth: 0, ...(isMobile ? { flexShrink: 1 } : { marginRight: 'auto' }) }}>
        <span
          onClick={(e) => {
            e.stopPropagation()
            // The chip shows the whole recipient set, so the picker edits that
            // set — the draft is only touched to drop a typed mention.
            setPickerFor('target')
            setPickerQuery('')
            setMentionIndex(0)
            setPickerOpen(v => !v)
          }}
          title={recipients.length > 0
            ? t('talk.input.targets.tooltip', { targets: targetsLabel })
            : t('talk.input.noTarget.tooltip')}
          style={{
            display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: actionFont, lineHeight: '20px',
            color: recipients.length > 0 ? colors.accent : colors.textDimmed,
            border: '1px solid ' + (recipients.length > 0 ? colors.accentBorder : colors.border),
            borderRadius: 4, padding: '4px 10px', cursor: 'pointer', userSelect: 'none',
          }}
        >
          {/* Recipients as tokens rather than a comma-separated string. The
              group clips (never wraps) so the mobile button row keeps its
              height; the tooltip lists every recipient. */}
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4, minWidth: 0, overflow: 'hidden' }}>
            {recipients.length === 0 ? (
              <span style={{ whiteSpace: 'nowrap' }}>{t('talk.input.noTarget')}</span>
            ) : (
              <>
                {shownTargets.map(id => (
                  <span
                    key={id}
                    style={{
                      display: 'inline-flex', alignItems: 'center', gap: 1,
                      background: colors.bgChip, borderRadius: 4, padding: '0 6px',
                      lineHeight: '18px', whiteSpace: 'nowrap',
                    }}
                  >
                    <span style={{ color: colors.textDimmed }}>@</span>{nameOf(id)}
                  </span>
                ))}
                {hiddenTargets > 0 && (
                  <span style={{ color: colors.textDimmed, whiteSpace: 'nowrap' }}>+{hiddenTargets}</span>
                )}
              </>
            )}
          </span>
        </span>

        {/* Refusal strip, glued to the chip's right edge: the chip itself says
            "no worker", this says what to do about it. A muted amber (the
            palette's warn tone) reads as attention, not as an error. */}
        {noTargetHint && (
          <span
            style={{
              display: 'inline-flex', alignItems: 'center',
              marginLeft: 6, minWidth: 0, flexShrink: 1,
              fontSize: actionFont, lineHeight: '20px',
              color: colors.warn,
              border: '1px solid ' + colors.warn, borderRadius: 4,
              padding: '4px 10px', userSelect: 'none',
            }}
          >
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {t('talk.input.noTarget.hint')}
            </span>
          </span>
        )}

        {pickerOpen && (
          <div style={{ position: 'absolute', left: 0, bottom: '100%', marginBottom: 4, zIndex: 100 }}>
            <PickerDropdown
              header={pickerFor === 'target' ? '' : t('picker.mention')}
              options={pickList}
              selectedIds={checkedTargets}
              activeIndex={activeOptionIndex}
              onSelect={commitPicker}
              width={isMobile ? 480 : 280}
              onActivate={setMentionIndex}
              onExpand={pickerFor === 'target' ? () => { setPickerOpen(false); setTargetModalOpen(true) } : undefined}
              expandLabel={t('sidebar.workerSelector.expandShort')}
              searchValue={pickerQuery}
              onSearchValueChange={setPickerQuery}
              searchPlaceholder={t('workerPicker.search')}
            />
          </div>
        )}
    </div>
  )

  return (
    <div
      onDragEnter={(e) => {
        if (!e.dataTransfer?.types?.includes('Files')) return
        e.preventDefault()
        dragDepth.current += 1
        setDragging(true)
      }}
      onDragOver={(e) => {
        if (!e.dataTransfer?.types?.includes('Files')) return
        e.preventDefault()
      }}
      onDragLeave={(e) => {
        dragDepth.current = Math.max(0, dragDepth.current - 1)
        if (dragDepth.current === 0) setDragging(false)
      }}
      onDrop={async (e) => {
        e.preventDefault()
        const files = await filesFromTransfer(e.dataTransfer?.items, e.dataTransfer?.files ?? null)
        if (files.length) addFiles(files)
        dragDepth.current = 0
        setDragging(false)
      }}
      // flexShrink 0: a taller input box takes its room from the message
      // list above, never from the input itself.
      style={{ padding: isMobile ? '0 12px' : '0 24px', background: colors.inputBg, borderTop: '1px solid ' + colors.border, position: 'relative', flexShrink: 0, paddingBottom: 'calc(12px + env(safe-area-inset-bottom, 0px))', ...(dragging ? { outline: '2px dashed ' + colors.accent, outlineOffset: -2 } : {}) }}
    >
      {/* Drag overlay: a full-area hint shown while files hover over the
          input, so dropping is discoverable. Sits above the text. */}
      {dragging && (
        <div style={{ position: 'absolute', inset: 0, zIndex: 10, display: 'flex', alignItems: 'center', justifyContent: 'center', background: colors.bgChip, pointerEvents: 'none' }}>
          <span style={{ color: colors.accent, fontSize: fontSizes.md, fontWeight: 600 }}>{t('talk.attach.drop')}</span>
        </div>
      )}

      {/* Invisible resize hot zone along the panel's top border: drag to resize
          or double-click to reset — the grip glyph is gone, the interaction
          stays. */}
      <div
        onPointerDown={startResize}
        onDoubleClick={resetBoxHeight}
        title={t('talk.input.resize.tooltip')}
        style={{
          position: 'absolute', top: -6, left: 0, right: 0, height: 13, zIndex: 2,
          cursor: 'ns-resize', touchAction: 'none', userSelect: 'none',
        }}
      />

      {/* The composer's contents share the messages' column edges, whatever
          width the talk view is set to. */}
      <div style={contentWidth ? { width: '100%', maxWidth: contentWidth, marginLeft: 'auto', marginRight: 'auto' } : undefined}>
      <div style={{ position: 'relative', height: 0 }}>
        {/* Input-size toggle: at the panel's top-right, as before. The editor
            reserves a matching right inset so the first line never runs under
            it (see MarkdownComposer's rightInset). */}
        {showExpand && (
          <ChevronButton
            direction={boxState.expanded ? 'down' : 'up'}
            onClick={toggleExpand}
            title={boxState.expanded ? t('talk.input.collapse.tooltip') : t('talk.input.expand.tooltip')}
            width={isMobile ? 30 : 26}
            height={isMobile ? 22 : 16}
            halo={colors.inputBg}
            style={{ position: 'absolute', top: 6, right: 0, zIndex: 3 }}
          />
        )}
      </div>

      {/* Attachment chips: staged images (thumbnail) and uploaded files
          (name), each removable, plus upload/note status. */}
      {(attachments.length > 0 || uploading > 0 || attachNote) && (
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center', margin: '4px 0' }}>
          {attachments.map(a => (
            <span
              key={a.id}
              title={a.kind === 'file' ? a.path : `${a.name} (${Math.ceil(a.size / 1024)}KB)`}
              style={{
                display: 'inline-flex', alignItems: 'center', gap: 6, padding: '3px 8px',
                border: '1px solid ' + colors.border, borderRadius: 4, background: colors.bgLight,
                fontSize: fontSizes.sm, color: colors.textDim, userSelect: 'none',
              }}
            >
              {a.kind === 'image' ? (
                <img src={`data:${a.mime};base64,${a.data}`} alt={a.name} style={{ width: 28, height: 28, objectFit: 'cover', borderRadius: 4, display: 'block' }} />
              ) : (
                <span>{'📄'}</span>
              )}
              {a.kind === 'image' && a.n && (
                <span style={{ color: colors.accent, flexShrink: 0 }}>{'#' + a.n}</span>
              )}
              <span style={{ maxWidth: 160, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{a.name}</span>
              <span
                onClick={() => removeAttachment(a.id)}
                className="btn-hover"
                style={{ cursor: 'pointer', color: colors.textDimmed, padding: '0 2px', userSelect: 'none' }}
              >
                {'\u2715'}
              </span>
            </span>
          ))}
          {uploading > 0 && (
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: colors.textDimmed, fontSize: fontSizes.sm }}>
              <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
              {t('talk.attach.uploading')}
            </span>
          )}
          {attachNote && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{attachNote}</span>}
        </div>
      )}

      <MarkdownComposer
        ref={composerRef}
        value={input}
        onChange={handleChange}
        onFocus={onFocus}
        onKeyDown={handleKeyDown}
        onPaste={(e) => {
          // Pasted images / files stage as attachments instead of leaking into
          // the text as a path or binary junk. preventDefault must happen
          // synchronously: an await before it lets the browser paste first.
          // Plain text has no file item, so it is left to the native paste.
          const dt = e.clipboardData
          if (!dt) return
          const types = Array.from(dt.types ?? [])
          const hasText = types.includes('text/plain') || types.includes('text/html')
          const maybeFiles = types.includes('Files') ||
            Array.from(dt.items).some(item => item.kind === 'file') ||
            (dt.files?.length ?? 0) > 0
          if (!maybeFiles && hasText) return
          e.preventDefault()
          void (async () => {
            // A pasted folder is expanded via its directory entry so its files
            // upload too.
            let files = await filesFromTransfer(dt.items, dt.files)
            if (files.length === 0) {
              // The event had the type but no bytes (a file promise, as macOS
              // WKWebView delivers). The desktop shell reads the pasteboard
              // natively; a browser falls back to the async clipboard.
              if (isDesktopShell()) {
                const pasted = await readDesktopPaste()
                if (pasted?.files.length) files = pasted.files
              } else {
                files = await readClipboardFiles()
              }
            }
            if (files.length) await addFiles(files)
          })()
        }}
        placeholder={t('talk.input.placeholder')}
        height={boxH}
        fontSize={editorFont}
        minHeight={editorDefaultH}
        maxHeight={editorMaxH}
        rightInset={isMobile ? 48 : 44}
        colors={colors}
      />
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: isMobile ? 4 : 12, rowGap: isMobile ? 4 : 6, justifyContent: 'flex-end', alignItems: 'center' }}>
        {targetChip}
        {/* File picker: non-image files upload to the project's upload dir
            and enter the input as path references. */}
        <input
          ref={fileInputRef}
          type="file"
          multiple
          style={{ display: 'none' }}
          onChange={(e) => { if (e.target.files?.length) addFiles(e.target.files); e.target.value = '' }}
        />
        {/* Attach: text button at the left edge of the right-aligned
            action cluster (stop / mode / send). */}
        <span
          onClick={() => fileInputRef.current?.click()}
          title={t('talk.attach')}
          style={{
            cursor: 'pointer', userSelect: 'none',
            color: colors.textDim, fontSize: actionFont, lineHeight: '20px',
            padding: '4px 10px',
            border: '1px solid ' + colors.border, borderRadius: 4,
          }}
        >
          {t('talk.attach.add')}
        </span>
        {/* Stop sits left of the mode selector, so the mode label — and the
            dropdown anchored to it — stays next to Send on the right. */}
        <button
          onClick={onAbort}
          className="btn-stop"
          style={{
            background: 'none',
            color: colors.textDim,
            border: '1px solid ' + colors.border,
            padding: '4px 10px',
            borderRadius: 4,
            cursor: 'pointer',
            fontSize: actionFont,
            lineHeight: '20px',
          }}
        >
          {t('talk.input.stop')}
        </button>
        <div style={{ position: 'relative', display: 'inline-block' }}>
          <span
            onClick={(e) => { e.stopPropagation(); setModeOpen(v => !v) }}
            title={modeOptions.find(m => m.id === inputMode)?.hint}
            style={{
              display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: actionFont, lineHeight: '20px',
              color: colors.textDim,
              border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 10px',
              cursor: 'pointer', userSelect: 'none',
            }}
          >
            {isMobile ? t('talk.input.mode') : (
              <>
                <span style={{ color: colors.textDim }}>{t('talk.input.mode')}:</span>
                {/* Bright only while the picker is open: a permanently lit
                    label pulled the eye away from the message being typed. */}
                <span style={{ color: modeOpen ? colors.text : colors.textDim }}>{currentModeLabel}</span>
              </>
            )}
          </span>
          {modeOpen && (
            <div style={{ position: 'absolute', right: 0, bottom: '100%', marginBottom: 4, zIndex: 100 }}>
              <PickerDropdown
                header={t('picker.header.mode')}
                options={modeOptions}
                selectedId={inputMode}
                onSelect={(id) => { onModeChange(id); setModeOpen(false) }}
                width={modePickerWidth}
                fitContent
              />
            </div>
          )}
        </div>
        {/* Send needs a recipient and some content. It stays clickable while
            unready — pressing it explains what is missing (a dead button would
            silently swallow the press), and the tooltip says so on hover. */}
        <button
          onClick={() => {
            if (recipients.length === 0) { flashNoTarget(); return }
            if (!canSend) return
            onSend()
          }}
          aria-disabled={!canSend}
          title={canSend ? undefined : recipients.length === 0 ? t('talk.input.send.blocked') : undefined}
          className={canSend ? 'btn-send' : undefined}
          style={{
            background: 'none',
            color: canSend ? colors.text : colors.textDimmed,
            border: '1px solid ' + colors.border,
            padding: '4px 10px',
            borderRadius: 4,
            cursor: canSend ? 'pointer' : 'default',
            fontSize: actionFont,
            lineHeight: '20px',
          }}
        >
          {t('talk.input.send')}
        </button>
      </div>
      </div>
      {targetModalOpen && (
        // The sidebar's expanded picker, reused: same dialog, same search /
        // tag / online filters, and it toggles the same recipient set the
        // dropdown edits.
        <WorkerPickerModal
          title={t('sidebar.workerSelector')}
          workers={pickableWorkers}
          selected={new Set(recipients)}
          onToggle={toggleRecipient}
          onMention={(id) => { setTargetModalOpen(false); insertMention(id) }}
          onClose={() => setTargetModalOpen(false)}
          isMobile={isMobile}
        />
      )}
    </div>
  )
}