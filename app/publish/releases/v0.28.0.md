# niq v0.28.0

133 commits since v0.27.0: worker and bus control contracts converged with a mailbox runtime (plus the distributed skeleton), manual context compaction and tool-argument changes in the reason worker, split/file-preview/workspace views in the WebUI, and a bilingual architecture doc set.

## core / standalone

- Worker and bus control contracts converged: worker declaration/lifecycle controllers split, `workerctl` renamed to `lifecycle`, close-loop bus identity controller, `busctl` dual-write manager removed.
- `WorkerManifest` and the creation identity seed unified; ACL seeding moved into the bus identity module; creation transaction folded into `ControlPlane`.
- Mailbox runtime added for the local host; local worker controllers split into focused files.
- Credentials converge in gateway auth; ephemeral worker credentials held in memory.
- Gateway home layout settled: `gateway/inbound` (host role, incl. `auth/`), `gateway/outbound` (client role), with the existing migration moving old files over.

## distributed

- Mailbox-backed distributed runtime skeleton; `app/cluster` renamed to `app/distributed` (env prefixes, Helm naming, docs).

## reason worker

- Manual context compaction; compaction generation tags usage; preflight yields at the hard budget line; soft-budget reminder clarified and deduplicated.
- `request` tool: optional `timeout_ms` (one transient round timer from the longest synchronous timeout; async calls ignore it); `arguments` field renamed to `payload`; arguments validated before dispatch with clearer schema and error hints.
- Invalid tool calls emit a durable `reason.invalid_tool_call` event (rendered as failed cards in the WebUI).
- Diagnostics for empty/malformed tool arguments logged before transcript normalization; argument-error results include bounded raw arguments.
- `tracked_tools` (pending, parked/async, preempted) exposed in `worker.activity.status` / `worker.activity.changed`.

## webui

- Split layout: generic `SplitLayout`, worker detail as a pane view, per-pane back/forward history, view switching from pane header titles, split-open actions from context menus and the workspace header, other-pane fullscreen for replies/tables/diagrams/file preview.
- File preview: preview view reading through the local gateway, tabs, markdown fullscreen reader with text-size control, markdown code wrap toggle.
- Workspace view: mounts, branches, diff stats and child git repos; primary-mount marks; workspace branch in the sidebar header with click-to-copy.
- Talk/composer: slash commands with keyboard-aware popup selection, composer triggers, uploaded-file placeholder tokens, per-project drafts, timing-start picker, image lightbox transitions, 125% reading-size preset, collapsible long user inputs and reply actions.
- Timeline: per-delta re-render cuts, stream deltas kept out of the live-window trim, collapsed-timeline backfill with load-earlier control, history backfill on worker switch.
- Sidebar/activity: double-line rows with configurable aux info, activity popover with tracked tools and event click-through, group separators, faster worker polling while active/after send.
- Theme/controls: scheme preview from the theme manager, theme options with better inline-code contrast, unified context menus (native menu off on desktop), square corners and popup dismissal tweaks.

## tui

- Workspace tool cards (write/edit/read/bash/ls/grep/find/readImg/skills/mount/mode), restyled surfaces, brief digest and style submenu.
- Thinking traces fold to five rows; bash command previews capped; flush answer-text alignment.
- Theme palettes mirrored from the WebUI with matching ids and sidebar accents.

## desktop

- Development-mode checkmark syncs inside the View submenu; `about:srcdoc` iframes allowed for HTML preview; larger app icon mark (1.1x); native context menu disabled in favour of the WebUI's.

## docs

- Bilingual architecture set under `doc/architecture/` (overview, core, standalone + gateway, distributed, reason compaction); help docs moved to `doc/help/`.

## testing

- Credential device-flow test made deterministic (fixes the 10-minute CI timeout); conversation-stream e2e regression suites; e2e compaction budget paths; stub model context window raised.
