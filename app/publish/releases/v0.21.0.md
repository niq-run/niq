# niq v0.21.0

This release is mostly about the conversation surface: the worker list finally
knows which worker you just used, the WebUI's timeline, composer and layout got
a rework, and the TUI and desktop shell caught up. Underneath, `core/impl` was
split into three layers with a test enforcing the direction, and two issues
affecting thinking models were fixed.

32 commits since v0.20.0.

## Highlights

- **The worker list is ordered by last activity.** A worker stamps the moment
  an event asks something of it, and `GET /api/workers` returns the most
  recently used first. The stamp lives in the worker's own `activity.json` —
  not in runtime state, and not in the declarative `workers.json`.
- **The WebUI talk view was reworked.** Folded runs and message rows are one
  timeline block model; the composer is a Markdown editor; replies show when
  they landed and what the triggering event cost in LLM calls. Also: a centred
  layout, a swap grip for the sidebar's two blocks, and a browser login page
  for the gateway.
- **TUI card headers and input.** Message and tool cards carry the event time,
  collapsible parameters and a `$ name → target` header; input renders
  Markdown. Worker-to-worker `worker.input` now names the actual sender instead
  of always saying "you".
- **The desktop shell got its standard menus.** Edit, About, GitHub, Hide and
  Services are wired up, and the menu bar mark is back to its original size.
- **Thinking fixes.** Thinking signatures and reasoning items survive across
  turns, and DeepSeek's empty `reasoning_content` is echoed back in thinking
  mode.
- **core was relaid out.** `core/impl` is gone: mechanisms moved to `core/kit`,
  runtime machinery to `core/runtime`, and the ten worker types to
  `core/workers`. A new `archtest` enforces the direction with `go list`
  import edges; the reason engine and the reason worker are now one package.

## 1. Last-active ordering

`baseworker` now carries the stamping mechanism — `TouchActive` /
`TouchActiveAt` with a `SetOnActive` persistence sink — so any worker can use
it; the policy of what counts as activity stays with the worker. The
reason family stamps before dispatching an event and deliberately skips
`worker.ready`, `worker.gone` and `worker.health`: bus presence is not the same
as being used. Both the reason and coding builders wire the sink.

The stamp only moves forward. It is stored in `<workers>/<id>/activity.json`, a
few bytes read straight from disk with no memory cache, so a worker created a
moment ago shows up on the next poll. It is neither in `state.json` (state is
what a worker needs to resume) nor in `workers.json` (the declarative config,
rewritten whole on every change); `State.Delete` removes the sidecar with the
directory. `last_active_at` appears on the worker-list API as an RFC3339 UTC
field; the frontend keeps the server's order. A worker with no stamp — never
addressed, or a third-party worker whose state lives in another process —
lands last.

A TODO in the code marks the follow-up: when `workers.json` becomes a SQLite
table with one row per worker, this field becomes an `active_at` column and the
sidecar goes away.

## 2. WebUI

- **One timeline model.** Folded groups and message rows share a
  `TimelineBlock`; rendering, history paging and the scroll anchor no longer
  patch around each other. Block keys are derived from the next visible row,
  so a run keeps its identity while older pages extend its head, and open
  state follows the block rather than event ids.
- **Composer and layout.** A CodeMirror 6 Markdown editor (Shift+Enter
  continues lists, inline draft highlighting, grows with content). The centred
  setting puts both sides in one fixed-width column. The sidebar's bottom block
  lines up with the composer's top border, and the divider's grip swaps the
  project nav and the worker selector. Project rows show the directory and a
  trimmed port, and the logo plays the wordmark's flip on click.
- **Time and cost.** Replies show when they landed, with today/another day/
  another year levels of detail. LLM spend from the calls a trigger set off is
  aggregated per worker on the reply that carries its quote, expandable to the
  individual calls. If the trigger predates the loaded window, the totals are
  recovered by paging back in the background (capped at 1000 events) without
  touching the timeline.
- **Gateway login.** Unauthenticated page navigations redirect to a bundled
  `/login` form that plants a signed session cookie — some embedded WebViews
  never show the native HTTP Basic dialog. API and asset requests still return
  401, so Bearer tokens, basic auth and CLI/ACP callers are unaffected.

## 3. TUI and desktop

TUI's message and message-tool blocks now have an `A → B` header with the
event's time; tool and request cards have a `$ name → target` header with
collapsible parameters and replies; Markdown messages go through the same
renderer. The desktop shell gained macOS's standard Edit / Hide / Services
menus, About (showing the stamped build version) and a GitHub item, and the
menu bar mark was resized after the Tauri bump made it too large.

## 4. Provider and reason

- Thinking signatures and reasoning items are preserved across turns, so a
  model does not reject its own history after tool calls.
- DeepSeek's thinking mode echoes an empty `reasoning_content`, matching the
  upstream protocol.
- A new round cancels the previous round's timeout timer.
- The system prompt now explains when to attach a program proactively, the
  difference between instructions and playbooks, and when to use `request`
  versus `run`.

## 5. core layering (affects code importing `core/impl` directly)

`core/impl` no longer exists: foundational mechanisms moved to `core/kit`,
runtime mechanisms to `core/runtime`, and the ten worker types to
`core/workers`. `core/archtest` reads `go list` dependency edges — importing
upwards fails the test, and a worker-to-worker import needs a declared reason.
The reason engine and reason worker merged into one package; `coding` no longer
imports `workspace` and `program` no longer imports `directory` (both are now
injected by the assembly layer). Every core package gained a README. External
code importing `core/impl/...` must update its paths.

## 6. Other fixes

- The npm-acp bin shim `bin/niq-acp.js` had been swallowed by `.gitignore`'s
  `bin/` rule, so the `@niq.run/niq-acp` packages were missing from v0.20.0.
  It is tracked again.
- Documentation for revoking gateway tokens by name now matches
  `niq token revoke <name>`.
- Readmes and comments that had drifted from the code were corrected (host's
  `acl.update`, registry `list`, pgbackend entry-file preference, and others).

## Verification

`go build ./...`, `go vet ./...`, `go test ./...`, `make e2e` (all four suites)
and the SDK's 100 tests passed; rebuilding the WebUI left `dist/` identical to
the committed bundle.
