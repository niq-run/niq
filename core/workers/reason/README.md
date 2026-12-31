# reason — the reasoning mechanism and its generic worker

`reason` is niq's domain-agnostic reasoning mechanism, shared by every
reason-family worker (e.g. the generic reason worker).
It consumes events from the bus, calls the LLM, and publishes outcomes as
events. An embedding worker composes its own subscriptions, tools, event
conversion and goals (programs) onto `BaseReasonWorker`.

The package also ships that generic worker itself — `Worker` / `NewWorker`
(worker.go) — together with the default extension toolkit it adds on top of the
mechanism (defaults.go, compactor.go). The mechanism and the one worker built
from it live together, so a reason-family worker has a single package to look
at for both halves.

## The model

Every reason-family worker is **one actor over one data structure**: an event
arrives, the handler edits the transcript, the gate decides whether a round may
run, the round calls the model and writes the answer back, and events go out.

1. **An event arrives.** One goroutine owns the worker; it serializes every
   event under one lock.
2. **The handler edits the transcript.** An input, a tool result, a timer, a
   peer announcement, an abort — each becomes a `TranscriptPatch` and/or a
   scheduling fact. Handlers do not call the model.
3. **The gate decides.** `tryReason` asks: is there something the model has
   not seen, and is nothing still awaited? If yes, a round opens.
4. **The round calls the model** with a request built from the transcript. Its
   answer is written back as a transcript patch (assistant message, tool
   placeholders, or preserved partial text).
5. **Events go out.** Lifecycle (`reason.*`), tool invocations, replies. Then
   the gate is evaluated again.

### Two operations, one shape

The main line is reasoning. There is one other asynchronous action — a
self-maintenance action such as compaction — and it has the same shape (read
the transcript, call a model, write it back, hand control back to the main
line). Both are async, both write the transcript, and neither holds the lock
across the model call. The difference is **who decides to start it**:

|  | a reasoning round | a compaction |
|---|---|---|
| started by | `tryReason` — the gate | `handleContextOp` — the trigger event |
| why now | accumulated work the model has not seen | a `context.compress` trigger |
| reads | `Snapshot` (the request's view) | `Fork` (a read-only view + stability fence) |
| model call | the reasoning model | the summarizer |
| writes | an assistant message / tool placeholders | `FoldHead` (replaces the settled prefix) |
| emits | `reason.*` and tool invocations | a completion note and an observation event |
| ends by | `endRoundLocked` → the gate | `enqueue` → the gate |
| concurrency | one round at a time | one flight at a time; may run beside a round |

They also differ in *when* they write. A round writes on both sides of the
call: before it (parking pending tools, settling the program ledger) and after
it (the answer, or tool placeholders) — and handlers keep editing the transcript
while the model is thinking. A maintenance action reads a snapshot and writes
once, at the fold.

So it is not a second event loop, not a second owner of the transcript, and not
a second lock. It is a second **entry point into async work**: a
self-maintenance operation, decided by its own trigger instead of by the gate.
Naming it is what keeps "one model" true — a future feature must join one of
these two entry points rather than invent a third.

The transcript is the worker's only semantic state. Everything else is a
scheduling fact grouped by lifetime/ownership in `state.go` (`roundState`,
`pendingWork`, `preloadState`, `compactionState` embedded; `rateLimit` and
`activeTimeout` named) and is one of:

| kind | examples | lifetime |
|---|---|---|
| a wait for something we sent | `requestTracker`, `timerTicket` (`activeTimeout`, `rateLimit.retry` = id + owner), the compaction flight, preload replies | until it resolves, is parked, or is cancelled |
| a latch / fact | the unhandled/urgent queue, `isReasoning`, round cursor, `rateLimit.attempts`, `lastAttempt`, `suppressWake` | the current round / bounded |
| configuration & observability | provider, budgets, trace id, usage | long-lived |

`timerTicket{id, provider}` is the shared shape of a timer we asked a peer to
arm: the id it will fire with plus the peer that owns it, captured at arm time
so cancellation goes to the right worker. `lastAttempt` is the failure fact
(see Failure handling and retry); `suppressWake` is the abort quiet latch.

### Invariants

These are the rules the mechanism must keep. They are what keep the worker
simple enough to reason about; a change that breaks one is a design change, not
a feature.

1. **One gate, one entry per operation.** A round is opened only by
   `tryReason`, and only `reason` calls the reasoning model. A maintenance
   operation such as compaction has exactly one trigger point and is
   single-flight; it never calls the reasoning model and never starts a round.
   No handler does either.
2. **Handlers only edit and enqueue.** A handler translates an event into
   transcript writes and scheduling facts. It does not sleep, loop on IO, or
   emit work on its own behalf (replying to a request it serves is the one
   exception).
3. **The transcript is the memory.** Anything a later round must know is in the
   transcript. A new field must be a wait, a latch, or configuration; if it is
   none of those it is a hidden mode, and the design is wrong.
4. **History changes only through the algebra.** Every write is a sealed
   `TranscriptPatch`. Existing messages change in exactly two ways: an in-place
   placeholder replacement, and `FoldHead`, which is generation-checked and
   fenced by stability. Nothing else rewrites the past.
5. **Waits are explicit.** Everything the worker sends and then waits on is
   tracked, and abort/stop cancel or quiet each kind deliberately — never by
   hoping the reply does not arrive.
6. **One lifecycle per round.** The gate opens a round; every exit path closes
   it through the same `endRoundLocked`, which also decides whether to
   re-evaluate the gate and records the attempt outcome in `lastAttempt`.
7. **Failures are facts, not hidden modes.** The outcome of the most recent
   attempt lives in `lastAttempt`; the gate never reads it. `worker.retry` is a
   control event whose admission (`canRetryLocked`) is derived from that fact,
   and a retryable failure never writes the transcript.
8. **Boundaries validate; the hot path trusts.** Sealed patches keep `Apply`
   cheap; `transcript.ValidateAndRepair` runs at `Restore`, `FoldHead` and the
   send-time snapshot, while providers own only wire-shape guards. Semantic
   transcript invariants are never re-implemented in a provider.

### Adding something

- **New event?** Prefer an extension (an event type with a handler) or the
  existing `request.*` reply convention. Do not add a bespoke side channel.
- **New state?** First ask whether it belongs in the transcript. If it is a
  wait, track it with the thing it waits for; if it is a latch, keep it to one
  bit or one counter and say when it clears.
- **New async work?** It is either a round (goes through the gate) or a
  maintenance operation (one trigger event, single-flight, ends by handing back
  to the gate). Do not invent a third entry point.
- **New compaction behaviour?** It must not freeze the transcript, must not
  fold a message that can still change, and must converge to a no-op.

## Architecture

The concrete shape of the model above:

```
watch() — the event-fetch goroutine
  │
  ├─ sleep point: <-busCh (block wait, zero CPU)
  ├─ process(evt) — dispatch a single event (see process.go)
  │     each handler translates the event into a transcript input + scheduling
  └─ tryReason() — the decision gate
        └─ (unhandled && Resolved) || urgent → go reason() (own goroutine)
              │
              ├─ LLM call (seconds, does not block the event loop)
              ├─ tool calls → insert placeholders → dispatch to target → return
              └─ text response → publish → return
                    └─ tryReason() — pick up overlapping events
```

`unhandled` is a queue of transcript changes the model has not handled yet:
input, tool results, late results, async dispatches, budget reminders and
context edits. A round opens when the queue is non-empty and no tool call is
still Pending; `urgent` (append/interrupt input, reminders, timeouts) opens one
even with Pending tools, and that round parks them. The queue is consumed when
the request is built (`prepareReasoning`), so anything arriving during a round
is queued for the next gate evaluation rather than lost. An abort drops the
queue without queueing its own note: the model stays quiet until new input.

A round also records the transcript cursor its request was built from. When it
finishes, its output (assistant message, tool placeholders, or preserved
partial text) is inserted at that cursor instead of appended, so it lands
before anything that arrived while it was in flight. The transcript therefore
never implies the output was based on content the model never saw, and a parked
call sits before the update that preempted it — the park note only has to name
the cause.

Division between the loop and dispatch:

- **base.go** — the event loop goroutine (`watch`) + the `tryReason` decision gate, next to the `Start`/`Stop` lifecycle that runs them.
- **process.go** — `process` dispatch + its handlers + event→transcript-input
  translation.
- **state.go** — the scheduling facts grouped by lifetime: `roundState` (slot,
  cancel handle, round anchors, interrupt/trigger causes, `lastAttempt`,
  `suppressWake`), `pendingWork`, `preloadState`, `compactionState`,
  `timerTicket`, and `rateLimitState` (attempts + armed retry ticket, with
  derived `waiting()` / `remaining()`).
- **reason.go / helper / transcript / wireguard** — the outline is: provider
  response parse + `wireguard.NormalizeAssistantMessage` → worker ingress
  (`ensureToolCallIDs`, name/arg normalization, truncation/malformed-call
  failure) → transcript (`Apply`; `ValidateAndRepair` at restore/fold/send) →
  `wireguard.PrepareRequestMessages` at the provider wire boundary. See
  "Tool-call validation and repair".

## Files

| File | Responsibility |
|---|---|
| `base.go` | `BaseReasonWorker` — the generic reasoning body (embeds `baseworker.BaseWorker`) + `Config` + `NewBaseReasonWorker` + lifecycle (`Start`/`Stop`/`Snapshot`/`Restore`/`Messages`) + the event loop (`watch`) + the `tryReason` decision gate + `endRoundLocked`/`setLastAttemptLocked` (the one writer of `lastAttempt`) + lazy restore wiring (baseworker gate, deferred preload, `Restored()`) + the exported accessors the concrete worker builds on (`Transcript`, `TryReason`, `LLMToolDefs`, ...) |
| `state.go` | the grouped scheduling facts: `roundState` (execution slot, cancel handle, round anchor, the two cause fields, `currentTraceID`, `lastAttempt`, `suppressWake`), `pendingWork`, `preloadState`, `compactionState`, `timerTicket{id, provider}`, and `rateLimitState` (`attempts` + armed retry ticket; derived `waiting()`/`remaining()`) |
| `reason.go` | the reasoning round: prepareReasoning / consumeStream / finishReasoning + the worker's own event-type constants (lifecycle `reason.*` broadcasts + the generated self tools `message` / `request`) + tool dispatch handleToolCalls + `handleContextBudget` (context-window pressure) + ingress validation (`ensureToolCallIDs` owns unique ids, normalization, truncation/malformed-call failure, visible-only thinking publication) + send-time `transcript.PrepareRequestMessages` |
| `process.go` | event dispatch `process` + handlers (abort / retry / timeout / tool-result / input) + the event→transcript-input conversion (`DefaultConverter` / `ConvertInputEvent` / `resultOutcome`) |
| `activity.go` | live-only activity facts for observers: `worker.activity.status` (read-only query) and transient `worker.activity.changed`; reports reasoning/pending/unhandled/urgent/compaction/rate-limit state plus `tracked_tools` (all still-tracked Pending and Parked calls with call id, model tool name, dispatched event, target, status, park cause and issued_at — including `park_cause=async` background tasks) |
| `capability.go` | **capability**, own-only. `Capabilities()` projects the registry; `ToolListBuilder` / `ToolScope` / `DefaultToolListBuilder` decide the LLM tool list; resolution — `toolNameOfCapability` / `capabilityByToolName` / `isRequestCap` / `isRunProgramCap`; the convention capabilities the mechanism itself invokes — `invokeCapability` with `invokeContextCompress` (self) / `invokeRateLimitRetryTimer` (configured timer, delivering `worker.retry` with `retry_source=rate_limit_timer`); `HandleWorkerReady` / `handleWorkerGone` maintain only the peer presence table |
| `provider.go` | provider management, exposed through the extension mechanism: `ProviderSources` / `ProviderInfo` + `registerBaseExtensions` (provider.switch/list/current) + `setActiveProvider` / `resolveContextWindow` |
| `readme.go` | the worker's self-description: the generic `worker.readme` read capability + the advertised `worker.readme.update` write, seeded from `params.whoami` / `params.focus`, with runtime updates persisted in the snapshot |
| `llmerror.go` | LLM error policy and failure facts: context overflow → compression request, rate limit → retry timer (`rateLimit.retry`), auth/bad request → non-retryable failure, else retry; the `lastAttempt` fact, `canRetryLocked`, rate-limit state helpers (`clearRateLimitWaitLocked`, `cancelRateLimitRetryTimerLocked`), and `retryableFailure` |
| `systemprompt.go` | renders the system prompt from the applied program set (a pure function of it — see "System prompt stability" below) |
| `programs_ledger.go` | the program attribute: `Applied` (what the system prompt renders) + `Delta` (ledger of attach/detach operations not applied yet) + the `Apply` that folds them, and the export-side accessors the worker's program extensions use |

The generic worker built on this mechanism:

| File | Responsibility |
|---|---|
| `worker.go` | `Worker` + `NewWorker` — the generic "reason" worker: `BaseReasonWorker` plus the default extension toolkit |
| `defaults.go` | the default toolkit: `send_message` / `request` / `run` and `context.compress`, plus the `program.*` management extensions, each as its own event type |
| `compactor.go` | the worker's own context strategy: fork → project → summarize off-lock → fold the summarized prefix back in; budget-graded projection ladder (`full`→`emergency`, rune-safe caps on tool results/args/text), summarizer preflight against the window + `ErrorContextLength` degradation, `FallbackCompactDirective`, reason-keyed outcome notes, and projection-level observability |
| `compaction.go` | the single-flight coordination, the synchronous ack for a model call, completion notes/wake, the safety rails (timeout, panic recovery, failure backoff, abort suppression), and the outcome projection metadata (`projectionLevel`/`promptTokens` in the observation event) |

Self-contained sub-domains extracted as subpackages:

| Package | Responsibility |
|---|---|
| `core/workers/reason/transcript` | the `Transcript` interface + sealed `TranscriptPatch` variants (the context-construction algebra) + `AccumulateTranscript`, the default accumulate implementation — self-synchronized, with a fork/fold window that keeps the live transcript writable — plus `ValidateAndRepair` / `PrepareRequestMessages` (structural validator + copy-on-write repairer at Restore / FoldHead / send boundaries); see its own README |
| `core/workers/reason/requesttracker` | `RequestTracker` — lifecycle of the requests this worker issued under each capability's own event type (Pending/Parked, late results) + `PreemptCause` (why a wait/round was preempted) |

Note on vocabulary: a tool call has two names. On the **LLM side** the
transcript holds tool calls (`ToolPlaceholdersPatch`, `ToolResultPatch`, ...).
On the **bus side** this worker sends an invocation event under the
capability's own event type, tracked by `RequestTracker`. Capability handling
lives in one place: `capability.go` holds both directions — learning others'
contracts and declaring this worker's own — the resolution over them, and the
two ways the universe is applied (the LLM tool list and bus invocations).

The shared base every built-in worker embeds — `BaseWorker` (identity,
subscriptions, tool-request replies, arg helpers) plus the generic `Extension`
registry (`Register` / `DispatchExtension` / `Extensions`) — lives in
**`core/kit/baseworker`**, not here. `core/itfs/worker` remains contracts only
(`Worker` / `ManagedWorker` + the `Tool` / `ToolFunc` data types).

**`Extension`** (core/kit/baseworker) is the mechanism — how a worker extends
itself, "what it responds to and how". **`Capability`** (this package,
capability.go) is the same fact projected for the LLM tool list; it is own-only.
Peers are not a capability source: a worker that wants a peer's contract asks
the peer with `worker.discover`.

The generic tools (`send_message`, `request`, `run`) and the context meta op
(`context.compress`) are **not** part of the mechanism even though they live in
this package — they are the generic worker's own toolkit (`defaults.go`,
`compactor.go`), registered by `NewWorker`. The mechanism only declares
the `context.compress` convention and fires it under window pressure; shrinking
the transcript is the worker's strategy.

