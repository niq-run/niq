# requesttracker — the requests a worker issued

`requesttracker` tracks the bus-side half of a tool call. A tool call has two
names: the LLM sees a tool call in the transcript, while the worker invokes the
capability on the bus under its own event type and waits for the
`request.completed` / `request.failed` / `request.rejected` result that echoes
the call's `RequestId`. This package owns only the pending map — which issued
requests are still awaited, which were parked, and why — so late results can be
matched and framed. It is used by `core/workers/reason` (`BaseReasonWorker`),
which keeps one tracker as worker state and rides it in snapshots.

## The shape — map, states, causes

`RequestTracker` is a `sync.Mutex`-guarded `map[callID]*TrackedRequest`. A
`TrackedRequest` records `CallID`, `Name` (the model-facing tool name), `Event`
(the capability event it was dispatched as — differs from `Name` for the
generic `request` tool), `TargetID` (the worker it was sent to, kept for
recall), a `RequestStatus`, and a `ParkCause` (meaningful only when parked).
Status is deliberately narrow:

| Status | Meaning |
|---|---|
| `RequestPending` | active: the reasoner is still waiting |
| `RequestParked` | no longer awaited, but a result may still arrive late |

`PreemptCause` is the "why a wait stopped" vocabulary shared by parking and
round scheduling: `PreemptCauseInput`, `PreemptCauseTimeout`, `PreemptCauseAbort`,
`PreemptCauseRestart`, `PreemptCauseReminder`, `PreemptCauseNoDispatch`, the
neutral fallback `PreemptCauseSuperseded` (kept distinct from `Input` so the
model never wrongly believes the user typed), and `PreemptCauseAsync` (not a
preemption: a fire-and-forget task parked at dispatch time whose late result is
still matched).

## Lifecycle

`Add(targetID, toolCalls)` records tool-call blocks as `Pending`; `AddEvent(targetID,
eventType, toolCalls)` also records the dispatched capability event. `HandleResponse`
matches a result event by `evt.RequestId` against a `Pending` request, removes
it, and returns it (the result event no longer self-describes the tool name, so
the matched `Name` is the source). `ParkAll(cause)` flips every still-`Pending`
request to `Parked` with the cause and returns them; already-resolved ones are
gone. `ResolveLate` matches a result against a `Parked` request as a late result,
removes it, and returns it for contextualized framing. `Resolved` reports whether
nothing is still `Pending`. `TrackedRequests` returns a stable, copied snapshot of
every request still in the map (Pending and Parked) for observer status — this is
how activity facts expose background `async` tasks after the round goes idle.

## Snapshot and restore

`State` serializes every request still in the map; an empty tracker yields a
`nil` blob so a quiet snapshot does not grow. `Restore` is faithful — a `Pending`
call comes back `Pending` — but drops entries that could never be matched (no
call id, or a status that is neither `Pending` nor `Parked`), since both
`HandleResponse` and `ResolveLate` would skip them forever.

## Boundaries and where it sits

It manages the map only. It does **not** publish the invocation or
`request.cancel` events (the caller does), interpret the outcome (completed /
failed / rejected are message-level and built by the caller from the event), or
track terminal outcomes. Deciding what a restored `Pending` wait still means is
also the caller's policy, not this package's. It imports only `core/itfs/event`
and `core/itfs/llm`, in the `workers` layer, with no edge to another worker's
package.

```go
rt := requesttracker.NewRequestTracker()
rt.Add(targetID, toolCalls)                        // -> Pending
rt.AddEvent(targetID, eventType, toolCalls)        // -> Pending + dispatched event
if tr := rt.HandleResponse(evt); tr != nil { /* tr.Name, build message */ }
rt.ParkAll(requesttracker.PreemptCauseTimeout)     // -> Parked
late := rt.ResolveLate(evt)                        // late result on a parked call
_ = rt.Resolved()
snapshot := rt.TrackedRequests()                 // stable copy for observers
```
