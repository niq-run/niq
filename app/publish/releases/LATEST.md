# niq v0.23.0

MCP is one runtime-managed worker now, with progressive discovery and a tool
list that is served from cache, so a large registry no longer costs seconds per
expansion. Credential references collapsed into one syntax resolved on every
request, which lets a rotated key apply without restarting anything. The reason
loop gained an unhandled-work queue and a pre-flight context budget, and programs
moved into the declaration. The WebUI kept its rework going — live sidebar
ordering, a reading width, per-worker drafts, a first-run guide, the reworked
worker dialog and a Credentials page — the desktop shell gained a gateway
manager, `niq g` split into a client and a server half, and state files are
written atomically so a project read can no longer catch a half-written
snapshot.

124 commits since v0.22.1.

## Highlights

- **MCP is one worker.** The fixed/dynamic split and the exposure modes are
  gone; `mcp.server.add` / `remove` / `update` are the only management surface
  and `server.list → tool.list → tool.desc → tool.call` is the discovery path.
  `tool.list` returns names and one-line descriptions from an in-memory cache
  (`refresh: true` re-fetches), and `tool.desc` takes and returns arrays with
  per-item errors.
- **One credential syntax.** `vault://NAME`, `env://NAME`, `file:///path` or an
  inline `${…}` reference; the old `vault:` / `env:` / `file:` forms and bare
  `${VAR}` no longer parse. A declaration is stored as given and validated at
  create/update, so a dangling reference fails the call instead of surfacing at
  request time.
- **Credentials are resolved per request.** Each reason worker's binding builds
  a client before every LLM request, so a rotated key or an edited endpoint
  applies on the next call. The capability is `baseworker.Credentials`, and
  `RegisterType` injects it (plus the activity and checkpoint sinks) after
  construction.
- **The reason loop queues work.** `needReason` / `scheduled` became one
  unhandled-work queue; a late result, tool result, async dispatch, reminder or
  context edit queues an item, and a round consumes the queue when its request
  snapshot is rendered. The model window is checked *before* sending: compress
  when the prompt does not fit, clamp `MaxTokens` to the remaining room when it
  does.
- **WebUI.** The sidebar reorders live by drag with resident/temporary folds,
  the conversation has a real reading width, single mode keeps one draft per
  worker, a first-run guide covers provider → project → view, and the worker
  dialog sizes itself to its tab.
- **Gateway and desktop.** `niq g` separates the gateway this machine connects
  to from the tokens this gateway has issued, `niq token` mints and revokes
  them, and the desktop shell manages gateways (connect, edit, delete, switch)
  with an API token carried as an HttpOnly cookie.

## 1. MCP: one runtime-managed worker

The MCP worker no longer has a fixed/dynamic split or an exposure mode. A
project adds, edits and removes servers with `mcp.server.add` /
`mcp.server.remove` / `mcp.server.update`; discovery is one progressive path:
`server.list` for the configured servers, `tool.list` for names and one-line
descriptions, `tool.desc` for schemas and `tool.call` for the call. The retired
parameters are stripped by the project and template migrations.

- **The tool list is cached.** `mcp.tool.list` answers from the worker's
  in-memory list cache. `refresh: true` re-fetches, and `mcp.server.update` /
  `mcp.server.remove` invalidate the cache. Against a large remote this took a
  list from 2.6–9.2 s per expansion to 4–63 ms cached (~2.6 s for a refresh),
  which the panel's explicit refresh action now asks for.
- **`tool.desc` is array-only.** It takes `{server, tools: [...]}` and answers
  with an array in request order; an unknown or filtered-out name becomes a
  per-item `{name, error}` instead of failing the whole call. The retired
  single-`tool` form is rejected explicitly.
- **Per-server allowlists.** `allowed_tools` lives on each server, with the
  worker-level list kept as the fallback. Server names are editable (a rename is
  remove + add), and a pasted `{"mcpServers": …}` snippet, an array or a single
  object can be imported.
- **WebUI.** The panel and the create dialog share the form pieces: a key/value
  header editor, an "insert credential" action that composes `Bearer ${ref}`,
  `${ref}` or the bare reference at the cursor, and the shared tag input for the
  allowlist. The panel can delete the worker behind an inline confirmation,
  drops the redundant `mcp` type chip beside its id, and hides the refresh
  action while a list is loading.

## 2. Credentials

`vault://NAME`, `env://NAME`, `file:///path` and inline `${…}` are the whole
reference syntax; the old `vault:` / `env:` / `file:` spellings and bare
`${VAR}` are gone. This is a breaking change for any declaration carrying the
old forms.

