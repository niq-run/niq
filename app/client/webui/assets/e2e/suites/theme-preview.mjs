// Theme Manager: the per-row preview button applies a scheme globally without
// confirming it, marks the previewing row, hides the "current" tag, switches
// between rows, exits on a second click, and never leaves a stale preview when
// the drawer closes or the editor opens.
import { BASE, WORKER, openBrowserPage, prepareApp, pressEscape, talkSnap } from '../lib/harness.mjs'

export const meta = { name: 'theme-preview', description: 'theme manager preview toggle, switching, exit and cleanup' }

const submenuItem = (label) => `(() => {
  const els = [...document.querySelectorAll('.theme-scheme-submenu *')]
  const el = els.find(e => (e.textContent || '').trim() === ${JSON.stringify(label)} && e.children.length <= 1)
    || els.find(e => (e.textContent || '').trim() === ${JSON.stringify(label)})
  if (!el) return false
  el.click()
  return true
})()`

async function openThemeSubmenu(page, label) {
  await page.js(`(() => { const m = [...document.querySelectorAll('[aria-label="更多"]')].find(e => e.offsetParent !== null); m?.click() })()`)
  await page.wait(200)
  await page.js(`(() => { const r = [...document.querySelectorAll('div[aria-expanded]')].find(e => (e.innerText || '').includes('配色')); r?.click() })()`)
  await page.wait(200)
  return page.js(submenuItem(label))
}

