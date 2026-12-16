# niq v0.24.0

One worker base instead of two. The bus loop, outbound request correlation,
inbound subscriptions and the approval inbox now live on `BaseWorker`; there is
no separate interface worker. The human's identity is `user` (id and type),
shared by the WebUI and the TUI over HTTP. The talk view can select the pi and
codex coding-agent bridges and renders their traffic with its own rows, and it
gained a split view. Workspace mounts moved into the declaration, the TUI keeps
its block surfaces with a plain composer, and the desktop shell hands links to
the system browser.

54 commits since v0.23.0.

## Highlights

- **One worker base.** `BaseWorker` owns serving (`Serve` / `StartServing` /
  `StopServing` / `Step`), outbound `Request` (correlation, timeout,
  `ReplyError`, fail-fast on stop), inbound `OnEvent` subscriptions and the
  optional approval inbox. `core/kit/iface` is gone, and so is the TS
  `InterfaceWorker`: the TypeScript SDK is 0.13.0 and `BusHandle` / `ToolHost`
  are structural slices of `BaseWorker` for backends and their tests.
- **The user worker.** The identity that speaks for a person is `user` now, id
  and type. It is joined by the assembly (never declared in `workers.json`), its
  grants are reconciled in code on every start, and the old `webui` identity is
  revoked. The migration maps `webui-hiw` / `webui` / `interface` to `user`,
  rewrites the workspace approver and drops the leftover declaration.
- **Coding agents in the talk view.** pi and codex are selectable observers
  (not `worker.input` partners). Their prompts render as input bubbles, tool
  start/end pair into one card with arguments and result, thinking and answers
  reuse the thinking/response blocks, and their results are always directed to
  one worker instead of broadcast. A new per-worker event endpoint backs the
  detail panel's Agent I/O tab.
- **Workspace mounts are declaration.** `mount.add` / `mount.remove` and an
  approved expansion patch `params.mounts`; the snapshot no longer keeps a
  second mount set, and legacy snapshots migrate. `approval.request` is slimmer,
  and the WebUI approval pill opens an inline approve/reject popover.
- **Talk rows and chips.** A cancelled request is an ordinary row again, every
  lifecycle row has the same detail link, tool calls name their addressee, a
  run's span starts where its rows' work started and its chip stops when the
  work does. The right-click copy takes what was hit (link, selection, reply).
- **Desktop (macOS).** Links in a reply open in the system browser instead of
  navigating the chrome-less webview; `⌘[` / `⌘]` walk the in-app history.

## Also

- **Reason.** Tool calls that cannot be replayed (no name, malformed arguments)
  are repaired before they reach the transcript, and an argument parse error
  becomes a failed tool result instead of an empty-argument dispatch. Side
  compaction no longer freezes the transcript, and the two async entry points
  are named for what they do.
- **TUI.** The block surfaces stay; the composer is plain text without
  background bands.
- **WebUI polish.** Split view (one talk instance per pane), dialogs at the
  document root, a linked usage bar, a filterable dropdown, a tidier worker
  detail block, and one switch group per sidebar footer setting (a blocked
  notification switch re-checks the permission instead of going dead).
- **Docs.** A rewritten README around the shape of the system, one install path
  with three channels, and refreshed WebUI/TUI screenshots.

## Notes for upgrade

- **Worker API.** If you implemented the interface worker (`iface.Backend` /
  `ToolHost` in Go, `InterfaceWorker` / `Backend` in TS), move to
  `BaseWorker`: the worker itself is the handle, and it now provides `Request`
  and `OnEvent`. Existing `BaseWorker` users only gain methods.
- **Identity.** A project started on this build migrates its human worker to
  `user`; clients that keyed on the literal `webui` should read the roster.
- **Workspace state.** The mounted set lives in `params.mounts`; the snapshot's
  copy migrates on load.
