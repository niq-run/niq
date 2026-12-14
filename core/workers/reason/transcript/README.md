# transcript — the context-construction algebra

`transcript` is where a reason worker's context gets built. The only cross-round
state of a reason node is "the workbench notes", and this package holds them: a
`Transcript` that folds lifecycle facts into a message list and renders it for
the next LLM round. It is provider-agnostic and knows no bus, no worker identity
and no IO — the reason worker translates its events into the sealed
`TranscriptPatch` variants declared here, then reads back messages. It is used by
`core/workers/reason` (`BaseReasonWorker`) and, via the declared family edge, by
`core/workers/coding`.

## The shape — the interface and the patch algebra

A `Transcript` (transcript.go) exposes `Apply`, `Render`, `EstimatedTokens`,
`State`/`Restore`, and the fork pair `Fork` / `FoldHead`. The inputs are a
**sealed** sum type: `TranscriptPatch` is an unexported-method interface, so the
only variants are the seven declared in this package, one per `Apply` call,
applied in order:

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
is a pure read, it pins nothing, and dropping one leaves no trace.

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

`sanitizeDanglingToolCalls` runs at fold time and is copy-on-write: it drops
`tool_calls` blocks whose result did not survive the cut, so the rendered
transcript never violates the provider's assistant↔tool pairing rule.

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
`"content"` array; plain-text events are the caller's. It imports only
`core/itfs/llm`, in the `workers` layer.

```go
tr := transcript.NewAccumulateTranscript(transcript.WithMaxPayloadBytes(n))
tr.Apply(transcript.InputPatch{Messages: in})
tr.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
tr.Apply(transcript.ToolResultPatch{CallID: id, Name: name, Content: content})

f := tr.Fork(-1)                  // snapshot; -1 = no positional write owed
digest := summarize(f.Messages()) // off-transcript work; live writes keep landing
res := tr.FoldHead(f, []llm.Message{digestMessage(digest)}, budget)
// res.Applied / res.Stale / res.Cut / res.Kept
```

## Files

| File | Responsibility |
|---|---|
| `transcript.go` | package doc, the `Transcript` interface, `Fork` / `FoldResult`, the sealed `TranscriptPatch` variants, the pairing invariant |
| `transcript_accumulate.go` | `AccumulateTranscript`: `Apply`/`Render`/`EstimatedTokens`, `Fork`/`FoldHead` (stable-boundary fence), payload truncation, `TailTokensBudget`, `State`/`Restore` |
| `estimate.go` | the token heuristic (`estimateMessageTokens`), `Kind`, `EstimateText`, `EstimateByKind` |
| `content.go` | `PayloadToLlmContent`: structured event `"content"` array → `llm.ContentBlock` (text / image / file note) |
| `*_test.go` | `content`, `estimate`, and `transcript_accumulate` suites pinning the behaviors above |
