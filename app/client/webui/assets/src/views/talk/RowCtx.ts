// The shared context handed to every talk row component: colors/l10n, the
// look-and-feel metrics, the identity helpers, and the interaction callbacks.
// Memoized by TalkView so its reference is stable, which is what lets the
// memoized rows skip re-rendering when only volatile per-row data changed.
import type { CSSProperties } from 'react'
import type { Palette } from '../../theme'
import type { StringKey } from '../../i18n'
import type { EventPayload, WorkerDetailTab } from '../../types'
import type { MentionSpelling } from '../../components/talk/talk-utils'

export interface RowCtx {
  dark: boolean
  colors: Palette
  // Content-block surfaces (colors.bg / colors.inputBg with the active
  // scheme's content transparency applied).
  contentBg: string
  contentInputBg: string
  t: (key: StringKey, vars?: Record<string, string | number>) => string
  isMobile: boolean
  // Folds consecutive process rows into one collapsed group (see TalkRows).
  collapseEvents: boolean
  thinkingExpanded: boolean
  // columnMax is the width cap of a bubble's column: a percentage of the
  // timeline normally, or a FIXED pixel width while centred (so the column does
  // not keep shrinking as the window grows, and only shrinks with the window
  // once the window is narrower than it).
  columnMax: string
  tPad: string
  tFontSize: number
  // centered puts both sides in one centered column (see ViewSettings.centered).
  centered: boolean
  // fontScale multiplies the text size of message bodies (a response, and
  // a message a worker or the human sent). Tool/process cards ignore it: the
  // setting is about reading text, not the UI around it.
  fontScale: number
  itemSep: CSSProperties
  humanId: string
  // Whether a worker can appear in talk (partner or agent-bridge observer).
  isVisible: (id: string) => boolean
  displayName: (id?: string) => string
  // Spellings that address a talk partner (@label or @id), shared with the
  // composer so transcript @-mentions resolve to the same chips.
  mentionSpellings: MentionSpelling[]
  isReason: (id: string) => boolean
  // isPartner reports whether a worker is a talk partner (reason / niq) — the gate for ⌘-click avatar mention.
  isPartner: (id: string) => boolean
  directionOf: (evt: EventPayload, alignRight?: boolean) => string
  // Who an event was aimed at: the explicit target, else — for a tool call,
  // which names no target — the single worker that received it.
  addressee: (evt: EventPayload) => string
  // Opens the event in the detail drawer (the same panel the events list uses).
  onShowEvent?: (evt: EventPayload) => void
  expandedContent: Set<string>
  toggleExpanded: (key: string) => void
  // Tool/request cards are an accordion: at most one is open (openToolId), so
  // only one code body is rendered/highlighted at a time.
  openToolId: string | null
  toggleTool: (key: string) => void
  onMention?: (id: string) => void
  // False while this conversation view is cached but hidden (single mode).
  viewShown: boolean
  // Opens the worker's detail panel, optionally landing on a tab (the Readme
  // menu entry deep links that way).
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
  onAddFilter?: (id: string) => void
  onFocusWorker?: (id: string) => void
  onTraceClick: (traceId: string) => void
  onDecide?: (id: string, approved: boolean, note?: string) => void
  scrollToEvent: (evtId: string, gap?: number, selector?: string) => void
  // Sends a message from the full-screen reader's quick input. Resolves false
  // when there is no addressee (or the send failed), so the box stays open.
  onQuickSend?: (text: string) => Promise<boolean>
  // deactivateFollow turns follow-to-bottom off when a reader toggles a run, so
  // the follow loop cannot repin to the bottom (which flung the view past a tall
  // expanded run) — the toggle keeps the chip anchored instead.
  deactivateFollow?: () => void
}
