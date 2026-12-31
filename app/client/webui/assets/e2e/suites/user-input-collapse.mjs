// Long user input messages keep a four-line preview with a soft right fade
// and an explicit expand/collapse toggle; inputs within four lines stay whole.
import {
  WORKER, openBrowserPage, openTalk, installSseInjection, eventFactory,
} from '../lib/harness.mjs'

export const meta = { name: 'user-input-collapse', description: 'long user input messages keep a four-line preview and expand/collapse on demand' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1200, height: 900 })
  try {
    await installSseInjection(page)
    await openTalk(page, { clear: true })

    const mk = eventFactory()
    const previewText = '这是一条很长的用户输入消息，用来验证对话里的用户消息默认展示几行，超出部分应该折叠起来并有展开入口。'
    const longText = previewText.repeat(10)
    await page.js(`window.__injectEvt(${JSON.stringify(mk('collapse-long', 'worker.input', 'user', {
      target_worker_id: WORKER,
      payload: { content: [{ type: 'text', text: longText }] },
    }))})`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="collapse-long"] [data-input-message-body]')`, 5000)
    await page.wait(300)

    const collapsed = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-long"]')
      const body = row.querySelector('[data-input-message-body]')
      const toggle = row.querySelector('[data-input-message-toggle]')
      const cs = getComputedStyle(body)
      return {
        height: +body.getBoundingClientRect().height.toFixed(1),
        clientHeight: body.clientHeight,
        scrollHeight: body.scrollHeight,
        lineHeight: parseFloat(cs.lineHeight),
        maxHeight: cs.maxHeight,
        overflow: cs.overflow,
        collapsedAttr: body.hasAttribute('data-collapsed'),
        toggle: (toggle?.innerText || '').trim(),
        mask: cs.maskImage || cs.webkitMaskImage || '',
      }
    })()`)
    log('collapsed:', JSON.stringify(collapsed))
    check(collapsed.collapsedAttr && collapsed.toggle === '展开消息', 'long user input starts collapsed with an expand action', collapsed)
    check(Math.abs(collapsed.height - collapsed.lineHeight * 4) <= 2 && collapsed.scrollHeight > collapsed.clientHeight * 1.5, 'collapsed long input shows a four-line preview with hidden overflow', collapsed)
    check(collapsed.overflow === 'hidden' && collapsed.mask.includes('gradient'), 'collapsed line fades at the right edge', { overflow: collapsed.overflow, mask: collapsed.mask })

    const align = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-long"]')
      const textLeft = (el) => {
        const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
        let node
        while ((node = walker.nextNode()) && !(node.textContent || '').trim()) {}
        if (!node) return null
        const r = document.createRange()
        r.selectNodeContents(node)
        return +r.getBoundingClientRect().left.toFixed(2)
      }
      return {
        body: textLeft(row.querySelector('[data-input-message-body]')),
        toggle: textLeft(row.querySelector('[data-input-message-toggle]')),
      }
    })()`)
    log('toggle alignment:', JSON.stringify(align))
    check(Math.abs(align.toggle - align.body) <= 1, 'collapsed input toggle is flush-left with the message text (no unhovered padding gap)', align)

    const expanded = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-long"]')
      const toggle = row.querySelector('[data-input-message-toggle] [role="button"]')
      toggle.click()
      return true
    })()`)
    check(expanded, 'clicked the user message expand toggle')
    await page.wait(200)
    const open = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-long"]')
      const body = row.querySelector('[data-input-message-body]')
      const toggle = row.querySelector('[data-input-message-toggle]')
      const cs = getComputedStyle(body)
      return {
        height: +body.getBoundingClientRect().height.toFixed(1),
        clientHeight: body.clientHeight,
        scrollHeight: body.scrollHeight,
        collapsedAttr: body.hasAttribute('data-collapsed'),
        toggle: (toggle?.innerText || '').trim(),
        mask: cs.maskImage || cs.webkitMaskImage || 'none',
      }
    })()`)
    log('expanded:', JSON.stringify(open))
    check(!open.collapsedAttr && open.toggle === '收起消息', 'expanded long input offers a collapse action', open)
    check(open.height > collapsed.height * 1.5 && open.scrollHeight <= open.clientHeight + 2, 'expanded long input shows the full multi-line message', { open, collapsed })
    check(open.mask === 'none', 'expanded input has no right fade mask', open.mask)

    await page.js(`document.querySelector('[data-evt-id="collapse-long"] [data-input-message-toggle] [role="button"]').click()`)
    await page.wait(200)
    const recollapsed = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-long"]')
      const body = row.querySelector('[data-input-message-body]')
      const toggle = row.querySelector('[data-input-message-toggle]')
      return {
        height: +body.getBoundingClientRect().height.toFixed(1),
        collapsedAttr: body.hasAttribute('data-collapsed'),
        toggle: (toggle?.innerText || '').trim(),
      }
    })()`)
    log('recollapsed:', JSON.stringify(recollapsed))
    check(recollapsed.collapsedAttr && recollapsed.toggle === '展开消息' && Math.abs(recollapsed.height - collapsed.height) <= 1, 'clicking collapse returns the message to the four-line preview', recollapsed)

    // Multi-paragraph input (paragraph margins between lines) still clips at a
    // complete line boundary: no half-visible trailing line at the preview edge.
    const para = previewText.repeat(2)
    const paragraphText = para + '\n\n' + para + '\n\n' + para
    await page.js(`window.__injectEvt(${JSON.stringify(mk('collapse-paragraphs', 'worker.input', 'user', {
      target_worker_id: WORKER,
      payload: { content: [{ type: 'text', text: paragraphText }] },
    }))})`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="collapse-paragraphs"] [data-input-message-body]')`, 5000)
    await page.wait(250)
    const paragraph = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-paragraphs"]')
      const body = row.querySelector('[data-input-message-body]')
      const br = body.getBoundingClientRect()
      const lines = []
      const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT)
      let node
      while ((node = walker.nextNode())) {
        const range = document.createRange()
        range.selectNodeContents(node)
        for (const r of range.getClientRects()) {
          if (r.width <= 0) continue
          if (!lines.some(l => Math.abs(l.t - r.top) < 2)) lines.push({ t: r.top, b: r.bottom })
        }
      }
      const visible = lines.filter(l => l.t < br.bottom - 0.5)
      const straddling = visible.filter(l => l.b > br.bottom + 0.5).length
      return {
        toggle: (row.querySelector('[data-input-message-toggle]')?.innerText || '').trim(),
        bodyBottom: br.bottom,
        visibleLines: visible.length,
        straddling,
      }
    })()`)
    log('paragraphs:', JSON.stringify(paragraph))
    check(paragraph.toggle === '展开消息', 'multi-paragraph long input starts collapsed', paragraph)
    check(paragraph.straddling === 0, 'collapsed multi-paragraph input never leaves a half-clipped trailing line', paragraph)

    // A medium input within the four-line preview stays fully visible.
    await page.js(`window.__injectEvt(${JSON.stringify(mk('collapse-medium', 'worker.input', 'user', {
      target_worker_id: WORKER,
      payload: { content: [{ type: 'text', text: previewText.repeat(3) }] },
    }))})`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="collapse-medium"] [data-input-message-body]')`, 5000)
    await page.wait(250)
    const medium = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-medium"]')
      const body = row.querySelector('[data-input-message-body]')
      return {
        collapsedAttr: body.hasAttribute('data-collapsed'),
        toggle: !!row.querySelector('[data-input-message-toggle]'),
        height: +body.getBoundingClientRect().height.toFixed(1),
        scrollHeight: body.scrollHeight,
        clientHeight: body.clientHeight,
      }
    })()`)
    log('medium:', JSON.stringify(medium))
    check(!medium.collapsedAttr && !medium.toggle && medium.scrollHeight <= medium.clientHeight + 2, 'input within four lines stays fully visible without a toggle', medium)

    // A short user input fits on one line and must not show a toggle or mask.
    await page.js(`window.__injectEvt(${JSON.stringify(mk('collapse-short', 'worker.input', 'user', {
      target_worker_id: WORKER,
      payload: { content: [{ type: 'text', text: '短消息' }] },
    }))})`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="collapse-short"] [data-input-message-body]')`, 5000)
    await page.wait(250)
    const short = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="collapse-short"]')
      const body = row.querySelector('[data-input-message-body]')
      return {
        collapsedAttr: body.hasAttribute('data-collapsed'),
        toggle: !!row.querySelector('[data-input-message-toggle]'),
        height: +body.getBoundingClientRect().height.toFixed(1),
        scrollHeight: body.scrollHeight,
        clientHeight: body.clientHeight,
      }
    })()`)
    log('short:', JSON.stringify(short))
    check(!short.collapsedAttr && !short.toggle && short.scrollHeight <= short.clientHeight + 2, 'short user input is not collapsed and has no toggle', short)
  } finally {
    await page.close()
  }
}
