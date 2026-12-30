import { memo, useState, useRef, useEffect, useLayoutEffect, useMemo, useCallback, type CSSProperties } from 'react'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import PickerDropdown, { type PickerOption } from '../ui/PickerDropdown'
import CascadePicker, { type CascadeOption, type CascadeSelectContext } from '../ui/CascadePicker'
import { menuListKeyAction } from '../../keyboard/menuKeys'
import SlashMenu, { handleSlashMenuKey, type SlashMenuAnchor, type SlashMenuPage } from './SlashMenu'
import WorkerPickerModal from '../worker/WorkerPickerModal'
import Modal from '../ui/Modal'
import PopupMenu from '../ui/PopupMenu'
import ChevronButton, { GRIP_LENGTH, GRIP_THICKNESS } from '../ui/ChevronButton'
import SelectDropdown from '../ui/SelectDropdown'
import { ModelPickerFields } from '../ui/ModelPicker'
import TextButton from '../ui/TextButton'
import ContextUsagePanel, { type UsageAnchor } from './ContextUsagePanel'
import MarkdownComposer, { type MarkdownComposerHandle } from './MarkdownComposer'
import { uploadFile, fetchWorkerProviders, switchWorkerProvider, fetchWorkerContext } from '../../services/api'
import { prefetchWorkerSkills, skillEntry, useSkillsVersion } from '../../services/skills'
import { prefetchPrograms, programEntry, useProgramsVersion } from '../../services/programs'
import { registerReference, type ReferenceInfo } from '../../services/references'
import { isDesktopShell, readDesktopPaste } from '../../services/desktop'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../../services/projectStorage'
import { lastInputModality } from '../../services/inputModality'
import { TALK_COMPOSER_EDITOR_H } from '../../layoutMetrics'
import { isReasonFamilyType, isTalkPartnerType, REASONING_EFFORTS, type ProgramInfo, type ProviderListResult, type StagedAttachment, type WorkerContextStatus, type WorkerDetailTab, type WorkerInfo, type WorkerSkill } from '../../types'
import type { RoundUsagePoint, UsageMeta } from './talk-utils'
import { mentionsIn, leadingMentions, mergeTargets, mentionName, mentionSpellings } from './talk-utils'
import { showChipHover, hideChipHover, imageHoverContent, fileHoverContent } from './placeholderChipStyle'

// Commands typed with a leading "/" are control events or canned inputs, not
// draft text.
export type SlashCommand = 'stop' | 'compact' | 'continue'

// Attachment limits: images ride inline as base64, files go through
// /api/upload and only their path enters the message content; the draft
// carries an inline reference token for both.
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
function readBoxState(project?: string): BoxState {
  try {
    const raw = getProjectStorage(BOX_HEIGHT_KEY, project)
    const s = raw ? JSON.parse(raw) as BoxState : null
    if (s && (s.h === null || (Number.isFinite(s.h) && s.h > 0))) {
      return { h: s.h, expanded: !!s.expanded }
    }
  } catch { /* ignore: unreadable or private-mode storage */ }
  return { h: null, expanded: false }
}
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
// The viewport height the composer may use: the *visual* viewport when the
// browser exposes it. A phone's on-screen keyboard shrinks only the visual
// viewport (see hooks/useVisualViewport); the layout viewport
// (window.innerHeight) stays full size, so measuring it would let the box grow
// behind the keyboard.
function visibleViewportHeight(): number {
  if (typeof window === 'undefined') return 800
  return window.visualViewport ? window.visualViewport.height : window.innerHeight
}
// The tallest the box may get, so the conversation never disappears.
function maxBoxHeight(): number {
  return Math.max(MIN_BOX_H, visibleViewportHeight() - RESERVED_H)
}
// The expand preset: a fairly tall box, but never more than the room the
// layout can spare.
function expandedBoxHeight(): number {
  return Math.round(Math.min(maxBoxHeight(), visibleViewportHeight() * 0.45))
}

// skillMatches is the skill picker's case-insensitive filter: every
// whitespace-separated term must appear in the name, description or path,
// mirroring the workspace worker's own query semantics.
function skillMatches(s: WorkerSkill, q: string): boolean {
  const terms = q.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (terms.length === 0) return true
  const hay = (s.name + ' ' + (s.description || '') + ' ' + s.path).toLowerCase()
  return terms.every(term => hay.includes(term))
}

// programMatches is the program picker's filter over the registry row's
// name, description, tags and kind fields.
function programMatches(p: ProgramInfo, q: string): boolean {
  const terms = q.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (terms.length === 0) return true
  const hay = [p.name, p.description || '', ...(p.tags || []), p.content_type || '', p.form_type || ''].join(' ').toLowerCase()
  return terms.every(term => hay.includes(term))
}

// A program's slash-name groups the menu when the name carries a path prefix:
// "ptc/hello" belongs to the "ptc" group. Flat names share the trailing
// "other" group.
function programGroupOf(name: string): string | null {
  const i = name.indexOf('/')
  return i > 0 ? name.slice(0, i) : null
}

// Group ids are encoded so the trailing (ungrouped) group cannot collide with a
// real slash-name prefix.
function programGroupKey(prefix: string | null): string {
  return 'g:' + (prefix ?? '')
}

function programGroupPrefix(key: string): string | null {
  return key === 'g:' ? null : key.slice(2)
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
  // Single-selection mode fixes one target, so that target's provider, model
  // and thinking effort can be edited from its chip. In multi mode the target
  // set is open and the chip stays a plain picker.
  singleSelect?: boolean
  // The worker single-selection fixes on, when there is one. The chip shows it
  // even before the message has an explicit target.
  fixedWorker?: string
  // Latest completed round's usage per worker, taken from the pane's timeline
  // (reason.end events). The composer's own context readout prefers this over
  // the one-shot context.status snapshot so every round — including tool-call
  // rounds — moves it as soon as the round finishes.
  roundUsages?: Record<string, RoundUsagePoint>
  // Opens a worker's detail overlay: the fixed target's name links there, and
  // the context popover's "View details" jumps into its context tab.
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
  // A send was refused because the message has no target: open the target
  // picker with a short explanation instead of dropping the draft.
  promptTarget?: boolean
  // The prompt's answer: the picked worker (already added to the target set),
  // or null when it was dismissed.
  onTargetPrompt?: (picked: string | null) => void
  // When the prompt opens the target picker, narrow it to these workers (the
  // ones in the current view). Empty means the view is "all": keep everyone.
  promptChoices?: string[]
  // Refresh the worker list after the picker's sleep/wake action (a suspend or
  // resume over the bus), so the rows re-derive from the new lifecycle state.
  onRefreshWorkers?: () => void
  // A "/" command chosen from the slash menu: dispatch the event instead of
  // sending draft text.
  onSlashCommand?: (command: SlashCommand) => void
}

