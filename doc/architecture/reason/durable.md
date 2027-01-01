# Reason worker durable state architecture

**English** · [简体中文](durable.zh-CN.md)

> Status: as-built (2027-01-01). Covers `core/workers/reason`, `core/kit/baseworker/durable.go`, `core/runtime/lifecycle`, and standalone assembly.
>
> Code map: `core/workers/reason/base.go`, `core/workers/reason/state.go`, `core/workers/reason/provider.go`, `core/workers/reason/readme.go`, `core/kit/baseworker/durable.go`, `core/runtime/lifecycle/lifecycle.go`, `app/standalone/worker/builtin/inject.go`, `app/standalone/worker/builtin/workers/reason.go`, `app/standalone/store/state.go`.
> Runtime behavior also lives in [`core/workers/reason/README.md`](../../../core/workers/reason/README.md); persistence mechanics in [`core/kit/baseworker/README.md`](../../../core/kit/baseworker/README.md) and [`core/runtime/lifecycle/README.md`](../../../core/runtime/lifecycle/README.md).

---

## 1. Scope and goals

Reason worker durability answers two questions:

1. **Which runtime state must survive an activation or process restart?**
2. **While the worker mutates state under its lock, how does that state become a snapshot and reach disk safely, asynchronously, and in order?**

Design goals:

- **Content and mechanism stay separate**: reason owns what is in the snapshot and how to restore it; baseworker supplies the generic change signal and async loop; lifecycle decides Checkpoint / Suspend / Resume; the store handles atomic writes.
- **A clear lock boundary**: state capture gets a consistent view under `w.mu`; persistence I/O never runs under `w.mu`.
- **Never block the event loop**: a handler holding the lock only raises a non-blocking signal; snapshotting and I/O happen later on a dedicated goroutine.
- **Coalesce and serialize**: a burst of changes collapses into a small number of checkpoints; durable callbacks for one worker run serially so snapshots cannot overwrite each other out of order.
- **Never overwrite disk with an empty state**: a lazily restored worker materializes its snapshot before Snapshot; shutdown snapshotting skips an untouched lazy worker.
- **Semantics remain consistent after restore**: transcript, tool-request tracker, synthesized tool-call sequence, retry and rate-limit facts restore coherently, and an in-flight round that cannot survive a restart is normalized into an explainable state.

Core invariants:

- `NotifyDurableChange()` only records a signal; it never invokes the callback inline. It is safe to call while holding `w.mu`.
- `Snapshot()` acquires `w.mu` itself; the durable callback must not hold that lock when calling it.
- A snapshot contains runtime state only; worker declaration/configuration (provider, model, programs, workspaces, budget params, …) comes from manifest params and is not duplicated into the snapshot.
- The transcript and its pending tool placeholders must be captured together with `requestTracker` in the same snapshot.
- Restore never re-dispatches tool calls that were already issued; every restored wait is parked with restart semantics.

---

## 2. Persistence boundaries

Four kinds of data live around a reason worker and must not be conflated:

| Data | Storage / owner | Content | Part of reason snapshot? |
|---|---|---|---|
| Worker declaration | `workers.json` / manifest store | id, type, provider/model, context window, programs, workspaces, budgets, etc. | No |
| Reason runtime snapshot | `state.json` `snapshot` field / `store.State` | transcript, request tracker, tool-call sequence, context usage, retry/rate-limit facts, runtime overrides | Yes |
| Event history | eventbus durable event store | non-`Transient` event stream for history/audit/replay | No; orthogonal to worker snapshots |
| Activity | activity sidecar / `store.Activity` | derived `last-active` timestamp for ordering | No; never triggers a snapshot write |

Boundary rules:

- **Configuration is declaration; runtime results are snapshot.** For example, `provider.switch` changes provider/model/context window through `PatchConfig` into manifest params; only a change to snapshot-owned `reasoning_effort` triggers a durable checkpoint.
- **Frequent events do not rewrite the transcript snapshot per event.** Reason's `OnActive` only updates the lightweight activity sidecar; current explicit `NotifyDurableChange` calls cover runtime effort changes and readme updates. Transcript durability is captured at lifecycle snapshot boundaries.
- **Timers belong to the timer worker.** The reason snapshot stores only the rate-limit retry timer id and provider ticket; waiting/remaining are re-derived locally after restore.

---

## 3. Overall architecture diagram

