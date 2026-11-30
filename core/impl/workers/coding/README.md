# coding — the coding reason worker

`coding` is a reason-family worker that runs **parallel to** the generic reason
worker: same shared mechanism (`core/impl/workers/reason` — the reasoning round, budget,
tool dispatch, system-prompt rendering, lifecycle), its own composition and
policy for coding work.

**The tool surface is the reason worker's, unchanged:** `message`, `request`,
`run`. There is no PTC tool-mode branch any more; a coding agent receives events
exactly like any reason worker, and the programmatic path is a script it chooses
to run, not a narrowed tool list.

What coding adds is context and policy:

## 1. Workspace and project seeds

At construction, coding seeds the transcript (messages, not system prompt) with:

- **the bound workspace's guide and its full capability schemas** when
  `workspace` is set — tool names, path boundary, controls, and the JSON Schema
  for every tool, so the model does not spend its first rounds discovering what
  it was given;
- **the project's `AGENT.md`** when `cwd` is set (`AGENTS.md` is accepted as the
  common alternative spelling) — directory conventions, build/test commands and
  caveats. Missing or empty: silently skipped.

Both are working material and may be compacted; the model can re-read the files
if they age out.

## 2. Compaction keeps the coding working set

The summarizer directive is the caller's override (or the default) **plus** a
coding addendum that makes a compacted transcript preserve:

- the exact list of files already created/edited (absolute paths) and what
  changed in each;
- the current task state and next step;
- failed commands/tests and why.

The addendum is appended after the override, so a custom `compact_directive`
cannot silently drop it.

> Follow-up (not implemented yet): track the edited-file set programmatically
> (from the worker's own write/edit calls) and re-inject it as a pinned note,
> instead of relying on the summarizer to keep it.

## 3. Self-description and label

Coding enables `allow_label_update` on the base reason worker, so
`worker.readme.update` can write:

- `whoami` / `focus` — runtime identity state (snapshot), rendered as
  `worker.readme` and used for the presence description;
- `label` — the declaration's display name, through `PatchConfig` (the
  assembly's control plane). Without a declaration store the update reports
  that the label was not persisted.

A task-oriented coding worker should refresh `whoami` / `focus` / `label` so the
user can find the task in the worker list.

## Composition

`NewWorker(Config)` assembles a `reason.BaseReasonWorker` with
`DefaultToolListBuilder`, the coding compaction directive, the workspace /
`AGENT.md` transcript seeds, and the shared reason-family toolkit
(`reasonworkers.RegisterDefaultExtensions` — message / request /
context.compress / program.*).

Registered as worker type **`coding`**; params of interest:

| Param | Meaning |
|---|---|
| `workspace` | workspace worker id to bind (its guide is seeded) |
| `cwd` | project directory; `AGENT.md` / `AGENTS.md` is read from it |
| `whoami` / `focus` | seed for `worker.readme` |

Everything else (`provider` / `model` / `budget_*` / `tail_tokens` /
`compact_directive` / `goal` / `brief` / `publish` / `subscriptions` /
`programs`) is shared with the generic reason worker.

## Files

| File | Responsibility |
|---|---|
| `worker.go` | `Config` + `NewWorker` + the compaction addendum + the workspace / `AGENT.md` transcript seeds |
| `worker_test.go` | tool-surface alignment, compaction addendum, seeds, label toggle |