## Core ideas

### The transcript is the workbench notes

The only cross-round state of a reason node is the transcript — workers (single
reasoning rounds) take turns at the workbench, each reading the notes the
previous one left, reasoning, and writing back. The transcript is not the
worker's core state; it is a projection of facts plus working memory, held in a
`Transcript` (transcript.go). Render is an identity projection of the
transcript; the `[system]` prompt comes from the worker's programs
(`systemprompt.go`), not the transcript.

The transcript is self-synchronized: it carries its own lock and a fork pair
(`Fork`/`FoldHead`). A rewrite that must be computed over a long, off-transcript
computation (an LLM summary) starts by taking a fork — a pure read-only
snapshot — computes without holding any lock, then folds the **stable** prefix
back in. The live transcript keeps accepting every write meanwhile (inputs, tool
results, round outputs), so the event loop never blocks and nothing is buffered,
dropped or torn.

### Event dispatch

All events go through `process()`. The three input levels (`input_mode`) are a
spectrum of increasing intrusion, not a "default vs non-default":

| level | behavior | queues unhandled? | urgent? |
|---|---|---|---|
| schedule (level 1) | leave a message; only trigger a round when idle | yes | no |
| append (level 2) | record cause + schedule next round, don't interrupt in-flight | yes | yes |
| interrupt (level 3) | interrupt in-flight + schedule + park (hiw usually takes this) | yes | yes |

Other events are dispatched by `process`:

