# niq v0.25.0

Themes become something you can edit: a local theme directory with a scheme
selector, custom palettes, classic presets, and per-scheme background images
with their own enable switch, all managed from a new scheme drawer. The talk
composer learns slash references to experiences, skills and programs, with a
multi-level menu anchored where you type and chips that echo what you picked.
Model requests now carry session, trace and request headers, and reasoning
effort is set per model across eight canonical levels. The WebUI's split view
and full-screen reader get a round of polish, the sidebar reports what each
worker is actually doing, and the desktop app runs one instance per window in
Chinese and English. The TUI stops shaking when you scroll with a trackpad.

95 commits since v0.24.1.

## Highlights

- **A theme system you can extend.** Themes live in a local directory with a
  scheme selector, custom palettes and per-scheme backgrounds. Classic presets
  remain, an accent logo follows the scheme, and a new scheme drawer edits the
  palette while a background drawer sets each scheme's image (with its own
  enable switch). Code, tables, markdown and mermaid all follow the theme, and
  custom palettes expose every colour those renderers read.
- **Slash references in the composer.** Typing `/` opens a generic multi-level
  menu anchored at the slash. Skills, programs and experiences resolve through
  workspace workers, the program list is flat, and each choice echoes back as a
  reference chip. Attach is part of the same menu, and the experience card folds
  with it.
- **Request metadata and reasoning efforts.** Every model request can send
  session, trace and request headers (with request-scoped templates and an
  `auto_headers` config), and reasoning effort is now a per-model subset of
  eight canonical levels instead of one global setting. The provider model UI
  is rebuilt around inline multi-selects and a shared `EditableList`.
- **The sidebar says what workers are doing.** Reason workers self-report
  activity facts (reasoning, queued work, awaited tools, compaction,
  rate-limit backoff), the project API caches them, and the sidebar shows one
  label per worker plus an unread dot when a task finishes while you are
  elsewhere.
- **Split view and the reader.** Each pane keeps its own settings and stream
  subscription, the divider's pill opens a share/swap menu (left click or right
  click), and the header names the conversation. The full-screen reader gains a
  quick message box (Space opens it) and puts its controls in the corners.
- **Desktop: one instance per window, bilingual.** Window state is per window,
  Cmd+N opens another (each may sit on a different gateway), and the menu bar,
  tray and manager page follow the system language or the reader's choice.
- **TUI: trackpad scrolling.** Horizontal wheel reports no longer read as
  up/down, and a queued burst of wheel events becomes one net scroll and one
  redraw.

## Theme

- `4a423949` local theme directory, scheme selector, custom palettes and
  per-scheme backgrounds; `35245423` classic presets, per-scheme background
  drawers, accent logo; `cdb42355` per-scheme background enable switch.
- `216b34fd` background image settings in the scheme drawer and translucent
  surfaces with opaque text; `bad681ce` click-to-open scheme submenu and
  double-click the split divider to center it.
- `2b6cb3d0` aligned Solarized text ramp and theme-aware code, tables and
  mermaid; `921f6ce0` custom palettes expose every markdown/mermaid colour.
- `1ddf8fe0` only the background image fades, sidebar opacity, opaque tool
  cards and a compact tool header; `199560b9` opaque thinking cards and the
  header canvas following the sidebar's transparency.

## Talk: composer, references and chips

- `af8507b5` a generic multi-level slash menu anchored at the slash;
  `44df6952` skill references inserted through workspace workers;
  `09eb6b95` slash experience references in both WebUI and TUI;
  `7c4ed9ee` direct skill/program slash root, flat programs, echoed reference
  chips.
- `a3c0febe` experience folded with attach and attachment added to the slash
  menu; `34b5767e` clearer placeholders for `@` worker and `/` reference;
  `cf6f9694` `工作单元` in the mention copy.
- `cd39717a` placeholder chips unified with hover cards and the send/mode
  control split; `d2939e84` gradient interactive hover cards and sent text
  dropped from experience cards; `496e019d` hover cards fade in and out on a
  solid surface; `7507d457`, `b795c4c4`, `b80f0378` chip label centering.
- `9066b1ea` the deferred composer caret is clamped to the current document.

## Talk: rows, reader and split view

- `f3a282ad` per-pane settings, the divider menu, and an adaptive composer that
  folds Attach/mode into a More menu before it drops the model readout;
  `1a392549` single mode trims each pane to one worker and the split menu opens
  upward; `fc230e6d` the header names the conversation and the split handle
  toggles its menu; `8c7b2260` a handle on the divider opens the share menu;
  `af4b4fcf` right click on the handle opens it too.
- `4ccab2ab` a quick message box in the full-screen reader; `3ad2f1aa` Space
  opens it; `cf64ccf9` / `5f2448be` reader controls settle in the corners;
  `70be9b00` the response reveals fullscreen with top actions on hover.
