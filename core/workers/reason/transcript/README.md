# transcript — the context-construction algebra

`transcript` is where a reason worker's context gets built. The only cross-round
state of a reason node is "the workbench notes", and this package holds them: a
`Transcript` that folds lifecycle facts into a message list and renders it for
the next LLM round. It is provider-agnostic and knows no bus, no worker identity
and no IO — the reason worker translates its events into the sealed
`TranscriptPatch` variants declared here, then reads back messages. It imports
only `core/itfs/llm` and the dependency-free `core/kit/helper` tool-call
normalization; it is used by `core/workers/reason` (`BaseReasonWorker`).

## The shape — the interface and the patch algebra

A `Transcript` (transcript.go) exposes `Apply`, `Render`, `Snapshot`, `Mark`,
`EstimatedTokens`, `State` → `Restore`, and the fork pair `Fork` → `FoldHead`.
`Render` returns a copy; `Snapshot` returns `(messages, cursor, generation)` for
exactly one locked view; `Mark` returns the atomic `(cursor, generation)` pair
a round uses to validate its output anchor.

The inputs are a **sealed** sum type: `TranscriptPatch` is an unexported-method
interface, so the only variants are the seven declared in this package, one per
`Apply` call, applied in order:

| Variant | What it folds in |
|---|---|
| `InputPatch` | externally-sourced messages (user input, reminders, timeout/abort notices) |
| `AssistantOutputPatch` | a completed round's final message |
| `PartialOutputPatch` | content preserved from an interrupted round |
| `ToolPlaceholdersPatch` | `[pending]` tool_result entries for dispatched calls, in order |
| `ToolResultPatch` | replaces a placeholder with the resolved outcome (`Content`, `IsErr`) |
| `ToolParkedPatch` | replaces a placeholder for a call no longer awaited (`Cause`) |
| `LateResultPatch` | appends a contextualized user message for a late result on a parked call |

The pairing invariant is the thing the variants protect: a tool call and its
tool_result must stay adjacent. `ToolPlaceholdersPatch` inserts the placeholder
up front so a `ToolResultPatch` replaces it *in place* rather than appending a
second entry; a late result cannot be a second tool_result (providers reject
that), so `LateResultPatch` becomes a plain user message instead.

## AccumulateTranscript — apply, forks, and pairing

`AccumulateTranscript` (transcript_accumulate.go) is the default and currently
only implementation: a flat `[]llm.Message` with its own `sync.Mutex`. Every
method locks internally and never calls back into the worker, so the transcript
is never held across another lock.

**`Apply` always takes effect.** There is no edit state to buffer or drop an
input into: an input, a tool result, a round output and a park note all land
immediately, in arrival order. A live fork changes nothing about that — a fork
is a pure read, it pins nothing, and dropping one leaves no trace. `Apply`
trusts its sealed patches on purpose (it is the hot path); structural
validation happens at the boundaries below.

### The stable boundary

The only thing a fold must respect is **stability**: a message is stable when no
later `Apply` can change it. The sealed patch algebra makes that decidable — the
only writes ever owed against existing history are

1. an in-flight round inserting its output at the cursor it was built from
   (`AssistantOutputPatch` / `PartialOutputPatch` / `ToolPlaceholdersPatch`),
2. a tool result or park note replacing a `[pending]` placeholder.

Everything else appends. So `Fork(writeAt)` records

```
safe = min(writeAt, firstPendingPlaceholder)
```

(`writeAt` = the in-flight round's cursor, or -1 when the caller owes no
positional write). Pending placeholders always follow their own assistant, so
the scan that finds one is bounded by the current turn. A fold never cuts past
`safe`:

```
cut = min(tailCut(live, tailTokens), fork.Safe())
cut is snapped back so the retained tail never opens on an orphan tool_result
new = head + live[cut:]
new = ValidateAndRepair(new) + tool-call normalization   // the seam is re-checked
```

Three properties follow:

- **Nothing that can still change is folded** — the current turn, a pending
  result, and everything that arrived during the summary are kept verbatim.
- **Everything settled is foldable**, including the newest turn: a large input
  or a resolved large tool result that happens to be recent is *not* protected
  by being recent. (Protecting "the last turn" instead would deadlock: the
  model could not answer without the fold, and the turn would never settle.)
- **A stale fork does nothing.** If a rewrite landed in between, the generation
  no longer matches and the result is reported `Stale` and dropped.

Why the seal matters: stability is not a heuristic, it is an enumeration. A new
patch variant that rewrites history must extend the fence rule; the test suite
classifies every variant, so forgetting shows up as a failure.

A cut of 0 is a no-op: no bytes change and the generation does **not** advance,
so a warm prompt cache survives a compression that found nothing to fold.

`Render` and `Snapshot` return **copies**: a round's request must not observe a
tool result that lands while it is being serialized, and callers may read the
slice without the lock. `State` takes the lock for the same reason (a fold can
swap the slice concurrently).

Payload-bearing messages (`InputPatch`, tool results, late results) pass through
`limitMessageText`, which truncates text blocks over `DefaultMaxPayloadBytes`
(20 KiB, overridable with `WithMaxPayloadBytes`) on a rune boundary; the caller's
message is copied, never mutated. Model output (`AssistantOutputPatch`,
`PartialOutputPatch`) is applied verbatim.

## Structural validation and repair (`validate.go`)

The sealed patch algebra keeps the worker's own writes well-formed; a transcribed
snapshot can still be damaged (a legacy build, a partial write, a hand-edited
blob, a provider that echoed a duplicate id). `validate.go` defines the
**contract of a replayable transcript** and a pure, copy-on-write repairer that
runs at the boundaries:

