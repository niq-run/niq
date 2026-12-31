// Reply block's "full screen in other split pane" option: the reply action
// collapses into a fullscreen button whose dropdown offers the pane modes.
// In split view the other-pane mode overlays the other pane temporarily
// without changing its content; in single view choosing it opens the split
// first and hosts the reader there, leaving the newly opened pane intact.
import {
  BASE, WORKER, openBrowserPage, openTalk, prepareApp, pressEscape,
} from '../lib/harness.mjs'

export const meta = { name: 'other-pane-fullscreen', description: 'reply fullscreen dropdown offers other-pane mode in single and split view, opening the split when needed without changing the other pane content' }

const OPTION = '在另一个分屏中全屏'
const PANE_OPTION = '分屏内全屏'

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })

  const openFullscreenMenu = async (pi) => {
    const opened = await page.js(`(() => {
      const sh = document.querySelector('[data-pane-shell="${pi}"]')
      const card = [...(sh?.querySelectorAll('[data-response-card]') || [])].find(c => !!c.querySelector('[data-response-fullscreen-trigger] [data-response-fullscreen-menu]'))
      const arrow = card?.querySelector('[data-response-fullscreen-trigger] [data-response-fullscreen-menu]')
      if (!arrow) return false
      arrow.click()
      return true
    })()`)
    if (opened) {
      await page.waitFor(`!!document.querySelector('[data-popup-menu]')`, 3000)
      await page.wait(100)
    }
    return opened
  }
  const menuLabels = () => page.js(`(() => {
    const m = document.querySelector('[data-popup-menu]')
    return m ? [...m.querySelectorAll('[data-popup-idx]')].map(r => r.textContent.trim()) : []
  })()`)
  const clickMenuItem = async (label) => {
    const clicked = await page.js(`(() => {
      const m = document.querySelector('[data-popup-menu]')
      const row = m && [...m.querySelectorAll('[data-popup-idx]')].find(r => r.textContent.trim() === ${JSON.stringify(label)})
      if (!row) return false
      row.click()
      return true
    })()`)
    if (clicked) {
      await page.wait(120)
      await page.waitFor(`!document.querySelector('[data-popup-menu]')`, 2000).catch(() => { })
    }
    return clicked
  }

  try {
    await openTalk(page, { clear: true })
    await page.waitFor(`!!document.querySelector('[data-response-card]')`, 20000)

    const singleHeader = await page.js(`(() => {
      const actions = document.querySelector('[data-response-actions]')
      return {
        text: actions?.textContent || '',
        flatPaneButtons: [...(actions?.querySelectorAll('[role="button"], button') || [])].filter(b => b.textContent.trim() === ${JSON.stringify(PANE_OPTION)} || b.textContent.trim() === ${JSON.stringify(OPTION)}).length,
      }
    })()`)
    check(!singleHeader.text.includes(PANE_OPTION) && !singleHeader.text.includes(OPTION) && singleHeader.flatPaneButtons === 0, 'pane fullscreen modes are collapsed behind the fullscreen dropdown, not laid out flat in the header', { text: singleHeader.text, flatPaneButtons: singleHeader.flatPaneButtons })
    check(await openFullscreenMenu(0), 'opened the reply fullscreen dropdown in single view')
    const singleMenu = await menuLabels()
    log('single menu:', JSON.stringify(singleMenu))
    check(singleMenu.length === 2 && singleMenu.includes(PANE_OPTION) && singleMenu.includes(OPTION), 'single-view fullscreen dropdown offers both split-pane and other-pane full screen', singleMenu)

    // Single view: picking the other-pane mode opens the split first and hosts
    // the reader in the newly opened pane, leaving that pane's own content in
    // place behind it.
    const pickedSingle = await clickMenuItem(OPTION)
    check(pickedSingle, 'picked other-pane fullscreen from the single-view dropdown')
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 2 && !!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 5000)
    await page.wait(300)

    const openedFromSingle = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const s1 = document.querySelector('[data-pane-shell="1"]')
      const r0 = s0.getBoundingClientRect(), r1 = s1.getBoundingClientRect(), rd = d.getBoundingClientRect()
      return {
        shells: document.querySelectorAll('[data-pane-shell]').length,
        hostPane: d.closest('[data-pane-shell]')?.getAttribute('data-pane-shell'),
        mode: d.getAttribute('data-fullscreen-mode'),
        containedInOther: Math.abs(rd.left - r1.left) <= 1 && Math.abs(rd.top - r1.top) <= 1 && Math.abs(rd.width - r1.width) <= 1 && Math.abs(rd.height - r1.height) <= 1,
        sourceStillMounted: !!s0.querySelector('.talk-scroll'),
        readerBody: !!d.querySelector('.md-fullscreen'),
        otherHasEmptyPane: !!s1.querySelector('[data-empty-pane][data-pane-index="1"]'),
        otherHasTalkContent: !!s1.querySelector('.talk-scroll'),
      }
    })()`)
    log('opened from single:', JSON.stringify(openedFromSingle))
    check(openedFromSingle.shells === 2 && openedFromSingle.hostPane === '1' && openedFromSingle.mode === 'other', 'single-view other-pane action opens the split and hosts the reader inside the new pane', openedFromSingle)
    check(openedFromSingle.containedInOther && openedFromSingle.readerBody, 'reader fills the new pane and renders the reply', { contained: openedFromSingle.containedInOther, body: openedFromSingle.readerBody })
    check(openedFromSingle.sourceStillMounted && openedFromSingle.otherHasEmptyPane && !openedFromSingle.otherHasTalkContent, 'the newly opened pane keeps its own empty-chooser content untouched behind the reader', openedFromSingle)

    const closeSingleReader = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const b = d && [...d.querySelectorAll('[role="button"]')].find(x => (x.getAttribute('title') || '').includes('退出全屏'))
      if (!b) return false
      b.click()
      return true
    })()`)
    check(closeSingleReader, 'clicked the reader close control opened from single view')
    await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)
    const afterSingleClose = await page.js(`({
      shells: document.querySelectorAll('[data-pane-shell]').length,
      emptyPane: !!document.querySelector('[data-pane-shell="1"] [data-empty-pane][data-pane-index="1"]'),
      sourceTalk: !!document.querySelector('[data-pane-shell="0"] .talk-scroll'),
      dialogs: document.querySelectorAll('[role="dialog"][data-fullscreen-mode]').length,
    })`)
    log('after single close:', JSON.stringify(afterSingleClose))
    check(afterSingleClose.shells === 2 && afterSingleClose.emptyPane && afterSingleClose.sourceTalk && afterSingleClose.dialogs === 0, 'closing the reader leaves the auto-opened split open with its panes restored', afterSingleClose)

    // Split view with conversations in both panes.
    const split = {
      split: true, activePane: 0, ratio: 0.5,
      left: { kind: 'talk', workers: [WORKER] },
      right: { kind: 'talk', workers: [WORKER] },
    }
    await prepareApp(page)
    // Split state is persisted per project id (derived from the /p/<id> path).
    await page.js(`localStorage.setItem(${JSON.stringify('niq-talk-split:/p/niq-dev')}, ${JSON.stringify(JSON.stringify(split))})`)
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(WORKER))
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 2 && document.querySelectorAll('[data-pane-shell] [data-response-card]').length >= 2`, 20000)
    await page.waitFor(`['0', '1'].every(pi => {
      const sh = document.querySelector('[data-pane-shell="' + pi + '"]')
      return !!sh && !!sh.querySelector('[data-response-fullscreen-trigger] [data-response-fullscreen-menu]')
    })`, 15000)
    await page.wait(700)

    // Mark the target (right) pane's live DOM and state before opening anything.
    const before = await page.js(`(() => {
      const s1 = document.querySelector('[data-pane-shell="1"]')
      const sc = s1.querySelector('.talk-scroll')
      window.__rightShell = s1
      window.__rightScroll = sc
      window.__leftScroll = document.querySelector('[data-pane-shell="0"] .talk-scroll')
      return {
        cards: s1.querySelectorAll('[data-response-card]').length,
        scrollTop: sc ? sc.scrollTop : null,
      }
    })()`)

    check(await openFullscreenMenu(0), 'opened the left-pane reply fullscreen dropdown in split view')
    const splitMenu = await menuLabels()
    log('split menu:', JSON.stringify(splitMenu))
    check(splitMenu.includes(PANE_OPTION) && splitMenu.includes(OPTION), 'split-view fullscreen dropdown offers split-pane and other-pane fullscreen', splitMenu)
    const picked = await clickMenuItem(OPTION)
    check(picked, 'picked other-pane fullscreen from the dropdown')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 5000)
    await page.wait(400)

    const open = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const s1 = document.querySelector('[data-pane-shell="1"]')
      const r0 = s0.getBoundingClientRect(), r1 = s1.getBoundingClientRect(), rd = d.getBoundingClientRect()
      const sc1 = s1.querySelector('.talk-scroll')
      return {
        hostPane: d.closest('[data-pane-shell]')?.getAttribute('data-pane-shell'),
        mode: d.getAttribute('data-fullscreen-mode'),
        containedInOther: Math.abs(rd.left - r1.left) <= 1 && Math.abs(rd.top - r1.top) <= 1 && Math.abs(rd.width - r1.width) <= 1 && Math.abs(rd.height - r1.height) <= 1,
        coversSource: !(rd.right <= r0.left + 1 || rd.left >= r0.right - 1),
        // The other pane's original content is still mounted, not replaced.
        sameShell: s1 === window.__rightShell,
        sameScroll: sc1 === window.__rightScroll && !!sc1?.isConnected,
        cards: s1.querySelectorAll('[data-response-card]').length,
        scrollTop: sc1 ? sc1.scrollTop : null,
        sourceStillMounted: !!s0.querySelector('.talk-scroll'),
        readerBody: !!d.querySelector('.md-fullscreen'),
      }
    })()`)
    log('open:', JSON.stringify(open))
    check(open.hostPane === '1' && open.mode === 'other', 'full-screen reader is hosted inside the other split pane', { hostPane: open.hostPane, mode: open.mode })
    check(open.containedInOther && !open.coversSource, 'reader fills the other pane and leaves the source pane uncovered', { containedInOther: open.containedInOther, coversSource: open.coversSource })
    check(open.sameShell && open.sameScroll && open.cards === before.cards && open.scrollTop === before.scrollTop, 'other pane keeps its original DOM, cards and scroll behind the temporary reader', { sameShell: open.sameShell, sameScroll: open.sameScroll, cards: open.cards, beforeCards: before.cards, scrollTop: open.scrollTop, beforeScroll: before.scrollTop })
    check(open.sourceStillMounted && open.readerBody, 'source pane stays mounted and the reader renders reply content', { source: open.sourceStillMounted, readerBody: open.readerBody })

    const closeClicked = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const b = d && [...d.querySelectorAll('[role="button"]')].find(x => (x.getAttribute('title') || '').includes('退出全屏'))
      if (!b) return false
      b.click()
      return true
    })()`)
    check(closeClicked, 'clicked the reader close control')
    await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)

    const after = await page.js(`(() => {
      const s1 = document.querySelector('[data-pane-shell="1"]')
      const sc = s1?.querySelector('.talk-scroll')
      return {
        sameShell: s1 === window.__rightShell,
        sameScroll: sc === window.__rightScroll && !!sc?.isConnected,
        cards: s1?.querySelectorAll('[data-response-card]').length,
        scrollTop: sc ? sc.scrollTop : null,
        dialogs: document.querySelectorAll('[role="dialog"][data-fullscreen-mode]').length,
      }
    })()`)
    log('after close:', JSON.stringify(after))
    check(after.sameShell && after.sameScroll && after.cards === before.cards && after.scrollTop === before.scrollTop, 'closing the temporary reader reveals the unchanged other pane', { after, before })
    check(after.dialogs === 0, 'no full-screen layer remains after closing')

    // Right-click menu offers the same mode, and Escape dismisses the reader.
    const cardMenu = await page.js(`(() => {
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const card = [...s0.querySelectorAll('[data-response-card]')][0]
      if (!card) return false
      const r = card.getBoundingClientRect()
      card.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, button: 2, clientX: Math.max(20, Math.min(innerWidth - 20, r.left + 40)), clientY: Math.max(20, Math.min(innerHeight - 20, r.top + 40)) }))
      return true
    })()`)
    check(cardMenu, 'opened the reply context menu')
    await page.wait(150)
    const contextLabels = await page.js(`[...document.querySelectorAll('div')].filter(d => d.children.length === 0).map(d => (d.textContent || '').trim()).filter(x => x === '应用级全屏' || x === ${JSON.stringify(PANE_OPTION)} || x === ${JSON.stringify(OPTION)})`)
    check(contextLabels.includes(OPTION) && contextLabels.includes('应用级全屏'), 'reply context menu includes the other-pane fullscreen option', contextLabels)
    const contextPicked = await page.js(`(() => {
      const row = [...document.querySelectorAll('div')].find(d => d.children.length === 0 && (d.textContent || '').trim() === ${JSON.stringify(OPTION)})
      if (!row) return false
      row.click()
      return true
    })()`)
    check(contextPicked, 'picked the other-pane fullscreen option from the context menu')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)
    const fromMenuPane = await page.js(`document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')?.closest('[data-pane-shell]')?.getAttribute('data-pane-shell')`)
    check(fromMenuPane === '1', 'context-menu option also opens in the other pane', fromMenuPane)
    await pressEscape(page)
    await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)
    check(true, 'Escape closes the other-pane reader')

    // Symmetric direction: right pane's reply opens over the left pane.
    check(await openFullscreenMenu(1), 'opened the right-pane reply fullscreen dropdown')
    check(await clickMenuItem(OPTION), 'picked other-pane fullscreen from the right pane')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)
    const reverse = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const s0 = document.querySelector('[data-pane-shell="0"]')
      return {
        hostPane: d?.closest('[data-pane-shell]')?.getAttribute('data-pane-shell'),
        sameLeftScroll: s0?.querySelector('.talk-scroll') === window.__leftScroll && !!window.__leftScroll?.isConnected,
      }
    })()`)
    check(reverse.hostPane === '0' && reverse.sameLeftScroll, 'right-pane reply opens temporarily over the left pane and keeps its content', reverse)
    await pressEscape(page)
    await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)

    // Closing the split while a temporary reader is open must drop the overlay
    // instead of leaving a detached portal behind.
    await openFullscreenMenu(0)
    await clickMenuItem(OPTION)
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')`, 3000)
    const splitToggle = await page.js(`(() => {
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const b = [...s0.querySelectorAll('[title]')].find(x => x.getAttribute('title') === '关闭本分屏')
      b?.click()
      return !!b
    })()`)
    await page.wait(400)
    const afterLeave = await page.js(`({ dialogs: document.querySelectorAll('[role="dialog"][data-fullscreen-mode]').length, shells: document.querySelectorAll('[data-pane-shell]').length, singleContent: !!document.querySelector('[data-pane-shell="0"] .talk-scroll') })`)
    log('leave split:', JSON.stringify({ splitToggle, afterLeave }))
    check(splitToggle && afterLeave.dialogs === 0 && afterLeave.shells === 1 && afterLeave.singleContent, 'closing the split drops the temporary reader and keeps the single view', { splitToggle, afterLeave })
  } finally {
    await page.close()
  }
}