The write path no longer seals a declaration: it is stored as written and its
references are validated on create and update, so a missing `vault://` entry or
an unreadable file fails the call instead of appearing at request time. A
literal stays literal until the Credentials page converts it, and the API-key
field in the provider and MCP forms picks an entry from a searchable overlay
(vault / environment / file) and inserts the reference.

Resolution happens per request. A reason worker's binding builds its client
before every LLM request, so replacing a `vault://` value or editing an endpoint
takes effect on the next call without a restart. The shared capability is
`baseworker.Credentials` (`SetCredentials` / `Credentials`), the package is
`app/standalone/credentials`, its read/validate interface is `Resolver`, and the
file-backed store is `Store`. The `vault://` scheme and the `/api/vault` routes
keep their names: they describe the storage source, not the capability.

`RegisterType` now wraps `Build` and injects credentials, the activity sink and
the durable-checkpoint sink into any worker embedding `baseworker.BaseWorker`.
The reason and coding builders lose their duplicated closures, the MCP builder
loses its resolver pass-through, and `ctx.ParamsPatch` is the one whole-params
declaration writer shared by MCP and niq. The reason family keeps its own patch
semantics (a display label plus a restricted parameter set).

The Credentials page gains a New-credential dialog (also used for replace, with
the name fixed), app-style timestamps and a one-line note.

## 3. Providers

