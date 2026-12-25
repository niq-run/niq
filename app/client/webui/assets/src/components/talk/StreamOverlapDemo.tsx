// TEMPORARY preview for thinking + reply overlapping streaming: plays a
// synthetic trace where thinking deltas keep arriving after reply text starts,
// then terminalizes thinking and response, so the height behavior can be
// inspected with real TalkRows / StreamingTail / StreamingText.
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, FontScaleProvider, FullscreenFontScaleProvider, FullscreenWidthProvider } from '../../theme'
import { useI18n } from '../../i18n'
import TalkRows from '../../views/talk/TalkRows'
import { useChatScroll, TALK_SCROLL_CLASS } from '../../views/talk/useChatScroll'
import { computeStreamingTraces } from '../../views/talk/streaming'
import { FullscreenLiveContext } from './fullscreenLive'
import { setStreamHandoffPreviewLegacy } from './StreamingText'
import type { RowCtx } from '../../views/talk/RowCtx'
import type { EventPayload } from '../../types'

const now = () => Date.now()

export default function StreamOverlapDemo() {
  const { colors } = useTheme()
  const [open, setOpen] = useState(false)
  const [run, setRun] = useState(0)
  const [mode, setMode] = useState<'before' | 'after'>('after')
  return createPortal(
    <>
      <button
        type="button"
        onClick={() => { setRun(v => v + 1); setOpen(true) }}
        style={{
          position: 'fixed', right: 16, bottom: 120, zIndex: 99999,
          padding: '6px 12px', borderRadius: 4, cursor: 'pointer',
          border: '1px solid ' + colors.accent, background: colors.overlayBg,
          color: colors.accent, fontSize: fontSizes.sm, boxShadow: 'var(--niq-popup-shadow)',
        }}
      >
        ▶ 预览思考/回复重叠流式（临时）
      </button>
      {open && (
        <OverlapOverlay
          key={mode + ':' + run}
          mode={mode}
          onModeChange={(m) => { setMode(m); setRun(v => v + 1) }}
          onReplay={() => setRun(v => v + 1)}
          onClose={() => setOpen(false)}
        />
      )}
    </>,
    document.body,
  )
}

const THINK_CHUNKS = [
  '先梳理一下需要检查的内容：\n\n- 当前项目运行状态\n- 最近一次回复的摘要\n',
  '- 需要跟进的待办事项\n- 是否有未完成的后台任务\n\n',
  '这一步只读取信息，不会修改任何文件。我先看看最近的记录，再决定下一步。\n\n',
  '另外需要确认配置项是否一致，并对比上一次的输出差异。\n\n',
  '最后把结论整理成简洁的要点，方便直接回复。\n\n',
  '补充一段较长的思考内容，让最后一次 thinking delta 到达后仍需持续展开：\n\n' +
  '- 检查第一条记录：配置一致，没有发现异常。\n' +
  '- 检查第二条记录：历史回复已经提交，摘要完整。\n' +
  '- 检查第三条记录：当前没有阻塞任务。\n' +
  '- 检查第四条记录：运行状态正常。\n' +
  '- 检查第五条记录：待办事项需要继续跟进。\n\n' +
  '把以上检查结果整理成摘要：先说明整体状态，再列出关键结论和待确认事项，最后给出下一步建议。\n\n' +
  '这一段的长度是为了让高度展开跨越提交 thinking 的时刻，从而观察回复块是否会被重新从零展开。',
]

const TEXT_CHUNKS = [
  '## 项目状态摘要\n\n我先检查了最近的项目状态，目前整体运行正常。\n\n',
  '- 关键结论：当前没有阻塞项\n- 最近一次回复已成功提交\n',
  '- 待确认：下次发布前再检查一次配置\n\n',
  '### 下一步建议\n\n1. 处理列表里优先级最高的一项\n2. 观察流式输出是否稳定\n3. 确认历史翻页不会跳动\n\n',
  '```text\nstatus = ok\npending = 0\n```\n\n以上就是这一轮的摘要。',
]

function makeEvent(type: string, payload: Record<string, unknown>, traceId: string, worker: string, human: string, seq: number): EventPayload {
  const t = now() + seq
  return {
    id: `overlap-${String(seq).padStart(4, '0')}-${type}`,
    type,
    worker_id: type === 'worker.input' ? human : worker,
    target_worker_id: type === 'worker.input' ? worker : human,
    timestamp: t,
    trace_id: traceId,
    payload,
  }
}

