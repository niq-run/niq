// Every fullscreen-capable content block (Markdown tables, Mermaid diagrams,
// and the Markdown file-preview reader) offers the same "在另一个分屏中全屏"
// mode as replies: in a split it overlays the other pane temporarily; in a
// single view it opens the split first and claims the request after the pane
// tree remounts, leaving the source pane and the other pane's content intact.
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import {
  WORKER, openBrowserPage, openTalk, installSseInjection, eventFactory, pressEscape,
} from '../lib/harness.mjs'

export const meta = { name: 'other-pane-fullscreen-content', description: 'other-pane fullscreen for tables, mermaid and markdown file preview' }

const OPTION = '在另一个分屏中全屏'
const PANE_OPTION = '分屏内全屏'

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'niq-e2e-preview-'))
  const tmpFile = path.join(tmpDir, 'other-pane-preview.md')
  const previewMarker = 'FILE_PREVIEW_OTHER_PANE_MARKER_91c2'
  fs.writeFileSync(tmpFile, `# Preview ${previewMarker}\n\n| 列 | 值 |\n| --- | --- |\n| one | 1 |\n\nPreview body text for fullscreen.\n`)

  const openMenu = async (triggerExpr) => {
    const opened = await page.js(`(() => {
      const trigger = ${triggerExpr}
      if (!trigger) return false
      trigger.click()
      return true
    })()`)
    if (!opened) return false
    await page.waitFor(`!!document.querySelector('[data-popup-menu]')`, 3000)
    await page.wait(100)
    return true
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
  const dialogState = (selector) => page.js(`(() => {
    const d = [...document.querySelectorAll('[role="dialog"][data-fullscreen-mode]')].find(x => x.matches(${JSON.stringify(selector)}) || !!x.querySelector(${JSON.stringify(selector)}))
    if (!d) return null
    const shell = d.closest('[data-pane-shell]')
    const r = d.getBoundingClientRect(), sr = shell ? shell.getBoundingClientRect() : null
    return {
      hostPane: shell ? shell.getAttribute('data-pane-shell') : null,
      mode: d.getAttribute('data-fullscreen-mode'),
      contained: !!sr && Math.abs(r.left - sr.left) <= 1 && Math.abs(r.top - sr.top) <= 1 && Math.abs(r.width - sr.width) <= 1 && Math.abs(r.height - sr.height) <= 1,
      shells: document.querySelectorAll('[data-pane-shell]').length,
    }
  })()`)
  const clickDialogClose = async (selector) => {
    const clicked = await page.js(`(() => {
      const d = [...document.querySelectorAll('[role="dialog"][data-fullscreen-mode]')].find(x => x.matches(${JSON.stringify(selector)}) || !!x.querySelector(${JSON.stringify(selector)}))
      const b = d && [...d.querySelectorAll('[title]')].find(x => (x.getAttribute('title') || '').includes('退出全屏'))
      if (!b) return false
      b.click()
      return true
    })()`)
    if (clicked) await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode]')`, 3000)
    return clicked
  }
  const closeSplit = async () => {
    await page.js(`(() => {
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const b = s0 && [...s0.querySelectorAll('[title]')].find(x => x.getAttribute('title') === '关闭本分屏')
      b?.click()
      return !!b
    })()`)
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 1`, 3000)
    await page.wait(300)
  }

  try {
    await installSseInjection(page)
    await openTalk(page, { clear: true, settings: { collapseEvents: false, responseOnly: false } })
    const mk = eventFactory()
    const trace = 'trace-opc'
    const responseText = [
      '| 名称 | 数值 |',
      '| --- | --- |',
      '| alpha | 1 |',
      '| beta | 2 |',
      '',
      '```mermaid',
      'flowchart LR',
      '  A[开始] --> B[结束]',
      '```',
      '',
      '预览文件：' + tmpFile,
    ].join('\n')
    const events = [
      mk('opc-input', 'worker.input', 'user', {
        trace_id: trace,
        payload: { content: [{ type: 'text', text: '查看表格和图表' }], input_mode: 'append' },
      }),
      mk('opc-start', 'reason.start', WORKER, { trace_id: trace }),
      mk('opc-resp', 'reason.response', WORKER, {
        trace_id: trace,
        payload: { content: [responseText], meta: { duration_ms: 100, tool_calls: 0 } },
      }),
    ]
    await page.js(`(() => { for (const e of ${JSON.stringify(events)}) window.__injectEvt(e) })()`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="opc-resp"] .md-table-block table')`, 8000)
    await page.waitFor(`!!document.querySelector('[data-evt-id="opc-resp"] .niq-mermaid svg')`, 15000)
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 1`, 3000)
    await page.wait(400)

    // 1. Table in single view: dropdown offers other-pane, opens the split and
    //    hosts the fullscreen table temporarily inside the new right pane.
    const tableMenuTrigger = `document.querySelector('[data-evt-id="opc-resp"] .md-table-block [data-fullscreen-menu]')`
    check(await openMenu(tableMenuTrigger), 'opened the table fullscreen menu in single view')
    const tableMenu = await menuLabels()
    log('table menu:', JSON.stringify(tableMenu))
    check(tableMenu.includes(PANE_OPTION) && tableMenu.includes(OPTION), 'table fullscreen menu offers pane and other-pane modes', tableMenu)
    check(await clickMenuItem(OPTION), 'picked other-pane fullscreen for the table')
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 2 && !!document.querySelector('[role="dialog"][data-fullscreen-mode="other"].md-table-fullscreen')`, 6000)
    await page.wait(350)
    const tableOverlay = await dialogState('.md-table-fullscreen')
    const tableContent = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"].md-table-fullscreen')
      const text = d?.innerText || ''
      return {
        hasRows: text.includes('alpha') && text.includes('beta'),
        sameShellContent: !!document.querySelector('[data-pane-shell="0"] [data-evt-id="opc-resp"] .md-table-block table'),
        otherEmpty: !!document.querySelector('[data-pane-shell="1"] [data-empty-pane][data-pane-index="1"]'),
      }
    })()`)
    log('table overlay:', JSON.stringify({ tableOverlay, tableContent }))
    check(tableOverlay && tableOverlay.mode === 'other' && tableOverlay.hostPane === '1' && tableOverlay.contained, 'table other-pane view fills the other split pane opened from single view', tableOverlay)
    check(tableContent.hasRows && tableContent.sameShellContent && tableContent.otherEmpty, 'table overlay leaves the source conversation and the newly opened pane content intact', tableContent)
    check(await clickDialogClose('.md-table-fullscreen'), 'closed the table other-pane fullscreen')
    const afterTable = await page.js(`({ shells: document.querySelectorAll('[data-pane-shell]').length, dialogs: document.querySelectorAll('[role="dialog"][data-fullscreen-mode]').length, empty: !!document.querySelector('[data-pane-shell="1"] [data-empty-pane][data-pane-index="1"]') })`)
    check(afterTable.shells === 2 && afterTable.dialogs === 0 && afterTable.empty, 'closing the table fullscreen keeps the split open with both panes restored', afterTable)

    // 2. Mermaid in the now-split view: opens as a temporary layer over pane 1
    //    without replacing pane 1's content.
    await page.waitFor(`!!document.querySelector('[data-pane-shell="0"] [data-evt-id="opc-resp"] .niq-mermaid svg')`, 15000)
    const mermaidBefore = await page.js(`(() => {
      const s1 = document.querySelector('[data-pane-shell="1"]')
      window.__opcRightShell = s1
      return { empty: !!s1?.querySelector('[data-empty-pane]') }
    })()`)
    const mermaidMenuTrigger = `(() => {
      const el = document.querySelector('[data-pane-shell="0"] [data-evt-id="opc-resp"] .niq-mermaid')
      return el?.closest('[data-block]')?.querySelector('[data-fullscreen-menu]')
    })()`
    check(await openMenu(mermaidMenuTrigger), 'opened the mermaid fullscreen menu in split view')
    const mermaidMenu = await menuLabels()
    log('mermaid menu:', JSON.stringify(mermaidMenu))
    check(mermaidMenu.includes(PANE_OPTION) && mermaidMenu.includes(OPTION), 'mermaid fullscreen menu offers pane and other-pane modes', mermaidMenu)
    check(await clickMenuItem(OPTION), 'picked other-pane fullscreen for the mermaid diagram')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"] [data-mermaid-fullscreen-controls]')`, 6000)
    await page.wait(500)
    const mermaidOverlay = await dialogState('[data-mermaid-fullscreen-controls]')
    const mermaidBody = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      return {
        hasSvg: !!d?.querySelector('.niq-mermaid svg'),
        sameOtherShell: document.querySelector('[data-pane-shell="1"]') === window.__opcRightShell,
        sourceMermaid: !!document.querySelector('[data-pane-shell="0"] [data-evt-id="opc-resp"] .niq-mermaid svg'),
        sourceTalk: !!document.querySelector('[data-pane-shell="0"] .talk-scroll'),
      }
    })()`)
    log('mermaid overlay:', JSON.stringify({ mermaidOverlay, mermaidBody }))
    check(mermaidOverlay && mermaidOverlay.mode === 'other' && mermaidOverlay.hostPane === '1' && mermaidOverlay.contained, 'mermaid other-pane view fills the other split pane', mermaidOverlay)
    check(mermaidBody.hasSvg && mermaidBody.sameOtherShell && mermaidBody.sourceMermaid && mermaidBody.sourceTalk, 'mermaid overlay keeps both panes mounted behind it', mermaidBody)
    check(await clickDialogClose('[data-mermaid-fullscreen-controls]'), 'closed the mermaid other-pane fullscreen')
    check(!(await page.js(`!!document.querySelector('[role="dialog"][data-fullscreen-mode]')`)), 'mermaid overlay closes without leaving a fullscreen layer')

    // 3. Mermaid from single view also opens the split and claims the pending
    //    request after the remount (content key survives the remount).
    await closeSplit()
    await page.waitFor(`!!document.querySelector('[data-pane-shell="0"] [data-evt-id="opc-resp"] .niq-mermaid svg')`, 15000)
    check(await openMenu(mermaidMenuTrigger), 'opened the mermaid fullscreen menu in single view')
    check(await clickMenuItem(OPTION), 'picked other-pane fullscreen for mermaid in single view')
    await page.waitFor(`document.querySelectorAll('[data-pane-shell]').length === 2 && !!document.querySelector('[role="dialog"][data-fullscreen-mode="other"] [data-mermaid-fullscreen-controls]')`, 8000)
    await page.wait(400)
    const mermaidFromSingle = await dialogState('[data-mermaid-fullscreen-controls]')
    check(mermaidFromSingle && mermaidFromSingle.hostPane === '1' && mermaidFromSingle.mode === 'other' && mermaidFromSingle.contained, 'single-view mermaid other-pane action opens the split and hosts the diagram in the new pane', mermaidFromSingle)
    check(await clickDialogClose('[data-mermaid-fullscreen-controls]'), 'closed the mermaid fullscreen opened from single view')

    // 4. File preview Markdown reader: path link in the reply opens a preview
    //    in pane 1; its fullscreen menu can host the reader in pane 0.
    const clickPreviewLink = await page.js(`(() => {
      const link = [...document.querySelectorAll('[data-pane-shell="0"] [data-evt-id="opc-resp"] a[href]')].find(a => (a.getAttribute('href') || '').includes('other-pane-preview.md'))
      if (!link) return false
      link.click()
      return true
    })()`)
    check(clickPreviewLink, 'clicked the file path link to open the Markdown preview')
    await page.waitFor(`!!document.querySelector('[data-pane-shell="1"] [data-file-preview]') && !![...document.querySelectorAll('[data-pane-shell="1"] [data-file-preview]')].find(e => (e.innerText || '').includes(${JSON.stringify(previewMarker)}))`, 15000)
    await page.wait(400)
    const previewMenuTrigger = `document.querySelector('[data-pane-shell="1"] [data-file-preview] [data-file-preview-fullscreen-menu]')`
    check(await openMenu(previewMenuTrigger), 'opened the file preview fullscreen menu')
    const previewMenu = await menuLabels()
    log('file preview menu:', JSON.stringify(previewMenu))
    check(previewMenu.includes(PANE_OPTION) && previewMenu.includes(OPTION), 'file preview fullscreen menu offers pane and other-pane modes', previewMenu)
    const talkBefore = await page.js(`(() => {
      const s0 = document.querySelector('[data-pane-shell="0"]')
      window.__opcTalkShell = s0
      return { hasTalk: !!s0?.querySelector('.talk-scroll'), scroll: s0?.querySelector('.talk-scroll')?.scrollTop ?? null }
    })()`)
    check(await clickMenuItem(OPTION), 'picked other-pane fullscreen for the file preview')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode="other"] [data-file-preview-fullscreen-content]')`, 6000)
    await page.wait(500)
    const previewOverlay = await dialogState('[data-file-preview-fullscreen-content]')
    const previewBody = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode="other"]')
      const s0 = document.querySelector('[data-pane-shell="0"]')
      const s1 = document.querySelector('[data-pane-shell="1"]')
      return {
        marker: (d?.innerText || '').includes(${JSON.stringify(previewMarker)}),
        hostIsTalkPane: d?.closest('[data-pane-shell]') === s0,
        talkKept: s0 === window.__opcTalkShell && !!s0?.querySelector('.talk-scroll'),
        talkSameScroll: (s0?.querySelector('.talk-scroll')?.scrollTop ?? null) === ${talkBefore.scroll},
        previewStillMounted: !!s1?.querySelector('[data-file-preview]'),
        sourceFileText: (s1?.querySelector('[data-file-preview]')?.innerText || '').includes(${JSON.stringify(previewMarker)}),
      }
    })()`)
    log('file preview overlay:', JSON.stringify({ previewOverlay, previewBody }))
    check(previewOverlay && previewOverlay.mode === 'other' && previewOverlay.hostPane === '0' && previewOverlay.contained, 'file preview other-pane reader fills the other pane (the talk pane)', previewOverlay)
    check(previewBody.marker && previewBody.hostIsTalkPane && previewBody.talkKept && previewBody.talkSameScroll && previewBody.previewStillMounted && previewBody.sourceFileText, 'file preview overlay keeps the talk pane and preview pane content intact behind it', previewBody)
    await pressEscape(page)
    await page.waitFor(`!document.querySelector('[role="dialog"][data-fullscreen-mode]')`, 3000)
    check(true, 'Escape closes the file preview other-pane reader')
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
    try { fs.rmSync(tmpDir, { recursive: true, force: true }) } catch { /* ignore cleanup */ }
  }
}