```
role ∈ {system, user, assistant, tool_result}; no empty messages
empty tool_result → placeholder text
assistant tool_call: non-empty, globally unique id; exactly one immediately
  following tool_result per call, in call order; no orphan tool_result
```

`ValidateAndRepair(msgs) ([]llm.Message, RepairReport)` never mutates its input
slices/blocks. Repairs (each recorded in `RepairReport.Repaired` by kind and
input index):

| anomaly | repair |
|---|---|
| unknown role | **Fatal**: reported and kept out of the output (Restore fails) |
| empty user / assistant / system message | dropped (`empty_message_dropped`) |
| empty tool_result content | placeholder `[empty tool result]` (`empty_tool_result_filled`) |
| missing call id | assigned `niq_fix_<n>` (`missing_call_id_assigned`) |
| duplicate call id (same message or across turns) | later one renamed with its paired result (`duplicate_call_id_renamed`) |
| results out of call order (ids are a permutation) | reordered to call order (`tool_results_reordered`) |
| mismatched result ids | realigned positionally to the call id (`tool_result_id_realigned`) |
| call with no result | call block dropped; text/thinking kept (`missing_tool_result_dropped_call`) |
| orphan tool_result | converted to a user message naming it (`orphan_tool_result_converted`) |

`niq_fix_<n>` scanning reserves every id already in the input, so synthesized ids
cannot collide with existing or other synthesized ones. `RepairReport` carries
`Repaired` and `Fatal` slices plus `Clean()` / `Summary()` (counts per kind) for
logging; the send-time caller logs it with the trace id.

Where it runs:

- **`Restore`** — after JSON decode, before committing the state. Fatal errors
  fail the restore (corrupt state is not trusted); repairs are logged; the
  generation bumps so pre-restore forks are stale. Tool-call names/arguments are
  normalized on the restored copy (`NormalizeToolCallsCopy`).
- **`FoldHead`** — after `head + live[cut:]` is assembled, the seam is run
  through `PrepareRequestMessages`; a dangling tool_call opened by the new head
  or the cut boundary is stripped, an empty assistant is dropped, and an orphan
  result is converted. The repaired list is what becomes the live transcript.
- **Worker send copy** — `reason.prepareReasoning` calls
  `transcript.PrepareRequestMessages` on the snapshot copy (with a trace-tagged
  log); the live transcript is not rewritten by this repair.

`PrepareRequestMessages(msgs)` is the combined send-time normalization:
`ValidateAndRepair` followed by `helper.NormalizeToolCallsCopy` (replayable tool
names and JSON-object arguments). Both steps are copy-on-write.

The provider adapters do **not** call this package: their wire-only guard lives
in `core/kit/provider/internal/wireguard`, which normalizes wire shape without
reordering/pairing/ID ownership. That separation keeps the semantic contract
here and the wire contract there.

## Estimation and the retained tail

There is no tokenizer here (the transcript is provider-agnostic), so
`estimateMessageTokens` is a deterministic byte-driven heuristic: ~4 bytes/token
plus fixed per-message/per-block overhead, an image floor. `EstimatedTokens`
sums it over the messages; `EstimateText` and `EstimateByKind` reuse the same
constants, so a caller's `Kind` breakdown (`KindInput`, `KindAssistant`,
`KindThinking`, `KindToolCall`, `KindToolResult`) exactly partitions the budget
math. `TailTokensBudget(msgs, tailTokens)` selects the recent suffix a
compaction keeps, snapped backward so a tail never opens on an orphan
tool_result — a call and its results stay together even slightly over budget.

## Boundaries, the ladder, and a minimal sketch

It deliberately does **not** render the system prompt (that is the worker's
programs), choose compaction policy (the caller decides the head and the
budget), or produce exact token counts (heuristics only, never billing).
`PayloadToLlmContent` (content.go) converts only events carrying a structured
`"content"` array; plain-text events are the caller's.

```go
tr := transcript.NewAccumulateTranscript(transcript.WithMaxPayloadBytes(n))
tr.Apply(transcript.InputPatch{Messages: in})
tr.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
tr.Apply(transcript.ToolResultPatch{CallID: id, Name: name, Content: content})

f := tr.Fork(-1)                  // snapshot; -1 = no positional write owed
digest := summarize(f.Messages()) // off-transcript work; live writes keep landing
res := tr.FoldHead(f, []llm.Message{digestMessage(digest)}, budget)
// res.Applied / res.Stale / res.Cut / res.Kept

// Send-time normalisation of a snapshot copy (the worker does this in prepareReasoning):
msgs, report := transcript.PrepareRequestMessages(snapshotCopy)
if !report.Clean() { log.Printf("transcript repair: %s", report.Summary()) }
```

## Files

| File | Responsibility |
|---|---|
| `transcript.go` | package doc, the `Transcript` interface, `Fork` / `FoldResult`, the sealed `TranscriptPatch` variants, the pairing invariant |
| `transcript_accumulate.go` | `AccumulateTranscript`: `Apply`/`Render`/`Snapshot`/`Mark`/`EstimatedTokens`, `Fork`/`FoldHead` (stable-boundary fence + post-fold `PrepareRequestMessages`), payload truncation, `TailTokensBudget`, `State`/`Restore` (restore validation) |
| `validate.go` | the structural contract: `ValidateAndRepair`, `RepairReport` / issue kinds, `PrepareRequestMessages` (validator + tool-call normalization) |
| `estimate.go` | the token heuristic (`estimateMessageTokens`), `Kind`, `EstimateText`, `EstimateByKind` |
| `content.go` | `PayloadToLlmContent`: structured event `"content"` array → `llm.ContentBlock` (text / image / file note) |
| `*_test.go` | `content`, `estimate`, `transcript_accumulate` suites plus `validate_test.go` (repairs, fatal role, random-damage invariant property test, restore/fold seam) |
