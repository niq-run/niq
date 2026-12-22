# niq v0.26.0

A foundational release for workers and the desktop client. Approvals, credential
prompts and MCP human-in-the-loop requests now share one elicitation protocol;
a new `credential` builtin worker handles token and OAuth acquisition; the MCP
worker gains dual-era protocol support, events and per-server auth. The WebUI
gets project-scoped configuration, richer worker forms, saved views and a
sizable Mermaid upgrade, while the desktop shell adds a gateway manager, Dock
menus and project-aware window titles. The TUI and theme system get another
round of polish, and the CI gate drops its redundant macOS matrix jobs.

98 commits since v0.25.0.

## Highlights

- **Unified elicitations.** One protocol (`core/itfs/elicitation`) now covers
  decision, form and URL prompts for approvals, credential entry and MCP
  server elicitations. The human inbox lives in the user worker; workspace/MCP
  approvals and credential prompts use `elicitation.request / response /
  dismiss`, with durable approvals checkpointed and credential prompts kept
  memory-only.
- **Credential worker.** New builtin `credential` worker acquires tokens and
  OAuth credentials on demand (RFC 8628 device flow and client credentials),
  stores structured `niq.secret.v1` envelopes, refreshes tokens in place, and
  never puts raw secret material on the bus. The shared vault migrates to the
  structured schema at startup.
- **MCP worker upgrades.** Dual-era MCP client (stateless `2026-07-28` with
  fallback to the legacy `initialize` handshake), poll-based MCP Events
  subscriptions, elicitation approval bridging with a configurable approver,
  per-server auth via the credential worker, config validation and expanded
  docs/tests.
- **Builtins and reason.** `host`, `directory`, `history`, `timer` and
  `program` are injected directly into the assembly with code-owned ACLs;
  the coding worker is merged into `reason`; workspace mount is a base reason
  capability. Legacy projects, identities and templates migrate cleanly.
- **Project-scoped WebUI configuration.** Worker filters, talk split state,
  theme, language, input modes, target memory, sidebar views/prefs, worker
  order/sleep and saved server-side files are isolated per project and reload
  when switching projects in the SPA.
- **WebUI workflow polish.** Worker creation/detail forms, JSON import and
  clipboard prefill, saved views and view editor, MCP form improvements,
  single-select defaults, command palette, keyboard focus model, and a
  long-list dropdown scroll fix.
- **Mermaid.** Copy diagram as PNG, fullscreen shortcuts (`f` fit, `r` reset),
  Cmd/Ctrl+click fullscreen, a project-scoped wheel-zoom mode (wheel zooms,
  Cmd/Ctrl+wheel pans, Shift+wheel scrolls horizontally), and native SVG
  labels for reliable WebKit rasterization.
- **Desktop shell.** Gateway manager with token-cookie auth, per-window Vite
  dev-mode toggle, bilingual menus, macOS Dock window list, project-aware
  window titles, last-project restore and external link/history shortcuts.
- **TUI.** Talk-partner-scoped transcript, worker mention chips, stop and
  process folding, ex-command support and terminal theme/color updates.

## Workers, core and storage

- **Elicitations and approvals.** Added `core/itfs/elicitation`; moved the
  inbox out of `BaseWorker` into the user worker; migrated workspace/MCP
  approvals and credential token/OAuth prompts onto the unified event surface;
  compatibility v6 upgrades default workspace/MCP grants from approval events
  to `elicitation.request`. Legacy approval API views are projected from the
  unified inbox.
- **Credential broker.** New `core/workers/credential` with token prompts,
  device authorization, client credentials, refresh-token rotation and
  single-flight refresh; shared secret store uses `niq.secret.v1` envelopes
  with a startup vault migration and redacted prompt payloads.
- **MCP.** Dual-era client negotiation, server metadata (`protocol_version`,
  `server_info`), MCP Events list/subscribe/unsubscribe/subscriptions with
  cursors, dedup and backoff, elicitation approver handoff, auth config and
  credential resolution, and a large increase in unit/integration coverage.
