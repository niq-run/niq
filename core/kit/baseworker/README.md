# baseworker — the shared base every built-in Go worker embeds

`baseworker` is the `core/kit/` part that every built-in Go worker embeds to get
the repetitive plumbing for free: an id, its announcement (`Presence`), the
tool-request reply helpers, argument readers, the extension registry, the
catalog/readme conventions, the durable-change signal, and the last-active
stamp. The contracts it partially implements (`Worker` / `ManagedWorker`) stay in
`core/worker`; workers like `reason`, `directory`, `host`, `mcp`, `program` hold
it and add their own event loop on top.

## The shape: identity, presence, replies, extensions

`NewBaseWorker(id, ch)` binds the worker's id and its worker-side bus channel.
The id is injected by the holder — `baseworker` never decides who it is.
`Presence` (type, description, publishes) is the roster announcement, set once
with `SetPresence` and refreshed with `SetDescription`; `AnnounceReady`
broadcasts it, and `AnswerHealth` answers a directed `worker.health` request.

Tool-serving is the bulk of it. `ParseToolCall(evt)` reads the common fields of
an invocation (the event type IS the tool name, the payload IS the arguments).
Replies go out through `ReplyCompleted` / `ReplyCanceled` / `ReplyString` / `ReplyObject` /
`ReplyObjectTransient`, with `ReplyFailed`, `ReplyRejected` and `ReplyUnknownTool`
for the error paths; every reply echoes the request id and trace. `ArgString`,
`ArgInt` and `ArgStrings` read JSON-decoded arguments without per-call type
switches.

The `Extension` registry is the uniform "what does this worker respond to, and
how". `Register(ext, handler)` binds an event type to a handler, `Unregister`
withdraws it, and `DispatchExtension` routes an arriving event (with
`worker.discover` / `worker.health` handled first). Handlers run outside the
registry lock, so a handler may register more; an `Internal` extension is
refused to any peer that is not its owner.

## The peer-facing contract: catalog, readme, schema

The registry is also the source for what peers see. `CapabilityIndex`,
`CapabilityDetail`, `Contract`, and `WatchEntries` render it, and
`worker.discover` answers at three depths (index, full, single capability).
`RegisterCapabilityNotes` attaches per-capability prose shown only in the
single-capability answer. `RegisterReadme` registers `worker.readme`, whose text
a declaration can override or append (`readme`, `readme_append`) with `{{key}}`
params. `ObjectSchema`, `ArraySchema` and `StringSchema` keep declared
request/response shapes consistent — they document, they do not validate.

## Credentials

Every worker can be handed a read-only credential handle: `SetCredentials(c)`
stores a `Credentials` capability whose only operation is `Resolve(value)` — a
`vault://NAME`, `env://NAME` or `file:///path` reference, or an inline `${...}`
placeholder, expanded to the secret. The handle is global (a user-level resource
shared by every project), injected at construction; the interface says nothing
about storage, so a keychain or database backend can replace the file store
without touching worker code, and a future permission model can narrow the same
handle. A worker decides *when* to resolve: a per-request transport every call,
a per-build path once. Creating a credential is a management action, not
something a worker does; `Credentials()` returns nil for a host that wired
none.

## Durable changes and declaration edits
Persisting means `Snapshot()`, which takes the worker's own lock — the lock a
handler already holds when it changes state. So `NotifyDurableChange` is a
signal, not an action: non-blocking, coalescing bursts, with
`StartDurableLoop(ctx)` (or `StartDurableLoopTracked(ctx, wg)` for shutdown
accounting) delivering the installed `SetOnDurableChange` callback on a
goroutine free to take the lock until ctx is cancelled. `PatchConfig` forwards a merge patch to
the assembly-injected `SetConfigPatcher` (or returns `ErrConfigUnavailable`): the
worker asks the control plane to persist, it does not write its own declaration.

## Lazy restore