| event | effect | queues unhandled? | urgent? |
|---|---|---|---|
| worker.discover | reply request.completed + contract | no | no |
| worker.abort | park + recall + record; drop the queue; clear `lastAttempt` to interrupted | no | no |
| worker.retry | control: validate per `retry_source` (user = no id check; `rate_limit_timer` must match `rateLimit.retry.id`), then `canRetryLocked` → `enqueue`; never writes the transcript | yes (only when admitted) | no |
| timer.timeout | park leftover tools (cause=timeout) + schedule | yes | yes |
| worker.ready/gone | record/forget the peer's type (presence only) | no | no |
| request.completed/failed/rejected/canceled | resolve or park-late + update transcript + queue the result | yes | no (the gate opens when the last Pending settles) |
| request.progressed | async parked calls only: convert free-form progress (text/message) into a trailing user message and queue it; the call stays parked for its late result | yes (for accepted async progress) | no |
| capability event (send_message, context.compress, provider.*, ...) | dispatch to the registered extension by event type (own Internal events arrive addressed to self); a context.compress starts or joins the single compaction flight and schedules nothing itself | no (the flight's completion note queues the round) | no |
| worker.input | handle per the three input_mode levels (an ordinary reminder timer — `at` / `interval` / a model-armed `elapse` — fires here too; a 429 backoff timer delivers `worker.retry` instead) | yes | depends on level |

### Tools, extensions and the request-response convention

A reason worker serves tools through the extension registry (core/kit/baseworker):
each registered extension declares the event it responds to and the handler
that serves it. The LLM-facing tool list is the builder's view over the worker's
own registry (core/workers/reason/capability.go), narrowed by `ToolScope.Own`.
Each capability is invoked under its own event type (the old `tool.request`
dispatch event is retired); invoking any capability is answered with the one
request-response convention:
`request.completed` (result) / `request.failed` / `request.rejected` /
`request.canceled` (terminal cancel state), echoing the request's
`RequestId` (empty id = notification, no reply).

A meta extension (context.compress, provider.switch, ...) is a direct edit of
this worker's own state — it is registered with its **own event type**, not
multiplexed into a single shared update event. When the LLM calls one, `handleToolCalls`
reroutes it into that event type sent to self (e.g. `context.compress`), on
the same auditable bus path as every other invocation. The system-side
compaction triggers (hard budget, pre-flight, `ErrorContextLength`) and the
human/UI manual command funnel through the same `context.compress` event, and it
carries the reason it fired.
`context.compress` is the one meta extension that answers synchronously: the
model's call is acknowledged in place ("started" / "already running") and the
real outcome arrives later as a `[system]` note — see "Context budget and
compaction".

### System prompt stability and the program ledger

The system prompt is the **head** of every request, so changing it invalidates
the provider's entire prefix cache: every message behind it is re-read at full
price. The invariant is therefore structural, not a convention:

- the prompt is a pure function of `programState.Applied`, and
- `Applied` may only change between two consecutive requests **when the cache
  cost is already being paid** — before the first request ever sent (nothing is
  cached), after a compaction that actually rewrote the transcript, or on a
  `provider.switch` (a fresh provider starts cold).

`program.attach` / `program.detach` hence record a **delta** (`programState.Delta`)
instead of editing `Applied`: the operation is in force immediately through a
`[system]` note appended to the transcript (an attached instruction carries its
full text), and it reaches the prompt at the next reset boundary. `prepareReasoning`
performs the fold inside the same critical section that builds the request, so
"new transcript with the old prompt" is never sent. The boundary is armed by
`CommitTranscript`, which finishes the transcript edit and arms in one critical
section. It reads the boundary from the edit rather than from a caller-declared
flag: a commit that installs a **head** replaced the transcript's front (the
digest that folded older history), while a commit without one is a compression
that folded nothing — it still ends the edit and merges buffered inputs, but
changes no bytes, so the prompt (and its warm cache) is left alone.
`provider.switch` settles the ledger immediately (a fresh provider starts cold),
and `ApplyProgramsAtNextRound` is the arming hook for a future boundary that
rewrites nothing the mechanism can see.

The **declaration** is the source of truth: `program.attach` / `program.detach`
write the effective set to `params.programs` (via `PatchConfig`) before touching
the ledger, so a failed write changes nothing and a restart reads the whole set
from config. `programs_ledger.go` keeps `Applied` and `Delta` in memory only —
they schedule the prompt render, they are not storage. `Snapshot` therefore
carries no program state, and `Restore` leaves the configured set alone (an old
snapshot's `program_state` / `programs` is moved into params by `migrate`).
`program.query` reports the **effective** set (`Applied` + delta) — what the
worker is really holding — which keeps attach's additive-name and locked rules
checking against the right list. An explicit empty `programs: []` means "no
programs" (a runtime detach of the last one); an absent key seeds the type
default.

Also on the head of the request: the tool list. Its ordering is pinned
(`defaultToolListBuilder` sorts by name) so re-discovery cannot reorder it mid-episode.

### Self-description (readme)

Every reason worker carries a readme in two parts: **what it is responsible for**
(its scope and what it is for) and **what it has recently been working on** (its
current focus, the last piece of work it carried, what a peer handing it more
work should know). It is seeded from `params.readme` at creation and then owned
by the worker — the point is that after weeks of drifting, the description still
says what the worker actually became and where it currently is, not what the
spawner guessed.

The first part is **identity, not policy**. It answers "what is this worker";
rules, policies, standing instructions and step-by-step procedures answer "what
must it do and how", and belong to **programs** (instruction / playbook content
on the program worker). A worker that writes its rulebook into the readme has put
it where the reasoning loop never reads it as a rule: the tool description and
the system prompt both say so to keep that drift out. The second part is a short
status line, refreshed when the focus moves on — it is not a work log, and it
must not turn into one.

- `worker.readme` (peer-facing) returns the current text, so the recall flow is:
  search the roster (directory), then read the candidates' readmes / ask their
  worker.discover to confirm which worker is the right one — and what it is busy with right now.
- `worker.readme.update { whoami, focus, label? }` updates them. `label` is the declaration's display name and is gated by `AllowLabelUpdate`. It is advertised like the
  read half: the WebUI and authorized peers can discover it in the roster, and
  the bus ACL — not the announcement — decides who may send the update.
- The value is durable. An update signals the host to checkpoint; `Snapshot`
  always carries the current text (a pointer, so a deliberate clear survives),
  and `Restore` overrides the config seed. A managed restart is a fresh rebuild
  and therefore re-seeds from `params.readme`.

### Tool-call lifecycle (placeholders)

The LLM API forbids inserting a non-tool_result message between
`assistant(tool_calls)` and its `tool_result`. When reason dispatches tool
calls it immediately inserts `tool_result(pending)` placeholders; a result
replaces it in place, parking replaces it in place with an explanation, and a
late result is appended as a user message (a second tool_result for the same
call_id would violate the pairing invariant). This pairing invariant lives in
the transcript (transcript.go); the worker translates its lifecycle into sealed
`TranscriptPatch` variants handed to the transcript.

`RequestTracker` (core/workers/reason/requesttracker) records only requests still being awaited:
- **Pending** — active, the reasoner is still waiting.
- **Parked** — no longer awaited, kept in case a late result arrives
  (`ParkCause` distinguishes input/timeout/abort/restart).

