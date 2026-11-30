# niq v0.20.0

A release about how agents find and talk to each other — and about the newest
way to talk to niq at all.

## Highlights

- **Discovery became progressive.** `worker.discover` is the contract protocol
  now, in three levels: the index (`{}`), every schema (`{"detail": true}`), or
  one capability plus its notes (`{"cap": "<event>"}`). `worker.help` is gone —
  its guides folded into discover's cap mode. A model takes the cheap index
  first and pays for a schema only when it is about to call.
- **Presence and contract split for good.** `worker.ready` broadcasts only
  `{type, description}`; the contract is a directed `worker.discover` request.
  `worker.health` became a request/response too: it must carry a request id and
  is answered with a transient `request.completed` carrying presence — so a
  model can call it like any other capability and receive a result.
- **`niq-acp`: niq as an ACP agent.** A new binary (and npm package) speaks the
  Agent Client Protocol: every editor connection gets its own workspace worker,
  a run steers mid-turn via `_session/steering`, and tool cards show live
  thinking/text deltas with collapsible script and output.
- **A gateway manager, a shared gateway list, and named API tokens.** Bare
  `niq` lands on the project picker; `niq g` opens the gateway manager, which
  can generate a remote-ready config with a freshly minted token. TUI, desktop
  and ACP read the same `gateways.json`, and the active gateway is remembered.
- **A Go worker SDK.** `sdk/go/worker` dials the gateway bus over HTTP/SSE,
  announces presence and runs the dispatch loop, so an out-of-process Go
  program only registers its capabilities.
- **The TypeScript SDK is 0.11.3** — with the discover protocol, capability
  notes and health-as-request, and without `registerHelp`/`announceReadyTo`.

## 1. Progressive discovery

Four surfaces used to answer "what can this worker do": `worker.ready`'s
payload, `directory.describe`, `worker.help`, and the reason worker's peer
table. All four are now projections of one extension registry:

| ask | answer |
|---|---|
| presence | broadcast `worker.ready` `{type, description}`, plus `worker.health` request/response for catch-up |
| contract | directed `worker.discover` — index / detail / cap |
| narrative | `worker.readme` |

`worker.readme` also became identity state: `whoami` (one line) and `focus`
(current work) are structured fields a worker updates about itself, and
`worker.readme.update` can write the declaration `label` when the host allows
it — the coding worker does.

**Breaking.** `worker.help` is removed. Workers answering `worker.health` must
be able to publish `request.completed` (identity `publish` needs `request.*`;
built-ins already do).

## 2. niq-acp

The ACP agent client (`niq-acp`, also on npm) lets an ACP editor drive niq:

- one workspace worker per connection, tagged `acp`, invisible to the WebUI;
- `_session/steering` steers a running turn instead of queueing a new one;
- tool cards present a program run's script as the invocation parameter, fence
  it as markdown, and stay whole across their updates; thinking and text deltas
  stream live;
- `session/load` replays a session without watchdog noise;
- the initialize response carries the menubar mark as the agent icon.

## 3. Gateway and tokens

- **Named API tokens** for programmatic callers: `niq token revoke <name>`
  rotates exactly one machine's credential, and other clients keep working.
- **A shared gateway list** (`gateways.json`, 0600, `NIQ_GATEWAYS_CONFIG`):
  named entries with url + token or basic auth; `acp.json` references one by
  id; TUI, desktop and ACP all read it, and a 2 s watcher rebuilds the desktop
  menu when it changes.
- **The active gateway is sticky**: bare `niq` goes straight to the project
  picker, `-g` opens selection, and the desktop 网关 menu persists the choice.
- **`niq g` opens the gateway manager**: switch the active gateway or generate
  a remote config (`--out`) with a freshly minted API token under a name you
  enter — copy the file to the other machine, done.

## 4. Worker SDKs

- **Go**: new `sdk/go/worker` — transport, presence and the dispatch/reply run
  loop for a remote worker; `Options.Channel` overrides the transport so tests
  run against a fake bus.
- **TypeScript 0.11.3** (published): the discover protocol, optional
  per-capability notes via `registerCapabilityNotes`, health answered with a
  transient `request.completed`. **Breaking:** `registerHelp`, `announceReadyTo`
  and `HelpFunc` are removed; `announceReady()` takes no arguments — set
  presence with `setPresence` first.

## 5. CLI, TUI, WebUI

- `niq i` folded into bare `niq`; `niq s` is a status alias; projects open with
  `-p/--project`.
- TUI run cards have collapsible script and output, and gateway rows follow the
  project rows' table grammar.
- WebUI: the worker selector grew a persistent filter (query / tags / online,
  saved to localStorage) and a single/multi select mode; the inline rename
  field widens with the sidebar; a text-size setting for the conversation;
  context usage on tool cards.

## Upgrade notes

- **Protocol**: external workers need `request.*` in their publish grants and
  must answer `worker.health` with `request.completed` (the TS SDK 0.11.3 does
  this for you).
- **Spawn params**: the reason worker's readme params are `whoami` / `focus`
  now (`readme` and `tool_mode` are gone).
- **SDK consumers**: migrate `registerHelp` → `registerCapabilityNotes`, and
  `announceReady(type, publishes)` → `setPresence(...)` + `announceReady()`.