```mermaid
flowchart LR
  subgraph R["Reason worker runtime layer (core/workers/reason + core/kit/baseworker)"]
    STATE["mutate durable state under the lock<br/>reason handler / provider / readme"]
    SIG["coalesce one durable-change signal<br/>BaseWorker.NotifyDurableChange"]
    DLOOP["run callbacks serially off the event loop<br/>BaseWorker.StartDurableLoop"]
    SNAP["capture and serialize a consistent snapshot<br/>BaseReasonWorker.Snapshot"]
    RESTORE["restore and normalize runtime state<br/>BaseReasonWorker.Restore"]
  end

  subgraph A["Standalone assembly layer (app/standalone/worker)"]
    SINK["wire the signal to lifecycle management<br/>builtin.DurableSink"]
    TRIG["point-load and trigger restore on demand<br/>wireRestoreTrigger"]
  end

  subgraph L["Lifecycle and storage layer (core/runtime/lifecycle + app/standalone/store)"]
    CHK["run a checkpoint and track snapshot sequence<br/>lifecycle.Controller.Checkpoint"]
    LIFE["take snapshots at suspend/restart/shutdown<br/>lifecycle.Controller.Suspend / SnapshotAll"]
    STORE["atomically write the worker state file<br/>store.State.SaveState"]
    LOAD["point-read state and snapshot<br/>store.State.LoadState / LoadStateStatus"]
  end

  STATE --> SIG
  SIG -. "capacity-1 signal channel" .-> DLOOP
  DLOOP --> SINK
  SINK --> CHK
  CHK --> SNAP
  SNAP -->|"snapshot bytes"| CHK
  CHK --> STORE
  LIFE --> SNAP
  LIFE --> STORE
  STORE --> LOAD
  LOAD --> TRIG
  TRIG --> RESTORE
```

Responsibility boundaries:

- **Worker runtime layer**: decides snapshot content and restore semantics; mutating under the lock only raises a signal.
- **Standalone assembly layer**: injects `OnDurableChange` and the restore trigger into constructed workers; connects core workers to lifecycle and the store.
- **Lifecycle and storage layer**: coordinates snapshot timing, concurrency, and atomic persistence; it does not interpret reason's snapshot JSON.

---

## 4. Durable-change signal and the durable loop

### 4.1 Why a dedicated goroutine exists

Event handlers usually mutate state while holding `w.mu`:

```text
holding w.mu
  → mutate transcript / effort / readme
  → need to save a snapshot
```

Calling `Snapshot()` or writing disk inline would mean:

```text
holding w.mu → Snapshot() tries to take w.mu again → deadlock
holding w.mu → store.SaveState() does I/O / takes store locks → blocks the event loop and risks lock inversion
```

The mechanism is therefore split into "raise a signal" and "run the callback later":

```mermaid
sequenceDiagram
    participant H as mutate state under worker lock<br/>reason handler
    participant S as coalesce durable-change signal<br/>baseworker.NotifyDurableChange
    participant D as run persistence callbacks serially<br/>baseworker.StartDurableLoop
    participant C as orchestrate a lifecycle checkpoint<br/>lifecycle.Controller.Checkpoint
    participant W as capture a consistent snapshot<br/>BaseReasonWorker.Snapshot
    participant DB as atomically write the state file<br/>store.State.SaveState

    H->>H: w.mu.Lock(); mutate state
    H->>S: NotifyDurableChange()
    Note over S: capacity-1 channel; drop when a signal is already pending
    H->>H: w.mu.Unlock()
    S-)D: wake the durable goroutine
    D->>C: DurableSink → Checkpoint(id)
    C->>W: Snapshot()
    W->>W: EnsureRestored(); w.mu.Lock(); serialize; Unlock
    W-->>C: snapshot bytes
    C->>C: verify still running; update entry.snapshot / snapSeq
    C->>DB: SaveState(id, running, snapshot)
    DB-->>C: atomic write complete
```

### 4.2 Signal coalescing

`NotifyDurableChange()` performs a non-blocking send to a capacity-1 channel:

- if a signal is already pending, the new one is dropped;
- this is safe because the pending callback has not run yet, so its later snapshot already includes the latest state;
- if state changes while the callback is running, the channel is empty and another signal is queued, causing one more save of the newest state after the current callback returns.

A burst therefore usually produces one or two writes instead of one write per event.

### 4.3 Lifecycle and startup

- After creating the activation-scoped `runCtx`, `BaseReasonWorker.Start` calls `StartDurableLoop(runCtx)`.
- The durable goroutine shares the event loop's lifetime: today `Stop()` cancels `runCtx`, which makes the goroutine exit.
- Without an injected `OnDurableChange`, no goroutine starts and `NotifyDurableChange` is a no-op.
- One goroutine invokes callbacks serially; two durable callbacks never run concurrently for the same worker.

