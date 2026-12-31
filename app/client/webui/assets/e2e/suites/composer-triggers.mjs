// Composer trigger menus: @ mention and / command open only when typed into
// the composer (the command menu also opens from its toolbar button); colon
// stays plain text. Escape leaves the trigger character as plain text; typing
// or deleting around it (including a restored draft after refresh) must never
// reopen the popup until a fresh trigger character is inserted.
import {
  BASE, openBrowserPage, openTalk, clickAt, pressEscape, pressKey, waitTalkReady,
} from '../lib/harness.mjs'

export const meta = { name: 'composer-triggers', description: 'composer @ and / menus trigger only on typed input; command menu also opens from its button; colon stays plain; Escape, editing, deletion and reload never resurrect popups' }

const draftText = (page) => page.js(`document.querySelector('.cm-content')?.textContent ?? ''`)
const menuOpen = (page) => page.js(`!!document.querySelector('.picker-dropdown')`)

async function focusComposer(page) {
  const box = await page.js(`(() => {
    const el = document.querySelector('.cm-content')
    if (!el) return null
    const r = el.getBoundingClientRect()
    return { x: r.left + 24, y: r.top + 16 }
  })()`)
  if (!box) throw new Error('composer editor not found')
  await clickAt(page, box.x, box.y)
  await page.wait(100)
  // Clicking inside an existing draft can land mid-text; edits/deletions in
  // these checks act at the end of the restored/user-typed draft.
  await pressKey(page, 'End', 'End', 35)
  await page.wait(50)
}

async function typeChars(page, text, delay = 20) {
  for (const ch of text) {
    await page.send('Input.insertText', { text: ch })
    await page.wait(20)
    if (delay > 20) await page.wait(delay - 20)
  }
}

async function backspaceMany(page, n) {
  for (let i = 0; i < n; i++) {
    await pressKey(page, 'Backspace', 'Backspace', 8)
    await page.wait(45)
  }
}

async function checkTrigger({ check, log }, page, { char, label, tail }) {
  log(`--- ${label} (${char}) ---`)
  await focusComposer(page)
  await page.send('Input.insertText', { text: char })
  await page.waitFor(`!!document.querySelector('.picker-dropdown')`, 3000)
  check(await menuOpen(page), `${label}: typing "${char}" opens its popup`)
  check((await draftText(page)) === char, `${label}: composer keeps the typed trigger`, await draftText(page))

  await pressEscape(page)
  await page.wait(250)
  check(!(await menuOpen(page)), `${label}: Escape closes the popup`)
  check(await page.js(`document.activeElement?.classList?.contains('cm-content')`), `${label}: Escape returns focus to the composer`)
  check((await draftText(page)) === char, `${label}: Escape leaves the trigger character in the draft`, await draftText(page))

  // Typing after Escape must stay in the composer, not reopen/search the popup.
  let reopenedWhileTyping = false
  for (const ch of tail) {
    await page.send('Input.insertText', { text: ch })
    await page.wait(25)
    if (await menuOpen(page)) { reopenedWhileTyping = true; break }
  }
  await page.wait(120)
  check(!reopenedWhileTyping, `${label}: typing after Escape never reopens the popup`)
  check((await draftText(page)) === char + tail, `${label}: typed text lands in the composer`, await draftText(page))

  // Deleting the tail one character at a time, including spaces and back to
  // the bare trigger, must never re-trigger the popup.
  let reopenedOnDelete = false
  let draftAtReopen = ''
  for (let i = 0; i < tail.length; i++) {
    await pressKey(page, 'Backspace', 'Backspace', 8)
    await page.wait(45)
    if (await menuOpen(page)) {
      reopenedOnDelete = true
      draftAtReopen = await draftText(page)
      break
    }
  }
  await page.wait(80)
  log(`${label} after deleting tail:`, JSON.stringify({ draft: await draftText(page), open: await menuOpen(page) }))
  check(!reopenedOnDelete, `${label}: deleting text after a dismissed trigger never reopens the popup`, { draftAtReopen })
  check((await draftText(page)) === char, `${label}: deleting back to the bare trigger leaves it in the draft`, await draftText(page))
  check(!(await menuOpen(page)), `${label}: a bare dismissed trigger does not show the popup`)

  // Removing that trigger ends its plain-text life; a fresh one opens again.
  await pressKey(page, 'Backspace', 'Backspace', 8)
  await page.wait(120)
  check((await draftText(page)) === '', `${label}: Backspace removes the dismissed trigger`, await draftText(page))
  check(!(await menuOpen(page)), `${label}: removing the trigger does not open the popup`)
  await page.send('Input.insertText', { text: char })
  await page.wait(250)
  check(await menuOpen(page), `${label}: a fresh trigger opens the popup again`)
  await pressEscape(page)
  await page.wait(200)
  await backspaceMany(page, 1)
  await page.wait(100)
}

async function reloadWithDraft(page) {
  await page.wait(300) // let the draft persistence effect write storage
  await page.send('Page.reload', { ignoreCache: true })
  await page.wait(400)
  await waitTalkReady(page)
  await page.waitFor(`!!document.querySelector('.cm-content')`, 12000)
  await page.wait(250)
}

