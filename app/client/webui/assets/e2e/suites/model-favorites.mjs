// Model picker favorites: star a model in the dropdown, keep favorites across
// projects in unscoped localStorage, collapse the main list to favorites plus a
// "more models" row, open the full list in a side flyout (not by replacing the
// main panel), pick from the flyout, and unfavorite back to the full list.
import {
  BASE, WORKER, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = { name: 'model-favorites', description: 'model dropdown favorites: cross-project storage, favorites-only list, side more flyout, star toggle' }

const LONG_MODEL = 'provider-family-extremely-long-model-name-that-should-fade-out-at-the-right-edge-2026'
const MODELS = ['alpha-model', LONG_MODEL, 'beta-model', 'gamma-model', 'delta-model']

async function installMock(page) {
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
    const orig = window.fetch.bind(window)
    window.__modelSwitches = []
    window.__currentModel = ${JSON.stringify(MODELS[0])}
    const json = (body) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    const models = ${JSON.stringify(MODELS)}
    const details = models.map((id) => ({ id, context_window: 200000, reasoning: true, reasoning_efforts: ['low', 'medium', 'high'] }))
    const providersPayload = () => ({
      providers: [{ name: 'mock', default: '${MODELS[0]}', models, model_details: details }],
      current: {
        provider: 'mock', model: window.__currentModel, effort: 'medium',
        context_window: 200000, context_window_cap: 0, model_context_window: 200000,
        model_detail: details.find((d) => d.id === window.__currentModel),
      },
    })
    window.fetch = async (input, init) => {
      const u = typeof input === 'string' ? input : (input && input.url) || ''
      const method = String(((init && init.method) || (input && input.method) || 'GET')).toUpperCase()
      if (u.includes('/api/workers/${WORKER}/providers') && method === 'GET') return json(providersPayload())
      if (u.includes('/api/workers/${WORKER}/provider') && !u.includes('/providers') && method === 'POST') {
        const body = JSON.parse((init && init.body) || '{}')
        window.__modelSwitches.push(body)
        if (body.model) window.__currentModel = body.model
        return json({ done: true, provider: body.provider || 'mock', model: window.__currentModel, effort: body.effort || 'medium', context_window: body.context_window || 0 })
      }
      if (u.includes('/api/workers/${WORKER}/context') && method === 'GET') {
        return json({ context_window: 200000, model_context_window: 200000, context_window_cap: 0, transcript_tokens: 1000, messages: 1, budget_soft: 0, budget_hard: 0, rounds: 0 })
      }
      return orig(input, init)
    }
  })()` })
}

const openModelPopover = async (page) => {
  await page.waitFor(`!!document.querySelector('[data-w="model"] [role="button"]')`, 12000)
  await page.js(`document.querySelector('[data-w="model"] [role="button"]').click()`)
  await page.waitFor(`!!document.querySelector('[data-model-popover]')`, 4000)
  await page.wait(150)
}
const openDropdown = async (page) => {
  const ok = await page.js(`(() => {
    const pop = document.querySelector('[data-model-popover]')
    const label = [...(pop?.querySelectorAll('label') || [])].find((l) => l.firstElementChild?.textContent?.trim() === '模型')
    const trig = label?.querySelector('[role="button"]')
    if (!trig) return false
    trig.click()
    return true
  })()`)
  if (ok) await page.waitFor(`!!document.querySelector('[data-dropdown-panel]')`, 3000)
  await page.wait(150)
  return ok
}
const mainInfo = (page) => page.js(`(() => {
  const panel = document.querySelector('[data-dropdown-panel]')
  if (!panel) return null
  const rows = [...panel.querySelectorAll('[data-dd-row]')]
  return {
    open: true,
    labels: rows.map((r) => (r.firstElementChild?.textContent || '').trim()),
    stars: rows.flatMap((r) => [...r.querySelectorAll('[data-favorite-model]')].map((s) => ({
      model: s.getAttribute('data-favorite-model'), on: s.getAttribute('data-favorite-on') === 'true',
    }))),
    rect: (() => { const r = panel.getBoundingClientRect(); return { l: r.left, r: r.right, t: r.top, b: r.bottom } })(),
  }
})()`)
const subInfo = (page) => page.js(`(() => {
  const sub = document.querySelector('[data-dropdown-submenu]')
  const panel = document.querySelector('[data-dropdown-panel]')
  if (!sub || !panel) return null
  const rows = [...sub.querySelectorAll('[data-dd-subrow]')]
  const sr = sub.getBoundingClientRect(), pr = panel.getBoundingClientRect()
  return {
    labels: rows.map((r) => (r.firstElementChild?.textContent || '').trim()),
    selected: rows.filter((r) => r.getAttribute('aria-selected') === 'true').map((r) => (r.firstElementChild?.textContent || '').trim()),
    stars: rows.flatMap((r) => [...r.querySelectorAll('[data-favorite-model]')].map((s) => ({
      model: s.getAttribute('data-favorite-model'), on: s.getAttribute('data-favorite-on') === 'true',
    }))),
    side: sr.left >= pr.right - 1 || sr.right <= pr.left + 1,
    rect: { l: sr.left, r: sr.right, t: sr.top, b: sr.bottom },
    mainRect: { l: pr.left, r: pr.right, t: pr.top, b: pr.bottom },
  }
})()`)

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1200, height: 900 })
  try {
    await installMock(page)
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'single' } })
    await openModelPopover(page)
    check(await openDropdown(page), 'opened the model dropdown from the model popover')

    const initial = await mainInfo(page)
    log('initial:', JSON.stringify(initial))
    check(initial && initial.labels.join(',') === MODELS.join(',') && initial.stars.length === MODELS.length && initial.stars.every((s) => !s.on),
      'with no favorites the model dropdown lists every model with an unfilled star', initial)
    const fadeInfo = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').includes(${JSON.stringify(LONG_MODEL)}))
      const label = row?.querySelector('[data-fade-text]')
      if (!label) return null
      const cs = getComputedStyle(label)
      return {
        clipped: label.getAttribute('data-fade-clipped'),
        mask: cs.maskImage,
        textOverflow: cs.textOverflow,
        whiteSpace: cs.whiteSpace,
        overflow: cs.overflow,
        scrollW: label.scrollWidth,
        clientW: label.clientWidth,
      }
    })()`)
    log('long model fade:', JSON.stringify(fadeInfo))
    check(!!fadeInfo && fadeInfo.clipped === 'true' && fadeInfo.mask.includes('linear-gradient') && fadeInfo.textOverflow === 'clip' &&
      fadeInfo.whiteSpace === 'nowrap' && fadeInfo.overflow === 'hidden' && fadeInfo.scrollW > fadeInfo.clientW,
      'an overflowing model name is clipped with a right-edge gradient fade instead of an ellipsis', fadeInfo)

    // Hover the clipped item's padding (not its text): the whole row is the
    // hover target, and the full-name layer opens outside the row/panel side.
    const longPt = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').includes(${JSON.stringify(LONG_MODEL)}))
      const label = row?.querySelector('[data-fade-text]')
      const panel = document.querySelector('[data-dropdown-panel]')
      if (!row || !label || !panel) return null
      const r = row.getBoundingClientRect(), lr = label.getBoundingClientRect(), pr = panel.getBoundingClientRect()
      return {
        x: r.left + 4, y: r.top + r.height / 2, row: { left: r.left, right: r.right, top: r.top, bottom: r.bottom },
        label: { left: lr.left, right: lr.right }, panel: { left: pr.left, right: pr.right, top: pr.top, bottom: pr.bottom },
      }
    })()`)
    if (longPt) await mouseMove(page, longPt.x, longPt.y)
    await page.waitFor(`!!document.querySelector('[data-fade-tooltip]')`, 2500)
    await page.wait(350)
    const tip = await page.js(`(() => {
      const el = document.querySelector('[data-fade-tooltip]')
      if (!el) return null
      const r = el.getBoundingClientRect()
      const cs = getComputedStyle(el)
      return {
        text: el.textContent, rect: { l: r.left, r: r.right, t: r.top, b: r.bottom }, side: el.getAttribute('data-fade-tooltip-side'),
        position: cs.position, pointerEvents: cs.pointerEvents, visibility: cs.visibility,
        opacity: cs.opacity, transition: cs.transition, padding: cs.padding,
        minWidth: cs.minWidth, maxWidth: cs.maxWidth, borderRadius: cs.borderTopLeftRadius,
      }
    })()`)
    log('long model hover tip:', JSON.stringify(tip))
    check(!!tip && tip.text === LONG_MODEL && tip.position === 'fixed' && tip.pointerEvents === 'none' && tip.visibility === 'visible' && tip.opacity === '1',
      'hovering a clipped model row (not only its text) shows a fixed non-interactive floating layer with the full name', tip)
    check(!!tip && tip.transition.includes('opacity') && tip.transition.includes('0.15s') && tip.padding === '12px' && parseFloat(tip.minWidth) >= 160 && parseFloat(tip.maxWidth) <= 340 && parseFloat(tip.borderRadius) > 0,
      'the model hover layer uses the same card style and opacity fade as the mention hover card', tip)
    check(!!tip && longPt && (tip.rect.l >= longPt.row.right - 1 || tip.rect.r <= longPt.row.left + 1) && (tip.rect.l >= longPt.panel.right - 1 || tip.rect.r <= longPt.panel.left + 1),
      'the full-name floating layer opens outside the row/panel side instead of overlapping it', { tip: tip && tip.rect, row: longPt && longPt.row, panel: longPt && longPt.panel, side: tip && tip.side })
    // Moving away closes it after the same short grace/fade as the mention
    // hover card; a short row never opens one.
    await mouseMove(page, longPt ? longPt.x : 10, longPt ? longPt.y + 80 : 10)
    await page.wait(520)
    check(!(await page.js(`!!document.querySelector('[data-fade-tooltip]')`)), 'moving off the clipped row closes the floating layer')
    if (longPt) await mouseMove(page, longPt.panel.left + 80, longPt.row.bottom + 40)
    await page.wait(200)
    const hoverShort = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').trim() === 'alpha-model')
      const label = row?.querySelector('[data-fade-text]')
      if (!row || !label) return null
      const r = row.getBoundingClientRect()
      return { clipped: label.getAttribute('data-fade-clipped'), x: r.left + 4, y: r.top + r.height / 2 }
    })()`)
    if (hoverShort) await mouseMove(page, hoverShort.x, hoverShort.y)
    await page.wait(200)
    check(!!hoverShort && hoverShort.clipped === null && !(await page.js(`!!document.querySelector('[data-fade-tooltip]')`)),
      'a short model row has no fade and does not show a floating layer', hoverShort)

    // Star alpha-model: the panel stays open and collapses to favorites + more.
    await page.js(`document.querySelector('[data-dropdown-panel] [data-favorite-model="alpha-model"]').click()`)
    await page.wait(250)
    const one = await mainInfo(page)
    log('after first star:', JSON.stringify(one))
    check(one && one.labels.length === 2 && one.labels[0] === 'alpha-model' && one.labels[1].includes('更多模型'), 'favoriting a model keeps the panel open and restricts the main list to favorites plus more', one)
    check(one.stars.length === 1 && one.stars[0].model === 'alpha-model' && one.stars[0].on, 'the favorite star turns filled in the main list', one.stars)
    const iconAlign = await page.js(`(() => {
      const row = document.querySelector('[data-dropdown-panel] [data-dd-row]')
      const star = row?.querySelector('[data-favorite-model] svg')
      const check = row?.lastElementChild?.querySelector('svg')
      if (!star || !check) return null
      const sr = star.getBoundingClientRect(), cr = check.getBoundingClientRect()
      return {
        starMid: sr.top + sr.height / 2, checkMid: cr.top + cr.height / 2,
        dy: Math.abs((sr.top + sr.height / 2) - (cr.top + cr.height / 2)),
        starSize: [sr.width, sr.height], checkSize: [cr.width, cr.height],
      }
    })()`)
    log('star/check alignment:', JSON.stringify(iconAlign))
    check(!!iconAlign && iconAlign.dy <= 0.5, 'the favorite star and selected check share the same vertical centre', iconAlign)
    const moreStyle = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').includes('更多模型'))
      if (!row) return null
      const rr = row.getBoundingClientRect()
      const arrow = row.lastElementChild
      const ar = arrow.getBoundingClientRect()
      return {
        label: (row.firstElementChild?.textContent || '').trim(),
        arrow: (arrow.textContent || '').trim(),
        arrowRightGap: Math.round(rr.right - ar.right),
        arrowLeft: Math.round(ar.left - rr.left),
        rowWidth: Math.round(rr.width),
      }
    })()`)
    log('more row style:', JSON.stringify(moreStyle))
    check(!!moreStyle && moreStyle.label === '更多模型' && !/[.…]/.test(moreStyle.label), 'the more row has no trailing ellipsis in its label', moreStyle)
    check(!!moreStyle && moreStyle.arrow === '\u203a' && moreStyle.arrowRightGap <= 16 && moreStyle.arrowLeft > moreStyle.rowWidth * 0.7,
      'the more row arrow sits in the right-hand check column like the shared cascade menu', moreStyle)
    const stored = await page.js(`(() => {
      const raw = localStorage.getItem('niq.favorite-models')
      return { raw, hasProjectSuffix: Object.keys(localStorage).some((k) => k.startsWith('niq.favorite-models:')) }
    })()`)
    log('stored:', JSON.stringify(stored))
    check(stored.raw === JSON.stringify(['mock::alpha-model']) && !stored.hasProjectSuffix, 'favorites persist in unscoped localStorage (shared across projects)', stored)

    // Hover/click More: a side flyout opens beside the still-open main panel.
    const moreClicked = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').includes('更多模型'))
      if (!row) return false
      row.click()
      return true
    })()`)
    check(moreClicked, 'clicked the more-models row')
    await page.waitFor(`!!document.querySelector('[data-dropdown-submenu]')`, 3000)
    await page.wait(200)
    const withMore = await mainInfo(page)
    const sub = await subInfo(page)
    log('more flyout:', JSON.stringify({ withMore: withMore && withMore.labels, sub }))
    check(withMore && withMore.labels.length === 2 && withMore.labels[0] === 'alpha-model', 'the main dropdown stays on favorites while the side flyout is open', withMore)
    check(!!sub && sub.labels.join(',') === MODELS.join(',') && sub.side, 'the more row opens the full model list as a side flyout beside the main dropdown', sub)
    check(sub.stars.length === MODELS.length && sub.stars.find((s) => s.model === 'alpha-model')?.on && !sub.stars.find((s) => s.model === 'gamma-model')?.on,
      'flyout rows carry their own star state', sub.stars)

    // Star gamma-model from the flyout; the main list updates live.
    await page.js(`document.querySelector('[data-dropdown-submenu] [data-favorite-model="gamma-model"]').click()`)
    await page.wait(250)
    const two = await mainInfo(page)
    const sub2 = await subInfo(page)
    log('after second star:', JSON.stringify({ main: two && two.labels, subStars: sub2 && sub2.stars }))
    check(two && two.labels.length === 3 && two.labels[0] === 'alpha-model' && two.labels[1] === 'gamma-model' && two.labels[2].includes('更多模型'),
      'favoriting from the flyout adds the model to the favorites-only main list', two)
    check(sub2 && sub2.stars.find((s) => s.model === 'gamma-model')?.on, 'the flyout star updates to filled immediately', sub2 && sub2.stars)

    // Pick a non-favorite model from the flyout: the switch happens and both panels close.
    const picked = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-submenu] [data-dd-subrow]')].find((r) => (r.firstElementChild?.textContent || '').trim() === 'beta-model')
      if (!row) return false
      row.click()
      return true
    })()`)
    check(picked, 'picked beta-model from the side flyout')
    await page.waitFor(`!document.querySelector('[data-dropdown-panel]') && !document.querySelector('[data-dropdown-submenu]')`, 3000)
    await page.wait(350)
    const afterPick = await page.js(`({
      switches: window.__modelSwitches.slice(),
      trigger: [...document.querySelectorAll('[data-model-popover] label')].find((l) => l.firstElementChild?.textContent?.trim() === '模型')?.querySelector('[role="button"]')?.textContent || '',
    })`)
    log('after pick:', JSON.stringify(afterPick))
    check(afterPick.switches.some((s) => s.model === 'beta-model' && s.provider === 'mock'), 'choosing a flyout model commits the provider/model switch', afterPick.switches)
    check(afterPick.trigger.includes('beta-model'), 'the model field trigger updates to the chosen model', afterPick.trigger)

    // Reopen: the main list is still favorites-only; the flyout marks beta as current.
    check(await openDropdown(page), 'reopened the model dropdown after choosing a non-favorite')
    const reopened = await mainInfo(page)
    log('reopened:', JSON.stringify(reopened))
    check(reopened && reopened.labels.length === 3 && reopened.labels[0] === 'alpha-model' && reopened.labels[1] === 'gamma-model' && reopened.labels[2].includes('更多模型'),
      'reopening keeps the main list limited to favorites plus more', reopened)
    const morePt = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-dropdown-panel] [data-dd-row]')].find((r) => (r.textContent || '').includes('更多模型'))
      if (!row) return null
      const r = row.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    if (morePt) await mouseMove(page, morePt.x, morePt.y)
    await page.waitFor(`!!document.querySelector('[data-dropdown-submenu]')`, 3000)
    await page.wait(150)
    const sub3 = await subInfo(page)
    check(!!sub3 && sub3.side && sub3.selected.includes('beta-model'), 'hovering more opens the side flyout, which marks the currently selected non-favorite model', sub3)

    // Close, reload, and confirm the favorites survived (cross-project key).
    await page.js(`document.querySelector('[data-w="model"] [role="button"]').click()`)
    await page.wait(150)
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(WORKER))
    await page.waitFor(`!!document.querySelector('[data-w="model"] [role="button"]')`, 12000)
    await openModelPopover(page)
    check(await openDropdown(page), 'reopened the model dropdown after reload')
    const reloaded = await mainInfo(page)
    log('after reload:', JSON.stringify(reloaded))
    check(reloaded && reloaded.labels.length === 3 && reloaded.labels[0] === 'alpha-model' && reloaded.labels[1] === 'gamma-model',
      'favorites persist across a reload via the unscoped storage key', reloaded)

    // Unfavorite both: the dropdown returns to the full list with no more row.
    await page.js(`document.querySelector('[data-dropdown-panel] [data-favorite-model="alpha-model"]').click()`)
    await page.wait(200)
    const oneLeft = await mainInfo(page)
    check(oneLeft && oneLeft.labels.length === 2 && oneLeft.labels[0] === 'gamma-model' && oneLeft.labels[1].includes('更多模型'), 'removing one favorite leaves the other plus more', oneLeft)
    await page.js(`document.querySelector('[data-dropdown-panel] [data-favorite-model="gamma-model"]').click()`)
    await page.wait(200)
    const noneLeft = await mainInfo(page)
    log('after unfavorite all:', JSON.stringify(noneLeft))
    check(noneLeft && noneLeft.labels.join(',') === MODELS.join(',') && noneLeft.stars.every((s) => !s.on),
      'removing the last favorite restores the full model list inline (no more row)', noneLeft)
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
