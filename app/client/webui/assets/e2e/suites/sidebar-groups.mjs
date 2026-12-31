// Sidebar workspace groups: the branch obeys the single/double row layout
// (single-line = icon only, double-line = full branch on its own second line)
// and the Cmd/Ctrl detail hint overlays the header without changing its height.
import {
  openBrowserPage, openTalk, mouseMove, clickAt, storageKey,
} from '../lib/harness.mjs'

export const meta = {
  name: 'sidebar-groups',
  description: 'workspace group header: single-line branch icon, double-line full branch, stable height under Cmd hover',
}

const BRANCH = 'feat/sidebar-workspace-branch-full-name'
const MOUNT = '/Users/pin/project/niq/app/client/webui/assets'

// Answer the workspace's branch bash query locally so the header content is
// deterministic and can include a long branch name that would previously have
// truncated the workspace title.
async function installBranchMock(page) {
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
    window.__copied = []
    try {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText: async (text) => { window.__copied.push(String(text)) } },
      })
    } catch { /* keep the browser clipboard */ }
    const orig = window.fetch.bind(window)
    const tag = 'e2e-branch-'
    window.fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : (input && input.url) || ''
      const method = (init && init.method) || (input && input.method) || 'GET'
      if (String(method).toUpperCase() === 'POST' && /\\/api\\/workers\\/[^/]+\\/event(?:\\?|$)/.test(url) && init && typeof init.body === 'string') {
        try {
          const body = JSON.parse(init.body)
          if (body && body.type === 'bash' && String(body.payload && body.payload.command || '').includes('git symbolic-ref')) {
            const id = decodeURIComponent(url.match(/\\/api\\/workers\\/([^/]+)\\/event/)[1])
            return new Response(JSON.stringify({ request_id: tag + id }), {
              status: 200, headers: { 'Content-Type': 'application/json' },
            })
          }
        } catch { /* not a branch query */ }
      }
      if (String(method).toUpperCase() === 'GET') {
        if (/\\/api\\/workers(?:\\?|$)/.test(url)) {
          const res = await orig(input, init)
          try {
            const list = await res.clone().json()
            if (Array.isArray(list)) {
              for (const w of list) {
                if (w && w.type === 'workspace') {
                  w.params = { ...(w.params || {}), mounts: [${JSON.stringify(MOUNT)}] }
                }
              }
              return new Response(JSON.stringify(list), { status: 200, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep the real response */ }
          return res
        }
        const m = url.match(/\\/api\\/events\\/by-request\\/(e2e-branch-[^/?]+)/)
        if (m) {
          const id = decodeURIComponent(m[1].slice(tag.length))
          const multi = localStorage.getItem('niq-e2e-branch-mode') === 'multi'
          const repos = multi
            ? '/app/repo/frontend\\tfeature/auth-refresh\\n/app/repo/backend\\tmain\\n'
            : '.\\t${BRANCH}\\n'
          return new Response(JSON.stringify([{
            id: 'e2e-branch-reply',
            type: 'request.completed',
            worker_id: id,
            timestamp: Date.now(),
            payload: { result: 'Exit code: 0\\nSTDOUT:\\n' + repos + 'STDERR:\\n' },
          }]), { status: 200, headers: { 'Content-Type': 'application/json' } })
        }
      }
      return orig(input, init)
    }
  })()` })
}

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installBranchMock(page)
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    const filterKey = storageKey('niq-sidebar-worker-filter')
    const setLayout = async (rowLayout) => {
      await page.js(`(() => {
        const k = ${JSON.stringify(filterKey)}
        let f = {}
        try { f = JSON.parse(localStorage.getItem(k) || '{}') } catch { f = {} }
        f.groupBy = 'workspace'
        f.showWorkspaceBranch = true
        f.rowLayout = ${JSON.stringify(rowLayout)}
        localStorage.setItem(k, JSON.stringify(f))
      })()`)
      await page.js('window.__e2eReloadMark = true; setTimeout(() => location.reload(), 0); true')
      await page.waitFor(`window.__e2eReloadMark !== true && document.readyState === 'complete' && !!document.querySelector('[data-group-id] .workspace-branch-copy')`, 10000)
      await page.wait(250)
    }
    const headerInfo = () => page.js(`(() => {
      const row = document.querySelector('[data-group-id] .workspace-branch-copy')?.closest('[data-group-id]')
      if (!row) return null
      const title = row.querySelector('.workspace-group-title')
      const branch = row.querySelector('.workspace-branch-copy')
      const label = row.querySelector('.workspace-branch-copy-label')
      const mount = row.querySelector('[data-workspace-mount-dir]')
      const rr = row.getBoundingClientRect(), tr = title.getBoundingClientRect(), br = branch.getBoundingClientRect()
      const lr = label ? label.getBoundingClientRect() : null
      const mr = mount ? mount.getBoundingClientRect() : null
      const mtext = mount ? mount.firstElementChild : null
      const mtr = mtext ? mtext.getBoundingClientRect() : null
      return {
        rowH: rr.height, rowW: rr.width, rowTop: rr.top, rowRight: rr.right,
        title: title.textContent, titleRect: { l: tr.left, r: tr.right, t: tr.top, b: tr.bottom, w: tr.width },
        titleOverflow: title.scrollWidth > title.clientWidth + 1,
        branchMode: branch.getAttribute('data-workspace-branch'),
        branchText: branch.textContent.trim(),
        branchRect: { l: br.left, r: br.right, w: br.width, h: br.height, t: br.top, b: br.bottom },
        label: label ? label.textContent : null,
        labelRect: lr ? { l: lr.left, r: lr.right, t: lr.top, b: lr.bottom, w: lr.width, h: lr.height } : null,
        labelStyle: label ? {
          whiteSpace: getComputedStyle(label).whiteSpace,
          overflow: getComputedStyle(label).overflow,
          overflowWrap: getComputedStyle(label).overflowWrap,
          textOverflow: getComputedStyle(label).textOverflow,
        } : null,
        labelClipped: label ? label.getAttribute('data-workspace-branch-clipped') : null,
        labelMask: label ? getComputedStyle(label).maskImage : '',
        labelBoxW: label ? label.clientWidth : 0,
        labelScrollW: label ? label.scrollWidth : 0,
        labelOverflow: label ? (label.scrollWidth > label.clientWidth + 1 || label.scrollHeight > label.clientHeight + 1) : false,
        hasSvg: !!branch.querySelector('svg'),
        hasSecondLine: !!row.querySelector('[data-workspace-branch-line]'),
        rowOverflow: row.scrollWidth > row.clientWidth + 1,
        mount: mount ? {
          text: mount.textContent,
          title: mount.getAttribute('title'),
          clipped: mount.getAttribute('data-workspace-mount-clipped'),
          mask: getComputedStyle(mount).maskImage,
          whiteSpace: getComputedStyle(mount).whiteSpace,
          rect: { l: mr.left, r: mr.right, t: mr.top, b: mr.bottom, w: mr.width, h: mr.height },
          boxW: mount.clientWidth,
          textW: mtr.width,
          textRight: mtr.right,
        } : null,
      }
    })()`)
    const isMac = await page.js(`/Mac|iPhone|iPad/.test(navigator.platform)`)
    const mod = isMac
      ? { key: 'Meta', code: 'MetaLeft', vk: 91, native: 55, modifiers: 4 }
      : { key: 'Control', code: 'ControlLeft', vk: 17, native: 59, modifiers: 2 }
    const cmdHover = async () => {
      const pt = await page.js(`(() => {
        const row = document.querySelector('[data-group-id] .workspace-branch-copy')?.closest('[data-group-id]')
        const r = row.getBoundingClientRect()
        return { x: r.left + 96, y: r.top + r.height / 2 }
      })()`)
      await mouseMove(page, pt.x, pt.y)
      await page.wait(180)
      const before = await page.js(`(() => {
        const row = document.querySelector('[data-group-id] .workspace-branch-copy').closest('[data-group-id]')
        const r = row.getBoundingClientRect()
        return { h: r.height, w: r.width, top: r.top }
      })()`)
      await page.send('Input.dispatchKeyEvent', {
        type: 'rawKeyDown', key: mod.key, code: mod.code,
        windowsVirtualKeyCode: mod.vk, nativeVirtualKeyCode: mod.native, modifiers: mod.modifiers,
      })
      await page.wait(220)
      const during = await page.js(`(() => {
        const row = document.querySelector('[data-group-id] .workspace-branch-copy').closest('[data-group-id]')
        const r = row.getBoundingClientRect()
        const hint = [...row.querySelectorAll('.text-action')].map((e) => ({ text: (e.textContent || '').trim(), abs: getComputedStyle(e.parentElement.parentElement).position }))
        return { h: r.height, w: r.width, top: r.top, hint }
      })()`)
      await page.send('Input.dispatchKeyEvent', {
        type: 'keyUp', key: mod.key, code: mod.code,
        windowsVirtualKeyCode: mod.vk, nativeVirtualKeyCode: mod.native,
      })
      await page.wait(120)
      const after = await page.js(`(() => {
        const row = document.querySelector('[data-group-id] .workspace-branch-copy').closest('[data-group-id]')
        const r = row.getBoundingClientRect()
        return { h: r.height, w: r.width, top: r.top, hintCount: row.querySelectorAll('.text-action').length }
      })()`)
      return { before, during, after }
    }

    // ── Single-line layout: the branch is an icon only and never a label pill
    // that eats the workspace title's width. ──
    await setLayout('single')
    const single = await headerInfo()
    log('single-line header:', JSON.stringify(single))
    check(!!single, 'workspace group header with branch rendered')
    if (!single) return
    check(single.branchMode === 'icon' && single.hasSvg, 'single-line group header shows a git icon for the branch')
    check(single.label === null && single.branchText === '', 'single-line group header omits the branch name', { label: single.label, text: single.branchText })
    check(single.branchRect.w <= 20 && !single.hasSecondLine, 'single-line branch icon is compact and has no second line', single.branchRect)
    check(single.mount === null, 'single-line group header does not show the primary mount directory')
    check(!single.titleOverflow, 'single-line workspace title is not truncated by the branch', { title: single.title, titleRect: single.titleRect, overflow: single.titleOverflow })

    const separators = await page.js(`(() => {
      const list = document.querySelector('[data-worker-list]')
      const wrappers = [...list.querySelectorAll(':scope > [data-group-wrapper]')]
      const seps = [...list.querySelectorAll(':scope > [data-group-separator]')]
      return {
        groups: wrappers.length,
        listRect: (() => { const r = list.getBoundingClientRect(); return { left: r.left, right: r.right, width: r.width } })(),
        seps: seps.map((el) => {
          const cs = getComputedStyle(el)
          const r = el.getBoundingClientRect()
          return {
            h: r.height, w: r.width, top: r.top, bottom: r.bottom,
            left: r.left, right: r.right, ml: cs.marginLeft, mr: cs.marginRight,
            bg: cs.backgroundImage, inlineBg: el.style.background, pointerEvents: cs.pointerEvents,
          }
        }),
        firstBottom: wrappers[0]?.getBoundingClientRect().bottom,
        secondTop: wrappers[1]?.getBoundingClientRect().top,
        wrapperBounds: wrappers.map((el) => {
          const r = el.getBoundingClientRect()
          return { top: r.top, bottom: r.bottom }
        }),
      }
    })()`)
    log('group separators:', JSON.stringify(separators))
    check(separators.seps.length === Math.max(0, separators.groups - 1),
      'a separator is rendered between adjacent groups only', { groups: separators.groups, seps: separators.seps.length })
    check(separators.seps.every((sep) => sep.h === 1 && sep.bg.includes('linear-gradient') && sep.pointerEvents === 'none'),
      'group separators are a faint line that does not intercept pointer events', separators.seps)
    check(separators.seps.every((sep) => sep.left === separators.listRect.left && sep.right === separators.listRect.right && Number.parseFloat(sep.ml) === 0),
      'group separator spans the full list width', { listRect: separators.listRect, seps: separators.seps })
    check(separators.seps.every((sep) => sep.inlineBg.includes('transparent 0') && sep.inlineBg.includes('40px') && sep.inlineBg.includes('calc(100% - 40px)') && sep.inlineBg.includes('transparent 100%')),
      'separator fades across a wider inset on each side, with the solid stretch pulled toward the middle', separators.seps)
    check(separators.seps.length > 0 && separators.seps[0].top >= separators.firstBottom && separators.seps[0].bottom <= separators.secondTop,
      'the separator sits between the neighbouring group blocks', separators)
    check(separators.seps.every((sep, i) =>
      separators.wrapperBounds[i] && separators.wrapperBounds[i + 1] &&
      Math.abs(sep.top - separators.wrapperBounds[i].bottom) <= 0.5 &&
      Math.abs(sep.bottom - separators.wrapperBounds[i + 1].top) <= 0.5),
      'separator line sits flush against both neighbouring group edges (no pixel gap)', { seps: separators.seps, wrappers: separators.wrapperBounds })

    const singleCmd = await cmdHover()
    log('single-line Cmd hover:', JSON.stringify(singleCmd))
    check(singleCmd.during.hint.length > 0, 'Cmd/Ctrl hover reveals the workspace detail actions')
    check(singleCmd.during.h === singleCmd.before.h && singleCmd.after.h === singleCmd.before.h,
      'Cmd/Ctrl hover does not change the single-line group header height',
      { before: singleCmd.before, during: singleCmd.during, after: singleCmd.after })
    check(singleCmd.during.w === singleCmd.before.w && singleCmd.during.top === singleCmd.before.top && singleCmd.after.hintCount === 0,
      'Cmd/Ctrl hint overlays without shifting the header and clears on release',
      { before: singleCmd.before, during: singleCmd.during, after: singleCmd.after })

    // ── Double-line layout: the branch moves to its own second line; both the
    // branch and the primary mount stay on one line, fading out at the clipped
    // edge instead of wrapping or cutting hard. ──
    await setLayout('double')
    const double = await headerInfo()
    log('double-line header:', JSON.stringify(double))
    check(!!double, 'double-line workspace group header rendered')
    if (!double) return
    check(double.branchMode === 'line' && double.hasSvg && double.hasSecondLine, 'double-line group header places the branch on a second line with its icon', double)
    check(double.label === BRANCH && double.branchText === BRANCH, 'double-line branch label carries the full branch name', { label: double.label, text: double.branchText })
    const branchClipped = double.labelScrollW > double.labelBoxW + 1
    check(double.labelStyle && double.labelStyle.whiteSpace === 'nowrap' && double.labelStyle.overflow === 'hidden' && double.labelStyle.textOverflow !== 'ellipsis' &&
      double.labelRect && double.labelRect.h <= 18 && !double.rowOverflow,
      'double-line branch stays on one line instead of wrapping', { style: double.labelStyle, labelRect: double.labelRect, rowOverflow: double.rowOverflow })
    check(branchClipped ? (double.labelClipped === 'true' && double.labelMask.includes('linear-gradient')) : double.labelClipped === null,
      'a too-long branch fades its hidden tail instead of cutting it hard', { boxW: double.labelBoxW, textW: double.labelScrollW, clipped: double.labelClipped, mask: double.labelMask })
    check(double.labelRect && double.labelRect.t >= double.titleRect.b - 1 && Math.abs(double.branchRect.l - double.titleRect.l) <= 1,
      'double-line branch sits below and aligns with the workspace title', { titleRect: double.titleRect, branchRect: double.branchRect })
    check(!double.titleOverflow, 'double-line workspace title is not truncated by the branch', { title: double.title, titleRect: double.titleRect })
    check(!!double.mount && double.mount.text === MOUNT && double.mount.title === null,
      'double-line second line shows the primary mount directory without a native title tooltip', double.mount)
    if (double.mount) {
      check(Math.abs(double.mount.rect.t - double.labelRect.t) <= 1 && double.mount.rect.l >= double.labelRect.r + 7,
        'primary mount sits to the right of the branch on the same second line', { mount: double.mount.rect, branch: double.labelRect })
      check(Math.abs(double.mount.rect.r - (double.rowRight - 20)) <= 1,
        'primary mount is flush with the header content right edge', { mountRight: double.mount.rect.r, contentRight: double.rowRight - 20 })
      check(double.mount.whiteSpace === 'nowrap' && double.mount.textW > double.mount.boxW && Math.abs(double.mount.textRight - double.mount.rect.r) <= 1,
        'a too-long primary mount stays on one line, keeps its tail visible and hides the beginning', { whiteSpace: double.mount.whiteSpace, boxW: double.mount.boxW, textW: double.mount.textW, mountRight: double.mount.rect.r, textRight: double.mount.textRight })
      check(double.mount.clipped === 'true' && double.mount.mask.includes('linear-gradient'),
        'a clipped primary mount fades its hidden beginning instead of cutting it hard', double.mount)

      // Hovering the clipped primary mount reveals the full path in a small
      // floating layer; clicking copies it without folding the group.
      const mountPt = await page.js(`(() => {
        const m = document.querySelector('[data-group-id] [data-workspace-mount-dir]')
        const r = m.getBoundingClientRect()
        return { x: r.left + r.width / 2, y: r.top + r.height / 2, rows: m.closest('[data-group-id]').parentElement.querySelectorAll('[data-worker-row], [data-worker-id]').length }
      })()`)
      await mouseMove(page, mountPt.x, mountPt.y)
      await page.wait(260)
      const mountTip = await page.js(`(() => {
        const tip = document.querySelector('[data-workspace-mount-tip]')
        if (!tip) return null
        const cs = getComputedStyle(tip)
        const r = tip.getBoundingClientRect()
        return {
          text: tip.textContent, position: cs.position, opacity: cs.opacity, pointerEvents: cs.pointerEvents,
          rect: { l: r.left, r: r.right, t: r.top, b: r.bottom, w: r.width, h: r.height },
          mountRect: (() => {
            const m = document.querySelector('[data-group-id] [data-workspace-mount-dir]')
            const mr = m.getBoundingClientRect()
            return { l: mr.left, r: mr.right, t: mr.top, b: mr.bottom }
          })(),
        }
      })()`)
      log('mount hover tip:', JSON.stringify(mountTip))
      check(!!mountTip && mountTip.text === MOUNT, 'hovering the primary mount shows its full directory in a floating layer', mountTip)
      check(!!mountTip && mountTip.position === 'fixed' && mountTip.pointerEvents === 'none' && mountTip.opacity === '1',
        'primary mount floating layer is a non-interactive overlay', mountTip)
      check(!!mountTip && (Math.abs(mountTip.rect.t - (mountTip.mountRect.b + 6)) <= 1 || Math.abs(mountTip.rect.b - (mountTip.mountRect.t - 6)) <= 1),
        'primary mount floating layer is anchored directly below or above the path', mountTip)

      await clickAt(page, mountPt.x, mountPt.y)
      await page.wait(140)
      const copyState = await page.js(`(() => {
        const m = document.querySelector('[data-group-id] [data-workspace-mount-dir]')
        const tip = document.querySelector('[data-workspace-mount-tip]')
        const row = m.closest('[data-group-id]')
        const r = row.getBoundingClientRect()
        return {
          copied: window.__copied.slice(),
          mountText: m.textContent,
          copiedFlag: m.getAttribute('data-workspace-mount-copied'),
          tipText: tip ? tip.textContent : null,
          rowH: r.height,
          rowCount: row.parentElement.querySelectorAll('[data-worker-row], [data-worker-id]').length,
        }
      })()`)
      log('mount copy state:', JSON.stringify(copyState))
      check(copyState.copied.includes(MOUNT), 'clicking the primary mount copies its full directory', copyState.copied)
      check(copyState.copiedFlag === 'true' && copyState.mountText === MOUNT && copyState.tipText === '已复制',
        'copied primary mount keeps its layout and shows the copied feedback in the floating layer', copyState)
      check(copyState.rowH === double.rowH && copyState.rowCount === mountPt.rows,
        'clicking the mount keeps the group header height and does not fold the group', { before: mountPt.rows, after: copyState })
      await page.wait(1250)
      const reverted = await page.js(`(() => {
        const m = document.querySelector('[data-group-id] [data-workspace-mount-dir]')
        const tip = document.querySelector('[data-workspace-mount-tip]')
        return { mountText: m.textContent, tipText: tip ? tip.textContent : null }
      })()`)
      const revertedFlag = await page.js(`document.querySelector('[data-group-id] [data-workspace-mount-dir]')?.getAttribute('data-workspace-mount-copied')`)
      check(reverted.mountText === MOUNT && reverted.tipText === MOUNT && revertedFlag === null,
        'primary mount feedback reverts to the full directory', { ...reverted, copiedFlag: revertedFlag })
      await mouseMove(page, 700, 300)
      await page.wait(120)
      const tipGone = await page.js(`!!document.querySelector('[data-workspace-mount-tip]')`)
      check(!tipGone, 'primary mount floating layer closes when the pointer leaves')
    }

    const doubleCmd = await cmdHover()
    log('double-line Cmd hover:', JSON.stringify(doubleCmd))
    check(doubleCmd.during.hint.length > 0, 'Cmd/Ctrl hover reveals the workspace detail actions on the double-line header')
    check(doubleCmd.during.h === doubleCmd.before.h && doubleCmd.after.h === doubleCmd.before.h,
      'Cmd/Ctrl hover does not change the double-line group header height',
      { before: doubleCmd.before, during: doubleCmd.during, after: doubleCmd.after })
    check(doubleCmd.during.w === doubleCmd.before.w && doubleCmd.during.top === doubleCmd.before.top && doubleCmd.after.hintCount === 0,
      'Cmd/Ctrl hint overlays the double-line header without shifting it', { before: doubleCmd.before, during: doubleCmd.during, after: doubleCmd.after })

    // ── Multi-repo workspace (only git subdirectories, no primary branch):
    // double-line keeps the second line, but its git part is a compact
    // "multiple dirs" label beside the icon instead of a child branch.
    // Hovering still opens the popover listing every repo and branch. ──
    await page.js(`localStorage.setItem('niq-e2e-branch-mode', 'multi')`)
    await setLayout('double')
    const multi = await headerInfo()
    log('double-line multi-repo header:', JSON.stringify(multi))
    check(!!multi && multi.branchMode === 'line' && multi.hasSvg && multi.hasSecondLine,
      'multi-repo double-line header shows the second line with its git icon', multi)
    if (!multi) return
    check(multi.label === '多目录' && multi.branchText === '多目录',
      'multi-repo second line shows a compact multiple-dirs label instead of a branch', multi)
    check(!multi.branchText.includes('feature/auth-refresh') && !multi.branchText.includes('main'),
      'multi-repo second line does not flatten child branches', multi.branchText)
    check(multi.labelStyle && multi.labelStyle.whiteSpace === 'nowrap' && !multi.labelOverflow && !multi.rowOverflow,
      'multiple-dirs label stays on one short line', { style: multi.labelStyle, overflow: multi.labelOverflow, rowOverflow: multi.rowOverflow })
    check(multi.rowH > single.rowH, 'multi-repo header grows to the two-line layout', { multi: multi.rowH, single: single.rowH })
    check(!multi.titleOverflow, 'multi-repo workspace title is not truncated by the second line', { title: multi.title, titleRect: multi.titleRect })
    check(!!multi.mount && multi.mount.text === MOUNT, 'multi-repo second line still shows the primary mount on the right', multi.mount)
    if (multi.mount) {
      check(Math.abs(multi.mount.rect.t - multi.labelRect.t) <= 1 && multi.mount.rect.l >= multi.labelRect.r + 7 &&
        Math.abs(multi.mount.rect.r - (multi.rowRight - 20)) <= 1,
        'multi-repo primary mount sits at the right of its multiple-dirs label', { mount: multi.mount.rect, label: multi.labelRect, rowRight: multi.rowRight })
    }
    const branchPt = await page.js(`(() => {
      const b = document.querySelector('[data-group-id] .workspace-branch-copy')
      const r = b.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    await mouseMove(page, branchPt.x, branchPt.y)
    await page.wait(320)
    const tip = await page.js(`(() => {
      const tip = [...document.body.children].find((el) =>
        el instanceof HTMLSpanElement && el.hasAttribute('aria-hidden') &&
        getComputedStyle(el).position === 'fixed' && el.querySelectorAll('span').length >= 4)
      return tip ? {
        text: tip.textContent,
        rows: [...tip.children].map((c) => c.textContent),
      } : null
    })()`)
    log('multi-repo hover tip:', JSON.stringify(tip))
    check(!!tip && tip.rows.length === 2,
      'hovering the multiple-dirs label opens the repo list popover', tip)
    check(!!tip && tip.text.includes('frontend') && tip.text.includes('feature/auth-refresh') &&
      tip.text.includes('backend') && tip.text.includes('main'),
      'multi-repo popover lists each child repo and its branch', tip)

    await setLayout('single')
    const multiSingle = await headerInfo()
    check(!!multiSingle && multiSingle.branchMode === 'multi' && multiSingle.label === null &&
      multiSingle.branchText === '' && !multiSingle.hasSecondLine && multiSingle.mount === null,
      'multi-repo single-line header keeps only the placeholder icon', multiSingle)
  } finally {
    await page.close()
  }
}
