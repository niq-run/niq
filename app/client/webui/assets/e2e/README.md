# WebUI end-to-end suites

Browser regression suites for the WebUI, driven over the Chrome DevTools
Protocol without extra dependencies. They load a real project page, optionally
inject synthetic server events into the live `EventSource`, and assert the
rendered DOM, scroll geometry and network behaviour.

These suites protect the conversation stream's most fragile parts:

| suite | what it locks down |
| --- | --- |
| `talk-scroll` | scrolled-up viewport holds while a reply streams; jump-to-bottom re-pins |
| `stream-follow` | live deltas while scrolled up, unread dot on a new tail, live→committed response handoff, re-pinning after jump |
| `stream-pin` | pinned-at-bottom follow holds gap ≈ 0 on every frame across a long streaming burst |
| `stream-integrity` | duplicate ids ignored, out-of-order events merged by (timestamp, id), watchdog/delivery envelopes never rendered, live trace cleanup on finalize |
| `stream-model` | pure streaming model (`views/talk/streaming.ts`): finalized delta pruning leaves live traces/partials unchanged, dead-on-arrival frames, finalizer transitions (requires the Vite dev server) |
| `talk-window` | live-window trim: durable overflow past the cap trims while following (pinned, no auto history fetch), a long delta burst never pushes durable history out, late deltas after a terminal are dead, durable overflow still trims |
| `talk-pagination` | near-top history prefetch with loading dots and anchor stability across chunks, one page per gesture (hold latch), fresh wheel gesture, strict cursors to exhaustion, audit of rendered blocks against loaded pages, manual “load earlier” on a fitted timeline |
| `context-window-slider` | model popover / worker form context-window bar: pointer-driven slider drags directly by touch anywhere on the bar (live value, no dialog scroll, one commit on release), min 32K and right stop clears the cap, tap-to-jump, desktop mouse drag and keyboard Arrow/Home/End |
| `composer-controls` | input box controls (target chip, mention, command, split send/mode, expand chevron) all share the global `--niq-control-radius` corner, with only the split send/mode outer corners rounded; dropdown panels stay rounded popups; the mode arrow's dropdown opens on hover, keeps open when entering the panel, closes on leave; its chevron rests pointing up (the list opens upward) and flips down while expanded via an opacity cross-fade (no rotation animation) |
| `events-list` | events table paging: near-top prefetch, prepend anchor stability, one page per gesture |
| `timeline-model` | pure timeline model (`views/talk/timeline.ts`): folding, live row placement, block-key stability, visible-row rules (requires the Vite dev server) |
| `fullscreen-controls` | reply copy/full-screen action buttons use the global control radius; full-screen reader top-right font-size button: opaque bordered surface matching the close button, shared radius, clickable over scrolled content, size popover presets/percentage/Escape |
| `mermaid-menu` | Mermaid diagram 导出 / 复制 menu: hover opens on the whole button (desktop), tap/backdrop on mobile; full-screen controls have no group background, each button/percentage carries its own opaque background, four corner positions persist, and close stays fixed top-right |
| `activity-popover` | sidebar working-status hover popover: plain accent-colour headings (no chip background/border) left aligned inline with descriptions, all descriptions starting at one x; content-sized panel centred on the row; fades/slides in and out (opacity + transform transitions, exit plays before unmount); tracked tools keep their colored tags; a worker showing an activity pill hides its unread dot while idle unread workers keep theirs |
| `popup-dismiss` | composer pickers dismiss on outside click/tap, stay open on inside clicks, toggle from their trigger |
| `composer-triggers` | typing `@` opens the mention popup and `/` opens the command menu (also opened from its `/发送指令` button), while typed `:` stays plain text; Escape/editing/deletion/restored drafts never resurrect popups |
| `model-favorites` | model dropdown favorites: star toggle, cross-project unscoped localStorage, favorites-only main list plus a side flyout for all models, select from flyout, unfavorite back to the full list |
| `quick-send` | full-screen reader's quick-send popover outside-click dismissal and trigger toggle |
| `reply-quote` | reply quote block is upright (non-italic) text; switching the timing-start message via 切换消息 updates the quote body/sender/jump target, and 自动 restores the default trigger |
| `theme-preview` | Theme Manager preview toggle, switching, exit, and cleanup on close/edit |

## Prerequisites

1. A running control plane with a project that has a conversation (for example
   the project `niq-dev` served at `http://localhost:5173/p/niq-dev/`).
2. The WebUI Vite dev server: `cd app/client/webui/assets && npm run dev`
   (needed for the page itself and for `timeline-model`, which imports `/src/…`).
3. Chrome / Chromium. If nothing is listening on the CDP port the runner starts
   a throwaway headless Chrome itself (`NIQ_CHROME=/path/to/chrome` overrides
   the binary).

The pagination suites need a conversation with several hundred events. They
probe the history endpoint first and report `skip` (not a failure) when the
selected worker's history is too short, so they stay stable on small projects.

## Run

```sh
cd app/client/webui/assets
npm run test:e2e                      # every suite
npm run test:e2e -- talk pagination   # suites whose name contains a filter
npm run test:e2e -- --list
```

Options / environment:

| flag | env | default |
| --- | --- | --- |
| `--base <url>` | `NIQ_E2E_BASE` | `http://localhost:5173/p/niq-dev` |
| `--worker <id>` | `NIQ_E2E_WORKER` | `cluster` |
| `--cdp <port>` | `NIQ_CDP_PORT` | `9333` |
| — | `NIQ_CHROME` | auto-detected Chrome/Chromium for headless launch |

Exit code is non-zero when any check fails. Each suite opens its own tab and
resets the project-scoped preferences it depends on before loading the page.

## Layout

- `run.mjs` — runner (preflight, headless Chrome lifecycle, per-suite report)
- `lib/cdp.mjs` — minimal CDP client (new tab, evaluate, input events, navigate)
- `lib/harness.mjs` — shared app helpers: storage setup, talk view open/settle,
  SSE injection, history-request log, scroll sampler, pagination precondition probe
- `suites/*.mjs` — one suite per file, default export `run({ check, log })`