### 4.4 Current trigger sites

| Trigger | Location | Snapshot fields written | Fields not in snapshot |
|---|---|---|---|
| `provider.switch` changes thinking effort | `core/workers/reason/provider.go` | `reasoning_effort` | provider, model, context window go to declaration params |
| `worker.readme.update` changes whoami/focus | `core/workers/reason/readme.go` | `whoami`, `focus` | display label goes to declaration params |
| Suspend / restart / clean shutdown | lifecycle | complete `reasonState` | configuration still owned by the declaration |

Note: transcript appends do not trigger durable-change; they are captured at lifecycle snapshot boundaries such as Suspend / Restart / SnapshotAll. `OnActive` writes only the lightweight activity sidecar and explicitly does not trigger durable-change.

---

## 5. Snapshot contents

`BaseReasonWorker.Snapshot()` returns a `reasonState` JSON blob:

| Field | Content | Restore semantics / reason |
|---|---|---|
| `transcript` | raw transcript blob | restores the full conversation and prompt structure; failure is fatal to recovery |
| `requests` | `requestTracker` blob | restored together with pending transcript placeholders; corrupt data is logged and tolerated |
| `tool_call_seq` | monotonic counter for synthesized tool-call ids | uniqueness domain is the entire transcript; restarting from zero would collide with history |
| `context_usage` | context accounting of the last completed round | preserves `context.status` reporting after restore |
| `last_attempt` / `last_attempt_retryable` | outcome and retryability of the latest attempt | preserves `worker.retry` admission; `in_progress` restores as `interrupted` |
| `rate_limit_retry_timer_id` / `rate_limit_retry_timer_provider` / `rate_limit_attempts` | 429 retry ticket and consumed budget | stays aligned with the timer worker's persisted timer id; waiting/remaining are re-derived |
| `reasoning_effort` | runtime-selected thinking intensity | valid canonical values override the config seed; invalid values are logged and ignored |
| `whoami` / `focus` | worker self-description | runtime edits override the config seed; an empty value can be a deliberate clear |

Not in a reason snapshot:

- declaration configuration such as provider / model / context window cap / programs / workspaces / budget params / preload targets;
- the current round's execution slot, cancel function, round cursor / anchor, and tool timeout wait;
- in-flight compaction flights and failure counters;
- derived runtime facts such as peers, presence, activity facts, and preload progress.

---

## 6. Snapshot and Restore

### 6.1 Snapshot

```text
Snapshot()
  1. EnsureRestored()     // materialize disk snapshot first on lazy workers; never overwrite it with an empty one
  2. w.mu.Lock()
  3. transcript.State() + requestTracker.State()
  4. copy scalar facts into reasonState
  5. json.Marshal(reasonState)
  6. w.mu.Unlock()
  7. return snapshot bytes (the caller writes outside the lock)
```

Points:

- The public `Snapshot` contract acquires the lock itself; callers must not call it while holding `w.mu`.
- Inside the lock it only captures memory state and serializes; it performs no disk I/O and no lifecycle callback.
- `EnsureRestored` prevents a lazily restored worker from overwriting disk before it has loaded its state.

### 6.2 Restore

Restore is called after construction and before Start, and by the lazy-restore trigger:

```text
Restore(blob)
  1. decode reasonState
  2. restore transcript (failure returns an error)
  3. restore toolCallSeq, contextUsage, lastAttempt, rateLimit, effort, whoami/focus
  4. lastAttempt=in_progress → interrupted (the round no longer exists after restart)
  5. restore requestTracker; corruption is logged and does not block startup
  6. park every restored pending request with restart semantics and rewrite placeholders
  7. reclassify previously parked async calls as restart-interrupted
  8. promptSent=true when the restored transcript is non-empty
  9. MarkRestored(); announce ready again if the worker already started
```

Consistency guarantees:

- transcript and tracker are captured/restored as a pair, so a pending placeholder never lacks a tracker entry;
- restored tool calls are never re-dispatched, avoiding duplicate side effects;
- late tool results are handled as late results without corrupting transcript pairing;
- `toolCallSeq` stays monotonic so new tool-call ids cannot collide with history.

---

## 7. Lifecycle, persistence timing, and lazy restore

### 7.1 Snapshot timing

