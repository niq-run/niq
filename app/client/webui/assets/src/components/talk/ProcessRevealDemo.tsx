// TEMPORARY preview for process-event block height reveal: a floating button
// opens a mock conversation and appends process events (thinking blocks and
// tool cards) one by one while pinned to the bottom, so the new block height
// transition can be inspected. Replay/close sit in the overlay header.
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, FontScaleProvider, FullscreenFontScaleProvider, FullscreenWidthProvider } from '../../theme'
import { useI18n } from '../../i18n'
import TalkRows from '../../views/talk/TalkRows'
import { useChatScroll, TALK_SCROLL_CLASS } from '../../views/talk/useChatScroll'
import { FullscreenLiveContext } from './fullscreenLive'
import type { RowCtx } from '../../views/talk/RowCtx'
import type { EventPayload } from '../../types'

function now() { return Date.now() }

export default function ProcessRevealDemo() {
  const { colors } = useTheme()
  const [open, setOpen] = useState(false)
  const [run, setRun] = useState(0)
  return createPortal(
    <>
      <button
        type="button"
        onClick={() => { setRun(v => v + 1); setOpen(true) }}
        style={{
          position: 'fixed', right: 18, bottom: 112, zIndex: 99999,
          padding: '6px 12px', borderRadius: 4, cursor: 'pointer',
          border: '1px solid ' + colors.accent, background: colors.overlayBg,
          color: colors.accent, fontSize: fontSizes.sm, boxShadow: 'var(--niq-popup-shadow)',
        }}
      >
        ▶ 预览过程事件高度过渡（临时）
      </button>
      {open && (
        <ProcessRevealOverlay
          key={run}
          onReplay={() => setRun(v => v + 1)}
          onClose={() => setOpen(false)}
        />
      )}
    </>,
    document.body,
  )
}