Persistence: the tracker rides along in every snapshot (`Snapshot` captures the
transcript and the tracker together — a `[pending]` placeholder is never
persisted without its request). On `Restore` a rebuilt wait is always parked
(`PreemptCauseRestart`): the invocation was issued by an instance that no
longer exists, and in practice its target does not have it either (a restarted
peer has forgotten it; nothing reaps a pending call on worker.gone). A restored
Pending could therefore never resolve — and since `Resolved()` gates
schedule-mode input, that wait would now survive restarts. Parking keeps
tracker and transcript in step (the placeholder is rewritten with the
explanation) and a result arriving afterwards is matched as a late result
instead of being dropped. Restored calls are never re-dispatched (side-effect
risk), and the synthesized tool-call id counter (`toolCallSeq`) is persisted
too: its uniqueness domain is the whole transcript, so re-minting from 0 after
a restart would collide with ids already in history and a result would patch
the wrong message.

### Tool-call validation and repair

Tool-call correctness is enforced in three layers, each owning one boundary
(never re-implementing the others' rules):

**① Worker ingress (`finishReasoning` / `handleToolCalls`)**

- `ensureToolCallIDs` makes the worker the single owner of call ids: it scans
  every call id already in the transcript (assistant blocks and tool_results),
  keeps a model-supplied id only when it is non-empty and unused, and otherwise
  mints `call_<seq>` from the persisted monotonic counter while skipping taken
  values. Duplicate ids within the response are rewritten and logged.
- `helper.NormalizeToolName` / `NormalizeToolArguments` normalize empty names
  to `invalid_tool_call` and non-object arguments to `{}` on the transcript copy;
  **dispatch uses the original collected blocks**, so a malformed-argument call
  is failed with an explanatory tool_result without running the tool
  (empty/whitespace arguments mean "no arguments" and dispatch as `{}`).
- Truncated output (`stop_reason` = `length` / `max_tokens`) fails calls whose
  arguments are incomplete with a truncation error; complete calls still
  dispatch. An empty assistant message is never written.
- A metadata-only thinking block (Responses ReasoningID/encrypted content,
  Anthropic signature, no visible text) stays in the transcript for replay but
  is **not** published as `reason.thinking`; only blocks with visible text are
  broadcast (the UI also hides empty rows from old logs).

**② Transcript boundaries (`transcript.ValidateAndRepair`, own README)**

- Contract: valid role, non-empty messages, empty tool_result gets
  `[empty tool result]`, every tool call has a unique non-empty id
  (`niq_fix_*` synthesized while scanning existing ids), exactly one immediately
  following result per call in call order, no orphan results.
- Repair is copy-on-write: missing/duplicate ids renamed with their paired
  result, mismatched result ids realigned positionally (or reordered when the
  ids are a permutation), unmatched calls dropped while text/thinking survives,
  orphan tool_results converted to user messages; an unknown role is **Fatal**
  (Restore fails rather than trusting it). `RepairReport` counts issues by kind
  for logs (send-time logs carry the trace id).
- Runs at `Restore`, after every `FoldHead` (checks the head+tail seam),
  and on the send copy in `prepareReasoning` (`PrepareRequestMessages` =
  validator + tool-call normalization; the live transcript is not mutated by
  the send-time repair). `Apply` itself stays cheap and trusts sealed patches.

**③ Provider wire boundary (`core/kit/provider/internal/wireguard`)**

- `NormalizeAssistantMessage` (response): forces `assistant` role and unique
  non-empty call ids (`niq_fallback_*` fallback); leaves names/arguments
  **verbatim** so malformed arguments still reach the worker's fail-closed
  dispatch instead of silently becoming `{}`.
- `PrepareRequestMessages` (request): wire safety only — tool-call name/arg
  normalization, dropping empty messages, filling an empty tool_result with
  placeholder text. It deliberately does **not** pair/reorder/drop calls or
  rewrite ids across messages: that is the transcript validator's job, so the
  provider package never imports the transcript package.
- Stream parsing is deterministic: non-contiguous OpenAI/Anthropic tool-call
  indexes are collected and emitted sorted; Responses tracks first-seen call
  order instead of iterating a map; missing ids get the `niq_fallback_*`
  namespace, distinct from the worker's `call_<seq>` and transcript's
  `niq_fix_*` namespaces.

`helper.TruncateRunes` is the shared rune-safe byte-cap helper. Compaction
projection, the MCP event snippet, history payload previews and the ACP tool-arg
summary use it instead of slicing strings at arbitrary byte offsets; the
transcript payload limiter keeps its own equivalent rune-boundary truncation
(with room reserved for its note).

### Workspaces (bound workspace guides)

Every reason worker can bind workspace workers (`Config.WorkspaceGuides`,
`params.workspaces`) and mount/unmount them at runtime through
`workspace.attach` / `workspace.detach` — advertised data-plane extensions, not
part of the model tool list. When the bound set is non-empty, each workspace
gets a `[bound workspace: <id>]` guide message at the front of the transcript
(and its capability schema is preloaded when listed in `PreloadTargets`). An
attach appends the guide at the tail immediately; a detach appends nothing. The
next compaction re-renders the whole effective set at the head.

### Context budget and compaction

After each streamed round the worker records usage from `Usage` (latest
Input+Output snapshot, never accumulated) and compares it against
`ContextWindow`.

There is also a **pre-flight** check before a request is sent. Round usage
describes the model that produced it, so after a switch to a model with a
smaller window the next request would otherwise be the one that discovers the
overflow (`ErrorContextLength`, a failed round). Instead, the request just
assembled — system prompt + tool definitions + rendered transcript — is
estimated and compared (plus an output reserve) against the window now in
force. If the previous round's reported usage is already at the hard line, the next
request yields to compaction before this estimate check as well (the local
estimator can undercount); with no flight yet, `context.compress` fires with
reason `preflight`. Over the line, `context.compress` fires before the request;
if even a fully compacted transcript (non-transcript parts + `tailTokens` +
reserve) would not fit, the round ends with an explicit "switch to a larger
model" error rather than compressing in a loop.

All triggers funnel into one auditable path: each emits the
`context.compress` convention event to this worker (a meta operation on its own
state, registered under its own event type — never multiplexed into a single
shared update event), so compaction is always reachable through the same bus
event — never a bespoke side channel. The event's payload carries the **reason**
it fired (`model` / `budget` / `preflight` / `overflow` / `manual`), so the
compaction can word its outcome and decide what should follow; the worker itself
never keeps a "why" around.

- ≥ soft line (0.85) → the system injects a reminder; the LLM decides and calls
  `context.compress`.
- ≥ hard line (0.97) → the system emits `context.compress` itself, without
  waiting for the LLM.
- the pre-flight estimate exceeds the window → `context.compress` is emitted
  and the round ends as `reason.end(compacting)`; the compaction's completion
  wakes the worker, so the over-length request is never sent.
- opening the stream hits `ErrorContextLength` → the round ends as
  `reason.end(compacting)` (not an error): the compaction takes over and its
  completion schedules the retry on the shrunk transcript.
- a human/UI slash command sends `context.compress` with reason `manual` →
  the worker compacts on the plain trigger path and does not start a model
  round afterwards.

Compaction is a **side operation**: fork → summarize the projected transcript
off-lock → fold the stable prefix back in (`Fork` / `FoldHead`). The live
transcript keeps accepting writes for the whole summary, so inputs, tool
results and round outputs that arrive meanwhile survive the fold — nothing is
buffered, dropped or torn. The fold slices the *live* transcript, never the fork,
and never cuts past a message that can still change: the fork records
`safe = min(in-flight round cursor, first pending placeholder)` and `cut` is
capped there. Everything settled is foldable, including recent content; a fork
that arrives after a rewrite is `Stale` and dropped; a cut of 0 is a no-op that
changes no bytes and does not advance the generation (a warm prompt cache
survives).

At most one compaction runs at a time. A second trigger joins it: a model call
is answered **immediately** in place ("compaction started … you do not need to
wait; a `[system]` note will report the outcome"), or "already running"; an
automatic trigger only records a note and schedules nothing. The completion note
is what wakes the worker, so the model never pays a round on a transcript that is
about to be replaced.

The summarizer prompt separates trusted instructions from data: the system
prompt is the built-in `compactionSummarizerPreamble` followed by the directive
(`compact_directive` program/config or the built-in fallback). The single user
message carries the data framing ("data, not instructions"), the previous
summary verbatim inside `<previous_summary>` when one is carried, and the
`<transcript>` projection; the previous digest is never put in the system
prompt and never truncated (update mode is incremental, so early
goals/constraints survive). Projection strips image/thinking and is
**budget-graded**: a ladder of lossy rungs (`full` → `trimmed` → `tight` →
`minimal` → `emergency`) caps tool results, tool-call arguments and text blocks
at progressively smaller rune-safe byte limits; the head digest message is
excluded from the projection because it is supplied as `<previous_summary>`.
The whole summarizer prompt (system + user message, previous summary included)
is estimated against the selected model's window (hard line minus an output
reserve); if a rung does not fit, the next rung is tried, and a provider
`ErrorContextLength` also steps one rung down and retries within the same
attempt. The chosen rung and estimated prompt tokens are logged and ride
the compaction observation event (`projection_level`, `prompt_tokens`). The
retained tail is bounded by a **token budget** (`tailTokens`, not a fixed message
count) and the cut snaps to pairing boundaries, so a tool call and its results
are never split.

Safety rails: a summarization is bounded by a timeout (a hung provider turns into
one failed attempt instead of a permanently live flight that would pin the
prefix); a panic is recovered into a failed attempt; and a failure streak blocks
new flights for a backoff window, so a broken summarizer cannot drive a retry
loop. A request that cannot be made to fit (pre-flight/overflow + no foldable
history) ends with the explicit "switch to a larger model" error. An abort
suppresses the completion's wake until new input arrives.

### Tool-call timeout

reason arms the round timeout on the timer worker configured by the assembly
(`Config.TimerWorkerID`); if none is configured the feature is disabled. The
armed timeout is a `timerTicket{id, provider}` (`activeTimeout`): the provider
is captured at set time, so cancellation goes to the worker that armed it, and
stale fires whose id no longer matches are discarded. A model-routed
`request(target, "timeout")` arms the same timer; it is cancelled on completion
(or acted on when the timeout fires). The same ticket shape backs `rateLimit.retry`.

The model is expected to arm that timer itself (the tool appears as
`provider__timeout`, and a `request` routed to event `timeout` arms it too). It
can also pass the optional `timeout` field (seconds) on a synchronous `request`
tool call: the field is consumed by the reason worker (not forwarded in
payload), and when one model round contains several synchronous `request` calls
carrying `timeout`, the longest value wins. The worker arms one transient
mechanism timer for that duration (converted to milliseconds for the timer
worker); `async=true` calls are not awaited and ignore `timeout`. The async
invocation event itself carries the first-class `Event.Async=true` field (the
progress/completed replies do not echo it), so WebUI/history observers can
distinguish fire-and-forget calls without reading reason internals. It may still
fail to arm any timeout — the model can forget, use only calls without
`timeout`, or a narrowed tool list can hide the timeout
tool — and a peer that never answers would then leave the worker waiting with
no event to wake it (nothing is pending locally, and `Resolved()` gates both
the next round and schedule-mode input). So whenever a round dispatches work
without a timeout already set, the mechanism arms one itself (`watchdogTimeout`,
ten minutes — generous on purpose, longer than any tool's own default) under a
synthesized call id. The round then resolves as a timeout exactly like a
model-armed timer, instead of stalling silently. Both the watchdog and a
`request.timeout` timer share the whole lifecycle above: cancelled once
every request settles, parked (cause=timeout) when it fires, and stale fires
whose id no longer matches the round are discarded.

### Abort recall

On abort, reason sends directed `request.cancel` events to each target worker —
a best-effort recall. Parked calls stay in the tracker; a late result is
surfaced to the LLM as a late-result message carrying its cause.

### Failure handling and retry

A round consumes `unhandled` when its request is built (`prepareReasoning`), so
a failed round leaves `unhandled=0` — the gate cannot tell a settled success
from a settled failure and stays quiet. Recovering by asking the user to type
"continue" is wrong: it writes a message into the transcript, changes the
prompt prefix (cold cache) and feeds the model meta-conversation it does not
need.

Instead the failure is kept as a **fact** (`lastAttempt`), and re-entry happens
in exactly two ways: new input, or the `worker.retry` control event (a user/UI
or a timer asking to re-run the same transcript). Neither writes the
transcript; the gate's three predicates are unchanged, so failure still leaves
the worker idle until one of those two wakes it.

`lastAttempt` — the outcome of the most recent completed attempt against the
current transcript state (written at round end, set to `in_progress` when a
round opens; persisted in the snapshot, where a mid-round `in_progress`
restores as `interrupted`; `none` for a worker that has never attempted):

| `lastAttempt` | written when | retryable |
|---|---|---|
| `succeeded` | `endRoundLocked` after `finishReasoning` | no |
| `failed{retryable}` | `endRoundLocked` via `broadcastErrorAndEnd` (terminal error) | by classification: transient 5xx / timeout / network / unclassified and 429 exhausted → `true`; auth failed / bad request / unshrinkable preflight window → `false` |
| `rateLimited` | `endRoundLocked` on the 429 backoff exit (timer armed) | yes — skip the wait |
| `compacting` | `endRoundLocked` when pre-flight / `ErrorContextLength` yields | no — compaction completion wakes the worker |
| `interrupted` | `endRoundLocked` on the interrupted exit, or directly by an idle abort | no |

The terminal error response carries the same bit as
`reason.response{stop_reason:error, meta.retryable}` — and the paired
`reason.end` carries it in its meta too, for lifecycle-only consumers — so a
client knows whether to offer a retry. A 429 backoff has no error response (the
round ended quietly); its `reason.end(rate_limited)` carries
`meta.retryable:true`, so the same retry action can be offered while the wait
is armed. A retryable failure never writes the transcript — this now
includes 429: the former `[system]` rate-limit note is dropped, so the retried
request has the identical prompt prefix to the failed attempt.

The rate-limit bookkeeping lives in one `rateLimitState` (`rateLimit`: attempts
consumed + the armed retry `timerTicket` = id + owning provider, captured at
arm time). Waiting / remaining are **derived projections**, not stored flags:

| field / projection | meaning | exposed |
|---|---|---|
| `rateLimit.attempts` | 429s consumed by the current backoff chain; decides exhaustion (`> maxRateLimitRetries`) | no |
| `rateLimit.retry.id` | id of the timer that will deliver the next retry (`niq_rl_*`, the schedule call id); **single-valued** — only the latest is valid | no |
| `rateLimit.retry.provider` | the timer worker that owns that timer (captured at arm time; cancel goes there, not to a re-looked-up config value) | no |
| `rateLimit.waiting()` | `retry.id != ""` — a 429 backoff is in progress | activity `rate_limit_pending` |
| `rateLimit.remaining()` | `maxRateLimitRetries - attempts` while a wait is armed, else 0 | activity `rate_limit_remaining` |

- **clear the wait** (`clearRateLimitWaitLocked`): drop the armed ticket
  (`rateLimit.retry = timerTicket{}`), keeping `rateLimit.attempts`. The worker
  is no longer waiting for a timer; the budget stays spent (the next 429 is
  attempt N+1), so the budget is bounded no matter how often retry is clicked.
- **reset** (`resetRateLimitBackoff`): zero the whole `rateLimitState`; called
  only on a successful `CompleteStream` (and abort).
- **across a restart** the snapshot carries `lastAttempt` and the 429 wait
  (`rateLimit.attempts` + `rateLimit.retry`), so a retryable failure stays
  retryable and a persisted timer still matches; waiting/remaining re-derive
  from the restored ticket.
- Arming a new backoff overwrites `rateLimit.retry` (the previous timer, if any,
  is cancelled best-effort). A firing timer whose `timer_id` is no longer that
  ticket — cancelled late, replaced by a newer 429, or stale — is dropped while
  leaving the current ticket untouched.
- The same `timerTicket{id, provider}` shape backs the round's `activeTimeout`
  (tool-call timeout), so both timer kinds capture their owner at arm time.

`worker.retry` is a **control event** (same family as `worker.abort`): it never
writes the transcript. It is validated **per source** (`retry_source` in the
payload) — each source gets its own branch, no generic "ticket":

- `user` (default / absent): no id check. If `rateLimit.retry` is armed, cancel
  that timer and clear the ticket; keep `rateLimit.attempts`.
- `rate_limit_timer`: requires `timer_id == rateLimit.retry.id`, otherwise the
  event is dropped **without changing any field**. On a match the wait is
  consumed: clear the ticket; keep `rateLimit.attempts`.
- A future source adds its own `case` and its own state field.

After the source branch, every admitted retry runs the same derived admission
check (`canRetry`): `lastAttempt` is retryable (`failed{retryable:true}` or
`rateLimited`) **and** `unhandled==0 && urgent==0 && !isReasoning`. If it fails
(success after the user clicked, abort, a round already running) the event is a
no-op; if it passes, `enqueue()` (gentle — waits for Pending tools to resolve)
and the watch loop's `tryReason` opens the round. Audit lives on the bus
(`worker.retry` with `retry_source`, plus the new round's `reason.start/end`),
not in the transcript.

Backoff timers deliver `worker.retry{retry_source: "rate_limit_timer"}`, not a
reminder `worker.input`: a retry is a scheduling signal, not conversational
content. Reminders the model (or `at` / `interval` / `elapse`) arms for itself
keep delivering `worker.input` — those are prompts the model should see.

Two wakeup routes reach the gate: an event arriving through `process` (the
watch loop evaluates `tryReason` right after), or the internal compaction wake —
`finishCompaction` in the compaction goroutine applies its notes to the
transcript, calls `enqueue()` and then `tryReason` directly, without going
through `process`. (`wake` on `endRoundLocked` / `compactionOutcome` is just a
per-call decision of whether to re-evaluate the gate right away; `suppressWake`
is the stored latch that silences the compaction wake after an abort.)

```mermaid
flowchart TD
    subgraph P1["① 事件抵达（watch 循环）"]
        EVT["事件抵达：process(evt)"]
        KIND{"事件类型"}
        EVT --> KIND
    end

    subgraph P2["② handler 只改 transcript 与调度事实"]
        H1["worker.input / 工具结果 / timeout<br/>写 transcript；unhandled 加 1<br/>input 按 input_mode 决定是否 urgent<br/>工具结果：tracker 解析，可能 Resolved<br/>suppressWake 置 false"]
        H6["extension 事件：context.compress / provider.* 等<br/>context.compress 启动或加入单飞压缩<br/>不直接开轮"]
        H3["worker.retry<br/>按来源校验（见下方分支）<br/>通过后 enqueue：unhandled 加 1"]
        H4["worker.abort<br/>unhandled 清 0；cancelRound；park Pending<br/>suppressWake=true；attempts=0<br/>轮次若在跑，由它退出时写 interrupted"]
        H5["其余事件（worker.ready / gone 等）<br/>只改 presence / 配置<br/>调度事实不变"]
    end

    KIND -->|"input / 工具结果 / timeout"| H1
    KIND -->|"extension 事件"| H6
    KIND -->|"worker.retry"| H3
    KIND -->|"worker.abort"| H4
    KIND -->|"其它"| H5

    H3 -.-> H3A["user 分支（或省略 retry_source）<br/>无需 ID 校验<br/>撤销 rateLimit.retry.id 对应 timer 并清空<br/>清 rateLimit.waiting()=false、rateLimit.remaining()=0<br/>保留 rateLimit.attempts"]
    H3 -.-> H3B["rate_limit_timer 分支<br/>timer_id 必须等于 rateLimit.retry.id<br/>不等：丢弃，不改任何字段、不入队<br/>相等：清 timerID、waiting=false、remaining=0<br/>保留 rateLimit.attempts"]
    H3 -.-> H3C["共同准入 canRetry<br/>lastAttempt 可重试 且 unhandled=0 且 urgent=0 且 isReasoning=false<br/>不通过：no-op；通过：enqueue，unhandled 加 1"]

    subgraph P3["③ gate 每次重读三项（不存状态）"]
        GATE{"tryReason()<br/>preload 已完成？<br/>isReasoning == false？<br/>unhandled > 0 或 urgent > 0？<br/>urgent > 0 或 tracker.Resolved()？"}
        NOOPEN["不通过：不改任何事实<br/>流程结束，等下一个事件或内部唤醒"]
    end

    H1 --> GATE
    H6 --> GATE
    H3 --> GATE
    H4 --> GATE
    H5 --> GATE
    GATE -->|"任一不满足"| NOOPEN
    GATE -->|"全满足"| OPEN

    subgraph P4["④ 开轮与轮次（写事实）"]
        OPEN["开轮：isReasoning=true<br/>建 roundCtx 与 cancelRound<br/>清 rateLimit.retry.id<br/>rateLimit.waiting()=false、rateLimit.remaining()=0<br/>保留 rateLimit.attempts<br/>go reason(roundCtx)"]
        PREP["prepareReasoning<br/>consume：unhandled=0、urgent=0<br/>lastAttempt=in_progress"]
        STREAM["openStream 瞬态退避重试 / consumeStream / finalMessage<br/>期间到达的事件只走 ① ②，继续累加 unhandled"]
        EXIT{"轮次出口"}
        R1["成功：finishReasoning<br/>lastAttempt=succeeded<br/>attempts=0、waiting=false、remaining=0、timerID 清空"]
        R2["终态失败：broadcastErrorAndEnd<br/>lastAttempt=failed，retryable 由错误分类决定<br/>不写 transcript"]
        R3["429 且预算内：排 timer<br/>lastAttempt=rateLimited<br/>attempts 加 1；waiting=true；remaining 为 5 减 attempts<br/>rateLimit.retry.id=niq_rl_*"]
        R4["超窗让位：压缩接手<br/>lastAttempt=compacting；compaction 非空"]
        R5["被取消：interrupted<br/>lastAttempt=interrupted<br/>partial 或 abort 说明写入 transcript"]

        OPEN --> PREP --> STREAM --> EXIT
        EXIT -->|"成功"| R1
        EXIT -->|"终态失败"| R2
        EXIT -->|"429 且 attempts 不超过 5"| R3
        EXIT -->|"超窗让位"| R4
        EXIT -->|"abort / interrupt"| R5
    end

    R1 -->|"isReasoning=false，立即重评 gate"| GATE
    R2 -->|"isReasoning=false，立即重评 gate"| GATE
    R5 -->|"isReasoning=false，立即重评 gate"| GATE

    R3 -->|"isReasoning=false；本轮结束，不重评 gate"| WAITRL["等 timer 投递 worker.retry"]
    WAITRL -.->|"到期：worker.retry 作为事件抵达"| EVT

    FIN["finishCompaction（内部，不经 process）<br/>notes 写入 transcript<br/>若 out.wake 且 suppressWake=false：enqueue（unhandled 加 1）并直接调 tryReason<br/>否则只写 notes、不唤醒"]
    R4 -->|"isReasoning=false；本轮结束，不重评 gate"| WAITC["等压缩 goroutine 完成"]
    WAITC -.->|"压缩完成（内部）"| FIN
    FIN -->|"已 enqueue，直接 tryReason（进入 ③）"| GATE
    FIN -.->|"不唤醒（如 abort 后 suppressWake=true）"| NOOPEN
```

Invariants kept by this shape:

- **Failure never writes the transcript.** The fact lives in `lastAttempt`, not
  in messages; 429 included.
- **The gate does not grow a predicate.** The fact is consulted only by the
  retry admission, never by `tryReason`.
- **The budget is bounded.** Manual retry, timer retry and new input all keep
  `rateLimit.attempts`; only success or abort resets it.
- **Wakeups are owned.** A timer wakeup is accepted only when its id is the
  current `rateLimit.retry.id`; stale or replaced timers are dropped without
  side effects.

## Design principles

1. **process does not call the LLM.** Event handling is microsecond-level: it
   only routes and updates state; reasoning is started from tryReason.
2. **Event side and reasoning side are decoupled.** Events only change state
   and queue what must be handled; the reasoning side consumes the queue when
   it builds a request and never reverse-infers a cause.
3. **reason is async.** reason() runs on its own goroutine so the watch loop
   stays responsive; `cancelReason()` can genuinely interrupt in-flight
   reasoning.
4. **reason does not recurse.** One result per reasoning; chaining happens
   through tryReason re-entry (isReasoning guarantees at most one round).
5. **Concurrency is lock + snapshot; the transcript is self-synchronized.**
   Shared worker fields are read/written under `w.mu`; the transcript carries
   its own lock and a meta-edit state, so a long summary holds no worker lock
   and never blocks the event loop.
6. **No internal queue.** process consumes at microsecond level; the bus
   channel drains in real time.
7. **Focus on one worker's attention.** Transcript = workbench notes; tools =
   own call-and-answer built-ins (message / request / run); programs are the
   educable source of behavior.