| Scenario | Entry point | Persisted state | Behavior |
|---|---|---|---|
| Explicit runtime durable change | `DurableSink` → `lifecycle.Controller.Checkpoint` | `running` | takes snapshot, updates memory cache and `snapSeq`, atomically writes disk; does not hold the per-id lifecycle lock |
| Manual/automatic suspend | `lifecycle.Controller.Suspend` → `suspendLocked` | `suspended` | current implementation calls `Snapshot()` then `Stop()`, closes the channel, clears live references, saves state |
| Restart | `lifecycle.Controller.Restart` | `suspended` then `running` | suspends to save a snapshot, rebuilds, restores and starts; drops the blob on a type change |
| Clean shutdown | `ControlPlane.Stop` → `Controller.SnapshotAll` | `running` | snapshots restored running workers and writes disk, then StopAll; skips untouched lazy workers |
| Destroy | `lifecycle.Controller.Destroy` | deleted | after successful Stop, removes the entry and deletes persisted state |

Checkpoint/Suspend race:

- `Checkpoint` intentionally does not take the per-id lock because it runs on the worker's durable goroutine and may overlap Suspend.
- Each entry tracks `snapSeq`; Checkpoint updates the cache and writes `running` only if the worker is still running and still the same live instance.
- If Suspend observes that `snapSeq` changed, it keeps the newer checkpoint snapshot so an older snapshot cannot overwrite it.

### 7.2 Lazy restore

When standalone assembly has point-read capability (`LoadStateSnapshot`):

- SpawnSpec sets `LazyRestore`;
- `wireRestoreTrigger` injects a restore trigger that point-reads `LoadState(id)` and calls `Restore(snapshot)`;
- the worker starts without loading the large snapshot and reports `Restored()==false`; preload is deferred until after restore and start;
- when the first event needing restored state arrives, baseworker's `EnsureRestoredFor` synchronously triggers the one-shot point-read restore before dispatch;
- besides the generic rule, `reasonNeedsRestore` requires restore for transient queries that still depend on persisted state: `context.status`, `provider.*`, `worker.readme`, and `worker.readme.update`;
- `worker.activity.status` deliberately does not force restore because activity is live-only;
- `Snapshot()` calls `EnsureRestored` itself, so even an accidental snapshot cannot overwrite disk with blank state;
- `SnapshotAll` explicitly skips a lazy worker with `Restored()==false`, leaving its disk snapshot untouched.

Lazy recovery also relies on point/status reads:

- `LoadStateStatus(id)` parses only the `state` field of `state.json` to decide running/suspended without decoding the large snapshot;
- `LoadState(id)` or the restore trigger reads the snapshot only when it is actually needed.

---

## 8. Storage format and concurrency guarantees

### 8.1 `state.json`

A worker state file looks like:

```json
{
  "state": "running",
  "snapshot": { "transcript": {}, "tool_call_seq": 12 }
}
```

- `snapshot` is stored as raw JSON, avoiding double escaping;
- `SaveState` validates that the snapshot is valid JSON;
- writes use atomic replacement so recovery or migration never sees a half-written file;
- a missing or corrupt file is treated as "no state" so one bad file cannot block project startup;
- `Delete` removes the worker directory including the activity sidecar.

### 8.2 Concurrency and errors

- State fields are protected by `BaseReasonWorker.mu`; Snapshot gets a consistent view under the lock.
- The durable callback does not hold `w.mu`; Snapshot acquires it, so it does not directly deadlock against a lock-holding handler.
- The durable loop invokes callbacks serially; `Checkpoint` persistence should be treated as potentially slow and runs neither under the worker lock nor the lifecycle registry lock.
- If `Checkpoint` sees the worker stopped or the instance replaced, it returns an error and does not resurrect a suspended/destroyed worker.
- A Checkpoint error from the durable callback is logged by the assembly; the worker keeps running and disk retains the last successful snapshot.
- During recovery, transcript restore failure fails worker recovery; tracker restore failure degrades only late-result matching.

---

## 9. Trade-offs and current boundaries

### 9.1 Why not hold the lock and call `snapshotLocked` then save directly

- `snapshotLocked` only solves taking a snapshot; it cannot safely solve disk writes:
  - doing I/O under `w.mu` blocks the event loop, idle checks, and other state access;
  - it introduces a `w.mu → store/controller lock` order that can invert against lifecycle paths;
  - asynchronous sources (LLM completion, timer, configuration change, readme) do not all share one handler return point.
- The durable loop moves snapshot capture and persistence outside the lock while a capacity-1 signal coalesces bursts and one goroutine serializes ordering.

