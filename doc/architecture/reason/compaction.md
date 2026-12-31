# Reason worker context compaction architecture

**English** · [简体中文](compaction.zh-CN.md)

> Status: as-built (2026-12-31). Covers `core/workers/reason`.
>
> Code map: `reason.go`, `compactor.go`, `compaction.go`, `defaults.go`, `capability.go`, `contextstatus.go`, `activity.go`, `transcript/`.
> Runtime details and invariants also live in [`core/workers/reason/README.md`](../../../core/workers/reason/README.md).

---

## 1. Scope and goals

Reason worker compaction folds older transcript history into a digest while retaining a recent tail, so the worker can keep working without exceeding the model window.

Design goals:

1. **Side compaction**: summarization runs off-transcript. The live transcript keeps accepting inputs, tool results, and round outputs during compaction; the fold preserves concurrent events by pinning a safe prefix.
2. **One entry point**: every trigger (model tool, soft/hard budget, preflight, overflow, manual) converges on a self-addressed `context.compress` event handled by `handleContextOp`.
3. **Single flight**: at most one compaction flight per worker. Other triggers can only join or be refused; summaries never run concurrently.
4. **Recoverable and observable**: every result has an explicit outcome (applied / stale / skipped / failed), completion notes, events, and logs.
5. **Controlled blocking yield**: when a request cannot safely be sent, the round yields with `attemptCompacting` and resumes on the compaction completion wake. Ordinary side compaction allows other work to continue.
6. **Generation isolation**: recorded usage carries the compaction generation that produced it, so pre-compaction usage cannot trigger another compaction after a fold.

Core invariants:

- The transcript is never frozen during compaction; summarization runs without holding `w.mu`.
- A fold only touches a safe prefix: `safe = min(in-flight round cursor, first pending placeholder)`.
- A stale fork (generation mismatch) yields `Stale` and changes nothing.
- A no-op fold (`cut = 0`) changes no bytes and does not advance the transcript generation, preserving the prompt cache.
- Compaction only enters through `context.compress`; the reason travels in the event payload.
- Automatic compaction cannot retry forever: consecutive failures enter a backoff window.

---

## 2. Overall architecture diagram