`SetRestoreTrigger(triggerRestore)` installs the assembly-supplied restore
trigger on the shared restore gate. A lazy worker starts with
`Restored() == false`; `PrepareEvent` (called by `Step`, `DispatchExtension`,
and each worker's event loop) checks the gate before responding and invokes
`triggerRestore()` once, synchronously. The trigger does one thing: point-load
the worker's persisted snapshot and call the worker's normal `Restore` method;
`MarkRestored()` records success. Presence/health/discovery and transient
live-only events return without triggering it. The gate lives behind a pointer
in `BaseWorker`, so all copies share it.

## Inbox and graceful shutdown

`OpenInbox` returns an `Inbox` over the injected mailbox: `ServeDeliveries` /
`ServeInbox` loop on `Inbox.Take(ctx)` and call `Ack` only after the handler
returns. `Inbox` implements `coreworker.InternalSink` (`Submit`) for activation
local self-inbound events and exposes `CloseInbound`, `Drain(ctx)` and `Close`
so an embedding worker can stop accepting inbound, keep processing and
acknowledging already accepted deliveries, and wait for the drain before
closing. `BaseWorker.SelfSink()` returns the current activation's internal
sink. `DetachInbox` forgets the activation inbox after a successful shutdown.
Reason keeps separate work and inbox contexts so cancelling outbound executors
does not cancel the serve/drain loop prematurely.

The worker's outbound surface is `BaseWorker.Bus` (`corebus.WorkerEgressPort`):
`Send` / `Broadcast` only, with no connection identity or close semantics.
`MailboxOpener` takes `(ctx, workerID)`; the deployment binds the activation
`ExternalSource` / lease in the opener. `LegacyChannel()` is a temporary bridge
for the existing standalone direct-channel adapter and is removed when the
standalone dispatcher is wired.

## Activity

`TouchActive` records that the worker was just used, `TouchActiveAt` records a
specific moment (never moving the stamp backwards), and `LastActive` reads it
back. It lives here rather than in each worker because it is about an event
*reaching* a worker, not about what the worker does with it — what counts as use
stays the worker's policy (reason, for instance, ignores `worker.ready` / `gone` /
`health`). Persistence belongs to the owner: `SetOnActive(fn)` installs the sink
(the standalone assembly writes a small activity index), and nil keeps the stamp
in memory. Activity never raises the durable-change signal — that would rewrite a
transcript-sized snapshot for every received event.

## Boundaries and place in the ladder

`baseworker` owns no event loop. `Start` is an intentional no-op: the concrete
worker starts its own loop and calls `AnnounceReady` / `StartDurableLoop` itself.
It is generic bus machinery — it knows nothing about LLMs or what a worker
persists, and holds no identity of its own. Subscriptions are the identity's
`SubscribeAllow`, a control-plane attribute, not registered here. Structs stay
copyable by value: registry, notes, presence, durability and activity state sit
behind pointers so copies share one state.

## Minimal usage

```go
w := baseworker.NewBaseWorker(id, ch)
w.SetPresence(baseworker.Presence{Type: "demo", Description: "…"})
w.Register(baseworker.Extension{
    Event:      "demo.echo",
    Parameters: baseworker.ObjectSchema(map[string]any{"text": map[string]any{"type": "string"}}),
}, func(evt event.Event) {
    tc := baseworker.ParseToolCall(evt)
    w.ReplyString(tc.CallerID, tc.CallID, baseworker.ArgString(tc.Args, "text"), tc.TraceID)
})
w.SetOnDurableChange(func() { /* Snapshot and persist */ })
w.StartDurableLoop(ctx)
```

## Files

| File | Responsibility |
|---|---|
| `base.go` | id, `Presence`, `PatchConfig`, `ToolCall`, and the reply/argument helpers |
| `extension.go` | the `Extension` registry, protocol answers, `AnnounceReady` |
| `catalog.go` | the discover catalogue: index/full/detail rendering and notes |
| `readme.go` | `RegisterReadme` and the `{{key}}` param renderer |
| `schema.go` | `ObjectSchema` / `ArraySchema` / `StringSchema` constructors |
| `durable.go` | `SetOnDurableChange` / `NotifyDurableChange` / `StartDurableLoop` / `StartDurableLoopTracked` |
| `inbox.go` | `Inbox` (`Take` / `Submit` / `Ack` / `CloseInbound` / `Drain` / `Close`) and `OpenInbox` / `DetachInbox` / `SelfSink` |
| `serve.go` | `Serve` / `StartServing` / `Step` for standard workers, `ServeEvents` — the shared custom-worker loop over `busCh` with restore gating and a handler callback — and the lazy-restore gate (`SetRestoreTrigger`, `EnsureRestored` / `EnsureRestoredFor`, `PrepareEvent`, `MarkRestored`, `Restored`, `NeedsRestore`) |
