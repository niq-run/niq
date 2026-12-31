#!/usr/bin/env node
// WebUI end-to-end suite runner.
//
//   node e2e/run.mjs                 # every suite
//   node e2e/run.mjs talk pagination # suites whose name contains any word
//   node e2e/run.mjs --list
//   node e2e/run.mjs --base http://localhost:5173/p/<project> --worker <id>
//
// It starts a throwaway headless Chrome when the CDP port is not already open,
// and checks that the WebUI URL is reachable before running anything. The
// control plane / project / Vite dev server are the developer's (see README).
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawn } from 'node:child_process'
import { fileURLToPath, pathToFileURL } from 'node:url'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const SUITES_DIR = path.join(HERE, 'suites')

const argv = process.argv.slice(2)
const opts = { list: false, filters: [] }
for (let i = 0; i < argv.length; i++) {
  const a = argv[i]
  if (a === '--list' || a === '-l') opts.list = true
  else if (a === '--base') process.env.NIQ_E2E_BASE = argv[++i]
  else if (a === '--worker') process.env.NIQ_E2E_WORKER = argv[++i]
  else if (a === '--cdp') process.env.NIQ_CDP_PORT = argv[++i]
  else if (a.startsWith('--base=')) process.env.NIQ_E2E_BASE = a.slice(7)
  else if (a.startsWith('--worker=')) process.env.NIQ_E2E_WORKER = a.slice(9)
  else if (a.startsWith('--cdp=')) process.env.NIQ_CDP_PORT = a.slice(6)
  else if (a === '--help' || a === '-h') { console.log('usage: node e2e/run.mjs [--base URL] [--worker ID] [--cdp PORT] [--list] [name-filter ...]'); process.exit(0) }
  else opts.filters.push(a)
}

const BASE = (process.env.NIQ_E2E_BASE || 'http://localhost:5173/p/niq-dev').replace(/\/+$/, '')
const CDP_PORT = Number(process.env.NIQ_CDP_PORT || 9333)

const suiteFiles = fs.readdirSync(SUITES_DIR).filter((f) => f.endsWith('.mjs')).sort()
const selected = suiteFiles.filter((f) => {
  if (opts.filters.length === 0) return true
  const name = f.replace(/\.mjs$/, '')
  return opts.filters.some((q) => name.includes(q))
})
if (opts.list) {
  for (const f of selected) console.log(f.replace(/\.mjs$/, ''))
  process.exit(0)
}
if (selected.length === 0) {
  console.error('no suites matched', opts.filters)
  process.exit(1)
}

// ── Chrome / CDP ──
async function cdpAlive() {
  try {
    const r = await fetch(`http://127.0.0.1:${CDP_PORT}/json/version`, { signal: AbortSignal.timeout(800) })
    return r.ok
  } catch { return false }
}