const DRAWER = `document.querySelector('[role="dialog"][aria-label="主题管理"]')`

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await prepareApp(page, { clear: true })
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(WORKER))
    await page.waitFor(`!!document.querySelector('.talk-scroll')`, 15000)
    await page.wait(1500)
    check((await talkSnap(page)) !== null, 'talk view background loaded')

    check(await openThemeSubmenu(page, '主题管理…'), 'opened theme manager from the sidebar menu')
    await page.wait(350)
    check(await page.js(`!!${DRAWER}`), 'manager drawer rendered')
    const before = await page.js(`(() => {
      const d = ${DRAWER}
      const cur = [...d.querySelectorAll('[data-scheme-id]')].find(r => r.innerText.includes('当前'))
      return {
        currentId: cur?.getAttribute('data-scheme-id') || null,
        panelBg: getComputedStyle(d.closest('.niq-drawer-panel')).backgroundColor,
        bodyColor: getComputedStyle(d).color,
        ids: [...d.querySelectorAll('[data-scheme-id]')].map(r => r.getAttribute('data-scheme-id')),
      }
    })()`)
    log('before:', JSON.stringify({ currentId: before.currentId, panelBg: before.panelBg, bodyColor: before.bodyColor, schemes: before.ids.length }))
    check(!!before.currentId, 'current scheme tagged before preview')
    const target = before.ids.find((id) => id !== before.currentId && /^light-/.test(id)) || before.ids.find((id) => id !== before.currentId)
    const target2 = target && before.ids.find((id) => id !== target && id !== before.currentId && (/^light-/.test(id) !== /^light-/.test(target)))
    check(!!target && !!target2, 'picked two schemes to preview (both light/dark groups when available)', { target, target2 })

    // Preview on: active label/title, only this row marked, current tag hidden,
    // global colors change.
    await page.js(`(() => { const row = document.querySelector('[data-scheme-id="${target}"]'); row.scrollIntoView({ block: 'center' }); row.querySelector('[data-action="preview"]').click() })()`)
    await page.wait(250)
    const during = await page.js(`(() => {
      const d = ${DRAWER}
      const row = d.querySelector('[data-scheme-id="${target}"]')
      const btn = row.querySelector('[data-action="preview"]')
      return {
        btnText: btn.textContent.trim(),
        btnTitle: btn.getAttribute('title'),
        current: [...d.querySelectorAll('[data-scheme-id]')].filter(r => r.innerText.includes('当前')).map(r => r.getAttribute('data-scheme-id')),
        panelBg: getComputedStyle(d.closest('.niq-drawer-panel')).backgroundColor,
        bodyColor: getComputedStyle(d).color,
        previewingRows: [...d.querySelectorAll('[data-action="preview"]')].filter(b => b.textContent.trim() === '预览中').map(b => b.closest('[data-scheme-id]').getAttribute('data-scheme-id')),
      }
    })()`)
    log('during:', JSON.stringify({ btnText: during.btnText, current: during.current, previewing: during.previewingRows }))
    check(during.btnText === '预览中' && during.btnTitle === '点击退出预览', 'preview button shows the active label and exit title', { text: during.btnText, title: during.btnTitle })
    check(during.previewingRows.length === 1 && during.previewingRows[0] === target, 'only the target row is marked as previewing', during.previewingRows)
    check(during.current.length === 0, 'the current tag is hidden while previewing', during.current)
    check(during.panelBg !== before.panelBg || during.bodyColor !== before.bodyColor, 'theme colors change globally while previewing')

    // Switching preview to another scheme moves the marker.
    await page.js(`(() => { const row = document.querySelector('[data-scheme-id="${target2}"]'); row.scrollIntoView({ block: 'center' }); row.querySelector('[data-action="preview"]').click() })()`)
    await page.wait(250)
    const switched = await page.js(`(() => { const d = ${DRAWER}; return [...d.querySelectorAll('[data-action="preview"]')].filter(b => b.textContent.trim() === '预览中').map(b => b.closest('[data-scheme-id]').getAttribute('data-scheme-id')) })()`)
    check(switched.length === 1 && switched[0] === target2, 'clicking another preview switches the preview target', switched)

    // Toggle off restores the original scheme.
    await page.js(`document.querySelector('[data-scheme-id="${target2}"] [data-action="preview"]').click()`)
    await page.wait(250)
    const off = await page.js(`(() => {
      const d = ${DRAWER}
      const cur = [...d.querySelectorAll('[data-scheme-id]')].find(r => r.innerText.includes('当前'))
      return {
        currentId: cur?.getAttribute('data-scheme-id') || null,
        panelBg: getComputedStyle(d.closest('.niq-drawer-panel')).backgroundColor,
        bodyColor: getComputedStyle(d).color,
        active: [...d.querySelectorAll('[data-action="preview"]')].some(b => b.textContent.trim() === '预览中'),
      }
    })()`)
    check(!off.active && off.currentId === before.currentId, 'clicking the active preview exits preview and restores the current tag', off)
    check(off.panelBg === before.panelBg && off.bodyColor === before.bodyColor, 'theme colors restored after exiting preview')

    // Closing the drawer while previewing drops the preview.
    await page.js(`document.querySelector('[data-scheme-id="${target}"] [data-action="preview"]').click()`)
    await page.wait(250)
    await pressEscape(page)
    await page.wait(350)
    check(!(await page.js(`!!${DRAWER}`)), 'Escape closed the manager drawer')
    check(await openThemeSubmenu(page, '主题管理…'), 'reopened theme manager')
    await page.wait(300)
    const reopened = await page.js(`(() => {
      const d = ${DRAWER}
      const cur = [...d.querySelectorAll('[data-scheme-id]')].find(r => r.innerText.includes('当前'))
      return {
        currentId: cur?.getAttribute('data-scheme-id') || null,
        panelBg: getComputedStyle(d.closest('.niq-drawer-panel')).backgroundColor,
        bodyColor: getComputedStyle(d).color,
        active: [...d.querySelectorAll('[data-action="preview"]')].some(b => b.textContent.trim() === '预览中'),
      }
    })()`)
    check(!reopened.active && reopened.currentId === before.currentId && reopened.panelBg === before.panelBg && reopened.bodyColor === before.bodyColor, 'closing the drawer dropped the preview', reopened)

    // Opening the editor from a preview clears the preview and returns clean.
    await page.js(`document.querySelector('[data-scheme-id="${target}"] [data-action="preview"]').click()`)
    await page.wait(200)
    await page.js(`document.querySelector('[data-scheme-id="${target}"] [data-action="edit"]').click()`)
    await page.wait(350)
    const editTitle = await page.js(`document.querySelector('[role="dialog"]')?.getAttribute('aria-label')`)
    check(!!editTitle && editTitle.startsWith('编辑配色'), 'Edit opens the scheme editor', editTitle)
    await pressEscape(page)
    await page.wait(350)
    check(await page.js(`!!${DRAWER}`), 'closing the editor returns to the manager')
    const back = await page.js(`(() => { const d = ${DRAWER}; return { active: [...d.querySelectorAll('[data-action="preview"]')].some(b => b.textContent.trim() === '预览中'), cur: [...d.querySelectorAll('[data-scheme-id]')].find(r => r.innerText.includes('当前'))?.getAttribute('data-scheme-id') } })()`)
    check(!back.active && back.cur === before.currentId, 'returning from the editor leaves no stale preview', back)
    await pressEscape(page)
    await page.wait(200)
  } finally {
    await page.close()
  }
}