- **Direct builtins.** The assembler injects fixed builtins with code-owned
  identities; compatibility v5 retires legacy declarations from projects and
  templates while preserving state directories. Added direct-builtin tests and
  read-only roster handling.
- **Reason/workspace.** Merged `coding` into `reason` (schema v3 migration),
  made workspace attach/detach a base reason capability, restored lazy state
  before transient state queries, and added context-status/workspace-ledger
  coverage.
- **Gateway/storage.** Generic WebUI storage API for themes, views and
  backgrounds, credential prompt API updates, bus/server route changes, UI
  asset serving updates and migration tests.

## WebUI

- **Themes and surfaces.** Unified popup shadows, global background image,
  per-scheme enable switch, scheme ordering, custom scheme CSS, theme manager
  with edit/restore, searchable/scrollable scheme picker, many new/refined
  schemes (Classic, Carbon, Monokai, Cobalt2, Ayu, One, Gruvbox, DesertEx,
  GitHub, Dracula, Nord, Tokyo Night, Catppuccin, Rosé Pine, Terminal,
  niq CRT), accent foreground contrast and translucent surface controls.
- **Architecture and shell.** Components grouped by feature with shared UI
  primitives; unified `PopupMenu`; command palette, shortcut help, Vim-style
  ex command line and explicit keyboard focus ownership; adaptive/resizable
  workspace and program pickers; refreshed onboarding with provider discovery.
- **Talk and composer.** Mentions as references, explicit targets, placeholder
  chips, single-select addressing, response quotes, Vim command line, context
  usage ring/report, usage metadata folding, responsive model labels, split
  view alignment, fullscreen reader live working/unread status and history
  navigation.
- **Workers and MCP.** Worker creation/detail forms, split create button, JSON
  import and clipboard prefill, tag editor, placement terminology
  (`内置 / 托管进程 / 外部进程`), type colors, model picker, MCP shared card
  header, header-key suggestions and protocol note.
- **Sidebar and saved views.** Saved views, editor/quick custom views,
  default single-select mode (task and resident presets force single-select),
  project-scoped prefs and fixed filter/split leakage across projects.
- **Mermaid.** PNG copy with theme background and padding, fullscreen `f`/`r`
  shortcuts, Cmd/Ctrl+click fullscreen, Cmd-hover highlight confined to the
  diagram, wheel-zoom mode, and native SVG labels for WebKit-safe export.
- **Fixes.** Long model dropdowns no longer jitter or snap back on wheel
  scroll; nested dropdown placement and sizing fixed; split send/mode seam
  stays 1px across theme switches; scroll-to-bottom breathing survives theme
  changes.

## Desktop shell (Tauri)

- Gateway manager for adding, editing, deleting and switching gateways, with
  token cookies and remote probing.
- One instance per window; bilingual shell; menu event handling fixed so the
  dev-mode toggle sticks.
- View menu toggles each window between gateway WebUI and local Vite server.
- macOS: external links open in the system browser; `⌘[`/`⌘]` walk webview
  history; Dock menu lists open windows (click to focus/unminimize); native
  window title follows the open project; last project restores after relaunch.
- Release bundling/universal macOS validation updated and covered by local
  verification.

## TUI

- Transcript scoped to talk partners with housekeeping events dropped.
- Worker mention chips, stop action and brief process folding.
- Ex-command/keymap updates, terminal color/theme support and expanded tests.
- Updated for unified elicitations and the coding-to-reason migration.

## Compatibility and migration

- Project compatibility migrations v3 (`coding` → `reason`), v5 (direct
  builtins retired from manifests/templates), v6 (default grants moved to
  `elicitation.request`).
- Shared vault migrates legacy raw-string entries to structured `niq.secret.v1`
  envelopes.
- WebUI persisted configuration is now scoped per project; old unscoped keys
  are intentionally ignored to prevent cross-project leakage.
- CI now runs Go tests and e2e once on Ubuntu, keeps desktop builds on all
  three OSes, and cross-compiles both Darwin architectures.