```mermaid
flowchart TD
  subgraph TG["Triggers"]
    SOFT["soft budget 85%<br/>handleContextBudget<br/>remind once per crossing"]
    HARD["hard budget 97%<br/>handleContextBudget<br/>reason = budget"]
    PHARD["preflight hard budget<br/>prepareReasoning<br/>same-gen usage reaches hard"]
    PFIT["preflight window overflow<br/>contextPreflightLocked<br/>over + shrinkable"]
    OVER["Provider ErrorContextLength<br/>overflow"]
    MODEL["model calls context_compress tool"]
    MANUAL["manual or API context.compress<br/>reason = manual"]
  end

  subgraph SCHED["Scheduling gate"]
    GATE["tryReason gate<br/>restored=true<br/>not reasoning<br/>unhandled or urgent<br/>urgent or tools resolved<br/>preload done"]
    PREP["prepareReasoning<br/>snapshot transcript<br/>roundGen / roundCompactionGen<br/>clearUnhandled<br/>build request + breakdown"]
    SEND["send LLM request"]
    FINISH["finishReasoning<br/>record usage + budget decision"]
    YIELD["end round attemptCompacting<br/>no LLM request sent"]
    ERR["end with error"]
  end

  GATE -->|open a round| PREP
  PREP --> PHARD
  PHARD -->|hit, end round| YIELD
  PHARD -->|miss| PFIT
  PFIT -->|over and shrinkable| YIELD
  PFIT -->|over and unshrinkable| ERR
  PFIT -->|sendable| SEND
  SEND --> FINISH

  FINISH --> USAGE["record usage<br/>lastUsageTokens = input + output<br/>lastUsageCompactionGen = roundCompactionGen"]
  USAGE --> GENCHK{"roundCompactionGen<br/>equals compactionGen"}
  GENCHK -->|no, fold happened mid-round| IGNORE["keep usage but skip budget actions"]
  GENCHK -->|yes| RATIO{"usage / window"}
  RATIO -->|soft and not reminded| SOFT
  RATIO -->|hard| HARD
  RATIO -->|below threshold or reminded| NORMAL["normal end"]

  SOFT -->|advisory note plus enqueue| GATE

  subgraph CTX["context.compress event"]
    EMIT["handleContextOp<br/>directive = base + caller focus + hints"]
    BEGIN{"beginCompactionLocked"}
    JOIN["flight exists, join<br/>model gets already-running ack<br/>auto writes joined note"]
    REFUSE["backoff refusal<br/>model gets unavailable ack and enqueue<br/>preflight or overflow gets fatal"]
    START["start the only flight<br/>compaction req + fork<br/>fork at writeAt = round cursor fence<br/>go runCompaction"]
  end

  YIELD --> EMIT
  HARD --> EMIT
  OVER --> EMIT
  MODEL --> EMIT
  MANUAL --> EMIT

  EMIT --> BEGIN
  BEGIN -->|flight exists| JOIN
  BEGIN -->|in failure backoff| REFUSE
  BEGIN -->|idle| START

  subgraph BG["background compaction flight, at most one"]
    FORK["Fork read-only snapshot<br/>safe = min round cursor and pending placeholder"]
    PROJ["projection ladder<br/>full -> trimmed -> tight -> minimal -> emergency<br/>trim tool_result / tool_args / text"]
    SUMM["summarizer LLM<br/>system preamble + directive<br/>user previous_summary + transcript"]
    FOLD["foldCompactedTranscript<br/>FoldHead safe prefix<br/>digest + workspace guides + tailTokens"]
    OUT{"outcome"}
    FORK --> PROJ --> SUMM --> FOLD --> OUT
  end

  START --> FORK

  OUT -->|applied| APPLIED["applied<br/>cut / kept / projection<br/>transcript gen++<br/>compactionGen++<br/>failures = 0"]
  OUT -->|stale| STALE["stale note<br/>discard result, no wake"]
  OUT -->|skipped| SKIP["skipped note<br/>fatal for preflight or overflow"]
  OUT -->|failed timeout panic| FAILED["failed note<br/>failures++ and backoff<br/>fatal for preflight or overflow"]

  APPLIED --> FINC["finishCompaction<br/>clear flight + write notes<br/>update success/failure ledger"]
  STALE --> FINC
  SKIP --> FINC
  FAILED --> FINC

  FINC --> WAKE{"out.wake and not suppressWake<br/>and ctx alive"}
  WAKE -->|yes, enqueue then tryReason| GATE
  WAKE -->|no, stay idle| IDLE["idle"]

  subgraph FACTS["worker.activity.status / changed - facts only"]
    ACT["compacting<br/>reasoning<br/>pending_tools / tracked_tools<br/>unhandled / urgent<br/>rate_limit_pending / remaining"]
  end

  START -.-> ACT
  FINC -.-> ACT
  GATE -.-> ACT
```

---

## 3. State model

Compaction state is protected by `w.mu` (the transcript is independently concurrency-safe).

| State | Owner | Meaning |
|---|---|---|
| `contextWindow` | BaseReasonWorker | effective window of the active model; 0 disables budget checks |
| `budgetSoft` / `budgetHard` | BaseReasonWorker | soft/hard ratios; defaults 0.85 / 0.97 |
| `tailTokens` | BaseReasonWorker | recent-tail budget retained after compaction |
| `lastUsageTokens` | BaseReasonWorker | latest provider usage (Input + Output) |
| `lastUsageCompactionGen` | BaseReasonWorker | compaction generation of the request that produced that usage |
| `budgetReminded` | BaseReasonWorker | whether the soft reminder was already emitted in this crossing |
| `contextUsage` | BaseReasonWorker | full accounting of the last completed round (snapshotted, used by `context.status`) |
| `roundGen` | roundState | transcript generation at request snapshot time |
| `roundCompactionGen` | roundState | compaction generation at request snapshot time |
| `roundCursor` / `roundAnchor` | roundState | insertion anchor for the round output |
| `compaction` | compactionState | in-flight flight; nil means none |
| `compactionFailures` | compactionState | consecutive failure count |
| `compactionCooldown` | compactionState | failure-backoff deadline |
| `compactionGen` | compactionState | compaction generation; increments on every applied fold |
| `lastAttempt` | roundState | outcome of the latest attempt; yields set `compacting` |
| `ActivityFacts.Compacting` | ActivityFacts | read-only fact `compaction != nil` |

The in-flight `compaction` flight itself is not persisted: a process restart does not resume an in-flight summary. Transcript and `contextUsage` follow normal snapshot restore.