async function checkRestoredDraft({ check, log }, page, { char, label, tail }) {
  log(`--- ${label}: restored draft after reload ---`)
  await focusComposer(page)
  await page.send('Input.insertText', { text: char })
  await page.waitFor(`!!document.querySelector('.picker-dropdown')`, 3000)
  await pressEscape(page)
  await page.wait(200)
  await typeChars(page, tail)
  await page.wait(150)
  check((await draftText(page)) === char + tail, `${label}: draft has trigger plus tail before reload`, await draftText(page))
  await reloadWithDraft(page)
  check((await draftText(page)) === char + tail, `${label}: refresh restores the saved draft`, await draftText(page))
  check(!(await menuOpen(page)), `${label}: restoring the draft does not open any popup`)
  await focusComposer(page)
  let reopened = false
  for (let i = 0; i < tail.length; i++) {
    await pressKey(page, 'Backspace', 'Backspace', 8)
    await page.wait(45)
    if (await menuOpen(page)) { reopened = true; break }
  }
  await page.wait(80)
  log(`${label} after reload+delete:`, JSON.stringify({ draft: await draftText(page), open: await menuOpen(page) }))
  check(!reopened, `${label}: editing/deleting a restored trigger never opens the popup`)
  check((await draftText(page)) === char, `${label}: restored draft deletes back to the bare trigger`, await draftText(page))
  check(!(await menuOpen(page)), `${label}: restored bare trigger does not show the popup`)
  await backspaceMany(page, 1)
  await page.wait(120)
  check((await draftText(page)) === '', `${label}: restored trigger can be deleted`, await draftText(page))
}

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await page.waitFor(`!!document.querySelector('.cm-content') && !!document.querySelector('[data-picker-trigger="command"]')`, 12000)
    await page.wait(250)

    // Typed ":" is ordinary text; "/" opens the command menu like "@" opens
    // the mention picker.
    await focusComposer(page)
    await page.send('Input.insertText', { text: ':' })
    await page.wait(180)
    check(!(await menuOpen(page)), 'typing ":" does not open the command menu')
    check((await draftText(page)) === ':', 'typing ":" stays in the text draft', await draftText(page))
    await pressKey(page, 'Backspace', 'Backspace', 8)
    await page.wait(100)

    // Command menu: click the button -> popup opens above it; Escape closes.
    const cmdButtonText = await page.js(`document.querySelector('[data-picker-trigger="command"]')?.textContent?.trim()`)
    check(cmdButtonText === '/发送指令', 'command button label starts with a slash', cmdButtonText)
    const cmd = await page.js(`(() => { const b = document.querySelector('[data-picker-trigger="command"]'); const r = b.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    await clickAt(page, cmd.x, cmd.y)
    await page.waitFor(`!!document.querySelector('.picker-dropdown')`, 3000)
    const cmdMenu = await page.js(`(() => ({
      header: document.querySelector('.picker-header')?.textContent || '',
      rows: [...document.querySelectorAll('[data-picker-idx]')].map(r => (r.textContent || '').slice(0, 24)),
    }))()`)
    log('command button menu:', JSON.stringify(cmdMenu))
    check(await menuOpen(page), 'clicking /发送指令 opens the command menu')
    check(cmdMenu.header === '发送指令', 'command menu header is 发送指令', cmdMenu)
    check(cmdMenu.rows.length === 3, 'command menu lists continue / stop / compact', cmdMenu)
    await pressEscape(page)
    await page.wait(250)
    check(!(await menuOpen(page)), 'Escape closes the button-opened command menu')

    // Typing "/" opens the same command menu with the search focused and
    // leaves the slash token in the draft until a command or reference is
    // picked; typing filters the rows.
    await focusComposer(page)
    await page.send('Input.insertText', { text: '/' })
    await page.waitFor(`!!document.querySelector('.picker-dropdown')`, 3000)
    await page.wait(200)
    const slashSearch = await page.js(`({
      focused: !!document.activeElement?.closest?.('.picker-dropdown'),
      draft: document.querySelector('.cm-content')?.textContent ?? '',
    })`)
    check(slashSearch.focused && slashSearch.draft === '/', 'typing "/" opens the command menu with its search focused and leaves "/" in the draft', slashSearch)
    await page.send('Input.insertText', { text: 'stop' })
    await page.wait(200)
    const slashRows = await page.js(`[...document.querySelectorAll('[data-picker-idx]')].map(r => (r.textContent || ''))`)
    check(slashRows.length === 1 && slashRows[0].includes('停止'), 'typing in the slash menu filters the command list', slashRows)
    await pressEscape(page)
    await page.wait(200)
    await backspaceMany(page, 1)
    await page.wait(100)

    await checkTrigger({ check, log }, page, { char: '/', label: 'command', tail: 'hello world' })
    await checkTrigger({ check, log }, page, { char: '@', label: 'mention', tail: 'hello world' })

    // Reload: a fresh page has no in-memory dismissal state, so only
    // stateless "inserted trigger" detection keeps the popups quiet.
    await page.navigate(BASE + '/?talk=cluster')
    await waitTalkReady(page)
    await page.waitFor(`!!document.querySelector('.cm-content')`, 12000)
    await checkRestoredDraft({ check, log }, page, { char: '/', label: 'command', tail: 'keep me' })
    await checkRestoredDraft({ check, log }, page, { char: '@', label: 'mention', tail: 'keep me' })
  } finally {
    await page.close()
  }
}
