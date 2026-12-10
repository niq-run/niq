# niq v0.22.1

This release is about what a worker is allowed to do and how it is told: thinking
effort became a runtime setting switched through `provider.switch`, the reason
tool surface got smaller (`run` retired, `request` gained an async option),
delegated sub-calls are now attributed to the caller that started them, and a
late tool result can no longer be silently dropped. Events are stamped in
milliseconds, so the WebUI shows real tool-call durations. Worker ids are just
addressable ids now, Unicode included. The WebUI kept its rework going: a
three-way theme, one form system, a grouped sidebar, a reworked picker, a shared
modal shell, a full-screen reader, mermaid diagrams and one segmented switch.
The desktop shell reopens at the size it was left.

87 commits since v0.21.0.

## Highlights

- **Thinking effort is a runtime setting.** A provider-neutral
  `ReasoningEffort` (minimal / low / medium / high, default medium) rides the
  existing `provider.switch` event instead of a separate one. The switch accepts
  `{provider, model}` and/or `{effort}`, an effort-only switch is valid, and the
  choice is durable through the worker's snapshot. The WebUI gained a dedicated
  model tab for the reason worker with an effort selector limited to the
  model's declared `reasoning_efforts`.
- **The reason tool surface got smaller.** `run` is retired; the program
  worker's run is reached through `request`, which can now be fire-and-forget
  for long tasks. `discover` takes a cap array, spawn parameters are served as
  structured `spawn.<type>` docs, and `instruction` / `goal` / `brief` /
  `keep_tail` are retired spawn parameters.
- **Delegated calls are attributed to their caller.** A program script's
  sub-calls used to be published as the program worker itself, so the bus
  checked the wrong ACL. Events now carry `delegator_id`, set from the
  bus-authenticated caller, and publish rights are the intersection of sender and
  delegator grants. Replies inherit the attribution, and a cold delegation map
  falls back to the persisted request row.