---

## 4. Trigger paths

| Trigger | Location | `context.compress` reason | End/failure behavior |
|---|---|---|---|
| soft budget ≥ 0.85 | `handleContextBudget` after a round | model later calls `context_compress` | see §4.1 |
| hard budget ≥ 0.97 | `handleContextBudget` after a round | `budget` | automatic path; does not abort the current round |
| preflight hard budget | `prepareReasoning` before send | `preflight` | round ends `attemptCompacting`, no request sent |
| preflight window overflow | `prepareReasoning` before send | `preflight` | same; unshrinkable becomes a fatal error |
| provider `ErrorContextLength` | stream/overflow path | `overflow` | round ends `reason.end(compacting)`, not an error |
| model `context_compress` tool | `handleToolCalls` capability | `model` | tool call acked; model path wakes on outcome |
| manual / API `context.compress` | external event | `manual` | compact only, no extra round wake |

### 4.1 Soft budget (0.85)

When `ratio >= budgetSoft` and `!budgetReminded`, `handleContextBudget`:

- sets `budgetReminded = true`;
- appends one `RoleUser` system note as the final transcript write of the round (after assistant tool_call and placeholders, preserving pairing);
- calls `enqueue()` so the model gets a round to see it;
- clears `budgetReminded` when usage drops below soft.

Current note text:

```text
[system] Context usage is at 85% of the model window (X/Y tokens), at or above the soft compaction threshold. Recommended: compact older history before continuing by calling the context_compress tool. To perform compression, call context_compress with {} (or {"directive":"..."} to specify what the summary must preserve). A plain-text acknowledgement does not reduce context and will end the turn without compressing.
```

It is advisory and spells out the exact tool invocation and the consequence of a text-only acknowledgement.

### 4.2 Hard budget (0.97)

Usage is gated by the generation rules in §8. When `ratio >= budgetHard`:

- if `w.compaction != nil`: log and return; do not emit a duplicate `context.compress`;
- otherwise clear `budgetReminded` and call `invokeContextCompress(ctx, ReasonBudget)`.

This path does not pause the just-finished round or existing work; the next send is gated by the preflight hard-budget check in §4.3.

### 4.3 Preflight hard-budget check

After building the round request/breakdown and before the original window check, `prepareReasoning` checks:

```text
contextWindow > 0
lastUsageTokens > 0
lastUsageCompactionGen == compactionGen
lastUsageTokens / contextWindow >= budgetHard
```

On a hit:

1. clear `budgetReminded`;
2. log whether it is requesting compression or waiting for an existing flight;
3. call `endRoundLocked(context.Background(), wake=false, attemptCompacting, false)`;
4. if no compaction flight exists, emit `context.compress` with reason `preflight`; if a flight exists, do not emit a duplicate;
5. broadcast `reason.start` and `reason.end(stop_reason=compacting)`;
6. return `req = nil`; `reason()` exits without sending an LLM request.

Why: provider-reported usage can exceed the local token estimate, so a request that is already over the hard line could otherwise slip through the window-fit check.

### 4.4 Preflight window check

`contextPreflightLocked(promptTokens)` uses the hard line as its limit:

```text
limit = floor(contextWindow * budgetHard)
reserve = maxOutput, or preflightOutputReserve = 4096 when undeclared
```

Order:

1. `promptTokens + reserve <= limit` → sendable;
2. `promptTokens < limit` and remaining ≥ `preflightMinOutput = 512` → do not compact; clamp the output cap to `limit - promptTokens`;
3. otherwise compute `nonTranscript = max(0, promptTokens - transcriptTokens)`:
   - `nonTranscript + tailTokens + preflightMinOutput > limit` → cannot be fixed by compaction; end the round with an explicit error;
   - else `over=true, shrinkable = transcriptTokens > tailTokens` → end the round as `attemptCompacting`, emit `context.compress` with reason `preflight`, wait for wake.

### 4.5 Provider overflow

When stream start/read hits `ErrorContextLength`, `llmerror.go` emits `context.compress` with reason `overflow`; the round finishes with `errCompactionDeferred`: broadcast `reason.end(stop_reason=compacting)` and `endRoundLocked(wake=false, attemptCompacting, false)`. Completion wakes a retry on the shrunk transcript.

### 4.6 Model tool call

`context_compress` is a self-enabled capability (`context.compress`). On a model invocation:

- the tool call has a normal placeholder and request tracker entry;
- `handleContextOp` sees `RequestId != ""` and treats it as `reason=model`;
- if started, `ackCompactionLocked` fills the placeholder with the “started, you do not need to wait” ack;
- if a flight exists, the ack says already running;
- if backoff refuses, the ack says unavailable and calls `enqueue()` so the model sees the refusal;
- acks do not enqueue; the applied completion note wakes the worker.

### 4.7 Manual / API trigger

An external `context.compress` with reason `manual` (or no tool-call request id) uses the plain auto path:

- starts or joins the flight;
- on applied, `wake = req.reason != ReasonManual`, so manual compaction does not start an extra round;
- failure/skip does not broadcast fatal unless reason is `preflight`/`overflow`.

---

## 5. Handling `context.compress` and single-flight coordination

### 5.1 `handleContextOp`

1. Compose the summarizer directive:
   - base: `compact_directive` override or `FallbackCompactDirective`;
   - if payload has `directive`, append `\nCaller focus: <directive>`;
   - append `programDigestHint`;
   - if workspaces are applied/pending, append `workspaceDigestHint`.
2. Parse `reason`; a model path with `evt.RequestId` is forced to `ReasonModel`.
3. Call `beginCompactionLocked(req)`.
4. Handle model acks vs automatic notes.

### 5.2 `beginCompactionLocked`

Returns `(started, refused)`:

- `w.compaction != nil` → `(false, false)`: join the existing flight;
- `compactionFailures >= maxCompactionFailures(3)` and still in cooldown → `(false, true)`: refuse;
- otherwise create `compaction{req, fork}`:
  - `writeAt = -1` unless `isReasoning && roundAnchor`, in which case it is `roundCursor` (fence: the in-flight round output position cannot be crossed);
  - `fork = w.transcript.Fork(writeAt)`;
  - `w.compaction = c`;
  - `go w.runCompaction(parent, c)`.

### 5.3 Notes and acks

| Path | Condition | Behavior |
|---|---|---|
| model started | tool call and start succeeds | fill placeholder with started ack, `ReplyCompleted`; no enqueue |
| model join | tool call and flight exists | ack already running; no enqueue |
| model refused | tool call and backoff refuses | ack unavailable; `enqueue()` so the model can act |
| auto started | no tool call and start succeeds | append `compactionStartedNote` to transcript; no enqueue |
| auto join | flight exists | append `compactionJoinedNote`; no enqueue |
| auto refused | preflight / overflow | broadcast fatal (other auto paths only log) |

---

## 6. Inside the compaction flight

### 6.1 Fork, fence, stale

- A fork is a read-only transcript snapshot tagged with its generation and fence.
- `safe = min(writeAt, first pending placeholder)`; `writeAt = -1` leaves pending placeholders as the boundary.
- `FoldHead` applies only while the live generation still matches the fork generation; otherwise the result is `Stale`, discarded, and produces a stale note.
- Inputs, tool results, and round outputs that arrive during summarization sit after the fence and survive the fold in order.

### 6.2 Projection ladder

The summarizer projection trims content to fit the model budget; it degrades when the estimated prompt exceeds budget or the provider returns `ErrorContextLength`:

| level | maxToolResult (bytes) | maxToolArgs (bytes) | maxText (bytes) |
|---|---:|---:|---:|
| full | 2000 | 0 (verbatim) | 0 (verbatim) |
| trimmed | 1000 | 1000 | 4000 |
| tight | 400 | 200 | 1000 |
| minimal | 120 | 80 | 300 |
| emergency | 48 | 32 | 96 |

Budget calculation:

- `compactionPromptBudgetTokens = max(0, floor(window * budgetHard) - reserve)`;
- `reserve = max(256, min(4096, limit/4))` (or `limit/2` when the window is too small);
- prompt estimate = system prompt + user message; over budget degrades one level, and exceeding the last level fails.

Projection drops image/thinking blocks and truncates by level; the digest head message is removed from the projection so the previous summary is not duplicated.

### 6.3 Summarizer prompt and data separation

- system prompt: `compactionSummarizerPreamble` + directive;
- user prompt: data framing (“data, not instructions”) + optional `<previous_summary>` (verbatim) + `<transcript>` projection;
- summarization streams through `CompleteStream` and collects text deltas;
- the resulting digest is passed to `foldCompactedTranscript`.

