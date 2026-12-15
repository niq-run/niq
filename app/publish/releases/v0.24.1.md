# niq v0.24.1

A small patch on v0.24.0. A round cut short by the output-token limit now says
so when it fails a tool call, instead of blaming the model's JSON, and the WebUI
moved to Mermaid 12, which fixes the low-severity KaTeX advisory reached through
it.

4 commits since v0.24.0.

## Highlights

- **Truncated rounds fail honestly.** When a provider stops a round at the
  output-token limit (`stop_reason` `length` / `max_tokens`), every tool call in
  it is checked before dispatch. A call whose arguments finished is dispatched
  as usual; a call whose arguments were cut mid-JSON now fails with a
  `tool_result` that names the real cause — the token limit — and asks for a
  smaller payload, instead of the generic "invalid JSON" that invites the same
  oversized payload again.
- **Mermaid 12.** The WebUI's diagram renderer moved from Mermaid 11.17.2 to
  12.4.1, and with it KaTeX from 0.16.47 to 0.18.11, closing
  GHSA-238p-pmpm-9mq7. The renderer's pre-12 defaults (`layout: dagre`,
  `look: classic`) are pinned, so existing diagrams keep the layout and line
  style the app was built against; the theme choice is unchanged.

## Reason

`finishReasoning` now runs the truncation check on the raw model output it
already collected for dispatch, before `NormalizeToolCalls` can rewrite a bad
argument string to `{}` and make it look complete. The check is per call, not
per round, so a `max_tokens` round that emitted one complete call and one cut
call still executes the complete one.

## WebUI

- `mermaid` 12.4.1, `katex` 0.18.11. KaTeX is only reached through Mermaid, so
  the upgrade fixes the advisory on the dependency line upstream itself uses
  rather than forcing a version through an override.
- `MermaidBlock` pins `layout: 'dagre'` and `look: 'classic'` next to the theme
  it already chose. Mermaid 12 changed both unconfigured defaults (ELK, `neo`),
  and pinning them is what keeps existing flowcharts from silently redrawing.
- `dist` is rebuilt in the release commit.

## Notes for upgrade

- Mermaid 12 is an ES2024 build: the desktop webview and browsers need Safari
  17.4+ (macOS 14.4+). Vite transpiles the syntax for the bundle, but the
  runtime floor does move.
- Nothing to configure. Diagram source, themes and the render path are
  unchanged; a diagram that renders in v0.24.0 renders the same here.

## Verification

- `go build ./...`, `go vet ./...`, `go test ./core/...` on the release commit.
- `make webui` (type check plus Vite build) passes, and rebuilding produces no
  change against the committed `dist`.
- Checked in a live gateway against the `test` project: a flowchart with a
  subgraph and a `$$E = mc^2$$` node label rendered with KaTeX, alongside a
  sequence diagram, with no console or `mermaid.render` errors.