- **A late result is queued, not dropped.** An async completion (or a parked
  tool's real result) that lands mid-round used to be routed through
  `wakeIfIdle`, which does nothing during the LLM call; a text-only round then
  left it waiting for an unrelated event. It now marks a scheduled round that
  starts at the next genuine idle point.
- **Milliseconds.** The bus stamps events in Unix milliseconds, so a sub-second
  tool call shows its real duration instead of rounding to "within 1 second".
  Old second-based rows are normalized on read.
- **Worker ids are addressable ids.** The control plane rejects only what makes
  an id unaddressable (whitespace, path separators, `@`, control characters);
  Chinese and other non-ASCII names are legal and stored in hex-encoded state
  directories.
- **WebUI.** Three-way theme (auto / dark / light), one form system and one
  segmented switch, a grouped and foldable sidebar with a reworked worker
  picker, a shared modal shell, image references and a lightbox, mermaid
  diagrams with zoom, a full-screen reader with its own text size, and
  millisecond-aware timing on every card.
- **Desktop.** The window reopens at the logical size it was left at, capped to
  the current display.

## 1. Thinking effort

`llm` gains a canonical `ReasoningEffort` with parse and clamp helpers;
`Context.ReasoningEffort` is a pointer, so nil still means "send nothing". The
OpenAI and Responses adapters pass it as `reasoning_effort` / `reasoning.effort`;
Anthropic maps it to a thinking-token budget behind an explicit opt-in, raising
`max_tokens` and dropping `temperature` / `top_p`. `provider.json`'s `reasoning`
is a tri-state pointer: an undeclared model or provider is treated as
reasoning-capable so existing configs keep working, and `reasoning_efforts`
narrows the selectable subset. `spawn` accepts an optional `reasoning_effort`,
validated at startup.

The image-input gate is unchanged: an empty or unknown `input_types` list still
means "assume image-capable", and only an explicit non-image list disables it.

## 2. Reason, program and bus

- **`run` retired.** The tool is gone from the prompt and the tool list; the
  program worker's run is reached via `request`. The prompt now discourages
  wrapping a single call in a run.
- **Async request.** `request` takes an async option for fire-and-forget long
  tasks, so the caller is not held while the work continues.
- **Per-round timing.** `reason.response` carries `meta.duration_ms`,
  `ttft_ms` (when streamed) and `tool_calls` (0 = terminal round);
  `reason.thinking` carries its own span. The WebUI shows the round's wall clock
  and the thinking span, folds intermediate replies into the process run, and
  hangs the turn chip on the terminal reply; the TUI trails both blocks with
  their elapsed time.
- **Delegation.** `Event.DelegatorID` (with `ParentRequestID` and `TraceID`) is
  set by the program worker from the bus-authenticated `ToolCall.CallerID`,
  never from script input. The bus evaluates a delegated publish as the
  intersection of sender and delegator grants, so delegation can only shrink a
  worker's reach. The fields are persisted with an ALTER-based migration, and
  the worker-scoped filter matches `on_behalf` so the WebUI reaches them.
- **Reply attribution.** A reply echoes the delegation of the request it
  answers, fixing a delegated sub-call card that stayed pending forever. It
  stays ACL-exempt from the delegator's grant: attribution only, the answer is
  the responder's own action. When the in-memory map is cold, the request row is
  read back once by `request_id` and the cache is backfilled.
- **Late results.** `handleToolResult` now only sets a `scheduled` mark;
  `tryReason` launches the queued follow-up at the next idle point (not
  reasoning, no tool still awaited). If the round left tools pending or already
  set `needReason`, that resolution supersedes the queue entry; `handleAbort`
  clears the mark. A black-box e2e reproduces the orphan window and fails on the
  pre-fix code.
- **Skill discovery.** The workspace backend gains `SkillLister`: a backend
  lists the skills it can see in its own mounts, and the worker projects them as
  a `skills` tool. Discovery stays inside the worker's boundary, and skill use
  falls back to the ordinary read tool. The template mounts `~/.agents` but
  never creates it; external mounts are used when present and left absent
  otherwise.
- **Spawn metadata.** The host pre-validates spawn parameters and serves
  structured `spawn.<type>` docs; `ParamSpec` gained `Type`, `Required`,
  `Default` and `Group`. The peer schema is preloaded at start (prefix-stable and
  idempotent), and `discover` drops `detail` and accepts a cap array in both the
  Go and TS SDKs.

## 3. Events in milliseconds

The bus stamps milliseconds in `New`, the approval decision, `last_round_at` and
the TS SDK's `createEvent`. Everything that formats a stamp moved with it,
including history's `since`, which still accepts a seconds value because a model
computing `date +%s` will hand one over. Rows already on disk keep their
seconds: `NormalizeTimestamp` lifts anything below `1e11` as it comes off disk,
and the two eras are cleanly separable by magnitude (seconds only reach that
line in the year 5138). Filtering and paging stay on the raw column and remain
correct across the seam, since old rows are always the smaller, older ones.

The WebUI reads a duration off the two event stamps instead of the clock, so a
row paged in from history is as exact as one watched live. The mount-time refs,
the "is this card fresh" heuristic and the same-second abstention are gone.

## 4. Worker ids and state directories

An id only has to work as a bus identity and an event map key, so the control
plane now rejects just whitespace, path separators, `@` and control characters,
plus the two relative-path names. `helper.DirName` keeps a path-safe id as-is
(existing state directories keep working) and hex-encodes anything else behind a
`%` prefix; `helper.DirID` inverts it. State, activity and process
log/state directories use it, and `LoadAll` recovers the id. This replaces
`SafeName` alone, which folded different ids onto one directory name.

## 5. WebUI

- **Theme.** The theme row is a mode, not a boolean: auto / dark / light, where
  auto follows the OS live and each pinned mode ignores it. All three persist.
  The palette was reworked around one surface story: panels, menus and the
  sidebar share a tone, floating layers step above it, and the segmented switch
  has its own track with a selected slot that recedes in both themes.
- **Sidebar.** The view popover holds one grouping choice (none / workspace /
  tag) and the selection mode; groups fold, drag-reorder and keep their fold.
  Worker rows keep a hover band under their menu, unbound units get a trailing
  group, and free-text search moved to a magnifier beside the create action.
  Resident mode's plus opens the unit creator directly.
- **Controls.** One `SegmentedControl` covers every pick-one group, and
  `ChoicePills` / `FontSizeChoices` are thin spellings of it. Every dialog
  renders through one modal shell with a pinned header and footer and an escape
  stack. Floating surfaces share an 8px corner and a single panel material.
- **Talk.** Images render as a fixed-height strip that opens a lightbox with a
  counter and keyboard paging; pasted or attached images drop a numbered
  reference into the composer. Cmd/Ctrl+wheel resizes reply text, the
  full-screen reader has its own multiplier and size control, and Cmd+click
  opens a reply full screen. Tool cards show live and final durations in
  milliseconds.
- **Detail and providers.** A reason worker's model and provider config moved
  to a dedicated model tab with an effort selector and per-model capability
  display. The provider page is calmer: editor tabs and Save in the header, an
  identity header per card, grouped sections, hairline-separated model rows and
  capabilities behind Configure. Projects put import and new behind dialogs.
- **Diagrams and forms.** Mermaid blocks render lazily with zoom, pan and full
  screen; tag fields are chip inputs with suggestions from existing tags.

## 6. Desktop

The window's logical size is written to `window.json` in the app config dir on
hide and on exit, then restored on open, capped to the current display and
floored at the minimum.

## 7. Docs, migrations and SDK

- The `using-niq` playbook is aligned with the current tool surface (discover
  cap array, `spawn.<type>`, `niq/webui`).
- `migrate` drops the retired spawn params (`goal`, `brief`, `instruction`,
  `keep_tail`) on conversion; live params such as `provider` and mounts come
  through.
- The TypeScript SDK is 0.12.0: `discover` drops `detail` and `cap` accepts an
  array.

## Verification

`go build ./...`, `go vet ./...` and `go test ./...` pass on the release commit.