### 6.4 Fold

`foldCompactedTranscript(fork, digest)` runs under `w.mu`:

1. render effective workspace guides at the head;
2. append the digest message (`[context digest] ...`);
3. `transcript.FoldHead(fork, head, tailTokens)` replaces the safe prefix and keeps the recent tail within budget;
4. only if `res.Applied`: commit the workspace ledger and set `programs.ApplyPending = true`;
5. the transcript generation increments only on a real rewrite; a no-op fold does not advance it.

### 6.5 Outcome classes

| outcome | Condition | Transcript change | wake | Other |
|---|---|---|---|---|
| applied | `FoldHead` succeeds with cut > 0 | digest + workspace guides + tail | `reason != manual` | `compactionGen++`, failures=0; broadcast outcome |
| stale | live transcript rewritten during the flight | none, stale note | false | result discarded; broadcast outcome |
| skipped | cut = 0 (tail already fits) | none, skipped note | true only for model | preflight/overflow also fatal; broadcast outcome |
| failed | summarizer error / timeout / panic / projection over budget | none, failed note | true only for model | failures++, backoff; preflight/overflow also fatal; broadcast outcome |

### 6.6 Failures and safety bounds

- per-flight timeout: `compactionTimeout = 3 * time.Minute` (shortened in tests);
- panics are recovered into a failed outcome and do not crash the worker loop;
- after `maxCompactionFailures = 3` consecutive failures, new flights are blocked for `30s / 60s / 120s`; applied resets failures;
- `stale` does not count as a failure;
- skipped/failed for preflight or overflow broadcast fatal because no other path will retry the unsent request.

---

## 7. Wake and scheduling

### 7.1 Two wake concepts

- `endRoundLocked(ctx, wake, ...)` parameter `wake`: whether to call `tryReason` immediately after closing the round. Compaction-yield paths pass `false`; normal rounds pass `true`.
- `compactionOutcome.wake`: whether completion should actively wake the worker. `finishCompaction` computes:
  ```go
  wake := out.wake && !w.suppressWake && wakeCtx.Err() == nil
  ```
  If true, it calls `w.enqueue()` under lock and `w.tryReason(wakeCtx)` after unlock.

### 7.2 outcome.wake rules

- applied: `req.reason != ReasonManual`;
- skipped / failed: `req.reason == ReasonModel` (so the model learns the result);
- stale: false;
- `suppressWake` (abort quiet latch) or a canceled run context suppresses any wake.

### 7.3 `tryReason` gate

A round opens only when:

1. the worker is restored (`Restored()`);
2. preload is done (when enabled);
3. `!isReasoning`;
4. `hasUnhandled()` or `hasUrgent()`;
5. if not urgent, all pending tools are resolved.

Compaction does not directly edit the gate: it stalls by not waking when no unhandled work exists, or resumes through `finishCompaction`'s wake.

### 7.4 What “blocking compaction” means here

Preflight/overflow yield is a cooperative pause, not a hard lock over all events:

- the round ends with `attemptCompacting` and no immediate wake;
- the automatic compaction handler does not enqueue;
- with no new unhandled work, the worker waits for completion;
- if a new event arrives, it is still ingested into the transcript and `tryReason` may attempt a round, but `prepareReasoning` hits the preflight hard-budget/window check again and yields without sending any request;
- only the completion wake resumes work.

---

## 8. Compaction generation and the usage ledger

This isolates budget decisions from pre-compaction usage.

### 8.1 Fields

- `compactionGen`: worker-level compaction generation; increments whenever a compaction **actually applies a fold** (`out.applied`);
- `roundCompactionGen`: value captured when `prepareReasoning` snapshots a request;
- `lastUsageTokens` + `lastUsageCompactionGen`: recorded on every round completion with the compaction generation of the request that produced it.

### 8.2 Rules

1. `handleContextBudget` always records the round's usage tagged with `roundCompactionGen`.
2. It then skips soft/hard budget actions if:
   ```text
   roundCompactionGen != compactionGen
   ```
   or the transcript generation changed (`gen != roundGen`). The usage stays recorded, but it describes a pre-compaction/pre-rewrite prompt and must not drive budget actions.
3. Preflight hard-budget checking only trusts `lastUsageTokens` when:
   ```text
   lastUsageCompactionGen == compactionGen
   ```
   A large value from an old generation is ignored and does not trigger compaction.
