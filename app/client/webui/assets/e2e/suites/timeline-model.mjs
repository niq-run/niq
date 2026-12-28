// Talk timeline model (pure functions in views/talk/timeline.ts), exercised
// through the Vite dev server's served module. Covers folding of process rows,
// the provisional live rows (thinking folds into the open run, a live answer
// stays visible and keeps the run's identity stable until its terminal row
// lands), per-speaker run separation, and the visible-row rules.
// Dev-server only: the built bundle has no /src/* modules.
import { Skip, openBrowserPage, openTalk } from '../lib/harness.mjs'

export const meta = { name: 'timeline-model', description: 'timeline folding / live row placement / block key stability (Vite dev only)' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { worker: process.env.NIQ_E2E_WORKER || 'cluster' })
    const mod = await page.js(`(async () => {
      try {
        const mod = await import('/src/views/talk/timeline.ts')
        const ev = (id, type, extra = {}) => ({ id, type, worker_id: 'cluster', target_worker_id: '', timestamp: 1000, payload: {}, ...extra })
        const committed = [
          ev('in1', 'worker.input'),
          ev('rs1', 'reason.start'),
          ev('th1', 'reason.thinking', { trace_id: 't1', payload: { content: ['some thinking'] } }),
        ]
        const liveThinking = { evt: ev('stream-thinking-t1', 'reason.thinking', { trace_id: 't1', payload: { content: ['still thinking'] } }), alignRight: false, live: { kind: 'thinking', traceId: 't1' } }
        const liveAnswer = { evt: ev('stream-response-t1', 'reason.response', { trace_id: 't1', payload: { content: ['answer'] } }), alignRight: false, live: { kind: 'response', traceId: 't1' } }
        const committedFacts = committed.map(evt => ({ evt, alignRight: false }))
        const f1 = [...committedFacts, liveThinking]
        const f2 = [...committedFacts, liveThinking, liveAnswer]
        const f3 = [liveThinking]
        const b1 = mod.buildBlocks(f1)
        const b2 = mod.buildBlocks(f2)
        const b3 = mod.buildBlocks(f3)
        // Terminal response replaces the provisional one: the run key moves to
        // the committed response's id exactly once, and the response is its
        // own visible row.
        const finalResp = ev('resp1', 'reason.response', { trace_id: 't1', payload: { content: ['done'], meta: { duration_ms: 100, tool_calls: 0 } } })
        const f4 = [...committedFacts, { evt: finalResp, alignRight: false }]
        const b4 = mod.buildBlocks(f4)
        // Intermediate (tool-calling) responses fold into the run.
        const midResp = ev('resp-mid', 'reason.response', { trace_id: 't1', payload: { content: ['calling a tool'], meta: { duration_ms: 100, tool_calls: 2 } } })
        const f5 = [...committedFacts, { evt: midResp, alignRight: false }]
        const b5 = mod.buildBlocks(f5)
        // A folded run cannot straddle a speaker: two runs with distinct keys.
        const other = ev('th2', 'reason.thinking', { worker_id: 'other', payload: { content: ['x'] } })
        const f6 = [...committedFacts, { evt: other, alignRight: false }]
        const b6 = mod.buildBlocks(f6)
        const brief = (bs, facts) => bs.map(b => b.kind === 'row'
          ? { kind: 'row', key: b.key, live: !!(facts && facts[b.rowIndex] && facts[b.rowIndex].live) }
          : { kind: 'run', key: b.key, rows: b.run.rows.length, thinking: b.run.thinking, tools: b.run.tools })
        return {
          timeline: {
            liveThinkingFolded: brief(b1, f1),
            liveAnswerVisible: brief(b2, f2),
            keyStableWithLiveAnswer: b1[1].key === b2[1].key,
            loneLiveThinkingRun: brief(b3, f3),
            finalResponse: brief(b4, f4),
            midResponse: brief(b5, f5),
            speakerSplit: brief(b6, f6),
            visible: {
              input: mod.isVisibleRow(ev('a', 'worker.input')),
              thinking: mod.isVisibleRow(ev('b', 'reason.thinking')),
              final: mod.isVisibleRow(finalResp),
              mid: mod.isVisibleRow(midResp),
            },
          },
        }
      } catch (e) {
        return { error: String(e && e.message || e) }
      }
    })()`)
    if (mod.error) throw new Skip('timeline-model needs the Vite dev server (/src/views/talk/timeline.ts): ' + mod.error)
    const t = mod.timeline
    log('timeline:', JSON.stringify(t))

    const keys = (blocks) => blocks.map((b) => b.key)
    // 1. Process rows fold; live thinking joins the open run.
    check(t.liveThinkingFolded.length === 2 && t.liveThinkingFolded[0].kind === 'row' && t.liveThinkingFolded[0].key === 'row:in1', 'human input stays a visible row', t.liveThinkingFolded)
    check(t.liveThinkingFolded[1].kind === 'run' && t.liveThinkingFolded[1].rows === 3 && t.liveThinkingFolded[1].thinking === 2, 'reason.start + thinking + live thinking fold into one run', t.liveThinkingFolded[1])
    // 2. A live answer is visible and does not steal the open run's key.
    check(t.liveAnswerVisible.length === 3 && t.liveAnswerVisible[2].kind === 'row' && t.liveAnswerVisible[2].live === true, 'live answer renders as its own provisional row', t.liveAnswerVisible)
    check(t.keyStableWithLiveAnswer, 'the open run key stays stable while the live answer streams', keys(t.liveAnswerVisible))
    // 3. A lone live thinking row still forms a folded run.
    check(t.loneLiveThinkingRun.length === 1 && t.loneLiveThinkingRun[0].kind === 'run' && t.loneLiveThinkingRun[0].rows === 1, 'lone live thinking renders as a run', t.loneLiveThinkingRun)
    // 4. Terminal response: run key now derives from the committed response id.
    check(t.finalResponse.length === 3 && t.finalResponse[2].kind === 'row' && t.finalResponse[2].key === 'row:resp1' && t.finalResponse[2].live === false, 'committed terminal response is its own row', t.finalResponse)
    check(t.finalResponse[1].kind === 'run' && t.finalResponse[1].key === 'run:resp1:cluster:left:1' && t.finalResponse[1].rows === 2, 'open run adopts the committed response id once', t.finalResponse[1])
    check(t.liveAnswerVisible[1].key === 'run:end:cluster:left:1', 'the streaming run key is the end-of-list form', t.liveAnswerVisible[1])
    // 5. An intermediate (tool-calling) response folds into the run as a reply.
    check(t.midResponse.length === 2 && t.midResponse[1].kind === 'run' && t.midResponse[1].rows === 3 && t.midResponse[1].tools === 0, 'intermediate tool-calling response folds into the run', t.midResponse)
    // 6. Runs never straddle a speaker.
    check(t.speakerSplit.length === 3 && t.speakerSplit[2].kind === 'run' && t.speakerSplit[2].key !== t.speakerSplit[1].key, 'a new speaker starts a new run with a distinct key', t.speakerSplit)
    // 7. The visible-row predicate.
    check(t.visible.input === true && t.visible.thinking === false && t.visible.final === true && t.visible.mid === false, 'visible-row rules: inputs/terminal replies visible, process/intermediate folded', t.visible)
  } finally {
    await page.close()
  }
}
