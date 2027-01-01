// Workspace "+" opens a two-entry dropdown (normal / quick create). Normal
// opens the creation dialog; quick create generates an id, binds the
// workspace, enters the new worker's talk view, and adds a one-shot label
// update reminder to the first user message sent to that worker.
import {
  openBrowserPage, openTalk, clickAt, pressKey, mouseMove,
} from '../lib/harness.mjs'

export const meta = {
  name: 'quick-create-unit',
  description: 'workspace + create menu, quick create flow, first-message label reminder',
}

async function focusComposerAndSend(page, text) {
  const box = await page.js(`(() => {
    const el = document.querySelector('.cm-content')
    if (!el) return null
    const r = el.getBoundingClientRect()
    return { x: r.left + 24, y: r.top + 16 }
  })()`)
  if (!box) throw new Error('composer editor not found')
  await clickAt(page, box.x, box.y)
  await page.wait(100)
  await page.send('Input.insertText', { text })
  await page.wait(120)
  await pressKey(page, 'Enter', 'Enter', 13)
  await page.wait(220)
}

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
      window.__created = null
      window.__inputs = []
      const orig = window.fetch.bind(window)
      window.fetch = async (input, init) => {
        const url = typeof input === 'string' ? input : (input && input.url) || ''
        const method = String(((init && init.method) || (input && input.method) || 'GET')).toUpperCase()
        if (method === 'POST' && /\\/api\\/workers\\/create(?:\\?|$)/.test(url)) {
          const body = JSON.parse((init && init.body) || '{}')
          window.__created = {
            id: body.id, type: body.type, label: body.label || '', online: true,
            placement: body.placement || 'in-process', managed: true, state: 'running',
            params: body.params || {}, publish_allow: [], subscribe_allow: [],
          }
          return new Response(JSON.stringify({ id: body.id, type: body.type, managed: true, placement: body.placement }), {
            status: 200, headers: { 'Content-Type': 'application/json' },
          })
        }
        if (method === 'POST' && /\\/api\\/input(?:\\?|$)/.test(url)) {
          window.__inputs.push(JSON.parse((init && init.body) || '{}'))
          return new Response(null, { status: 204 })
        }
        if (method === 'GET' && /\\/api\\/workers(?:\\?|$)/.test(url) && window.__created) {
          const res = await orig(input, init)
          try {
            const list = await res.clone().json()
            if (Array.isArray(list) && !list.some(w => w.id === window.__created.id)) {
              list.push(window.__created)
              return new Response(JSON.stringify(list), { status: 200, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep real response */ }
          return res
        }
        return orig(input, init)
      }
    })()` })

    await openTalk(page, {
      clear: true,
      extra: {
        'niq-sidebar-worker-select-mode': 'single',
        'niq-sidebar-worker-filter': JSON.stringify({ groupBy: 'workspace' }),
      },
    })
    await page.waitFor(`!!document.querySelector('[data-group-id] [data-workspace-add]')`, 10000)
    await page.wait(300)
    const gid = await page.js(`document.querySelector('[data-group-id] [data-workspace-add]')?.closest('[data-group-id]')?.getAttribute('data-group-id')`)

    const openAddMenu = async () => {
      await page.js(`document.querySelector('[data-group-id] [data-workspace-add]').click()`)
      await page.waitFor(`!!document.querySelector('[data-popup-menu]')`, 3000)
      await page.wait(100)
      return page.js(`[...document.querySelectorAll('[data-popup-menu] [data-popup-idx]')].map(e => (e.innerText || '').trim())`)
    }
    const labels = await openAddMenu()
    log('workspace add menu:', JSON.stringify({ gid, labels }))
    check(labels.length === 2 && labels[0] === '创建推理工作单元' && labels[1] === '快速创建推理工作单元', 'workspace + opens the normal / quick create dropdown with the agreed titles', labels)

    // The + stays visible and active while its dropdown is open, even after
    // the pointer leaves the header row (same behaviour as the sidebar header +).
    await page.js(`window.__addBefore = (() => {
      const el = document.querySelector('[data-group-id] [data-workspace-add]')
      const r = el.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    const addPt = await page.js(`window.__addBefore`)
    await mouseMove(page, addPt.x, addPt.y)
    await page.wait(120)
    const plusHover = await page.js(`(() => {
      const el = document.querySelector('[data-group-id] [data-workspace-add]')
      const cs = getComputedStyle(el)
      return { cls: el.className, bg: cs.backgroundColor, opacity: cs.opacity }
    })()`)
    await mouseMove(page, 1100, 800)
    await page.wait(220)
    const plusAway = await page.js(`(() => {
      const el = document.querySelector('[data-group-id] [data-workspace-add]')
      const cs = getComputedStyle(el)
      return { menuOpen: !!document.querySelector('[data-popup-menu]'), cls: el.className, bg: cs.backgroundColor, opacity: cs.opacity, pe: cs.pointerEvents }
    })()`)
    log('workspace + active:', JSON.stringify({ plusHover, plusAway }))
    check(plusHover.cls.includes('btn-hover') && plusHover.bg !== 'rgba(0, 0, 0, 0)',
      'the workspace + has a hover background effect', plusHover)
    check(plusAway.menuOpen && plusAway.cls.includes('is-active') && plusAway.bg !== 'rgba(0, 0, 0, 0)' && plusAway.opacity === '1' && plusAway.pe !== 'none',
      'the workspace + stays visible and active while its dropdown is open after the pointer leaves', plusAway)

    // Normal entry still opens the full CreateUnitDialog.
    await page.js(`[...document.querySelectorAll('[data-popup-menu] [data-popup-idx]')].find(e => (e.innerText || '').trim() === '创建推理工作单元').click()`)
    await page.waitFor(`document.body.innerText.includes('新建推理工作单元')`, 3000)
    const dialogOpen = await page.js(`document.body.innerText.includes('新建推理工作单元') && document.body.innerText.includes('关联工作区')`)
    check(dialogOpen, 'the normal entry still opens the CreateUnitDialog')
    await page.js(`(() => {
      const nodes = [...document.querySelectorAll('span,div')].filter(e => (e.innerText || '').trim() === '取消')
      const btn = nodes.sort((a, b) => a.children.length - b.children.length)[0]
      if (btn) btn.click()
      return true
    })()`)
    await page.wait(250)
    check(!(await page.js(`document.body.innerText.includes('新建推理工作单元')`)), 'the normal create dialog closes cleanly')

    // Quick create: generated id, workspace bound, allow_label_update enabled.
    await openAddMenu()
    await page.js(`[...document.querySelectorAll('[data-popup-menu] [data-popup-idx]')].find(e => (e.innerText || '').trim() === '快速创建推理工作单元').click()`)
    await page.waitFor(`!!window.__created`, 4000)
    const created = await page.js(`window.__created`)
    log('quick created:', JSON.stringify(created))
    check(!!created && /^\d{15,20}$/.test(created.id) && created.type === 'reason' && created.placement === 'in-process' && created.label === '未命名', 'quick create generates a snowflake id and defaults the label to 未命名', created)
    check(created.params && created.params.allow_label_update === true && Array.isArray(created.params.workspaces) && created.params.workspaces[0] === gid, 'quick create enables label updates and binds the workspace', created.params)

    await page.waitFor(`new URL(location.href).searchParams.get('talk') === ${JSON.stringify(created.id)}`, 4000)
    await page.waitFor(`!!document.querySelector('.cm-content')`, 4000)
    await page.waitFor(`!!document.querySelector('[data-worker-row="${created.id}"] [data-worker-highlight]') || !!document.querySelector('[data-worker-row="${created.id}"]')`, 4000)
    const landed = await page.js(`(() => ({
      talk: new URL(location.href).searchParams.get('talk'),
      composer: !!document.querySelector('.cm-content'),
      rowExists: !!document.querySelector('[data-worker-row="' + ${JSON.stringify(created.id)} + '"]'),
    }))()`)
    log('quick create landed:', JSON.stringify(landed))
    check(landed.talk === created.id && landed.composer, 'quick create enters the new worker conversation view', landed)

    await focusComposerAndSend(page, '帮我分析一下登录报错')
    await page.waitFor(`window.__inputs.length === 1`, 4000)
    const first = await page.js(`window.__inputs[0]`)
    const firstText = first?.content?.[0]?.text || ''
    log('first input reminder:', JSON.stringify({
      text: firstText,
      hasReminder: firstText.includes('<system-reminder>'),
    }))
    check(Array.isArray(first?.targets) && first.targets.length === 1 && first.targets[0] === created.id, 'the first message targets the quick-created worker', first?.targets)
    check(firstText.includes('<system-reminder>') && firstText.includes('worker.readme.update') && firstText.includes('label') && firstText.includes(created.id) && firstText.includes('帮我分析一下登录报错'), 'the first message carries the one-shot label-update reminder from the user text', firstText)

    await focusComposerAndSend(page, '继续')
    await page.waitFor(`window.__inputs.length === 2`, 4000)
    const secondText = await page.js(`window.__inputs[1]?.content?.[0]?.text || ''`)
    log('second input:', JSON.stringify({ text: secondText }))
    check(!secondText.includes('worker.readme.update') && !secondText.includes('quick-create'), 'the label-update reminder is only attached to the first message', secondText)
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