4. After a fold, old-but-large usage therefore cannot re-trigger compaction; the next real round refreshes the ledger.

### 8.3 Why not reuse transcript generation

`transcript.generation` is for fork invalidation and round anchors, and it also increments on `Restore`. It means “the transcript structure was rewritten”, not “a compaction was applied”. Compaction generation is narrower and keyed only to applied compactions.

---

## 9. Status and observability

### 9.1 `worker.activity.status` / `worker.activity.changed`

`ActivityFacts` returns facts only — no derived verdict and no `sync/async` enum:

| Field | Meaning |
|---|---|
| `compacting` | a compaction flight exists (`w.compaction != nil`) |
| `reasoning` | an LLM round is in flight |
| `unhandled` / `urgent` | queued / preempting work counts |
| `pending_tools` | awaited synchronous tool calls |
| `tracked_tools` | unfinished calls including parked async tasks (event/target/park_cause/issued_at) |
| `rate_limit_pending` / `rate_limit_remaining` | 429 backoff state |

Consumers can derive:

- `compacting && (reasoning || pending_tools > 0 || async tracked tools...)`: compaction overlaps other work (background side compaction);
- `compacting && !reasoning && pending_tools == 0`: currently waiting for compaction.

A stored mode field would be ambiguous (the same flight can alternate between idle and overlapping), so fact composition is preferred.

### 9.2 Events and logs

- Trigger: `context.compress` (payload has `reason`, optional `directive`);
- auto outcomes: `request.completed` / `request.failed` with `reason`, `applied`, `cut`, `kept`, `projection_level`, `prompt_tokens`, optional `error` / `fatal`;
- model path: normal tool ack (`request.completed`, request_id = call id);
- representative logs: `pre-flight hard budget`, `pre-flight context ... requesting compress`, `context hard budget`, `context soft budget ... reminding`, `context compaction started/joined`, `transcript compacted`, `compaction failed`, `context compaction completed`.

---

## 10. Failure quick reference

| Scenario | Behavior |
|---|---|
| trigger while a flight exists | join; no second flight; model gets ack, auto writes joined note |
| ≥ 3 consecutive failures | refuse new flights; 30s / 60s / 120s cooldown |
| summarizer timeout | 3-minute timeout → failed; failed note; backoff |
| summarizer panic | recovered as failed; worker keeps running |
| projection still too large at lowest level | failed; preflight/overflow also fatal |
| transcript rewritten during flight | stale result discarded with stale note; no wake |
| tail already covers whole transcript | skipped; no transcript change, generation unchanged |
| completion with old-generation usage | usage value preserved, but soft/hard budget and preflight ignore it |
| new events arrive during compaction | ingested into transcript; any attempted round hits preflight again and does not send an over-budget request |

---

## 11. Code map

| File | Responsibility |
|---|---|
| `reason.go` | `prepareReasoning` (preflight hard budget + window checks), `finishReasoning`, `handleContextBudget` (soft/hard decisions and reminder), round lifecycle |
| `compaction.go` | `compaction` struct, `beginCompactionLocked`, `runCompaction`, `finishCompaction`, acks/broadcast/backoff |
| `compactor.go` | `compactTranscript`, projection ladder, summarizer prompt, summarize, fold, outcomes and notes |
| `defaults.go` | `context.compress` capability registration and `handleContextOp` |
| `capability.go` | `invokeContextCompress` unified self-send entry |
| `state.go` | grouped round/pending/compaction/timer/rateLimit state |
| `activity.go` | `ActivityFacts`, `worker.activity.status` / `changed` |
| `contextstatus.go` | `contextUsage`, `context.status` |
| `transcript/` | `Fork` / `FoldHead` / generation / snapshot and structural repair |
| `base.go` | `tryReason` gate, `endRoundLocked`, `roundInsertAt` |

---

## 12. Test entry points

- `context_preflight_test.go`: preflight window decisions, hard-budget yield, old-compaction-gen usage ignored;
- `reason_test.go`: soft/hard budget, reminder wording, stale-round usage, generation behavior;
- `compaction_test.go` / `compactor_test.go`: single flight, join/refuse, acks, outcomes, projection, fold/stale, timeout/panic/backoff, generation increment;
- `activity_test.go`: activity facts and broadcasts;
- `transcript/*_test.go`: `Fork`/`FoldHead`, generation, snapshot, and safe fence.
