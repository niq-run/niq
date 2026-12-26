# niq v0.27.0

53 commits since v0.26.0: reason worker compaction and transcript guards, a WebUI streaming/theme/mobile/PWA pass, role-grouped home files, desktop fixes, and CI rework.

## reason worker

- Budget-graded compaction: rune-safe projection ladder with `ErrorContextLength` degradation; summarizer instructions stay in the system prompt while the previous summary and transcript are framed user data and never truncated.
- Structural transcript validation and repair (`ValidateAndRepair`) at restore, fold and send boundaries, plus shared provider wire guards for OpenAI / Anthropic / Responses.
- Retryable failures: `worker.retry` control event (validated per `retry_source`), persisted `lastAttempt`, 429 backoff delivered by the timer as a retry, and `retryable` on error `reason.response` / `reason.end`.
- Selectable context-window cap: `context_window` on provider switch, exposed as `context_window` / `context_window_cap` / `model_context_window` by `provider.current` and `provider.list` with a worker-detail slider.
- `helper.TruncateRunes` for rune-safe previews (events, MCP SSE snippets, history payloads, ACP tool args).

## webui

- Retry button on failed rounds and 429 rate-limit notices; reason boundaries and origin-scoped approvals.
- Streaming: smooth height growth and seamless completion, overlap fix, stable history paging, reveal deadlines/quotes/scroll pill; hide empty thinking blocks; italic hint for empty tool arguments; drop the reasoning-completed block.
- Fullscreen: unified square corners, content peek, streaming fades, sticky block headers, shared modifier state, immediate open with restored fade, quick-send in every surface, split-pane fullscreen and a split-open jump button.
- Diagrams: Pele renderer replaces Mermaid (lazy chunks, zoom/pan/reset, fullscreen, export menu for source/PNG/SVG/HTML) with KaTeX lazy-loaded; one 24px diagram toolbar.
- Tables: header-drag resizing and PNG copy/export; unified hover dropdown menus and hover previews for attachments.
- Themes: Hextech dark/light, Zaun, Piltover and VS Code 2026 schemes, per-scheme background images/textures and content transparency, independent sidebar accent, theme-manager drag reorder.
- Notification sounds: Web Audio chime with a bright/mellow/electronic picker; worker in brackets on the first line, summary on the second.
- Mobile: app shell sized from the visual viewport so the composer sits above the on-screen keyboard; touch-friendly dialogs; iOS standalone bottom gap fixed.
- PWA: manifest with 192/512/maskable icons and Apple touch icon, app icon as favicon; immersive status bar (`theme-color` / `color-scheme` synced, `black-translucent`, safe-area padding).
- ACL worker graph view (Cards/Graph, spring layout); saved views become editable presets with live edits; 40px Program rows and aligned detail header; immediate view switch with 150ms ghost fade.
- Sidebar: live row/group drag reorder, resident/temporary folds, split accent and transitions, memoized rows and less polling churn.
- SSE disconnect banner removed; chunks grouped by domain, Prism lazy-loaded, syntax themes cached.

## desktop

- Clipboard pasteboard read on the main thread.
- Notification sounds played by the WebUI (native alert-sound command removed).
- macOS compact chrome with native traffic-light positioning; restore all open windows on relaunch.
- Development mode is an app-wide toggle synced across windows.
- ACL fixes for the notification-sound and clipboard commands.

## home layout / store

- Home files grouped by gateway role (`gateway/host/*`, `gateway/client/*`, `common/webui/*`, `logs/`, `cache/`) with a one-time, destination-wins migration (`store.EnsureHomeLayout`).
- `origin_worker_id` event attribution stored/indexed and selectable via `role=origin`.

## ci

- macOS desktop build moved to `macos-26-intel` (standard x86_64 image; the universal bundle still builds both slices) in its own `desktop-macos` job; the release workflow builds its macOS bundle on the same image.
- macOS desktop now runs on push `main` and `workflow_dispatch` only — skipped on PRs, so a short hosted runner pool cannot redden a pull request.
- `workflow_dispatch` added; job-level `if` no longer touches `matrix.*` (which had invalidated the workflow).