function TalkInput({ talkPartner, input, inputMode, onInputChange, onSend, onAbort, onModeChange, workers, archived, mentionKey, targets, onTargetsChange, isMobile, attachments, onAttachmentsChange, onFocus, contentWidth, singleSelect = false, fixedWorker, onOpenDetail, roundUsages, promptTarget = false, onTargetPrompt, promptChoices, onRefreshWorkers, onSlashCommand }: TalkInputProps) {
  const { colors, inputBg } = useTheme()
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
  // The no-target prompt: the target picker, opened by the send that found
  // nothing to address, with a one-line explanation and an opt-out.
  const [targetPrompt, setTargetPrompt] = useState(false)
  const [pickerOpen, setPickerOpen] = useState(false)
  // Where the picker hangs: beside the caret for a typed '@', above the button
  // (or chip) that opened it otherwise.
  const [pickerAnchor, setPickerAnchor] = useState<{ left: number; top: number; bottom: number; above: boolean } | null>(null)
  // The text ('@') picker is a CascadePicker that owns its own path, query and
  // focus. A new open seeds its query and remounts it fresh via pickerKey.
  const [pickerInitialQuery, setPickerInitialQuery] = useState('')
  const [pickerKey, setPickerKey] = useState(0)
  // Live query for the target picker's search box; used to filter its list.
  const [pickerQuery, setPickerQuery] = useState('')
  // The no-target prompt opens the target picker with an explanation.
  useEffect(() => {
    if (!promptTarget) return
    setTargetPrompt(true)
    setPickerFor('target')
    setPickerQuery('')
    setMentionIndex(lastInputModality() === 'keyboard' ? 0 : -1)
    const caret = composerRef.current?.getCaretRect(input.length)
    if (caret) setPickerAnchor({ left: caret.left, top: caret.top, bottom: caret.bottom, above: false })
    setPickerOpen(true)
    // input is read for the caret only; the prompt itself is the trigger.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [promptTarget])
  // Dismissed (Escape, outside click) without picking: hand the answer back so
  // the parent can stop asking, then drop the prompt.
  useEffect(() => {
    if (!targetPrompt || pickerOpen) return
    setTargetPrompt(false)
    onTargetPrompt?.(null)
  }, [targetPrompt, pickerOpen, onTargetPrompt])
  const [mentionIndex, setMentionIndex] = useState(0)
  // ── Slash command menu (generic multi-level dropdown) ──
  // Opens from a "/" typed in the draft (source 'slash', anchored beside the
  // slash token) or from the "/ 命令" button (source 'button', anchored above
  // the button just like the @ mention picker). `menuPath` is the path into
  // the slash command tree:
  //   []                                     slash root: direct commands
  //   ['experience']                         experience page (button opens here)
  //   ['experience', 'skills']               pick a workspace worker
  //   ['experience', 'skills', workerId]     pick one of that worker's skills
  //   ['experience', 'programs']             pick a slash-name program group
  //   ['experience', 'programs', groupKey]   pick a program in that group
  // A slash-root command dispatches an event and strips the "/query" token.
  // Experience leaves insert a reference sentence as a placeholder chip.
  const [menuOpen, setMenuOpen] = useState(false)
  const [menuSource, setMenuSource] = useState<'button' | 'slash'>('button')
  const [menuPath, setMenuPath] = useState<string[]>([])
  const [menuQuery, setMenuQuery] = useState('')
  const [menuIndex, setMenuIndex] = useState(0)
  const [slashAnchor, setSlashAnchor] = useState<SlashMenuAnchor | null>(null)
  // Re-render when a prefetched skill or program list arrives.
  const skillsVersion = useSkillsVersion()
  const programsVersion = useProgramsVersion()
  const [modeOpen, setModeOpen] = useState(false)
  // Hover-to-open for the split send control's mode arrow (mouse only, like
  // MenuButton): resting on the arrow opens the mode list, moving into the
  // panel keeps it open, leaving both closes it after a short grace period.
  // Touch keeps the click toggle.
  const modeHoverClose = useRef(0)
  const cancelModeHoverClose = useCallback(() => window.clearTimeout(modeHoverClose.current), [])
  const scheduleModeHoverClose = useCallback(() => {
    window.clearTimeout(modeHoverClose.current)
    modeHoverClose.current = window.setTimeout(() => setModeOpen(false), 180)
  }, [])
  const openModeOnHover = (e: React.PointerEvent) => {
    if (e.pointerType !== 'mouse') return
    window.clearTimeout(modeHoverClose.current)
    setModeOpen(true)
  }
  useEffect(() => () => window.clearTimeout(modeHoverClose.current), [])
  // Narrow composer: the action row never wraps. As width runs out the
  // controls fold into the "More" menu one at a time in their right-to-left
  // visual order: Stop, then Mention, then the context readout, then the
  // model. The target name and the split send/mode control always stay.
  const [collapsedCount, setCollapsedCount] = useState(0)
  const rowRef = useRef<HTMLDivElement>(null)
  // Natural widths of the row's pieces, measured from the DOM while they are
  // on screen (a folded piece keeps its last measured width).
  const rowWidthsRef = useRef<Record<string, number>>({})
  const [moreOpen, setMoreOpen] = useState(false)
  // The More button's viewport rect: its menu is portalled (the sidebar would
  // otherwise cover the menu's left edge) and grows upward from it.
  const [moreAt, setMoreAt] = useState<{ left: number; right: number; top: number; bottom: number } | null>(null)
  const contentRef = useRef<HTMLDivElement>(null)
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
  const projectScope = useProjectScope()
  const [boxState, setBoxState] = useState<BoxState>(() => readBoxState(projectScope))
  useEffect(() => {
    setBoxState(readBoxState(projectScope))
  }, [projectScope])
  // Persist on every change but a drag: a drag writes to localStorage only
  // once, when the pointer is released.
  const saveBox = (s: BoxState, persist = true) => {
    setBoxState(s)
    if (!persist) return
    setProjectStorage(BOX_HEIGHT_KEY, JSON.stringify(s), projectScope)
  }
  // Double-click collapses the composer to the sidebar-aligned default even
  // when the draft is long (the content then scrolls). The flag lasts until
  // the next edit, when auto-growth takes over again.
  const [collapsedToDefault, setCollapsedToDefault] = useState(false)
  // Live drag state: the pointer position the drag started at and the box
  // height at that moment (the new height is derived from the pointer delta).
  const resizeRef = useRef<{ startY: number; startH: number; h: number } | null>(null)
  // Highest attachment reference number handed out in this draft. Images and
  // files share the sequence so every staged chip has a unique #n, and both
  // reset with the attachment list (a send clears both).
  const attachSeqRef = useRef(0)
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
    if (attachments.length === 0) attachSeqRef.current = 0
  }

  // Talk partners: workers that consume worker.input — reason, and niq bridges. These are the mentionable / targetable workers in the
  // input.
  const partners = useMemo(() => workers.filter(w => isTalkPartnerType(w.type)), [workers])
  // Everyone the @ picker may mention: every worker is a potential resource,
  // not only the reason partners a message can be addressed to. A mention of a
  // non-partner is text the reason worker reads (it may then call that worker);
  // it never becomes a send target (see `mentioned` below).
  const mentionableWorkers = useMemo(() => workers.filter(w => !archived.has(w.id)), [workers, archived])
  const mentionSpellingList = useMemo(() => mentionSpellings(mentionableWorkers), [mentionableWorkers])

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

  // Next reference number for a staged attachment. The draft keeps a
  // "[图片 #n]" / "[文件 #n]" token at the caret where it was pasted, and the
  // chip above the box carries the same number, so several attachments stay
  // tellable apart.
  const nextAttachmentNo = () => {
    let max = attachSeqRef.current
    for (const a of attachments) if ((a.n ?? 0) > max) max = a.n ?? 0
    attachSeqRef.current = max + 1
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
          const n = nextAttachmentNo()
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
          const n = nextAttachmentNo()
          stage({ id: crypto.randomUUID(), kind: 'file', name: res.name, path: res.path, size: res.size, n })
          // Leave the reference where the caret was, as for images: the file
          // block carries the path, the token marks its place in the sentence.
          composerRef.current?.insertText(t('talk.file.token', { n }) + ' ')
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
    hideChipHover(undefined, true)
    onAttachmentsChange(prev => prev.filter(a => a.id !== id))
    // Drop the draft's token with the chip, or the message would reference an
    // attachment it no longer carries.
    if (gone?.n) {
      const token = t(gone.kind === 'image' ? 'talk.image.token' : 'talk.file.token', { n: gone.n })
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
    // "@" opens the reference picker; a whitespace-led "/token" opens the
    // command menu. Keeping "/" out of mid-word paths (URLs, relative paths)
    // avoids hijacking ordinary prose.
    const atMatch = beforeCursor.match(/@([^\s@]*)$/)
    const slashMatch = atMatch ? null : beforeCursor.match(/(^|\s)\/([^\s]*)$/)
    // A complete mention spelling before the caret is an existing placeholder
    // (or a token the user just finished typing), not a new query. Without
    // this, deleting the space after an inserted @mention reopens the cascade
    // seeded with the mention name; its auto-focused search box then steals
    // subsequent Backspace presses and the user starts editing the overlay
    // instead of deleting the draft.
    const isCompleteMention = !!atMatch && mentionSpellingList.some(m => m.spell === atMatch[1])
    // Keep the picker updating while the user is actively typing a token (so
    // a short spelling that is also a prefix of a longer name doesn't close
    // it); only a closed picker meeting a complete existing placeholder stays
    // closed.
    const activeTyping = pickerOpen && pickerFor === 'text'
    if (atMatch && (!isCompleteMention || activeTyping)) {
      if (menuOpen) closeSlashMenu()
      // A fresh '@' starts a fresh cascade at the root, seeded with the query
      // already typed after '@'; the picker owns its path/query from there.
      setPickerFor('text')
      setPickerInitialQuery(atMatch[1].toLowerCase())
      setPickerKey((k) => k + 1)
      setPickerOpen(true)
      setMentionIndex(0)
      const caret = composerRef.current?.getCaretRect(cursorPos)
      if (caret) {
        // Open toward the side with room: the list can be ~320px tall, so a
        // caret near the bottom of the window flips it above itself.
        const room = window.innerHeight - caret.bottom
        setPickerAnchor({ left: caret.left, top: caret.top, bottom: caret.bottom, above: room < 320 && caret.top > room })
      }
    } else {
      setPickerOpen(false)
      if (slashMatch) {
        setModeOpen(false)
        setMoreOpen(false)
        setMenuSource('slash')
        setMenuPath([])
        setMenuQuery(slashMatch[2])
        setMenuIndex(0)
        setMenuOpen(true)
        const tokenStart = (slashMatch.index ?? 0) + slashMatch[1].length
        const caret = composerRef.current?.getCaretRect(tokenStart)
        if (caret) setSlashAnchor(caret)
      } else if (menuOpen && menuSource === 'slash') {
        closeSlashMenu()
      }
    }
  }

  // mentioned is the @-addressed workers present in the input, in
  // first-appearance order. They are the message's recipients, so the chip can
  // show exactly who will receive it and the picker can check them off.
  const mentioned = useMemo(() => mentionsIn(input, partners), [input, partners])
  // Every mention in the draft, partners included: the picker's checkmarks and
  // its toggle-off path work for a mentioned resource too.
  const mentionedAny = useMemo(() => mentionsIn(input, mentionableWorkers), [input, mentionableWorkers])

  // Recipients are the TARGET set, nothing else. A mention is a reference in
  // the prose (it may name a worker or a resource), not an addressee: the two
  // are deliberately separate, so @-ing a worker does not silently send it the
  // message. The reason worker reads the mention and decides whether to call it.
  const recipients = targets
  // What the picker's checkmarks reflect: a typed mention being completed, or
  // the recipient set the chip edits (target set plus typed mentions).
  const checkedTargets = pickerFor === 'target' ? recipients : mentionedAny
  const typedTargets = mentioned

  // ── Single-target model settings ──
  // In single-selection mode there is exactly one fixed target, so its chip can
  // show and edit which provider/model/effort it runs on. The worker answers
  // over the bus, so the list can take a moment; the chip shows the model once
  // it arrives and a spinner while it is in flight.
  const loneTarget = singleSelect ? (fixedWorker || (recipients.length === 1 ? recipients[0] : null)) : null
  const [modelInfo, setModelInfo] = useState<ProviderListResult | null>(null)
  // The name being replaced: it stays painted under the incoming one for the
  // crossfade, so a switch never shows a blank chip between names.
  const [prevModelName, setPrevModelName] = useState('')
  const shownModelName = modelInfo?.current?.model || ''
  const lastModelName = useRef('')
  useEffect(() => {
    if (shownModelName && lastModelName.current && lastModelName.current !== shownModelName) {
      setPrevModelName(lastModelName.current)
      const id = window.setTimeout(() => setPrevModelName(''), 190)
      lastModelName.current = shownModelName
      return () => window.clearTimeout(id)
    }
    lastModelName.current = shownModelName
  }, [shownModelName])
  const [modelOpen, setModelOpen] = useState(false)
  // Frozen viewport anchor of the popover: the model name's width changes after
  // a switch, and a live-centred panel would slide with it.
  const [modelPop, setModelPop] = useState<{ left: number; bottom: number } | null>(null)
  const [modelBusy, setModelBusy] = useState(false)
  const [modelErr, setModelErr] = useState('')
  const [selProvider, setSelProvider] = useState('')
  const [selModel, setSelModel] = useState('')
  const [selEffort, setSelEffort] = useState('')
  const [selContextWindow, setSelContextWindow] = useState(0)
  // Occupancy of the lone target's window, shown as a percentage at the chip's
  // right; clicking it opens the same context popover the reply's usage line uses.
  const [ctxStatus, setCtxStatus] = useState<WorkerContextStatus | null>(null)
  // Wall-clock time of the last model/context-window switch: a round that
  // finished before it carries the old window, so the refreshed context.status
  // snapshot wins until a new round completes under the new window.
  const [ctxWindowChangedAt, setCtxWindowChangedAt] = useState(0)
  const [ctxAnchor, setCtxAnchor] = useState<UsageAnchor | null>(null)
  const modelRef = useRef<HTMLDivElement>(null)
  const modelPopRef = useRef<HTMLDivElement>(null)
  const adoptModelList = useCallback((res: ProviderListResult) => {
    const list = res.providers || []
    const cur = res.current || { provider: '', model: '' }
    const provider = cur.provider || list[0]?.name || ''
    const opt = list.find((x) => x.name === provider)
    setModelInfo(res)
    setSelProvider(provider)
    setSelModel(cur.model || opt?.default || opt?.models?.[0] || '')
    setSelEffort(cur.effort || 'medium')
    setSelContextWindow(cur.context_window_cap ?? 0)
  }, [])
  useEffect(() => {
    if (!loneTarget) {
      setModelInfo(null)
      setModelOpen(false)
      return
    }
    const ac = new AbortController()
    setModelBusy(true)
    setModelErr('')
    fetchWorkerProviders(loneTarget, ac.signal)
      .then((res) => { if (!ac.signal.aborted) adoptModelList(res) })
      .catch((e) => { if ((e as Error)?.name !== 'AbortError') setModelErr(String((e as Error)?.message || e)) })
      .finally(() => { if (!ac.signal.aborted) setModelBusy(false) })
    // Occupancy comes from the worker's own context snapshot; a missing window
    // simply leaves the ring out.
    setCtxStatus(null)
    fetchWorkerContext(loneTarget, ac.signal)
      .then((st) => { if (!ac.signal.aborted) setCtxStatus(st) })
      .catch(() => { /* the readout is optional */ })
    return () => ac.abort()
  }, [loneTarget, adoptModelList])
  // Outside click closes the model popover.
  useEffect(() => {
    if (!modelOpen || isMobile) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      // The dropdown's option panel is portalled to the body, outside the
      // chip: closing on its mousedown would swallow the very click that
      // picks an option.
      if (target?.closest?.('[role="listbox"]')) return
      if (modelRef.current && modelRef.current.contains(target as Node)) return
      if (modelPopRef.current && modelPopRef.current.contains(target as Node)) return
      setModelOpen(false)
    }
    const id = window.setTimeout(() => document.addEventListener('mousedown', onDown), 0)
    return () => { window.clearTimeout(id); document.removeEventListener('mousedown', onDown) }
  }, [modelOpen, isMobile])
  // The live reason.end usage wins while it is at least as new as the fetched
  // snapshot: the fetch happens once when the target is picked, whereas the
  // timeline receives one reason.end per completed LLM call (tool-call rounds
  // included). A newer snapshot (e.g. after a restart whose round event is not
  // in the loaded history window) still wins.
  const liveRound = loneTarget && roundUsages ? roundUsages[loneTarget] : undefined
  const snapshotAt = ctxStatus?.last_round_at ?? 0
  const liveUsage = liveRound && liveRound.at >= snapshotAt && liveRound.at > ctxWindowChangedAt ? liveRound.usage : null
  const rawPercent = liveUsage
    ? liveUsage.contextPercent
    : ctxStatus && ctxStatus.context_window > 0
      ? ((ctxStatus.total_tokens ?? ctxStatus.used_tokens ?? ctxStatus.transcript_tokens ?? 0) / ctxStatus.context_window) * 100
      : null
  const hasWindow = liveUsage ? liveUsage.contextWindow > 0 : (ctxStatus?.context_window ?? 0) > 0
  const ctxPercent = rawPercent !== null && hasWindow ? Math.max(0, Math.min(100, rawPercent)) : null
  // The panel speaks the response usage shape; the context snapshot carries
  // the same fields.
  const ctxMeta: UsageMeta | null = liveUsage
    ? { ...liveUsage, contextPercent: ctxPercent ?? 0 }
    : ctxStatus ? {
      input: ctxStatus.input_tokens ?? 0,
      output: ctxStatus.output_tokens ?? 0,
      total: ctxStatus.total_tokens ?? ctxStatus.used_tokens ?? ctxStatus.transcript_tokens ?? 0,
      cacheRead: ctxStatus.cache_read_tokens ?? 0,
      cacheCreation: ctxStatus.cache_creation_tokens ?? 0,
      cacheReported: ctxStatus.cache_read_tokens !== undefined,
      cacheHitPercent: ctxStatus.cache_hit_percent ?? 0,
      model: modelInfo?.current?.model || '',
      contextWindow: ctxStatus.context_window,
      contextPercent: ctxPercent ?? 0,
      breakdown: ctxStatus.breakdown ?? [],
    } : null
  const modelProviders = modelInfo?.providers || []
  const currentSel = modelInfo?.current || { provider: '', model: '' }
  const activeProvider = modelProviders.find((x) => x.name === selProvider)
  const providerModels = activeProvider?.models || []
  const selDetail = activeProvider?.model_details?.find((d) => d.id === selModel)
    ?? (selProvider === currentSel.provider && selModel === currentSel.model ? currentSel.model_detail : undefined)
  const reasoningSupported = !selDetail || selDetail.reasoning !== false
  const effortOptions = reasoningSupported
    ? REASONING_EFFORTS.filter((e) => !selDetail?.reasoning_efforts?.length || selDetail.reasoning_efforts.includes(e))
    : []
  // Apply one change immediately: provider+model together (the backend needs the
  // pair), effort alone, or context window alone. An absent contextWindow leaves
  // a stored cap unchanged; 0 clears it back to the model maximum.
  const commitModel = async (provider: string, model: string, effort?: string, contextWindow?: number) => {
    if (!loneTarget) return
    const pairChanged = provider !== '' && model !== ''
    setModelBusy(true)
    setModelErr('')
    try {
      const res = await switchWorkerProvider(loneTarget, pairChanged ? provider : '', pairChanged ? model : '', effort, contextWindow)
      if (!res.done) {
        setModelErr(res.error || t('talk.target.refused'))
      } else {
        setModelInfo((prev) => {
          if (!prev) return prev
          const nextProvider = pairChanged ? res.provider : prev.current.provider
          const nextModel = pairChanged ? res.model : prev.current.model
          const opt = (prev.providers || []).find((x) => x.name === nextProvider)
          const detail = pairChanged
            ? opt?.model_details?.find((d) => d.id === nextModel)
            : prev.current.model_detail
          const modelMax = detail?.context_window
            ?? (pairChanged ? 0 : (prev.current.model_context_window ?? 0))
          const cap = contextWindow !== undefined
            ? (res.context_window ?? contextWindow)
            : (prev.current.context_window_cap ?? 0)
          const effective = modelMax > 0 ? (cap > 0 ? Math.min(modelMax, cap) : modelMax) : 0
          return {
            ...prev,
            current: {
              ...prev.current,
              ...(pairChanged ? { provider: res.provider, model: res.model, model_detail: detail } : null),
              ...(effort ? { effort } : null),
              context_window_cap: cap,
              context_window: effective,
              model_context_window: modelMax,
            },
          }
        })
        if (contextWindow !== undefined) setSelContextWindow(res.context_window ?? contextWindow)
        // A model or cap change alters the effective window (and therefore the
        // occupancy percentage), so refresh context.status after the switch and
        // let that snapshot supersede the previous round's live usage.
        if (pairChanged || contextWindow !== undefined) setCtxWindowChangedAt(Date.now())
        fetchWorkerContext(loneTarget)
          .then((st) => setCtxStatus(st))
          .catch(() => { /* the readout is optional */ })
      }
    } catch (e) {
      setModelErr(String((e as Error)?.message || e))
    }
    setModelBusy(false)
  }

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
    const w = mentionableWorkers.find(p => p.id === id)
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
    const w = mentionableWorkers.find(p => p.id === id)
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

  // anchorAbove places the picker over a control (button or chip): the panel
  // hangs from its top edge instead of dropping from the left of the row.
  const anchorAbove = (el: Element | null) => {
    if (!el) return
    const r = el.getBoundingClientRect()
    setPickerAnchor({ left: r.left, top: r.top, bottom: r.bottom, above: true })
  }

  const closePicker = () => {
    setPickerOpen(false)
    setPickerQuery('')
    setMentionIndex(0)
  }
  const closePickerAndFocus = () => {
    closePicker()
    requestAnimationFrame(() => composerRef.current?.focus())
  }

  // Commit a target-picker selection. The target picker edits the recipient
  // set; the '@' reference menu is a CascadePicker with its own select handler.
  const commitPicker = (id: string, toggle = true) => {
    if (pickerFor !== 'target') return
    if (checkedTargets.includes(id)) {
      if (toggle) removeTarget(id)
    } else {
      addTarget(id)
      if (targetPrompt) {
        setTargetPrompt(false)
        onTargetPrompt?.(id)
      }
    }
    closePickerAndFocus()
  }

  // A leaf pick from the '@' cascade: references insert a token/chip, workers
  // toggle into the draft. A branch row never reaches here (the picker drills).
  const handleCascadeSelect = (item: CascadeOption, ctx: CascadeSelectContext) => {
    const id = item.id
    if (id === 'cat:attach') {
      openAttachmentPicker()
      return
    }
    if (id.startsWith('skill:') || id.startsWith('program:')) {
      if (id.startsWith('skill:')) {
        const rest = id.slice('skill:'.length)
        const sep = rest.indexOf(':')
        const workerId = sep > 0 ? rest.slice(0, sep) : ''
        const key = sep > 0 ? rest.slice(sep + 1) : rest
        const sk = skillEntry(workerId).skills.find(x => (x.path || x.name) === key)
        if (sk) insertSkillReference(sk, workerId)
      } else {
        const prog = programEntry().programs.find(x => x.name === id.slice('program:'.length))
        if (prog) insertProgramReference(prog)
      }
      closePickerAndFocus()
      return
    }
    const toggle = ctx.source !== 'enter'
    if (toggle && mentionedAny.includes(id)) removeMention(id)
    else if (!mentionedAny.includes(id)) insertMention(id)
    closePickerAndFocus()
  }

  const handlePickerRootBackspace = () => {
    setPickerOpen(false)
    setPickerQuery('')
    setMentionIndex(0)
    const cursorPos = composerRef.current?.getCaret() ?? input.length
    const before = input.slice(0, cursorPos)
    const after = input.slice(cursorPos)
    const m = before.match(/@[^\s@]*$/)
    if (m) {
      const head = before.slice(0, (m.index ?? 0))
      onInputChange(head + after)
      requestAnimationFrame(() => {
        composerRef.current?.focus()
        composerRef.current?.setCaret(head.length)
      })
      return
    }
    requestAnimationFrame(() => composerRef.current?.focus())
  }

  // Toggle one recipient in place, without closing anything: the expanded
  // dialog stays open while several workers are checked. Removing takes the id
  // out of both the target set and the draft (one uncheck really drops it);
  // adding extends the target set only.
  const toggleRecipient = (id: string) => {
    if (recipients.includes(id)) removeTarget(id)
    else addTarget(id)
  }

  // ── Slash command menu actions ──
  // Opens from the Experience button at its first level (skill / program)
  // with an empty query, and refreshes stale or errored skill/program lists in
  // the background (fresh ones answer from the prefetch cache).
  const openExperienceButtonMenu = () => {
    setPickerOpen(false)
    setModeOpen(false)
    setMoreOpen(false)
    setMenuSource('button')
    setMenuPath(['experience'])
    setMenuQuery('')
    setMenuIndex(0)
    setSlashAnchor(null)
    setMenuOpen(true)
    for (const w of skillableWorkers) void prefetchWorkerSkills(w.id)
    void prefetchPrograms()
  }

  const closeSlashMenu = () => {
    setMenuOpen(false)
    setMenuQuery('')
    setMenuPath([])
    setMenuIndex(0)
    setSlashAnchor(null)
  }
  // The "/ 命令" button opens the same root command menu as typing "/",
  // anchored above the trigger like the @ mention button's picker. A
  // keyboard-initiated open highlights the first command; a mouse click
  // leaves the list unselected until hover/arrow keys.
  const openCommandButtonMenu = (rect: { left: number; top: number; bottom: number }) => {
    setPickerOpen(false)
    setPickerQuery('')
    setMentionIndex(-1)
    setModeOpen(false)
    setMoreOpen(false)
    setMenuSource('button')
    setMenuPath([])
    setMenuQuery('')
    setMenuIndex(lastInputModality() === 'keyboard' ? 0 : -1)
    setSlashAnchor({ left: rect.left, top: rect.top, bottom: rect.bottom })
    setMenuOpen(true)
  }
  // Escape inside the search box closes the menu and hands the keyboard back
  // to the composer, so typing continues where the user left off.
  const closeSlashMenuAndFocus = () => {
    closeSlashMenu()
    requestAnimationFrame(() => composerRef.current?.focus())
  }
  // Empty Backspace at the root of a slash-triggered menu cancels the menu and
  // removes the "/" token from the composer (a button-triggered menu has no
  // token to remove, so it only closes and returns to the editor).
  const dismissSlashMenuOnEmptyBackspace = () => {
    if (menuSource === 'slash') {
      const cursorPos = composerRef.current?.getCaret() ?? input.length
      const before = input.slice(0, cursorPos)
      const after = input.slice(cursorPos)
      const m = before.match(/(^|\s)\/([^\s]*)$/)
      if (m) {
        const head = before.slice(0, (m.index ?? 0) + m[1].length)
        onInputChange(head + after)
        closeSlashMenu()
        requestAnimationFrame(() => {
          composerRef.current?.focus()
          composerRef.current?.setCaret(head.length)
        })
        return
      }
    }
    closeSlashMenuAndFocus()
  }

  // Walk back one level of the command tree (never past its root). The slash
  // root shows skills and programs directly, so the first branch page backs
  // out to [] instead of an empty experience page.
  const menuBack = () => {
    setMenuPath(prev => {
      if (menuSource === 'slash' && prev.length <= 2) return []
      return prev.slice(0, -1)
    })
    setMenuIndex(0)
  }

  // insertReference writes a reference at the caret, replacing a trailing
  // "/query" token when the menu was opened by typing "/". The draft stores the
  // exact sentence that will be sent; registerReference lets the composer show
  // it as a placeholder chip instead of raw prose.
  const insertReference = (info: ReferenceInfo) => {
    registerReference(info)
    const cursorPos = composerRef.current?.getCaret() ?? input.length
    const beforeCursor = input.slice(0, cursorPos)
    const afterCursor = input.slice(cursorPos)
    // The reference may be picked from the "/" menu or from the @ picker:
    // either token is consumed by the pick (the chip sentence replaces it).
    const tokenMatch = beforeCursor.match(/(^|\s)[\/@]([^\s@]*)$/)
    const head = tokenMatch
      ? beforeCursor.slice(0, (tokenMatch.index ?? 0) + tokenMatch[1].length)
      : beforeCursor
    const sep = head && !/\s$/.test(head) ? ' ' : ''
    const prefix = head + sep + info.sentence + ' '
    onInputChange(prefix + afterCursor)
    closeSlashMenu()
    requestAnimationFrame(() => composerRef.current?.setCaret(prefix.length))
  }

  // insertSkillReference records the skill, the workspace worker serving it
  // and the skill's path there. No "@" is inserted: the workspace worker is a
  // resource, not an addressee.
  const insertSkillReference = (skill: WorkerSkill, workerId: string) => {
    const w = workers.find(x => x.id === workerId)
    // Just the facts, in one machine-readable token: what it is, which worker
    // serves it and where it lives under that worker. The frontend can route
    // from these fields, and prose instructions are left to the user's own
    // message.
    const sentence = `[skill name=${skill.name}; worker=${workerId}; path=${skill.path || skill.name}]`
    insertReference({
      kind: 'skill',
      kindLabel: t('talk.skill'),
      name: skill.name,
      meta: w ? mentionName(w) : workerId,
      worker: workerId,
      description: skill.description,
      path: skill.path,
      sentence,
    })
  }

  const insertProgramReference = (prog: ProgramInfo) => {
    insertReference({
      kind: 'program',
      kindLabel: t('talk.program'),
      name: prog.name,
      description: prog.description,
      contentType: [prog.content_type, prog.form_type].filter(Boolean).join(' · ') || undefined,
      tags: prog.tags,
      // The program's name is its address in the program worker (the store's
      // unique, indexable id), so the token needs nothing else.
      sentence: `[program name=${prog.name}]`,
    })
  }

  // Select the row with the given id on the current menu page. Each branch
  // either pushes deeper into the command tree or performs the leaf action.
  const openSkillPicker = () => {
    setMenuPath(['experience', 'skills'])
    setMenuIndex(0)
    // Keep the query only when it still matches something below, so typing
    // "/review" flows into the skill list filtered.
    setMenuQuery(cur => {
      const ql = cur.trim().toLowerCase()
      return ql && skillableWorkers.some(w => skillWorkerMatches(w, ql)) ? cur : ''
    })
    for (const w of skillableWorkers) void prefetchWorkerSkills(w.id)
  }

  const openProgramPicker = () => {
    setMenuPath(['experience', 'programs'])
    setMenuIndex(0)
    setMenuQuery(cur => {
      const ql = cur.trim().toLowerCase()
      return ql && programDescendantMatches(ql) ? cur : ''
    })
    void prefetchPrograms()
  }

  // Attachment picked from the "/" menu or the @ picker: the "/query" or
  // "@query" token disappears like it does for a reference, and the file
  // picker opens in its place.
  const openAttachmentPicker = () => {
    const cursorPos = composerRef.current?.getCaret() ?? input.length
    const beforeCursor = input.slice(0, cursorPos)
    const afterCursor = input.slice(cursorPos)
    const tokenMatch = beforeCursor.match(/(^|\s)[\/@]([^\s@]*)$/)
    if (tokenMatch) {
      const head = beforeCursor.slice(0, (tokenMatch.index ?? 0) + tokenMatch[1].length)
      onInputChange(head + afterCursor)
      requestAnimationFrame(() => composerRef.current?.setCaret(head.length))
    }
    closeSlashMenu()
    setPickerOpen(false)
    setPickerQuery('')
    setMentionIndex(0)
    fileInputRef.current?.click()
  }

  // Direct slash commands: consume the typed "/token" and dispatch the
  // command event instead of putting anything into the draft.
  const runSlashCommand = (command: SlashCommand) => {
    if (menuSource === 'slash') {
      const cursorPos = composerRef.current?.getCaret() ?? input.length
      const beforeCursor = input.slice(0, cursorPos)
      const afterCursor = input.slice(cursorPos)
      const tokenMatch = beforeCursor.match(/(^|\s)\/([^\s]*)$/)
      if (tokenMatch) {
        const head = beforeCursor.slice(0, (tokenMatch.index ?? 0) + tokenMatch[1].length)
        onInputChange(head + afterCursor)
        requestAnimationFrame(() => composerRef.current?.setCaret(head.length))
      }
    }
    closeSlashMenuAndFocus()
    onSlashCommand?.(command)
  }

  const menuSelect = (id: string) => {
    if (menuPath.length === 0) {
      // Slash root: direct control commands (events) and canned inputs.
      if (id === 'command:continue') runSlashCommand('continue')
      else if (id === 'command:stop') runSlashCommand('stop')
      else if (id === 'command:compact') runSlashCommand('compact')
      return
    }
    if (menuPath[0] === 'experience' && menuPath.length === 1) {
      if (id === 'skills') openSkillPicker()
      if (id === 'programs') openProgramPicker()
      return
    }
    if (menuPath[0] === 'experience' && menuPath[1] === 'skills' && menuPath.length === 2) {
      // Chose a workspace worker: move into its skill list.
      setMenuPath(['experience', 'skills', id])
      setMenuIndex(0)
      // Keep the query only when it matches at least one of this worker's
      // skills (e.g. "/review" lands filtered); a query that only matched the
      // worker's own name would otherwise hide every skill.
      setMenuQuery(q => {
        const ql = q.trim().toLowerCase()
        if (!ql) return ''
        const entry = skillEntry(id)
        return entry.status === 'ready' && entry.skills.some(s => skillMatches(s, ql)) ? q : ''
      })
      void prefetchWorkerSkills(id)
      return
    }
    if (menuPath[0] === 'experience' && menuPath[1] === 'skills' && menuPath.length === 3) {
      const workerId = menuPath[2]
      const skill = skillEntry(workerId).skills.find(s => (s.path || s.name) === id)
      if (skill) insertSkillReference(skill, workerId)
      return
    }
    if (menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 2) {
      if (!hasProgramGroups) {
        // Flat list: the row is already a program (there is no group page).
        const prog = programEntry().programs.find(p => p.name === id)
        if (prog) insertProgramReference(prog)
        return
      }
      // Chose a slash-name group: list the programs under it.
      const prefix = programGroupPrefix(id)
      setMenuPath(['experience', 'programs', id])
      setMenuIndex(0)
      setMenuQuery(q => {
        const ql = q.trim().toLowerCase()
        if (!ql) return ''
        return programEntry().programs.some(p => programGroupOf(p.name) === prefix && programMatches(p, ql)) ? q : ''
      })
      void prefetchPrograms()
      return
    }
    if (menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 3) {
      const prefix = programGroupPrefix(menuPath[2])
      const prog = programEntry().programs.find(p => p.name === id && programGroupOf(p.name) === prefix)
      if (prog) insertProgramReference(prog)
    }
  }

  // Keyboard contract for the target picker's search box.
  const handlePickerKey = (e: { key: string; ctrlKey: boolean; isComposing?: boolean; keyCode?: number }): boolean => {
    if (e.isComposing || e.keyCode === 229) return false
    const list = pickList
    if (menuListKeyAction(e, {
      count: list.length,
      current: mentionIndex,
      setCurrent: setMentionIndex,
      scroller: document.querySelector('.picker-dropdown [data-picker-scroll]') as HTMLElement | null,
      getRow: (i) => document.querySelector<HTMLElement>(`[data-picker-idx="${i}"]`),
    })) return true
    if (e.key === 'Enter' || e.key === 'Tab') {
      if (list.length > 0 && mentionIndex >= 0) {
        const idx = Math.min(mentionIndex, list.length - 1)
        commitPicker(list[idx].id, false)
        return true
      }
      return false
    }
    if (e.key === 'Escape') {
      closePickerAndFocus()
      return true
    }
    if (e.key === 'Backspace' && pickerQuery === '') {
      setPickerOpen(false)
      setPickerQuery('')
      setMentionIndex(0)
      const cursorPos = composerRef.current?.getCaret() ?? input.length
      const before = input.slice(0, cursorPos)
      const after = input.slice(cursorPos)
      const m = before.match(/@[^\s@]*$/)
      if (m) {
        const head = before.slice(0, (m.index ?? 0))
        onInputChange(head + after)
        requestAnimationFrame(() => {
          composerRef.current?.focus()
          composerRef.current?.setCaret(head.length)
        })
        return true
      }
      requestAnimationFrame(() => composerRef.current?.focus())
      return true
    }
    return false
  }

  // Leave insert mode the same way Escape does (also used after Enter sends):
  // blur both the composer host and any contenteditable the engine kept
  // focused, then re-check on the next frame for WKWebView restoring focus.
  const editorStillFocused = () => {
    const active = document.activeElement as HTMLElement | null
    return !!active && (active.isContentEditable || !!active.closest?.('.cm-editor'))
  }
  const blurComposer = () => {
    // composerRef.blur() parks focus on the composer's non-editable host;
    // only re-blur if the engine actually left an editor node focused.
    composerRef.current?.blur()
    if (editorStillFocused()) {
      const active = document.activeElement as HTMLElement | null
      if (active && typeof active.blur === 'function') active.blur()
      composerRef.current?.blur()
    }
  }
  const blurComposerAndSettle = () => {
    blurComposer()
    requestAnimationFrame(() => { if (editorStillFocused()) blurComposer() })
  }

  // Called by the composer before CodeMirror's own key handling. Returning
  // true means the composer consumes the key (and prevents the editor's
  // default), so Enter can send while Shift+Enter still reaches markdown's
  // list-continuation command.
  const handleKeyDown = (e: KeyboardEvent): boolean => {
    // IME composition: keys (esp. Enter to confirm pinyin) must not trigger
    // send or mention navigation while composing.
    const composing = e.isComposing || e.keyCode === 229

    if (menuOpen && !composing) {
      if (handleSlashMenuKey(e, {
        page: menuPage,
        activeIndex: menuActiveIndex,
        onActiveIndexChange: setMenuIndex,
        onBack: menuCanGoBack ? menuBack : undefined,
        onClose: closeSlashMenu,
        backOnEmptyBackspace: menuQuery === '',
        query: menuQuery,
      })) return true
    }

    if (pickerOpen && !composing) {
      if (handlePickerKey(e)) return true
    }
    // Backspace on an empty draft walks up into the staged attachments: the
    // chips sit above the editor, so once there is no text left the key goes on
    // into them (newest first), instead of doing nothing. A staged
    // attachment's own "[Image #n]" / "[File #n]" token does not count as text.
    const attachmentTokens = attachments.map(a => a.n ? t(a.kind === 'image' ? 'talk.image.token' : 'talk.file.token', { n: a.n }) : '')
    const draftText = attachmentTokens.reduce((s, tok) => (tok ? s.split(tok).join('') : s), input).trim()
    if (e.key === 'Backspace' && !composing && draftText === '' && attachments.length > 0) {
      removeAttachment(attachments[attachments.length - 1].id)
      return true
    }
    const isEscape = e.key === 'Escape' || e.key === 'Esc' || e.keyCode === 27
    if (isEscape && !pickerOpen && !menuOpen) {
      // Vim-like: Escape leaves insert mode. Nothing focused means normal mode,
      // where ':' / '/' open the command line and the page keys scroll.
      // Blur the CodeMirror contentDOM explicitly too: WKWebView (the Tauri
      // shell) can keep the contenteditable focused after blurring the
      // document's active element, and can restore it after the keydown
      // dispatch. Also handle the legacy `Esc` key/keyCode spelling and an
      // active IME composition (desktop WKWebView can leave isComposing set),
      // so Escape always hands the keyboard back to normal mode.
      blurComposerAndSettle()
      return true
    }
    if (e.key === 'Enter' && !e.shiftKey && !composing) {
      // Nothing addressed: the app owns that case (it opens the target picker
      // with an explanation). Only a fleet with nobody to address is refused
      // here. (An addressed but empty draft is just a no-op.)
      if (recipients.length === 0) {
        if (partners.length > 0) onSend()
        else flashNoTarget()
        return true
      }
      if (canSend) {
        onSend()
        // Sending is a complete insert-mode action: drop focus like Escape so
        // the reader lands back in normal mode and can type : / page commands.
        blurComposerAndSettle()
      }
      return true
    }
    return false
  }

  // Close the picker on a click outside.
  useEffect(() => {
    const handler = () => {
      setPickerOpen(false)
      setModeOpen(false)
      setMoreOpen(false)
      setMenuOpen(false)
      setMenuQuery('')
      setMenuPath([])
      setMenuIndex(0)
      setSlashAnchor(null)
    }
    window.addEventListener('click', handler)
    return () => window.removeEventListener('click', handler)
  }, [])

  // Width budget for the action row. Every candidate count is tried against
  // the real row width using the natural widths of the pieces (measured once
  // while visible and remembered), so the same composer adapts to a wide view,
  // a half, or a third without a breakpoint.
  const collapseOrder = loneTarget
    ? (ctxPercent !== null ? ['command', 'mention', 'pct', 'model'] : ['command', 'mention', 'model'])
    : ['command', 'mention']
  const isCollapsed = (key: string) => {
    const i = collapseOrder.indexOf(key)
    return i >= 0 && i < collapsedCount
  }
  const hideCommand = isCollapsed('command')
  const hideMention = isCollapsed('mention')
  const hidePct = isCollapsed('pct')
  const hideModel = isCollapsed('model')
  const hasCollapsed = collapsedCount > 0 && collapseOrder.length > 0
  const rowGap = isMobile ? 4 : 12
  const decideRowTier = useCallback(() => {
    const row = rowRef.current
    if (!row) return
    const w = rowWidthsRef.current
    row.querySelectorAll<HTMLElement>('[data-w]').forEach((el) => {
      const key = el.dataset.w as string
      // The recipient group clips (that is how a long @-list fits); its own
      // scrollWidth is the natural width of the whole chip.
      const tokens = key === 'chip' ? el.querySelector<HTMLElement>('[data-w="chip-tokens"]') : null
      const width = tokens ? tokens.scrollWidth + 22 : el.offsetWidth
      if (width > 0) w[key] = width
    })
    const rowW = row.clientWidth
    if (rowW <= 0) return
    const commandW = w.command ?? 0
    const send = w.send ?? 0
    const more = w.more ?? 30
    const mentionW = w.mention ?? 0
    const nameW = w.name ?? 0
    const modelW = w.model ?? 0
    const pctW = w.pct ?? 0
    const chipW = w.chip ?? 0
    const order = loneTarget
      ? (ctxPercent !== null ? ['command', 'mention', 'pct', 'model'] : ['command', 'mention', 'model'])
      : ['command', 'mention']
    const needFor = (n: number) => {
      const hidden = new Set(order.slice(0, n))
      let total = 0
      let items = 0
      if (loneTarget) {
        const modelVis = !hidden.has('model')
        const pctVis = ctxPercent !== null && !hidden.has('pct')
        total += nameW + (modelVis ? modelW : 0) + (pctVis ? pctW : 0)
        if (modelVis || pctVis) total += 8
        items++
      } else {
        total += chipW
        items++
      }
      if (!hidden.has('mention')) { total += mentionW; items++ }
      if (!hidden.has('command')) { total += commandW; items++ }
      if (n > 0) { total += more; items++ }
      total += send
      items++
      total += rowGap * Math.max(0, items - 1)
      return total
    }
    let next = 0
    while (next < order.length && needFor(next) > rowW + 0.5) next++
    setCollapsedCount((prev) => (prev === next ? prev : next))
  }, [isMobile, loneTarget, ctxPercent, rowGap])

  // Re-decide after every render (a label or model name changed) and whenever
  // the pane's width changes (a divider drag, the view's column cap).
  useLayoutEffect(() => { decideRowTier() })
  useEffect(() => {
    const el = contentRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => decideRowTier())
    ro.observe(el)
    return () => ro.disconnect()
  }, [decideRowTier])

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

  // The @ picker offers every worker (a resource); the recipient chip's
  // picker stays on the talk partners, the only workers a message can be
  // addressed to. Archived workers are already out of the mentionable set.
  // No sleep/state filter here: the list reflects the worker roster as it is
  // (a suspended worker still lists; its offline state is what tells).
  const pickableWorkers = useMemo(() => {
    if (pickerFor === 'target') {
      // The prompt asks "who do you send this to?" inside the view you are
      // looking at, so it offers that view's workers; with no view selection
      // ("all") every partner stays available.
      return targetPrompt && promptChoices && promptChoices.length > 0
        ? partners.filter(w => promptChoices.includes(w.id))
        : partners
    }
    return mentionableWorkers
  }, [pickerFor, partners, mentionableWorkers, targetPrompt, promptChoices])
  // The picker's option list: one flat list, no tag groups. While searching the
  // best hit comes first — exact name, then prefix, then substring — so
  // spelling what you want puts it where the default highlight (and Enter)
  // lands. With no query, the recipients already addressed lead (in the chip's
  // order, so the two line up), then everyone else by display name.
  // The dropdown's sections, in the order they are listed: reason workers are
  // what a message is usually addressed to, then the other kinds a reason
  // worker may be pointed at as resources.
  const pickerGroupOf = useCallback((w: WorkerInfo) => {
    if (isReasonFamilyType(w.type)) return t('picker.group.reason')
    if (w.type === 'workspace') return t('picker.group.workspace')
    if (w.type === 'mcp') return t('picker.group.mcp')
    return t('picker.group.other')
  }, [t])
  const groupRank = (w: WorkerInfo) => {
    if (isReasonFamilyType(w.type)) return 0
    if (w.type === 'workspace') return 1
    if (w.type === 'mcp') return 2
    return 3
  }
  // Worker rows for a query and picker kind. The dropdown's search matches the
  // display name, the id, the type, the description and the tags.
  const workerRowsFor = (qRaw: string, forTarget: boolean): PickerOption[] => {
    const q = qRaw.trim().toLowerCase()
    const shown = !q ? pickableWorkers : pickableWorkers.filter(w =>
      w.id.toLowerCase().includes(q) ||
      mentionName(w).toLowerCase().includes(q) ||
      (w.type || '').toLowerCase().includes(q) ||
      (w.description || '').toLowerCase().includes(q) ||
      (w.tags || []).some(tag => tag.toLowerCase().includes(q)))
    let ordered: WorkerInfo[]
    if (q) {
      const rank = (w: WorkerInfo) => {
        const name = mentionName(w).toLowerCase()
        const id = w.id.toLowerCase()
        if (name === q || id === q) return 0
        return name.startsWith(q) || id.startsWith(q) ? 1 : 2
      }
      ordered = shown.slice().sort((a, b) =>
        rank(a) - rank(b) || groupRank(a) - groupRank(b) || mentionName(a).localeCompare(mentionName(b)))
    } else {
      const picked = forTarget
        ? checkedTargets.map(id => shown.find(w => w.id === id)).filter((w): w is WorkerInfo => !!w)
        : []
      const pickedIds = new Set(picked.map(w => w.id))
      const rest = shown
        .filter(w => !pickedIds.has(w.id))
        .slice()
        .sort((a, b) => groupRank(a) - groupRank(b) || mentionName(a).localeCompare(mentionName(b)))
      ordered = [...picked, ...rest]
    }
    return ordered.map(w => ({
      id: w.id,
      label: mentionName(w),
      sublabel: w.label ? w.id : undefined,
      // One line per worker: name + id. The description stays in the tooltip
      // (and the detail card), where it can be read without turning every row
      // into a two-line block.
      hint: w.description,
      // The recipient chip's picker is all reason workers; only the '@' picker
      // spans kinds and needs the sections.
      group: forTarget ? undefined : pickerGroupOf(w),
    }))
  }
  const pickList: PickerOption[] = workerRowsFor(pickerQuery, pickerFor === 'target')

  // ── Slash command menu data ──
  // Workspace workers whose mounts hold skills. Archived/suspended/offline
  // workers cannot answer the skills query, so they stay out of the picker.
  const skillableWorkers = useMemo(
    () => workers
      .filter(w => w.type === 'workspace' && !archived.has(w.id) && w.state !== 'suspended' && w.state !== 'stopped' && w.online !== false)
      .sort((a, b) => mentionName(a).localeCompare(mentionName(b))),
    [workers, archived],
  )

  // Prefetch once per set of workspace workers, and the project's programs
  // once on mount, so opening the menu has the lists ready. The polling
  // refresh changes the worker array identity but not the ids; keying on the
  // ids avoids re-running the effect on every poll.
  const skillWorkerKey = skillableWorkers.map(w => w.id).join('\n')
  useEffect(() => {
    for (const w of skillableWorkers) void prefetchWorkerSkills(w.id)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [skillWorkerKey])
  useEffect(() => {
    void prefetchPrograms()
  }, [])

  // Keep the slash popup anchored if the window is resized while it is open.
  useEffect(() => {
    if (!menuOpen || menuSource !== 'slash') return
    const reposition = () => {
      const pos = composerRef.current?.getCaret() ?? input.length
      const before = input.slice(0, pos)
      const m = before.match(/(^|\s)\/([^\s]*)$/)
      if (!m) return
      const r = composerRef.current?.getCaretRect((m.index ?? 0) + m[1].length)
      if (r) setSlashAnchor(r)
    }
    window.addEventListener('resize', reposition)
    return () => window.removeEventListener('resize', reposition)
  }, [menuOpen, menuSource, input])

  const menuQ = menuQuery.trim().toLowerCase()
  // At the worker level a query keeps a worker when it matches the worker
  // itself, any known skill, or while its skill list is still loading (cannot
  // rule it out yet) — so typing "/review" narrows to workers exposing review.
  const skillWorkerMatches = (w: WorkerInfo, q: string) => {
    if (!q) return true
    if (mentionName(w).toLowerCase().includes(q) || w.id.toLowerCase().includes(q) || (w.description || '').toLowerCase().includes(q)) return true
    const entry = skillEntry(w.id)
    if (entry.status !== 'ready') return true
    return entry.skills.some(s => skillMatches(s, q))
  }
  const programsState = programEntry()
  // Level 1 of the '@' root: one directory per reference kind. Attachments
  // lead: bringing a file in is the most common move, and a long list would
  // otherwise push it below every worker.
  const categoryOptionsFor = (qRaw: string): PickerOption[] => {
    const rows: PickerOption[] = [
      { id: 'cat:attach', label: t('picker.cat.attach'), hint: t('slash.attach.desc') },
      { id: 'cat:skill', label: t('picker.cat.skill'), hasChildren: true },
      { id: 'cat:program', label: t('picker.cat.program'), hasChildren: true },
      { id: 'cat:worker', label: t('picker.cat.worker'), hasChildren: true },
    ]
    const q = qRaw.trim().toLowerCase()
    if (!q) return rows
    return rows.filter(r => (r.label + ' ' + (r.hint || '') + ' ' + r.id).toLowerCase().includes(q))
  }
  // Skills, one level deeper than the other kinds: a workspace worker first
  // (skills belong to a mount of a worker), then its skills.
  const skillWorkerOptionsFor = (qRaw: string): PickerOption[] => {
    const q = qRaw.trim().toLowerCase()
    const out: PickerOption[] = []
    for (const w of skillableWorkers) {
      const entry = skillEntry(w.id)
      if (entry.status !== 'ready' || entry.skills.length === 0) continue
      if (q && !(
        mentionName(w).toLowerCase().includes(q) ||
        w.id.toLowerCase().includes(q) ||
        entry.skills.some(sk =>
          sk.name.toLowerCase().includes(q) ||
          (sk.path || '').toLowerCase().includes(q) ||
          (sk.description || '').toLowerCase().includes(q))
      )) continue
      out.push({
        id: `skillworker:${w.id}`,
        label: mentionName(w),
        sublabel: w.label ? w.id : undefined,
        hint: t('picker.skill.count', { n: entry.skills.length }),
        hasChildren: true,
      })
    }
    return out
  }
  // One workspace worker's skills, as picker rows.
  const skillsOf = (workerId: string, q: string): PickerOption[] => {
    const entry = skillEntry(workerId)
    if (!workerId || entry.status !== 'ready') return []
    const out: PickerOption[] = []
    for (const sk of entry.skills) {
      const key = sk.path || sk.name
      if (q && !(
        sk.name.toLowerCase().includes(q) ||
        key.toLowerCase().includes(q) ||
        (sk.description || '').toLowerCase().includes(q)
      )) continue
      // The mount-relative path, so the row's title stays the name: the
      // absolute path is long enough to squeeze it out of the line.
      const rel = sk.mount && sk.path.startsWith(sk.mount)
        ? sk.path.slice(sk.mount.length).replace(/^\/+/, '')
        : sk.path
      out.push({
        id: `skill:${workerId}:${key}`,
        // The name is what a skill IS; an unnamed one falls back to its last
        // path segment, never to the whole path as the row's title.
        label: sk.name || key.split('/').filter(Boolean).pop() || key,
        sublabel: rel,
        hint: [sk.description, sk.path].filter(Boolean).join(' · '),
      })
    }
    return out
  }
  // Programs available to the project.
  const programOptionsFor = (qRaw: string): PickerOption[] => {
    const q = qRaw.trim().toLowerCase()
    return programEntry().programs
      .filter(prog => !q || programMatches(prog, q))
      .map(prog => ({
        id: 'program:' + prog.name,
        label: prog.name,
        hint: prog.description,
        group: t('picker.group.program'),
      }))
  }
  // Resolve any level of the @ reference directory for a query. Shared by the
  // main list, the side panels and keyboard drill-down.
  const entriesForPath = (path: string[], q: string): PickerOption[] => {
    const query = q.trim().toLowerCase()
    if (path.length === 0) return categoryOptionsFor(query)
    if (path[0] === 'worker') return workerRowsFor(query, false)
    if (path[0] === 'program') return programOptionsFor(query)
    if (path[0] === 'skill') {
      if (path.length === 1) return skillWorkerOptionsFor(query)
      return skillsOf(path[1], query)
    }
    return []
  }
  // The next level an option opens, or null for a leaf (whose hover shows its
  // own details instead). Attachments open the file dialog — nothing to list.
  const childPathOf = (opt: PickerOption | undefined, basePath: string[]): string[] | null => {
    if (!opt) return null
    if (basePath.length === 0) {
      if (opt.id === 'cat:skill') return ['skill']
      if (opt.id === 'cat:program') return ['program']
      if (opt.id === 'cat:worker') return ['worker']
      return null
    }
    if (basePath[0] === 'skill' && basePath.length === 1 && opt.id.startsWith('skillworker:')) {
      return ['skill', opt.id.slice('skillworker:'.length)]
    }
    return null
  }
  const cascadeLevelTitle = (path: string[], parent?: PickerOption): string => {
    if (path[0] === 'skill') {
      if (path.length > 1) {
        if (parent?.label) return parent.label
        const w = skillableWorkers.find(x => x.id === path[1])
        return w ? mentionName(w) : path[1]
      }
      return t('picker.cat.skill')
    }
    if (path[0] === 'program') return t('picker.cat.program')
    if (path[0] === 'worker') return t('picker.cat.worker')
    return parent?.label ?? ''
  }
  const allPrograms = programsState.programs
  // Group programs by the first segment of their slash-name; flat names land
  // in the trailing "other" group.
  const programGroups = useMemo(() => {
    const map = new Map<string, { key: string; prefix: string | null; programs: ProgramInfo[] }>()
    for (const p of allPrograms) {
      const prefix = programGroupOf(p.name)
      const key = programGroupKey(prefix)
      const g = map.get(key) ?? { key, prefix, programs: [] }
      g.programs.push(p)
      map.set(key, g)
    }
    const list = [...map.values()]
    for (const g of list) g.programs.sort((a, b) => a.name.localeCompare(b.name))
    list.sort((a, b) => {
      if (a.prefix === null) return 1
      if (b.prefix === null) return -1
      return a.prefix.localeCompare(b.prefix)
    })
    return list
  }, [allPrograms])
  const programGroupLabel = (prefix: string | null) => prefix ?? t('picker.program.other')
  // With no slash-prefixed program names at all there is no grouping level:
  // the program list is shown flat, without a lone "other" bucket.
  const hasProgramGroups = programGroups.some(g => g.prefix !== null)
  const programDescendantMatches = (q: string) =>
    programGroups.some(g =>
      ((g.prefix !== null || hasProgramGroups) && programGroupLabel(g.prefix).toLowerCase().includes(q)) ||
      g.programs.some(p => programMatches(p, q)))

  const skillShownWorkers = skillableWorkers.filter(w => skillWorkerMatches(w, menuQ))
  const menuWorkerId = menuPath[2] ?? ''
  const menuWorker = workers.find(w => w.id === menuWorkerId)
  const menuSkillEntry = skillEntry(menuWorkerId)
  const menuSkillPage = menuPath[0] === 'experience' && menuPath[1] === 'skills' && menuPath.length === 3
  const skillShownSkills = menuSkillPage ? menuSkillEntry.skills.filter(s => skillMatches(s, menuQ)) : []
  const skillWorkerOptions: PickerOption[] = skillShownWorkers.map(w => ({
    id: w.id,
    label: mentionName(w),
    sublabel: w.label ? w.id : undefined,
    description: w.description,
    hint: w.id,
  }))
  const skillOptions: PickerOption[] = skillShownSkills.map(s => ({
    id: s.path || s.name,
    label: s.name,
    description: s.description,
    hint: s.path,
  }))

  // Programs: group page, then the programs inside the selected group. When
  // the project has no slash-prefixed names the group page is skipped and the
  // flat list (no "other" group) is the programs page itself.
  const menuProgramGroupPage = menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 2 && hasProgramGroups
  const menuFlatProgramPage = menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 2 && !hasProgramGroups
  const menuProgramListPage = (menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 3) || menuFlatProgramPage
  const menuProgramGroupId = menuPath[0] === 'experience' && menuPath[1] === 'programs' && menuPath.length === 3 ? menuPath[2] : ''
  const currentProgramGroup = programGroups.find(g => g.key === menuProgramGroupId)
  const currentProgramGroupPrefix = currentProgramGroup ? currentProgramGroup.prefix : programGroupPrefix(menuProgramGroupId)
  const shownProgramGroups = programGroups.filter(g =>
    !menuQ ||
    programGroupLabel(g.prefix).toLowerCase().includes(menuQ) ||
    g.programs.some(p => programMatches(p, menuQ)))
  const shownPrograms = menuFlatProgramPage
    ? allPrograms.filter(p => programMatches(p, menuQ))
    : menuProgramListPage
      ? (currentProgramGroup?.programs ?? []).filter(p => programMatches(p, menuQ))
      : []
  const programGroupOptions: PickerOption[] = shownProgramGroups.map(g => ({
    id: g.key,
    label: programGroupLabel(g.prefix),
    sublabel: t('picker.program.count', { n: g.programs.length }),
    description: g.programs.map(p => p.name).join(', '),
    hint: g.prefix ? `${g.prefix}/…` : t('picker.program.other'),
  }))
  const programOptions: PickerOption[] = shownPrograms.map(p => ({
    id: p.name,
    label: p.name,
    description: p.description,
    hint: p.name,
  }))

  // Skill and program entries shared by the slash root and the experience
  // button's first page. A query keeps an entry when it matches the entry
  // itself, or when anything below it matches, so typing "/review" or "/ptc"
  // still surfaces the branch instead of hiding it as a non-match.
  const experienceOptions: PickerOption[] = [
    { id: 'skills', label: t('slash.skills'), description: t('slash.skills.desc'), hint: t('picker.skill.worker') },
    { id: 'programs', label: t('slash.programs'), description: t('slash.programs.desc'), hint: t('picker.program.group') },
  ].filter(o => {
    if (!menuQ) return true
    if (o.label.toLowerCase().includes(menuQ) || (o.description || '').toLowerCase().includes(menuQ)) return true
    if (o.id === 'skills') return skillableWorkers.some(w => skillWorkerMatches(w, menuQ))
    return programDescendantMatches(menuQ)
  })

  // The slash root lists direct control commands. Resource references live
  // in the @ picker (workers, skills, programs, attachments); these entries
  // dispatch an event and never become draft text.
  const slashCommands: Array<{
    id: SlashCommand
    label: string
    sublabel: string
    description: string
    keywords: string
  }> = [
    {
      id: 'continue',
      label: t('slash.continue'),
      sublabel: 'worker.input',
      description: t('slash.continue.desc'),
      keywords: 'continue resume 继续',
    },
    {
      id: 'stop',
      label: t('slash.stop'),
      sublabel: 'worker.abort',
      description: t('slash.stop.desc'),
      keywords: 'stop abort 停止',
    },
    {
      id: 'compact',
      label: t('slash.compact'),
      sublabel: 'context.compress',
      description: t('slash.compact.desc'),
      keywords: 'compact compress 压缩',
    },
  ]
  const slashRootOptions: PickerOption[] = slashCommands
    .filter(c => !menuQ
      || c.label.toLowerCase().includes(menuQ)
      || c.sublabel.toLowerCase().includes(menuQ)
      || c.description.toLowerCase().includes(menuQ)
      || c.keywords.toLowerCase().includes(menuQ))
    .map(c => ({
      id: 'command:' + c.id,
      label: c.label,
      sublabel: c.sublabel,
      description: c.description,
    }))

  const programEmptyMessage = (total: number) => {
    if (programsState.status === 'loading' || programsState.status === 'idle') return t('talk.program.loading')
    if (programsState.status === 'error') return t('talk.program.loadError')
    return total === 0 ? t('talk.program.empty') : t('talk.skill.noMatch')
  }

  let menuPage: SlashMenuPage
  if (menuPath.length === 0) {
    menuPage = {
      header: t('picker.slash.root'),
      options: slashRootOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.slash.search'),
      emptyMessage: t('slash.noMatch'),
    }
  } else if (menuPath.length === 1) {
    menuPage = {
      header: t('picker.experience'),
      options: experienceOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.experience.search'),
      emptyMessage: t('slash.noMatch'),
    }
  } else if (menuPath[1] === 'skills' && menuPath.length === 2) {
    menuPage = {
      header: t('picker.skill.worker'),
      options: skillWorkerOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.skill.searchWorker'),
      emptyMessage: skillableWorkers.length === 0 ? t('talk.skill.noWorkers') : t('talk.skill.noMatch'),
    }
  } else if (menuPath[1] === 'skills') {
    menuPage = {
      header: t('picker.skill.skills', { worker: menuWorker ? mentionName(menuWorker) : menuWorkerId }),
      options: skillOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.skill.searchSkill'),
      emptyMessage: menuSkillEntry.status === 'loading' || menuSkillEntry.status === 'idle'
        ? t('talk.skill.loading')
        : menuSkillEntry.status === 'error'
          ? t('talk.skill.loadError')
          : menuSkillEntry.skills.length === 0
            ? t('talk.skill.empty')
            : t('talk.skill.noMatch'),
    }
  } else if (menuProgramGroupPage) {
    menuPage = {
      header: t('picker.program.group'),
      options: programGroupOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.program.searchGroup'),
      emptyMessage: programEmptyMessage(allPrograms.length),
    }
  } else {
    const groupPrefix = currentProgramGroup ? currentProgramGroup.prefix : programGroupPrefix(menuProgramGroupId)
    menuPage = {
      header: menuFlatProgramPage
        ? t('picker.program.all')
        : t('picker.program.programs', { group: programGroupLabel(groupPrefix) }),
      options: programOptions,
      onSelect: menuSelect,
      searchPlaceholder: t('picker.program.searchProgram'),
      emptyMessage: menuFlatProgramPage
        ? programEmptyMessage(allPrograms.length)
        : programEmptyMessage(currentProgramGroup?.programs.length ?? 0),
    }
  }
  const menuOptionIds = menuPage.options.map(o => o.id)
  const menuActiveIndex = menuOptionIds.length > 0 && menuIndex >= 0
    ? Math.min(menuIndex, menuOptionIds.length - 1)
    : -1
  // Slash root ([]) shows skills/programs directly; the next page is two deep
  // (['experience', 'skills'|'programs']), so both sources allow back past 1.
  const menuCanGoBack = menuPath.length > 1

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
  const currentModeHint = modeOptions.find(m => m.id === inputMode)?.hint
  const sendModeKey = inputMode === 'interrupt'
    ? 'talk.input.send.mode.interrupt'
    : inputMode === 'schedule'
      ? 'talk.input.send.mode.schedule'
      : 'talk.input.send.mode.append'
  const sendModeLabel = t(sendModeKey)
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
  // Fixed desktop default: the editor plus its chrome (action row 30 +
  // bottom padding 12 + top border 1 = 43) is 146px, the same height as the
  // collapsed swapped-sidebar band + footer above the window bottom, so the
  // composer's top border stays on the sidebar's divider without measuring the
  // DOM at runtime. Mobile has no sidebar divider and keeps its own defaults.
  // Clamped to the window so a very short window still leaves room to read.
  const editorDefaultH = isMobile
    ? 79 + 30
    : Math.max(MIN_BOX_H, Math.min(maxBoxHeight(), TALK_COMPOSER_EDITOR_H))
  // The default is also the drag floor: the box may grow above it but never
  // be pulled below it on desktop.
  const minEditorH = isMobile ? MIN_BOX_H : Math.max(MIN_BOX_H, editorDefaultH)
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
  // While a drag is in flight the host is painted directly; if an unrelated
  // render lands mid-drag, keep the in-flight height instead of snapping back
  // to the pre-drag state.
  const liveHeight = resizeRef.current ? resizeRef.current.h : boxH
  // The expand button is pointless once the box is already at least as tall
  // as the preset — expanding would shrink it. It stays visible while the
  // preset is on, so the box can be collapsed back.
  const showExpand = boxState.expanded || boxH === null || boxH < expandedBoxHeight()

  // Drag the grip: the panel grows upward, so a pointer that moves up makes
  // the box taller. The start height is the textarea's measured height
  // (its natural 3-row size when no explicit height is set yet).
  const startResize = (clientY: number) => {
    // Pointer and mouse handlers can both fire for the same press; only one
    // drag session may be active at a time.
    if (resizeRef.current) return
    // WKWebView's focused contenteditable makes live layout changes crawl in
    // some conversations (seen in the desktop shell, not Safari); the same
    // drag is smooth once the editor is blurred. Blur for the duration of the
    // drag and put focus back when it ends.
    const hadEditorFocus = editorStillFocused()
    if (hadEditorFocus) blurComposer()
    const startH = composerRef.current?.getHeight() || MIN_BOX_H
    resizeRef.current = { startY: clientY, startH, h: startH }
    document.body.style.cursor = 'ns-resize'
    document.body.style.userSelect = 'none'
    // A plain click on the line must not count as a resize (or switch the box
    // out of auto/collapsed mode); only actual movement commits a height.
    let moved = false
    let raf = 0
    // Apply the live height straight to the composer host once per frame. A
    // React setState per pointermove re-rendered this whole composer while the
    // CodeMirror editor was focused, which made the drag crawl. The committed
    // height is written once, on release.
    const paintHeight = () => {
      raf = 0
      const st = resizeRef.current
      if (st) composerRef.current?.setHeight(st.h)
    }
    const onMove = (ev: Event) => {
      const y = (ev as MouseEvent).clientY
      if (!moved && Math.abs(y - clientY) < 3) return
      moved = true
      const st = resizeRef.current
      if (!st) return
      const next = st.startH - (y - st.startY)
      st.h = Math.round(Math.min(maxBoxHeight(), Math.max(minEditorH, next)))
      if (!raf) raf = requestAnimationFrame(paintHeight)
    }
    const onUp = () => {
      if (raf) cancelAnimationFrame(raf)
      // Listen for both families: WKWebView can starve one stream while a
      // contenteditable is focused, and a focused editor is exactly when the
      // drag must still keep up. No setPointerCapture here — it is not needed
      // with window capture listeners, and capture on the moving handle
      // interacted badly with the focused WebKit editor.
      window.removeEventListener('pointermove', onMove, true)
      window.removeEventListener('mousemove', onMove, true)
      window.removeEventListener('pointerup', onUp, true)
      window.removeEventListener('mouseup', onUp, true)
      window.removeEventListener('pointercancel', onUp, true)
      window.removeEventListener('blur', onUp)
      document.body.style.cursor = ''
      document.body.style.userSelect = ''
      const st = resizeRef.current
      resizeRef.current = null
      if (moved && st) {
        // A drag leaves the collapsed and expanded presets, then commits the
        // final height in one render.
        setCollapsedToDefault(false)
        saveBox({ h: st.h, expanded: false })
      }
      if (hadEditorFocus) {
        requestAnimationFrame(() => composerRef.current?.focus())
      }
    }
    // Capture phase: runs before any handler on a focused editor can stop the
    // event, so dragging the top border stays responsive while typing.
    window.addEventListener('pointermove', onMove, true)
    window.addEventListener('mousemove', onMove, true)
    window.addEventListener('pointerup', onUp, true)
    window.addEventListener('mouseup', onUp, true)
    window.addEventListener('pointercancel', onUp, true)
    window.addEventListener('blur', onUp)
  }
  const onResizeDown = (e: React.PointerEvent | React.MouseEvent) => {
    e.preventDefault()
    // The editor may be focused while dragging. Keep this press from reaching
    // the editor/global handlers.
    e.stopPropagation()
    startResize(e.clientY)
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

  const modelFieldLabel: CSSProperties = { display: 'flex', flexDirection: 'column', gap: 4, fontSize: fontSizes.xs, color: colors.textDimmed }
  // Open (or close) the model popover anchored above the model label, or above
  // the More button when the label itself is folded away.
  const toggleModelOpen = (anchor?: { left: number; right: number; top: number; bottom: number } | null) => {
    setCtxAnchor(null)
    if (modelOpen) {
      setModelPop(null)
      setModelOpen(false)
      return
    }
    const r = anchor ?? modelRef.current?.getBoundingClientRect()
    if (r) {
      const half = isMobile ? 140 : 160
      setModelPop({
        left: Math.max(8 + half, Math.min((r.left + r.right) / 2, window.innerWidth - 8 - half)),
        bottom: window.innerHeight - r.top + 6,
      })
    }
    setModelOpen(true)
  }
  const modelPickerBody = (
    <>
      <ModelPickerFields
        providers={modelProviders}
        provider={selProvider}
        model={selModel}
        effort={selEffort}
        contextWindow={selContextWindow}
        loading={modelBusy}
        error={modelErr}
        onContextWindowCommit={(v) => { void commitModel('', '', undefined, v) }}
        onChange={(next, reason) => {
          setSelProvider(next.provider)
          setSelModel(next.model)
          setSelEffort(next.effort)
          setSelContextWindow(next.contextWindow)
          if (reason === 'effort') void commitModel('', '', next.effort)
          else if (reason === 'context') { /* commit on slider release */ }
          else {
            const capChanged = next.contextWindow !== (currentSel.context_window_cap ?? 0)
            void commitModel(next.provider, next.model, next.effort, capChanged ? next.contextWindow : undefined)
          }
        }}
      />
      <div style={{ height: 14, display: 'flex', alignItems: 'center', justifyContent: 'center', flexShrink: 0 }}>
        {modelBusy && (
          <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 1.5, borderColor: colors.accent, borderTopColor: 'transparent' }} />
        )}
      </div>
    </>
  )
  const modelChip = loneTarget ? (
    // The model name and the context percentage sit flush (each control brings
    // its own padding); only the worker name keeps a gap before the model.
    <div data-w="chip" style={{ position: 'relative', display: 'flex', alignItems: 'center', minWidth: 0, marginRight: 'auto', marginLeft: -8, overflow: 'hidden' }}>
      {/* No frame in single mode: the fixed target reads as a line of text.
          The worker name opens its detail overlay; the model name is the
          provider/model/effort control. The -8px left offset cancels the
          button's hover-band padding so the name stays flush with the editor
          text column whether or not it is hovered. */}
      <span data-w="name" style={{ display: 'inline-flex', flexShrink: 0, minWidth: 0, marginRight: (!hideModel || (ctxPercent !== null && !hidePct)) ? 8 : 0 }}>
      <TextButton
        band
        onClick={(e) => { e.stopPropagation(); onOpenDetail?.(loneTarget) }}
        title={t('badge.menu.detail')}
        style={{ color: colors.accent, whiteSpace: 'nowrap', borderRadius: 'var(--niq-control-radius)' }}
      >
        @{nameOf(loneTarget)}
      </TextButton>
      </span>
      {/* The narrowest pane keeps only the worker's name: the model and the
          usage readout are what it can look up elsewhere. */}
      {!hideModel && (
      <span ref={modelRef} data-w="model" style={{ position: 'relative', display: 'inline-flex', minWidth: 0, flexShrink: 0 }}>
        <TextButton
          band
          onClick={(e) => {
            e.stopPropagation()
            toggleModelOpen()
          }}
          title={t('talk.target.modelTooltip', { name: nameOf(loneTarget) })}
          style={{ borderRadius: 'var(--niq-control-radius)' }}
        >
          {modelBusy && !modelInfo ? (
            <span className="niq-spinner" style={{ width: 11, height: 11, borderWidth: 1.5, borderColor: colors.textDimmed, borderTopColor: 'transparent' }} />
          ) : (
            <span style={{ position: 'relative', display: 'inline-flex', minWidth: 0, overflow: 'hidden' }}>
              <span
                key={shownModelName}
                className={prevModelName ? 'name-swap-in' : undefined}
                style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
              >
                {shownModelName}
              </span>
              {prevModelName && (
                <span
                  aria-hidden
                  className="name-swap-out"
                  style={{
                    position: 'absolute', left: 0, top: 0, minWidth: 0,
                    overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', pointerEvents: 'none',
                  }}
                >
                  {prevModelName}
                </span>
              )}
            </span>
          )}
        </TextButton>
      </span>
      )}
        {modelOpen && isMobile && (
          <Modal
            onClose={() => { setModelPop(null); setModelOpen(false) }}
            title={t('talk.target.modelTooltip', { name: nameOf(loneTarget) })}
            headerBorder
            width={480}
            maxHeight="82vh"
            padded={false}
            zIndex={400}
            bodyStyle={{ padding: '12px 16px 16px', paddingBottom: 'calc(16px + env(safe-area-inset-bottom))' }}
          >
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>{modelPickerBody}</div>
          </Modal>
        )}
        {modelOpen && !isMobile && (
          <div ref={modelPopRef} style={{
            // Centred on the model name, not on the whole chip.
            position: 'fixed', left: modelPop?.left, bottom: modelPop?.bottom, transform: 'translateX(-50%)', zIndex: 100,
            width: 320, padding: 12, display: 'flex', flexDirection: 'column', gap: 10,
            background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
            boxShadow: 'var(--niq-popup-shadow)', cursor: 'default',
          }}>
            {modelPickerBody}
          </div>
        )}
      {!hidePct && ctxPercent !== null && (
        <span data-w="pct" style={{ display: 'inline-flex', flexShrink: 0 }}>
        <TextButton
          band
          onClick={(e) => {
            e.stopPropagation()
            setModelOpen(false)
            const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
            setCtxAnchor((prev) => prev ? null : { left: r.left, right: r.right, top: r.top, bottom: r.bottom })
          }}
          title={t('talk.usage.tooltipLast')}
          style={{ fontVariantNumeric: 'tabular-nums', borderRadius: 'var(--niq-control-radius)' }}
        >
          {Math.round(ctxPercent)}%
        </TextButton>
        </span>
      )}
      {ctxAnchor && ctxMeta && (
        <ContextUsagePanel
          meta={ctxMeta}
          anchor={ctxAnchor}
          align="center"
          onClose={() => setCtxAnchor(null)}
          workerId={loneTarget || undefined}
          onOpenDetail={onOpenDetail}
          lastRound
        />
      )}
    </div>
  ) : null
  const targetChip = loneTarget ? modelChip : (
    <div style={{ position: 'relative', display: 'flex', minWidth: 0, ...(isMobile ? { flexShrink: 1 } : { marginRight: 'auto' }) }}>
        <span
          data-w="chip"
          data-picker-trigger="target"
          onClick={(e) => {
            e.stopPropagation()
            // The chip shows the whole recipient set, so the picker edits that
            // set — the draft is only touched to drop a typed mention.
            if (menuOpen) closeSlashMenu()
            setPickerFor('target')
            setPickerQuery('')
            setMentionIndex(-1)
            anchorAbove(e.currentTarget)
            setPickerOpen(v => !v)
          }}
          title={recipients.length > 0
            ? t('talk.input.targets.tooltip', { targets: targetsLabel })
            : t('talk.input.noTarget.tooltip')}
          style={{
            display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: actionFont, lineHeight: '20px',
            color: recipients.length > 0 ? colors.accent : colors.textDimmed,
            border: '1px solid ' + (recipients.length > 0 ? colors.accentBorder : colors.border),
            borderRadius: 'var(--niq-control-radius)', padding: '4px 10px', cursor: 'pointer', userSelect: 'none',
            // A narrow pane squeezes the chip, never the controls beside it.
            minWidth: 0,
          }}
        >
          {/* Recipients as tokens rather than a comma-separated string. The
              group clips (never wraps) so the mobile button row keeps its
              height; the tooltip lists every recipient. */}
          <span data-w="chip-tokens" style={{ display: 'inline-flex', alignItems: 'center', gap: 4, minWidth: 0, overflow: 'hidden' }}>
            {recipients.length === 0 ? (
              <span style={{ whiteSpace: 'nowrap' }}>{t('talk.input.noTarget')}</span>
            ) : (
              <>
                {shownTargets.map(id => (
                  <span
                    key={id}
                    style={{
                      display: 'inline-flex', alignItems: 'center', gap: 1,
                      background: colors.bgChip, borderRadius: 0, padding: '0 6px',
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
              border: '1px solid ' + colors.warn, borderRadius: 'var(--niq-control-radius)',
              padding: '4px 10px', userSelect: 'none',
            }}
          >
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {t('talk.input.noTarget.hint')}
            </span>
          </span>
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
      // The composer's controls share the global --niq-control-radius corner:
      // real <button>s take it via [data-niq-sharp], and the span-based
      // triggers set the same variable themselves.
      data-niq-sharp=""
      // flexShrink 0: a taller input box takes its room from the message
      // list above, never from the input itself.
      style={{ padding: isMobile ? '0 12px' : '0 24px', background: inputBg, borderTop: '1px solid ' + colors.border, position: 'relative', flexShrink: 0, paddingBottom: 'calc(12px + env(safe-area-inset-bottom, 0px))', ...(dragging ? { outline: '2px dashed ' + colors.accent, outlineOffset: -2 } : {}) }}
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
        onPointerDown={onResizeDown}
        onMouseDown={onResizeDown}
        onDoubleClick={resetBoxHeight}
        title={t('talk.input.resize.tooltip')}
        style={{
          position: 'absolute', top: -6, left: 0, right: 0, height: 13, zIndex: 2,
          cursor: 'ns-resize', touchAction: 'none', userSelect: 'none',
        }}
      />

      {/* The composer's contents share the messages' column edges, whatever
          width the talk view is set to. */}
      <div ref={contentRef} style={contentWidth ? { width: '100%', maxWidth: contentWidth, marginLeft: 'auto', marginRight: 'auto' } : undefined}>
      <div style={{ position: 'relative', height: 0 }}>
        {/* Input-size toggle: at the panel's top-right, as before. The editor
            reserves a matching right inset so the first line never runs under
            it (see MarkdownComposer's rightInset). */}
        {showExpand && (
          <ChevronButton
            direction={boxState.expanded ? 'down' : 'up'}
            onClick={toggleExpand}
            title={boxState.expanded ? t('talk.input.collapse.tooltip') : t('talk.input.expand.tooltip')}
            width={isMobile ? 30 : GRIP_LENGTH}
            height={isMobile ? 18 : GRIP_THICKNESS}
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
              onMouseEnter={(e) => {
                const content = a.kind === 'image'
                  ? imageHoverContent({
                      noun: t('talk.image.kind'),
                      n: a.n,
                      src: a.data ? `data:${a.mime};base64,${a.data}` : undefined,
                      name: a.name,
                      size: a.size,
                    }, t)
                  : fileHoverContent({ name: a.name, path: a.path, size: a.size }, t)
                showChipHover(e.currentTarget, content, colors)
              }}
              onMouseLeave={(e) => hideChipHover(e.currentTarget)}
              style={{
                display: 'inline-flex', alignItems: 'center', gap: 6, padding: '3px 8px',
                border: '1px solid ' + colors.border, borderRadius: 0, background: colors.bgLight,
                fontSize: fontSizes.sm, color: colors.textDim, userSelect: 'none',
              }}
            >
              {a.kind === 'image' ? (
                <img src={`data:${a.mime};base64,${a.data}`} alt={a.name} style={{ width: 28, height: 28, objectFit: 'cover', borderRadius: 0, display: 'block' }} />
              ) : (
                <span>{'📄'}</span>
              )}
              {a.n && (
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
        height={liveHeight}
        fontSize={editorFont}
        minHeight={editorDefaultH}
        maxHeight={editorMaxH}
        rightInset={isMobile ? 48 : 44}
        colors={colors}
        t={t}
        mentions={mentionSpellingList}
        attachments={attachments}
      />
      {/* In a narrow pane the row never wraps: the chip (whose recipient group
          already clips) gives way instead, and the controls keep their one
          line. Everywhere else the row is allowed to wrap. */}
      <div ref={rowRef} style={{ position: 'relative', display: 'flex', flexWrap: 'nowrap', gap: rowGap, justifyContent: 'flex-end', alignItems: 'center', minWidth: 0 }}>
        {targetChip}
        {/* The @-mention picker lives on the row, not inside the target chip:
            single-select mode replaces the chip with the model readout, and
            the picker must still open when an @ is typed there. */}
        {pickerOpen && pickerFor === 'target' && (
          <div style={{
            // Anchored, not docked: above the recipient chip that opened it.
            // Clamped into the window; on mobile the panel centres itself.
            // Above the split divider (zIndex 800) so the divider line never
            // cuts across the mention picker in a split view.
            position: 'fixed',
            zIndex: 900,
            left: Math.max(8, Math.min(pickerAnchor?.left ?? 8, (window.innerWidth || 320) - 300)),
            ...(pickerAnchor?.above
              ? { bottom: Math.max(8, window.innerHeight - pickerAnchor.top + 4) }
              : { top: (pickerAnchor?.bottom ?? 120) + 4 }),
          }}>
            <PickerDropdown
              header={targetPrompt ? t('talk.targetPrompt.title') : ''}
              options={pickList}
              selectedIds={checkedTargets}
              activeIndex={pickList.length > 0 && mentionIndex >= 0 ? Math.min(mentionIndex, pickList.length - 1) : -1}
              onActiveIndexChange={setMentionIndex}
              onSelect={(id) => commitPicker(id, true)}
              width={isMobile ? 480 : 280}
              onExpand={() => { setPickerOpen(false); setTargetModalOpen(true) }}
              expandLabel={t('sidebar.workerSelector.expandShort')}
              searchValue={pickerQuery}
              onSearchValueChange={(v) => { setPickerQuery(v); setMentionIndex(0) }}
              onSearchKeyDown={(e) => { if (handlePickerKey(e)) e.preventDefault() }}
              searchPlaceholder={t('workerPicker.search')}
              onDismiss={closePicker}
              outsideIgnore={(target) => !!target.closest('[data-picker-trigger="target"]')}
            />
          </div>
        )}
        {pickerOpen && pickerFor === 'text' && (
          <CascadePicker
            key={pickerKey}
            anchor={pickerAnchor ?? { left: 8, top: 0, bottom: 120, above: false }}
            initialQuery={pickerInitialQuery}
            getItems={entriesForPath}
            getChildPath={childPathOf}
            getLevelTitle={cascadeLevelTitle}
            isSelected={(it) => checkedTargets.includes(it.id)}
            onSelect={handleCascadeSelect}
            onClose={closePickerAndFocus}
            onDismiss={closePicker}
            onBackspaceAtRoot={handlePickerRootBackspace}
            searchPlaceholder={t('workerPicker.search')}
            // The root is just the four reference categories (attach / skills /
            // programs / workers): no search box there; search belongs to the
            // levels that actually list references.
            searchable={(p) => p.length > 0}
            renderHeader={({ path, setPath }) => {
              const workerId = path[1]
              const crumbs: { label: string; path: string[] }[] = [{ label: t('picker.mention'), path: [] }]
              if (path.length > 0) {
                crumbs.push({
                  label: path[0] === 'worker' ? t('picker.cat.worker')
                    : path[0] === 'skill' ? t('picker.cat.skill')
                      : path[0] === 'program' ? t('picker.cat.program') : '',
                  path: [path[0]],
                })
              }
              if (workerId && path[0] === 'skill') {
                const w = skillableWorkers.find(x => x.id === workerId)
                crumbs.push({ label: w ? mentionName(w) : workerId, path: ['skill', workerId] })
              }
              return (
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
                  {crumbs.map((cr, i) => (
                    <span key={i} style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
                      {i > 0 && <span style={{ color: colors.textDimmed }}>{'\u203a'}</span>}
                      <span
                        role={i < crumbs.length - 1 ? 'button' : undefined}
                        onClick={i < crumbs.length - 1 ? () => setPath(cr.path) : undefined}
                        style={{ cursor: i < crumbs.length - 1 ? 'pointer' : 'default', color: i < crumbs.length - 1 ? colors.textDim : colors.textDimmed }}
                      >
                        {cr.label}
                      </span>
                    </span>
                  ))}
                </span>
              )
            }}
          />
        )}
        {/* File picker: non-image files upload to the project's upload dir
            and enter the input as path references. */}
        <input
          ref={fileInputRef}
          type="file"
          multiple
          style={{ display: 'none' }}
          onChange={(e) => { if (e.target.files?.length) addFiles(e.target.files); e.target.value = '' }}
        />
        {/* One mention button for every resource: workers, experience
            (skills/programs) and attachments all live in the @ picker. In a
            narrow pane it folds into the More menu instead. */}
        {!hideMention && (
        <span
          data-w="mention"
          data-picker-trigger="mention"
          className="btn-hover"
          onClick={(e) => {
            e.stopPropagation()
            if (menuOpen) closeSlashMenu()
            // The button toggles its own picker; opening another kind of
            // picker (target) switches to the mention list.
            if (pickerOpen && pickerFor === 'text') {
              closePicker()
              return
            }
            setPickerFor('text')
            setPickerInitialQuery('')
            setPickerKey(k => k + 1)
            setPickerQuery('')
            setMentionIndex(0)
            anchorAbove(e.currentTarget)
            setPickerOpen(true)
          }}
          title={t('talk.mention.tooltip')}
          aria-haspopup="listbox"
          aria-expanded={pickerOpen && pickerFor === 'text'}
          style={{
            cursor: 'pointer', userSelect: 'none',
            color: pickerOpen && pickerFor === 'text' ? colors.text : colors.textDim,
            fontSize: actionFont, lineHeight: '20px',
            padding: '4px 10px',
            border: '1px solid ' + (pickerOpen && pickerFor === 'text' ? colors.accent : colors.border),
            borderRadius: 'var(--niq-control-radius)', whiteSpace: 'nowrap', flexShrink: 0,
          }}
        >
          {'@ ' + t('talk.mention')}
        </span>
        )}
        {/* Mirror of the @ mention button: the same bordered trigger opens
            the slash-command menu above it. In a narrow pane it folds into
            the More menu instead. */}
        {!hideCommand && (
        <span
          data-w="command"
          data-picker-trigger="command"
          className="btn-hover"
          onClick={(e) => {
            e.stopPropagation()
            if (menuOpen && menuSource === 'button') {
              closeSlashMenu()
              return
            }
            openCommandButtonMenu(e.currentTarget.getBoundingClientRect())
          }}
          title={t('talk.command.tooltip')}
          aria-haspopup="listbox"
          aria-expanded={menuOpen && menuSource === 'button'}
          style={{
            cursor: 'pointer', userSelect: 'none',
            color: menuOpen && menuSource === 'button' ? colors.text : colors.textDim,
            fontSize: actionFont, lineHeight: '20px',
            padding: '4px 10px',
            border: '1px solid ' + (menuOpen && menuSource === 'button' ? colors.accent : colors.border),
            borderRadius: 'var(--niq-control-radius)', whiteSpace: 'nowrap', flexShrink: 0,
          }}
        >
          {'/ ' + t('talk.command')}
        </span>
        )}
        {/* Narrow pane: everything that is not the command/mention triggers
            and Send here. Attach is still one press away, in one small menu. */}
        {hasCollapsed && (
          <div data-w="more" style={{ position: 'relative', display: 'inline-block' }}>
            <span
              onClick={(e) => {
                e.stopPropagation()
                if (menuOpen) closeSlashMenu()
                const r = e.currentTarget.getBoundingClientRect()
                setMoreAt({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
                setMoreOpen(v => !v)
              }}
              title={t('talk.input.more')}
              aria-haspopup="menu"
              aria-expanded={moreOpen}
              style={{
                display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: actionFont, lineHeight: '20px',
                color: moreOpen ? colors.text : colors.textDim,
                border: '1px solid ' + (moreOpen ? colors.accent : colors.border), borderRadius: 'var(--niq-control-radius)',
                padding: '4px 8px',
                cursor: 'pointer', userSelect: 'none', flexShrink: 0,
              }}
            >
              {'\u22EF'}
            </span>
            {moreOpen && moreAt && !(menuOpen && menuSource === 'button') && (
              <PopupMenu
                x={(moreAt.left + moreAt.right) / 2}
                y={moreAt.top}
                direction="up"
                onClose={() => setMoreOpen(false)}
                items={[
                  ...(loneTarget && hideModel ? [{
                    label: t('wd.model'),
                    value: shownModelName,
                    onSelect: () => toggleModelOpen(moreAt),
                  }] : []),
                  ...(loneTarget && ctxPercent !== null && hidePct ? [{
                    label: t('talk.usage.short', { pct: Math.round(ctxPercent) }),
                    onSelect: () => {
                      setModelOpen(false)
                      if (moreAt) setCtxAnchor(prev => prev ? null : { left: moreAt.left, right: moreAt.right, top: moreAt.top, bottom: moreAt.bottom })
                    },
                  }] : []),
                  ...(hideMention ? [{
                    label: t('talk.mention'),
                    onSelect: () => {
                      if (!moreAt) return
                      setPickerFor('text')
                      setPickerInitialQuery('')
                      setPickerKey(k => k + 1)
                      setPickerQuery('')
                      setMentionIndex(0)
                      setPickerAnchor({ left: moreAt.left, top: moreAt.top, bottom: moreAt.bottom, above: true })
                      setPickerOpen(true)
                    },
                  }] : []),
                  ...(hideCommand ? [{
                    label: t('talk.command'),
                    onSelect: () => {
                      if (!moreAt) return
                      setMoreOpen(false)
                      openCommandButtonMenu(moreAt)
                    },
                  }] : []),
                ]}
              />
            )}
          </div>
        )}
        {/* Send and mode are one split control: the main button sends with the
            current mode, and the arrow's small right-hand segment opens the
            mode picker. Both halves read as one control on the action row. */}
        <div data-w="send" style={{ position: 'relative', display: 'inline-flex', alignItems: 'stretch', flexShrink: 0 }}>
          <button
            onClick={() => {
              setModeOpen(false)
              if (recipients.length === 0) {
                if (partners.length > 0) onSend()
                else flashNoTarget()
                return
              }
              if (!canSend) return
              onSend()
            }}
            aria-disabled={!canSend}
            title={recipients.length === 0 ? t('talk.input.send.blocked') : currentModeHint}
            className={canSend ? 'btn-send btn-send-split-main' : 'btn-send-split-main'}
            style={{
              background: 'none',
              color: canSend ? colors.text : colors.textDimmed,
              // Keep the sides as longhands: a border shorthand re-applied on
              // a theme colour change would reset borderRight to 1px (the
              // inline borderRight:'none' is unchanged in React's diff), making
              // the split control's hairline read as a thick double seam.
              borderTop: '1px solid ' + colors.border,
              borderBottom: '1px solid ' + colors.border,
              borderLeft: '1px solid ' + colors.border,
              borderRight: 'none',
              padding: '4px 10px',
              cursor: canSend ? 'pointer' : 'default',
              fontSize: actionFont,
              lineHeight: '20px',
              flexShrink: 0,
              whiteSpace: 'nowrap',
            }}
          >
            {sendModeLabel}
          </button>
          {/* Explicit 1px hairline between the send label and the mode
              arrow: keep it out of either button's border so adjacent sides
              never stack into a thicker seam. */}
          <span
            aria-hidden="true"
            style={{ width: 1, flexShrink: 0, alignSelf: 'stretch', background: colors.border }}
          />
          <button
            data-picker-trigger="mode"
            onPointerEnter={openModeOnHover}
            onMouseLeave={scheduleModeHoverClose}
            onClick={(e) => {
              e.stopPropagation()
              if (menuOpen) closeSlashMenu()
              setMoreOpen(false)
              cancelModeHoverClose()
              setModeOpen(v => !v)
            }}
            title={currentModeHint || t('talk.input.mode.header')}
            aria-haspopup="menu"
            aria-expanded={modeOpen}
            aria-label={t('talk.input.mode.header')}
            className="btn-send-split-arrow"
            style={{
              background: modeOpen ? colors.bgLight : 'none',
              color: modeOpen ? colors.text : colors.textDim,
              borderTop: '1px solid ' + colors.border,
              borderBottom: '1px solid ' + colors.border,
              borderRight: '1px solid ' + colors.border,
              borderLeft: 'none',
              padding: '0 7px',
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              cursor: 'pointer',
              flexShrink: 0,
            }}
          >
            {/* The mode list opens upward above the composer: the resting
                chevron points up, and flips down while the list is expanded.
                The two glyphs cross-fade (no rotation animation). */}
            <span aria-hidden="true" style={{ position: 'relative', width: 10, height: 10, display: 'inline-block', flexShrink: 0 }}>
              <svg
                data-mode-chevron="up"
                width="10" height="10" viewBox="0 0 10 10" fill="none"
                style={{ position: 'absolute', inset: 0, opacity: modeOpen ? 0 : 1, transition: 'opacity 0.14s ease' }}
              >
                <path d="M2 6.25 5 3.25l3 3" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
              <svg
                data-mode-chevron="down"
                width="10" height="10" viewBox="0 0 10 10" fill="none"
                style={{ position: 'absolute', inset: 0, opacity: modeOpen ? 1 : 0, transition: 'opacity 0.14s ease' }}
              >
                <path d="M2 3.75 5 6.75l3-3" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </span>
          </button>
          {modeOpen && (
            <div
              onMouseEnter={cancelModeHoverClose}
              onMouseLeave={scheduleModeHoverClose}
              style={{ position: 'absolute', right: 0, bottom: '100%', marginBottom: 4, zIndex: 100 }}
            >
              <PickerDropdown
                header={t('picker.header.mode')}
                options={modeOptions}
                selectedId={inputMode}
                onSelect={(id) => { cancelModeHoverClose(); onModeChange(id); setModeOpen(false) }}
                width={modePickerWidth}
                fitContent
                onDismiss={() => { cancelModeHoverClose(); setModeOpen(false) }}
                outsideIgnore={(target) => !!target.closest('[data-picker-trigger="mode"]')}
              />
            </div>
          )}
        </div>
      </div>
      </div>
      {/* Command menu: floats beside a typed "/" (source 'slash') or above
          the "/ 命令" button (source 'button'). Both share the same root
          command page and anchored panel. */}
      {menuOpen && (
        <SlashMenu
          page={menuPage}
          query={menuQuery}
          onQueryChange={(v) => { setMenuQuery(v); setMenuIndex(0) }}
          activeIndex={menuActiveIndex}
          onActiveIndexChange={setMenuIndex}
          onBack={menuCanGoBack ? menuBack : undefined}
          backLabel={t('talk.skill.back')}
          onClose={closeSlashMenuAndFocus}
          onDismiss={closeSlashMenu}
          onEmptyBackspace={dismissSlashMenuOnEmptyBackspace}
          width={320}
          anchor={slashAnchor}
        />
      )}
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
          onRefreshWorkers={onRefreshWorkers}
        />
      )}
    </div>
  )
}
// The composer has no dependency on the conversation's live events: App hands
// it state values and stable callbacks (and round usage that only changes when
// a round completes), so memoizing it keeps streamed deltas from re-rendering
// the whole editor and its pickers on every chunk.
export default memo(TalkInput)