- `2eb15299` back to a reply's top (footer, right-click, shift+click), with
  cmd-click on the header arrows for replies; `022c66a7`, `924c742b`,
  `fb466588`, `12e51a89`, `ae8fe8d1`, `ddaabd06` refine the gesture to
  opt+click on the whole reply row, claim mousedown so it does not select, and
  land flush or on the reply card as appropriate.
- `fe3874d5` jump-to-bottom animates for working workers and unread messages;
  `97133eb6` the breathing glow runs only while working and unread stays a
  static dot; `5834ee29` human action-run timing is frozen and the header title
  opens worker detail.

## WebUI

- `36213cf0` a faster first screen (the stream and history are scoped by
  worker type instead of matching every event), gzip + ETag + immutable caching
  for the embedded assets, and loading dots. `ca7ef0d4` rebuilds the bundle.
- `792525e2` the composer's context usage follows every LLM round, including
  tool-only ones; `8d118496` and `6eb1c2f9` the model tip explains itself on
  hover with a fixed height and a per-worker cache.
- Mermaid: `36fbbe86` a block is as tall as its diagram, `e6c59ae6` one frame,
  `84118494` the block sits on the page, `a4beae02` the canvas takes the
  conversation's surface.
- Sidebar: `51dbfa35` hover transitions, cmd/ctrl+click to open a worker in a
  split, and a rebuilt timeline that fades in; `5bae8d41` every page header
  shares the show-sidebar button; `e1b77ab5` the shortcut is cmd+B on macOS and
  ctrl+B elsewhere; `322167df` the unread dot.
- `e57b57a3` off-window reply quotes resolve by trace instead of staying
  pending; `5783fb98` sending keeps a scrolled-up reader's place.
- `bbc84efa` rolling counters for a live run; `93d67309` seconds stay at hour
  scale and the edge grips get slimmer; `3917f710` quieter counters and a still
  conversation behind the reader.

## Providers, requests and reasoning

- `008259af` session/trace/request observability headers, per-model reasoning
  effort subsets with eight canonical levels, a rebuilt provider model UI with
  inline multi-selects and a shared `EditableList`, and `auto_headers` with
  request-scoped header templates.
- `core/kit/provider/internal/reqheaders` owns header assembly for the
  Anthropic, OpenAI and OpenAI Responses providers; `core/kit/helper/sessionid`
  provides the session id those headers carry; `core/itfs/llm/requestmeta.go`
  defines the request metadata.

## Workers, workspaces and the store

- `6b4844ca` coding workers serve `workspace.attach` / `workspace.detach` as
  data-plane events, the binding lives only in `params.workspaces`, and the
  sidebar gains manual vs last-active sorting, an auxiliary slot, and shared
  workspace pickers.
- `d402025f` the approver is configuration, not state: `approver.set` patches
  the declaration, snapshots migrate at load, and an undeliverable approval
  request fails the parked call instead of waiting forever.
- `c15fd2b3` worker activity facts (see Highlights); `ab09daf7` reason state is
  restored lazily on the first stateful event.
- Store: `60eaa944` a `(trace_id, timestamp, id)` index for trace lookups;
  `c815719c` recipient ordering keys backfilled on open; `ad05fe31` indexes for
  worker history branches and recipient time keys; `7957e597` compatibility
  migration at startup behind a single version marker.

## Desktop

- `f6308bb8` one instance per window (per-window boot state, stream, gateway
  commands and notification grants), Cmd+N for a new window, and a bilingual
  shell whose menu bar, tray and manager page follow the resolved language. The
  manager page's theme and language choices move into one settings popover.
- `bed26f4c` every gateway row is clickable and the title drops its count.

## TUI

- `ee4a55d4` trackpad scrolling no longer shakes: horizontal wheel reports
  (buttons 66/67) decode as other instead of up/down, and the event loop folds
  a queued burst of wheel reports into one net scroll and one redraw.
- `09eb6b95` slash experience references, `7c4ed9ee` reference chips, and
  `a3c0febe` attach in the slash menu are shared with the WebUI.

## Notes for upgrade

- **Workspace bindings.** The mounted set lives in `params.workspaces`; legacy
  `params.workspace` and the retired cwd fields migrate on open.
- **Approver.** It is read from the declaration now. A state snapshot's
  approver moves into it at load (renamed through the retired worker ids), and
  an empty-but-present approver still disables the approval flow.
- **Store.** Compatibility migrations run at startup behind a single version
  marker; old projects are upgraded in place on first open.
- **Headers.** `auto_headers` is optional; without it requests send the default
  metadata headers only.
- **Themes.** Schemes now come from the local theme directory; the classic
  presets are still available from the scheme selector.

## Verification

- `go build ./...` passes.
- `go test ./app/... ./core/...` on the release commit.