function ProcessRevealOverlay({ onReplay, onClose }: { onReplay: () => void; onClose: () => void }) {
  const { dark, colors, contentBg, contentInputBg } = useTheme()
  const { t } = useI18n()
  const human = 'human'
  const worker = 'niq'

  const baseEvents = useMemo<EventPayload[]>(() => {
    const t0 = now() - 60000
    return [
      {
        id: 'demo-prev-u', type: 'worker.input', worker_id: human, target_worker_id: worker,
        timestamp: t0, trace_id: 'demo-prev',
        payload: { text: '上一轮的问题', content: [{ type: 'text', text: '上一轮的问题' }] },
      },
      {
        id: 'demo-prev-r', type: 'reason.response', worker_id: worker, target_worker_id: human,
        timestamp: t0 + 3000, trace_id: 'demo-prev',
        payload: {
          content: ['上一轮已完成的一条回复。这里保留一段对话历史，让页面在底部附近，方便观察新增过程事件时高度从底部平滑展开。'],
          meta: { duration_ms: 3000, ttft_ms: 300, tool_calls: 0 },
        },
      },
      {
        id: 'demo-input', type: 'worker.input', worker_id: human, target_worker_id: worker,
        timestamp: now() - 5000, trace_id: 'demo-live',
        payload: { text: '帮我检查一下项目状态并整理摘要', content: [{ type: 'text', text: '帮我检查一下项目状态并整理摘要' }] },
      },
    ]
  }, [])

  const steps = useMemo<EventPayload[]>(() => {
    const trace = 'demo-live'
    let ts = now()
    const next = () => (ts += 1000)
    return [
      {
        id: 'demo-th-1', type: 'reason.thinking', worker_id: worker, target_worker_id: '',
        timestamp: next(), trace_id: trace,
        payload: {
          content: ['先梳理一下需要检查的内容：\n\n- 当前项目运行状态\n- 最近一次回复的摘要\n- 需要跟进的待办事项\n\n这一步只读取信息，不会修改任何文件。'],
          meta: { duration_ms: 4200, ttft_ms: 300, tool_calls: 0 },
        },
      },
      {
        id: 'demo-tool-1', type: 'read', worker_id: worker, target_worker_id: worker,
        request_id: 'demo-req-1', timestamp: next(), trace_id: trace,
        payload: { path: 'notes/after-rain.md', lines: '1-120' },
      },
      {
        id: 'demo-tool-2', type: 'grep', worker_id: worker, target_worker_id: worker,
        request_id: 'demo-req-2', timestamp: next(), trace_id: trace,
        payload: { pattern: 'TODO|FIXME', path: 'notes/' },
      },
      {
        id: 'demo-th-2', type: 'reason.thinking', worker_id: worker, target_worker_id: '',
        timestamp: next(), trace_id: trace,
        payload: {
          content: ['已经拿到项目状态和笔记内容，接下来整理成一份简洁摘要：\n\n1. 保留关键结论\n2. 标出还需要确认的事项\n3. 给出下一步建议'],
          meta: { duration_ms: 3100, ttft_ms: 300, tool_calls: 0 },
        },
      },
      {
        id: 'demo-tool-3', type: 'write', worker_id: worker, target_worker_id: worker,
        request_id: 'demo-req-3', timestamp: next(), trace_id: trace,
        payload: { path: 'notes/summary.md', content: '## 状态摘要\n\n- 关键结论\n- 待确认事项\n- 下一步建议' },
      },
    ]
  }, [])

  const [events, setEvents] = useState<EventPayload[]>(baseEvents)
  const [added, setAdded] = useState(0)
  const timersRef = useRef<number[]>([])
  useEffect(() => {
    setEvents(baseEvents)
    setAdded(0)
    const timers: number[] = []
    steps.forEach((evt, i) => {
      const id = window.setTimeout(() => {
        setEvents(prev => [...prev, evt])
        setAdded(i + 1)
      }, 650 + i * 900)
      timers.push(id)
    })
    timersRef.current = timers
    return () => timers.forEach(id => window.clearTimeout(id))
  }, [baseEvents, steps])

  const relevantEvents = events
  const { scrollRef, atBottom, handleScroll, scrollToEvent, deactivateFollow } = useChatScroll({
    relevantEvents,
    events,
    hasOlder: false,
  })
  const ctx = useMemo<RowCtx>(() => ({
    dark, colors, contentBg, contentInputBg, t, isMobile: false, collapseEvents: false, thinkingExpanded: true,
    columnMax: '900px', tPad: '6px 12px', tFontSize: 14, fontScale: 1, centered: false,
    itemSep: { borderLeft: '1px solid ' + colors.textDimmed, paddingLeft: 8 },
    humanId: human,
    isVisible: (id) => id === human || id === worker,
    displayName: (id) => id === human ? t('talk.user') : id === worker ? '泥鳅' : id || '',
    mentionSpellings: [],
    isReason: (id) => id === worker,
    isPartner: (id) => id === worker,
    directionOf: () => '',
    addressee: () => '',
    onShowEvent: undefined,
    expandedContent: new Set<string>(), toggleExpanded: () => {}, openToolId: null, toggleTool: () => {},
    onMention: () => {}, onOpenDetail: () => {}, onAddFilter: () => {}, onFocusWorker: () => {},
    onTraceClick: () => {}, scrollToEvent, viewShown: true,
    deactivateFollow,
  }), [dark, colors, contentBg, contentInputBg, t, scrollToEvent, deactivateFollow])
  const live = useMemo(() => ({ active: true, unread: false, tailId: events[events.length - 1]?.id, returnToLatest: () => {} }), [events])

  return (
    <div style={{
      position: 'fixed', inset: 0, zIndex: 100000, background: colors.bg, color: colors.text,
      display: 'flex', flexDirection: 'column',
    }}>
      <div style={{
        flexShrink: 0, display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap',
        padding: '10px 16px', borderBottom: '1px solid ' + colors.border, background: colors.panelBg,
      }}>
        <strong style={{ fontSize: fontSizes.md }}>过程事件高度过渡预览（临时）</strong>
        <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>
          已追加 {Math.min(added, steps.length)} / {steps.length} 个事件 · {atBottom ? '吸底：新块高度缓动展开' : '已离开底部：新块直接出现'}
        </span>
        <span style={{ marginLeft: 'auto', display: 'inline-flex', gap: 8 }}>
          <button type="button" onClick={onReplay} style={{
            padding: '4px 10px', borderRadius: 4, cursor: 'pointer',
            border: '1px solid ' + colors.accent, background: colors.accentBg,
            color: colors.accent, fontSize: fontSizes.xs,
          }}>再播放一次</button>
          <button type="button" onClick={onClose} style={{
            padding: '4px 10px', borderRadius: 4, cursor: 'pointer',
            border: '1px solid ' + colors.border, background: 'transparent',
            color: colors.textDim, fontSize: fontSizes.xs,
          }}>关闭</button>
        </span>
      </div>
      <div
        ref={scrollRef}
        className={TALK_SCROLL_CLASS}
        onScroll={handleScroll}
        style={{ flex: 1, minHeight: 0, overflowY: 'auto', overflowX: 'hidden', padding: '0 24px 32px', overflowAnchor: 'none' } as CSSProperties}
      >
        <div style={{ maxWidth: 900, margin: '0 auto' }}>
          <div style={{ height: 220 }} />
          <FullscreenLiveContext.Provider value={live}>
            <FontScaleProvider scale={1}>
              <FullscreenFontScaleProvider scale={1} onChange={() => {}}>
                <FullscreenWidthProvider width={65} onChange={() => {}}>
                  <TalkRows
                    relevantEvents={relevantEvents}
                    allEvents={events}
                    responseOnly={false}
                    talkWorkers={new Set([worker])}
                    resultByRequestId={{}}
                    decisionByRequestId={{}}
                    toolPartials={{}}
                    turnUsageExtra={{}}
                    mayHaveOlder={false}
                    revealNewProcess={atBottom}
                    ctx={ctx}
                  />
                </FullscreenWidthProvider>
              </FullscreenFontScaleProvider>
            </FontScaleProvider>
          </FullscreenLiveContext.Provider>
        </div>
      </div>
    </div>
  )
}