function chromeCandidates() {
  if (process.env.NIQ_CHROME) return [process.env.NIQ_CHROME]
  const list = []
  if (process.platform === 'darwin') {
    list.push(
      '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      '/Applications/Chromium.app/Contents/MacOS/Chromium',
      '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
      '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    )
  } else if (process.platform === 'linux') {
    for (const bin of ['google-chrome', 'google-chrome-stable', 'chromium', 'chromium-browser', 'microsoft-edge']) {
      for (const dir of (process.env.PATH || '').split(':')) {
        if (dir) list.push(path.join(dir, bin))
      }
    }
  }
  return list
}

let chromeProc = null
let chromeDir = null
async function ensureChrome() {
  if (await cdpAlive()) return false
  const bin = chromeCandidates().find((p) => { try { return fs.statSync(p).isFile() } catch { return false } })
  if (!bin) return false
  chromeDir = fs.mkdtempSync(path.join(os.tmpdir(), 'niq-e2e-chrome-'))
  chromeProc = spawn(bin, [
    '--headless=new',
    `--remote-debugging-port=${CDP_PORT}`,
    `--user-data-dir=${chromeDir}`,
    '--no-first-run', '--no-default-browser-check', '--disable-gpu',
    '--window-size=1600,1200',
    'about:blank',
  ], { stdio: 'ignore' })
  chromeProc.unref()
  for (let i = 0; i < 100; i++) {
    if (await cdpAlive()) return true
    await new Promise((r) => setTimeout(r, 150))
  }
  throw new Error(`launched Chrome (${bin}) but CDP port ${CDP_PORT} never opened`)
}
function stopChrome() {
  if (chromeProc) { try { chromeProc.kill('SIGTERM') } catch { /* gone */ } chromeProc = null }
  if (chromeDir) { try { fs.rmSync(chromeDir, { recursive: true, force: true }) } catch { /* best effort */ } chromeDir = null }
}

// ── Preconditions ──
let serverOk = false
try {
  const r = await fetch(BASE + '/', { signal: AbortSignal.timeout(3000) })
  serverOk = r.ok
  if (!r.ok) console.error(`WebUI at ${BASE}/ answered HTTP ${r.status}`)
} catch (e) {
  console.error(`WebUI at ${BASE}/ is not reachable (${e.message})`)
}
if (!serverOk) {
  console.error(`
Start the control plane and the WebUI dev server first, then re-run:
  control plane (e.g. the desktop app or: niq w --foreground --addr 127.0.0.1:9527)
  cd app/client/webui/assets && npm run dev
A different project page or worker id can be passed with --base and --worker.`)
  process.exit(1)
}
let launchedChrome = false
try {
  launchedChrome = await ensureChrome()
} catch (e) {
  console.error(String(e.message || e))
  process.exit(1)
}
if (!(await cdpAlive())) {
  console.error(`No Chrome DevTools endpoint at 127.0.0.1:${CDP_PORT}. Set NIQ_CHROME to a Chrome/Chromium binary or start Chrome with --remote-debugging-port=${CDP_PORT}.`)
  process.exit(1)
}
process.on('exit', stopChrome)
process.on('SIGINT', () => { stopChrome(); process.exit(130) })

// ── Run ──
let passed = 0
let failed = 0
let skipped = 0
const failures = []
const t0 = Date.now()
console.log(`WebUI e2e  base=${BASE}  worker=${process.env.NIQ_E2E_WORKER || 'cluster'}  cdp=:${CDP_PORT}${launchedChrome ? ' (launched headless Chrome)' : ''}`)

for (const file of selected) {
  const name = file.replace(/\.mjs$/, '')
  const suiteStart = Date.now()
  console.log(`\n▶ ${name}`)
  const check = (cond, msg, extra) => {
    if (cond) {
      passed++
      console.log(`  ok    ${msg}`)
    } else {
      failed++
      failures.push(`${name}: ${msg}${extra !== undefined ? ' — ' + JSON.stringify(extra) : ''}`)
      console.log(`  FAIL  ${msg}${extra !== undefined ? ' — ' + JSON.stringify(extra) : ''}`)
    }
  }
  const log = (...args) => console.log('  ' + args.map((a) => typeof a === 'string' ? a : JSON.stringify(a)).join(' '))
  try {
    const mod = await import(pathToFileURL(path.join(SUITES_DIR, file)).href + `?t=${Date.now()}`)
    if (typeof mod.default !== 'function') throw new Error('suite has no default export')
    await mod.default({ check, log })
  } catch (e) {
    const { Skip } = await import(pathToFileURL(path.join(HERE, 'lib', 'harness.mjs')).href)
    if (e instanceof Skip) {
      skipped++
      console.log(`  skip  ${e.message}`)
    } else {
      failed++
      failures.push(`${name}: ${e && e.message || e}`)
      console.log('  ERROR ' + (e && e.stack || e))
    }
  }
  console.log(`  (${((Date.now() - suiteStart) / 1000).toFixed(1)}s)`)
}

const secs = ((Date.now() - t0) / 1000).toFixed(1)
console.log(`\n${failed === 0 ? 'PASS' : 'FAIL'}  ${passed} checks passed, ${failed} failed, ${skipped} suite(s) skipped  (${secs}s)`)
if (failures.length) {
  console.log('failures:')
  for (const f of failures) console.log('  - ' + f)
}
process.exitCode = failed === 0 ? 0 : 1