function OverlapOverlay({ mode, onModeChange, onReplay, onClose }: { mode: 'before' | 'after'; onModeChange: (m: 'before' | 'after') => void; onReplay: () => void; onClose: () => void }) {
  const { dark, colors, contentBg, contentInputBg } = useTheme()
  const { t } = useI18n()
  const human = 'human'
  const worker = 'niq'
  const trace = 'overlap-trace'
  useEffect(() => {
    setStreamHandoffPreviewLegacy(mode === 'before')
    return () => setStreamHandoffPreviewLegacy(false)
  }, [mode])

  const baseEvents = useMemo<EventPayload[]>(() => {
    const t0 = now() - 60000
    return [
      {
        id: 'overlap-prev-u', type: 'worker.input', worker_id: human, target_worker_id: worker,
        timestamp: t0, trace_id: 'overlap-prev',
        payload: { text: '上一轮的问题', content: [{ type: 'text', text: '上一轮的问题' }] },
      },
      {
        id: 'overlap-prev-r', type: 'reason.response', worker_id: worker, target_worker_id: human,
        timestamp: t0 + 2000, trace_id: 'overlap-prev',
        payload: { content: ['上一轮已完成的一条回复。保留一点历史上下文，方便观察底部吸底时的流式高度变化。'], meta: { duration_ms: 2000, ttft_ms: 200, tool_calls: 0 } },
      },
      {
        id: 'overlap-input', type: 'worker.input', worker_id: human, target_worker_id: worker,
        timestamp: now() - 3000, trace_id: trace,
        payload: { text: '帮我检查一下项目状态并整理摘要', content: [{ type: 'text', text: '帮我检查一下项目状态并整理摘要' }] },
      },
    ]
  }, [])

  const [events, setEvents] = useState<EventPayload[]>(baseEvents)
  const [phase, setPhase] = useState('准备中…')
  const timersRef = useRef<number[]>([])
  const seqRef = useRef(1)

  useEffect(() => {
    const timers: number[] = []
    setEvents(baseEvents)
    setPhase('准备中…')
    seqRef.current = 1
    const push = (evt: EventPayload, note: string) => {
      setEvents(prev => [...prev, evt])
      setPhase(note)
    }
    const at = (ms: number, fn: () => void) => { timers.push(window.setTimeout(fn, ms)) }

    // Overlapping deltas: thinking keeps growing after text deltas start.
    let thinking = ''
    let text = ''
    const addThinking = (i: number, ms: number) => {
      at(ms, () => {
        thinking += THINK_CHUNKS[i]
        push(makeEvent('reason.thinking_delta', { delta: THINK_CHUNKS[i] }, trace, worker, human, seqRef.current++), `thinking delta ${i + 1}/${THINK_CHUNKS.length}`)
      })
    }
    const addText = (i: number, ms: number) => {
      at(ms, () => {
        text += TEXT_CHUNKS[i]
        push(makeEvent('reason.text_delta', { delta: TEXT_CHUNKS[i] }, trace, worker, human, seqRef.current++), `text delta ${i + 1}/${TEXT_CHUNKS.length}（thinking 仍在增长）`)
      })
    }
    addThinking(0, 350)
    addThinking(1, 950)
    addText(0, 1250)
    addThinking(2, 1550)
    addText(1, 1850)
    addThinking(3, 2050)
    addThinking(4, 2450)
    addText(2, 2550)
    addThinking(5, 2750) // long final thinking chunk: still expanding at terminal
    addText(3, 2950)
    // Backend terminalizes thinking while its height animation is still running
    // and the reply is still streaming, then terminalizes the response right
    // after (finishReasoning broadcasts them back-to-back).
    at(3100, () => {
      push(makeEvent('reason.thinking', { content: [thinking], meta: { duration_ms: 2900, ttft_ms: 200, tool_calls: 0 } }, trace, worker, human, seqRef.current++), '提交 thinking（思考高度仍在展开，回复仍在流式）')
    })
    at(3220, () => {
      push(makeEvent('reason.response', { content: [text], meta: { duration_ms: 3100, ttft_ms: 200, tool_calls: 0 } }, trace, worker, human, seqRef.current++), '提交回复，流式结束')
    })
    at(3600, () => setPhase('播放结束'))
    timersRef.current = timers
    return () => timers.forEach(id => window.clearTimeout(id))
  }, [baseEvents])

  const relevantEvents = useMemo(() => events.filter(e => e.type !== 'reason.thinking_delta' && e.type !== 'reason.text_delta' && e.type !== 'request.progressed'), [events])
  const streamingTraces = useMemo(() => computeStreamingTraces(events, new Set([worker]), {}), [events])
  const { scrollRef, atBottom } = useChatScroll({ relevantEvents, events, hasOlder: false })
  const ctx = useMemo<RowCtx>(() => ({
    dark, colors, contentBg, contentInputBg, t, isMobile: false, collapseEvents: false, thinkingExpanded: true,
    columnMax: '900px', tPad: '6px 12px', tFontSize: 14, fontScale: 1, centered: false,
    itemSep: { borderLeft: '1px solid ' + colors.textDimmed, paddingLeft: 8 },
    humanId: human,
    isVisible: (id) => id === human || id === worker,
    displayName: (id) => id === human ? t('talk.user') : id === worker ? '泥鳅' : id || '',
    mentionSpellings: [], isReason: (id) => id === worker, isPartner: (id) => id === worker,
    directionOf: () => '', addressee: () => '', onShowEvent: undefined,
    expandedContent: new Set<string>(), toggleExpanded: () => {}, openToolId: null, toggleTool: () => {},
    onMention: () => {}, onOpenDetail: () => {}, onAddFilter: () => {}, onFocusWorker: () => {},
    onTraceClick: () => {}, scrollToEvent: () => {}, viewShown: true, deactivateFollow: () => {},
  }), [dark, colors, contentBg, contentInputBg, t])
  const live = useMemo(() => ({ active: true, unread: false, tailId: events[events.length - 1]?.id, returnToLatest: () => {} }), [events])

  return (
    <div style={{ position: 'fixed', inset: 0, zIndex: 100000, background: colors.bg, color: colors.text, display: 'flex', flexDirection: 'column' }}>
      <div style={{ flexShrink: 0, display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', padding: '10px 16px', borderBottom: '1px solid ' + colors.border, background: colors.panelBg }}>
        <strong style={{ fontSize: fontSizes.md }}>思考/回复重叠流式预览（临时）</strong>
        <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>
          {mode === 'before' ? '修复前：提交 thinking 时回复高度归零再展开' : '修复后：提交 thinking / 回复时高度连续过渡'} · {phase} · {atBottom ? '吸底' : '已离开底部'}
        </span>
        <span style={{ marginLeft: 'auto', display: 'inline-flex', gap: 8, alignItems: 'center' }}>
          <span style={{ display: 'inline-flex', border: '1px solid ' + colors.border, borderRadius: 4, overflow: 'hidden' }}>
            {(['before', 'after'] as const).map(m => (
              <button key={m} type="button" onClick={() => onModeChange(m)} style={{
                padding: '4px 10px', cursor: 'pointer', border: 'none',
                background: mode === m ? colors.accentBg : 'transparent',
                color: mode === m ? colors.accent : colors.textDim, fontSize: fontSizes.xs,
              }}>{m === 'before' ? '修复前' : '修复后'}</button>
            ))}
          </span>
          <button type="button" onClick={onReplay} style={{ padding: '4px 10px', borderRadius: 4, cursor: 'pointer', border: '1px solid ' + colors.accent, background: colors.accentBg, color: colors.accent, fontSize: fontSizes.xs }}>再播放一次</button>
          <button type="button" onClick={onClose} style={{ padding: '4px 10px', borderRadius: 4, cursor: 'pointer', border: '1px solid ' + colors.border, background: 'transparent', color: colors.textDim, fontSize: fontSizes.xs }}>关闭</button>
        </span>
      </div>
      <div ref={scrollRef} className={TALK_SCROLL_CLASS} style={{ flex: 1, minHeight: 0, overflowY: 'auto', overflowX: 'hidden', padding: '0 24px 32px', overflowAnchor: 'none' } as CSSProperties}>
        <div style={{ maxWidth: 900, margin: '0 auto' }}>
          <div style={{ height: 120 }} />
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
                    streamingTraces={streamingTraces}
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
