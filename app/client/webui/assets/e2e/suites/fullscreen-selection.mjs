// Selecting text in a reply (or a table/diagram) must not open fullscreen:
// mouseup clicks can carry a stale Cmd/Ctrl flag after a modifier shortcut, and
// the click that ends a drag/double-click selection lands on the card itself.
// A plain Cmd/Ctrl+click with no active selection still opens the reader.
import { WORKER, openBrowserPage, openTalk, mouseMove } from '../lib/harness.mjs'

export const meta = {
  name: 'fullscreen-selection',
  description: 'text selection and Cmd+V do not trigger response fullscreen; plain Cmd+click still does',
}

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { worker: WORKER, clear: true })
    await page.waitFor(`document.querySelectorAll('[data-response-card]').length > 0`, 15000)
    await page.wait(400)
    const isOpen = () => page.js(`!!document.querySelector('[role="dialog"][data-fullscreen-reader]')`)
    const selectText = () => page.js(`(() => {
      const card = [...document.querySelectorAll('[data-response-card]')].pop()
      const p = card.querySelector('.md-content p') || card.querySelector('.md-content')
      const node = p.firstChild || p
      const len = Math.min(4, (node.textContent || '').length)
      const range = document.createRange()
      range.setStart(node, 0)
      range.setEnd(node, len)
      const sel = window.getSelection()
      sel.removeAllRanges()
      sel.addRange(range)
      return sel.toString()
    })()`)

    // 1) Clicking the card while its text is selected must not open fullscreen,
    // even if the mouse event carries a modifier flag.
    const selected = await selectText()
    check(!!selected, 'selected text inside a response card', selected)
    await page.js(`(() => {
      const card = [...document.querySelectorAll('[data-response-card]')].pop()
      const p = card.querySelector('.md-content p') || card.querySelector('.md-content')
      p.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, metaKey: true }))
    })()`)
    await page.wait(200)
    check(!(await isOpen()), 'selected text + modified click does not open fullscreen')

    // 2) The reported paste flow: keep a reply selection, focus the composer,
    // press Cmd/Ctrl+V. No fullscreen reader may appear.
    await selectText()
    await page.js(`document.querySelector('.cm-content')?.focus()`)
    const macLike = await page.js(`/Mac|iPhone|iPad/.test(navigator.platform || '')`)
    const mod = macLike
      ? { key: 'Meta', code: 'MetaLeft', vk: 91, native: 55, modifiers: 4 }
      : { key: 'Control', code: 'ControlLeft', vk: 17, native: 59, modifiers: 2 }
    await page.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: mod.key, code: mod.code, windowsVirtualKeyCode: mod.vk, nativeVirtualKeyCode: mod.native, modifiers: mod.modifiers })
    await page.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'v', code: 'KeyV', windowsVirtualKeyCode: 86, nativeVirtualKeyCode: 9, modifiers: mod.modifiers })
    await page.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'v', code: 'KeyV', windowsVirtualKeyCode: 86, nativeVirtualKeyCode: 9, modifiers: mod.modifiers })
    await page.send('Input.dispatchKeyEvent', { type: 'keyUp', key: mod.key, code: mod.code, windowsVirtualKeyCode: mod.vk, nativeVirtualKeyCode: mod.native })
    await page.wait(250)
    check(!(await isOpen()), 'Cmd/Ctrl+V with a selected reply keeps the conversation out of fullscreen')

    // 3) With the selection cleared, a genuine modifier+click still opens the
    // reading view.
    await page.js(`window.getSelection()?.removeAllRanges()`)
    const pt = await page.js(`(() => {
      const card = [...document.querySelectorAll('[data-response-card]')].pop()
      const p = card.querySelector('.md-content p') || card.querySelector('.md-content')
      const sc = document.querySelector('.talk-scroll')
      const r = p.getBoundingClientRect()
      sc.scrollTop += r.top - sc.getBoundingClientRect().top - 200
      const r2 = p.getBoundingClientRect()
      return { x: r2.left + 10, y: r2.top + 8 }
    })()`)
    await mouseMove(page, pt.x, pt.y)
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: pt.x, y: pt.y, button: 'left', clickCount: 1, modifiers: mod.modifiers })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: pt.x, y: pt.y, button: 'left', clickCount: 1, modifiers: mod.modifiers })
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-reader]')`, 3000)
    check(await isOpen(), 'modifier+click without a text selection still opens fullscreen')
  } finally {
    await page.close()
  }
}