### 9.2 Known as-built boundaries

The following describe the current implementation; future work needs an explicit design:

1. **Stop is not yet a full graceful shutdown.** `BaseReasonWorker.Stop()` currently only cancels `runCtx` and clears `started`; it does not wait for the event loop, in-flight LLM/compaction tasks, mailbox drain, or the durable goroutine. The current suspend path is "Snapshot then Stop". A future `Shutdown(ctx)` must coordinate stopping intake, cancelling in-flight work, waiting for tasks and the current delivery Ack, draining/closing the mailbox, and only then taking the final snapshot of a stable worker.
2. **Scheduling counters are not in the snapshot yet.** `reasonState` does not currently persist `unhandledCount` / `urgentCount`; a future change will snapshot and clamp-restore them and trigger `tryReason` after preload when work remains.
3. **Lifecycle entries still cache snapshot bytes.** Resume currently depends on the in-memory snapshot in the entry; future work will clear the cache after a successful write and point-load from disk on Resume to reduce resident memory.
4. **The durable loop has no separate flush barrier.** It exits on `runCtx` cancellation; final consistency relies on lifecycle snapshot boundaries (Suspend / SnapshotAll). Graceful shutdown should explicitly wait for the durable loop and serialize the final save.
5. **Transcript changes are not checkpointed per event.** This is a cost trade-off: avoid rewriting a large snapshot for every message. Suspend/restart/clean shutdown capture the latest transcript; only runtime metadata that needs independent persistence raises an explicit signal.

---

## 10. Code map

| File | Responsibility |
|---|---|
| `core/workers/reason/base.go` | `Config.OnDurableChange`, starting the durable loop in `Start`, `Stop`, `Snapshot`, `Restore`, restore normalization, lazy-restore filter |
| `core/workers/reason/state.go` | grouped round / pending / preload / compaction / rate-limit state and ownership |
| `core/workers/reason/provider.go` | provider/effort switching; raises `NotifyDurableChange` on effort changes |
| `core/workers/reason/readme.go` | readme updates; raises `NotifyDurableChange` when whoami/focus changes |
| `core/kit/baseworker/durable.go` | coalescing signal mechanism: `SetOnDurableChange` / `NotifyDurableChange` / `StartDurableLoop` |
| `core/kit/baseworker/serve.go` | generic serve lifecycle and lazy-restore gate (`EnsureRestored` / `PrepareEvent`) |
| `core/runtime/lifecycle/lifecycle.go` | `Checkpoint`, `Suspend`, `Resume`, `Restart`, `SnapshotAll`, `RestoreSuspended`, `snapSeq` |
| `core/runtime/lifecycle/store.go` | `WorkerStore` and `StateRecord` contracts |
| `app/standalone/worker/builtin/inject.go` | `DurableSink` injection: connects worker signals to `Manager.Checkpoint` |
| `app/standalone/worker/builtin/workers/reason.go` | reason SpawnSpec, `LazyRestore` flag, and `wireRestoreTrigger` |
| `app/standalone/worker/builtin/workers/reason_family.go` | restore-trigger injection implementation |
| `app/standalone/store/state.go` | atomic `state.json` read/write, point reads, and status-only reads |
| `app/standalone/worker/controlplane.go` | `ControlPlane.Stop` runs `SnapshotAll` then `StopAll` |
| `core/runtime/eventbus/engine.go` | independent event-persistence boundary (`Transient` filtering and store hook) |

---

## 11. Test entry points

- `core/kit/baseworker/durable_test.go`: signal coalescing, no-op without callback, concurrent summary counts;
- `core/workers/reason/base_test.go`: snapshot/restore, lazy restore on stateful events, Snapshot materializing a lazy worker, pending/async restart parking, toolCallSeq recovery;
- `core/workers/reason/worker_test.go`: snapshot/restore round trip, bad blob, empty messages;
- `core/workers/reason/effort_test.go` / `provider_test.go`: effort durability, switch triggering the durable callback, restore overriding the config seed;
- `core/workers/reason/readme_test.go`: readme persistence and restore;
- `core/runtime/lifecycle/manager_test.go`: Checkpoint, RestoreSuspended, Checkpoint/Suspend race, SnapshotAll skipping untouched lazy workers;
- `app/standalone/store/state_test.go`: state atomic persistence, independent activity persistence, corruption tolerance;
- `app/standalone/worker/controllers_test.go`: recovery, checkpoint, and lifecycle state restoration.