A provider `Manager` holds the parsed catalog and keeps it current for the
process; a worker reads it per request rather than holding a copy. That is what
makes a rotated credential or an edited endpoint apply immediately, and it is
also what lets `provider.switch` write `provider` / `model` into the declaration
(the migration moves an older snapshot's selection into `params`).

- The provider type list is protocol-only — `openai-compatible`,
  `openai-responses`, `claude` — and the echo/reasoning default follows the
  endpoint instead of a vendor name.
- Model discovery is live (`POST /api/providers/models`) with a built-in
  context-window catalogue, and the model output cap travels through discovery.
- The provider page is calmer: tighter model rows, a quieter advanced fold, a
  delete confirmation for a provider (not for a single model), and an "+ add
  header" that actually adds a row.

## 4. The reason loop

- **An unhandled-work queue.** `needReason` and `scheduled` are replaced by one
  queue. A late result, tool result, async dispatch, budget reminder or context
  edit queues an item; the gate opens when the queue is non-empty and no tool
  call is still pending. Urgent input, a reminder or a timeout opens a round
  anyway and parks the pending tools. A round consumes the queue when its
  request snapshot is rendered, so arrivals during a round are re-evaluated at
  the terminal gate instead of being dropped. Abort drops the queue, and an
  unroutable tool call now fails in place as an ordinary error `tool_result`.
- **Budget before sending.** The assembled prompt (system, tools, transcript) is
  measured against the window currently in force. A prompt that does not fit
  triggers `context.compress` first; a fully compacted transcript that still
  will not fit ends the round with an explicit "pick a larger model" error rather
  than a provider `ErrorContextLength`. A prompt that fits but leaves less than
  the preferred output reserve still goes out, with `MaxTokens` clamped to the
  remaining room (at least 512). Refusing a fitting 8k prompt was the bug.
- **Programs live in the declaration.** `program.attach` / `program.detach`
  write `params.programs` before touching the ledger, an explicit `programs: []`
  means "no programs", and the ledger is prompt-cache scheduling only. The
  migration moves an older snapshot's program state into params.
- **Transcript and timing.** A round's output, tool placeholders and partial
  output are inserted at the request snapshot's cursor, before anything that
  arrived mid-round; a compaction bumps the generation and a stale cursor falls
  back to append. Each tool call records when it was issued and appends its
  elapsed time to the transcript, so the WebUI and the TUI show real durations.
  A park explanation names only the urgent trigger.
- `last_round_at` is read as Unix milliseconds, as the schema documents, and the
  default preload includes the directory worker.

## 5. WebUI

- **Sidebar.** One identity per row (remark name, else id) with an optional id
  beside the name, and an edge fade only when a name is genuinely cut. Rows drag
  with a FLIP transition and commit as they move; the saved order is the only
  order, and the pinned section is gone (the row menu's "Move to top" is a
  shortcut for the drag). The flat list folds into resident/temporary groups,
  which are ordinary drag slots — a row changes fold past a header's midpoint,
  and a collapsed fold is a wall. The filing is carried by the workers' own
  `webui/resident` / `webui/temporary` tags, so it persists with the project.
  Workspace headers stick while their group scrolls. Right-click opens a
  workspace group; cmd-hover on a row offers "view details".
- **Talk.** The conversation width is a reading measure — Narrow 720 / Standard
  880 / Full — shared by the header, messages and composer, with phones starting
  at 100%. Turn quotes appear once per turn with a reserved loading box while
  older history may still arrive, and history paging stops at the exhausted end.
  Single mode keeps one draft per worker; a half-written message follows its
  worker and comes back on return. Up to ten conversation views stay mounted
  behind `KEEP_TALK_VIEWS` (currently off, kept for a later performance pass),
  and the live-window trim no longer re-pages the timeline under the reader.
  A capability probe's `worker.discover` / `worker.readme` housekeeping events no
  longer enter the talk list.
- **Context.** A usage line ("context usage N% · cache hit M%") and a context
  ring replace the old footer, still opening the round breakdown. Capability
  contracts are asked on every open and their schemas fetched lazily, so a live
  switch shows the new model's capabilities.
- **Onboarding.** A first-run guide walks provider → project → default view,
  leaves the sidebar visible, and has a permanent entry in the resource list to
  reopen it (`GET/PUT /api/onboarding`).
- **Worker list and detail.** The filter bar keeps search on the left with the
  shared input; online status is a three-way switch (all / online / offline) and
  the type filter is a small popover (clear, reason/coding, one concrete type)
  sharing a single value. The description column moved to the detail panel. The
  dialog sizes itself to the active tab (520 wide, 84vh cap, a 240 ms measured
  height) with an underline tab strip, keeps visited panes mounted, and adds a
  Programs tab for reason workers. Params moved into a dialog beside "view
  events".
- **Provider page.** Same controls as the rest of the product: shared form rows,
  one control height, and the model tab's compact dropdowns replaced by 34 px
  fields so the column lines up.

## 6. Gateway, CLI and desktop

- **`niq g` has two halves.** The client half decides which gateway this machine
  connects to; the server half lists the tokens this gateway has issued and, per
  token, regenerates it (writing `niq-gateway-<client>.json`) or revokes it. A
  generated client config is named after the gateway host instead of a fixed
  "remote", so several are distinguishable.
- **Tokens.** `niq token new <name>` prints the plaintext once and stores only
  its SHA-256 digest; `niq token list` and `niq token revoke <name>` complete
  the loop. Re-running `new` for the same name rotates it immediately and leaves
  other clients alone. `doc/remote-gateway.md` walks through exposing the one
  gateway port to another machine.
- **Desktop.** The shell gains a gateway manager (connect / edit / delete /
  switch) instead of hand-editing `gateways.json`. A gateway accepts an API
  token as the HttpOnly `niq_token` cookie, with a token-only login page and a
  logout that clears both cookies; the desktop injects it before navigating.
  HTTP gateways are allowed in the macOS WebView, the webview owns drag and
  drop, and the shell reads the pasteboard when the webview cannot. The manager
  has auto/dark/light themes.
- The gateway list is written atomically, and the CLI export prompt reads the
  shared stdin.

## 7. Store, migrations and docs

- **Atomic writes.** `state.json` and `activity.json` now go through the same
  temp-file + rename path as the declaration files, with unique temp names, so a
  reader sees a complete old or new file. This was the real cause of the
  intermittent `404 project not found`: a migration read a truncated snapshot,
  treated the parse error as fatal, and the gateway reported the whole project
  as missing. A migration now treats `state.json` as derivative — an unreadable
  one is logged and skipped, and the next read retries.
- **Migration locking.** A project is migrated lazily on read, from the gateway
  proxy and its own process alike, so conversion holds a per-directory lock and
  cannot surface a transient 404 or race on a temp name.
- **Presence grants.** A project whose presence workers were identified before
  `worker.health` existed kept the old `worker.discover` grant, so the directory
  was denied its own health probe and host/timer could silently vanish from the
  roster. `migrate(identity)` repairs exactly those legacy default lists (and
  only those — a customised ACL stays authoritative).
- **Docs and repo.** The `using-niq` guide is reframed as a strategy playbook
  around attention, with companion guides for coordination and capability
  extension; the README shows the WebUI; `node_modules` is no longer tracked; the
  three input modes are described by behaviour (append / interrupt / queue) in
  both the WebUI and the TUI, and capability events are shown by default.

## Verification

`go build ./...`, `go vet ./...` and `go test ./...` pass on the release commit,
with `-race` on the store, provider and reason packages, Windows cross-compile,
and all four e2e suites green on both Linux and macOS. MCP discovery was
exercised against a real remote (43 tools) for the array form, partial errors and
cached/refresh latency; provider keys were verified with real completions for all
three configured providers, plus a negative control; and the WebUI was built with
`tsc -b` and `vite build` and exercised in headless Chrome against a live
gateway.
