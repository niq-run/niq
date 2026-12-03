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
`State`/`Restore`, and the edit trio `BeginEdit` / `Commit` / `AbortEdit`. The
inputs are a **sealed** sum type: `TranscriptPatch` is an unexported-method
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

## AccumulateTranscript — apply, buffering, and pairing

`AccumulateTranscript` (transcript_accumulate.go) is the default and currently
only implementation: a flat `[]llm.Message` with its own `sync.Mutex`. Every
method locks internally and never calls back into the worker, so the transcript
is never held across another lock.

The interesting part is the edit window. `BeginEdit` sets `editing` and returns a
snapshot, then releases the lock; the caller computes off-transcript (e.g. an
LLM summary). During that window `Apply` does not mutate: `InputPatch` and
`LateResultPatch` are the only variants buffered into `pendingInput` (they are
append-only and must survive the overwrite); all other variants are stale
lifecycle actions and are dropped. `Commit(head, tail)` rewrites to
`head + tail + buffered`, then `sanitizeDanglingToolCalls` strips tool_call
blocks whose result did not survive. `AbortEdit` clears the editing flag but
keeps `pendingInput`, so a later commit still merges it. `Commit` returns false
when no edit was in progress.

Payload-bearing messages (`InputPatch`, tool results, late results) pass through
`limitMessageText`, which truncates text blocks over `DefaultMaxPayloadBytes`
(20 KiB, overridable with `WithMaxPayloadBytes`) on a rune boundary; the caller's
message is copied, never mutated. Model output (`AssistantOutputPatch`,
`PartialOutputPatch`) is applied verbatim.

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
programs), choose compaction policy (the caller decides head and tail), or
produce exact token counts (heuristics only, never billing). `PayloadToLlmContent`
(content.go) converts only events carrying a structured `"content"` array; plain-text
events are the caller's. It imports only `core/itfs/llm`, in the `workers` layer.

```go
tr := transcript.NewAccumulateTranscript(transcript.WithMaxPayloadBytes(n))
tr.Apply(transcript.InputPatch{Messages: in})
tr.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
tr.Apply(transcript.ToolResultPatch{CallID: id, Name: name, Content: content})

snap := tr.BeginEdit()                       // snapshot, lock released
digest := summarize(snap)                    // off-transcript work
tail := transcript.TailTokensBudget(snap, budget)
tr.Commit([]llm.Message{digestMessage(digest)}, tail) // or tr.AbortEdit()
```

## Files

| File | Responsibility |
|---|---|
| `transcript.go` | package doc, the `Transcript` interface, the sealed `TranscriptPatch` variants, the pairing invariant |
| `transcript_accumulate.go` | `AccumulateTranscript`: `Apply`/`Render`/`EstimatedTokens`, begin/commit/abort buffering, payload truncation, `TailTokensBudget`, `State`/`Restore` |
| `estimate.go` | the token heuristic (`estimateMessageTokens`), `Kind`, `EstimateText`, `EstimateByKind` |
| `content.go` | `PayloadToLlmContent`: structured event `"content"` array → `llm.ContentBlock` (text / image / file note) |
| `*_test.go` | `content`, `estimate`, and `transcript_accumulate` suites pinning the behaviors above |
