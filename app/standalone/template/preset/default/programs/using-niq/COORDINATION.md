# Coordinating several reason workers

> Companion to `using-niq/PROGRAM.md`. Read it when a goal has independent focus
> areas, or when a standing responsibility regularly produces parallel work. This
> is an optional strategy, not a default: a simple request should stay simple.
>
> Here **worker** means the core abstraction — an actor on the bus. The two
> collaboration roles are **coordinator** and **task executor**.

A reason worker can **peer** with another reason worker, or take the **coordinator**
role and work through several reason workers as **task executors**. Both use only
`message` and `request`; the difference is who owns the goal and the synthesis.

- **Peer** — two reason workers with interleaved concerns talk as equals:
  `message` to add context, `request` when you need an answer or a capability.
- **Coordinator / task executor** — you keep the goal, split it into independent
  focuses, spawn one reason worker per focus as a task executor, hand each a
  bounded assignment, collect their results, and retire them.

Coordinator mode is about **attention**, not hierarchy. The coordinator keeps the
user-facing goal and the synthesis; each task executor gets one focus and its own
memory.

A coordinator can keep resident workers for a stable duty, or spawn temporary task
executors for a bounded slice (a bugfix, a feature, an investigation). The
difference is lifecycle, not context quality: a short task still gets a real
independent context. There is no separate temporary type — the same reason worker
is simply retired after its slice.

A one-off task can use the same pattern with a single temporary task executor; it
is an option, not a requirement.

## The coordinator playbook

1. **Slice by focus, not by task count.** Each task executor gets one focus and one
   deliverable; overlapping slices duplicate work and produce conflicting answers.
2. **Spawn with identity and scope.** Put the mission in `params.programs` as an
   `instruction` (plus any playbook); `params.whoami` and `params.focus` say who
   the task executor is and what it is doing; `params.collaborators` is the reason
   peers it may contact. Also state the reporting contract: what counts as a
   milestone, what needs escalation, and where reports go.
3. **Assign with `message`, or `request` with `async: true`.** A message is
   append-mode and schedules the task executor's own round; an async request parks
   the call and returns its result later. Neither interrupts an in-flight round.
4. **Track without polling.** A peer's `message` arrives as `worker.input`; an
   async request's reply is matched as a late result. Read the task executor's
   readme for its current focus, and its discover for what it can do. Do not send a
   stream of "are you done?" messages — append-mode input just queues more rounds.
   For ongoing work, wire the trigger and let events wake the executor instead of
   checking on it.
5. **Synthesize yourself.** The coordinator owns the final answer and reports one
   outcome; each task executor owns only its slice.
6. **Retire deliberately.** `suspend` a task executor you expect to reuse;
   `destroy` one whose slice is finished. `archive` keeps the declaration if you
   may want it back.

## Wiring the trigger and the reporting line

A task executor does not run because you remember it; it runs because an event
wakes it. When you assign the work:

- **Name the trigger.** User input, a timer, or a domain worker (GitHub, Feishu,
  calendar) can wake the executor. Decide delivery: the source targets this
  executor, or it broadcasts and the executor listens. Both are supported; choose
  by the source's capability and by how many consumers the event has.
- **State the reporting contract.** Say what counts as a milestone, what needs
  escalation, and that reports come by `message` to you. You own the synthesis, so
  an unreported slice is an unfinished slice.

## Spawning a task executor

The shape is always `request(host, "spawn", {"type", "id", "params"})`; the exact
field list and the type's parameters come from the host's own contract:

```
request(host, "worker.discover", {"cap": ["spawn.reason"]})          # schema
request(host, "worker.discover",
        {"cap": ["spawn"], "params": {"worker": "reason"}})          # guide
```

A reason worker reads its construction arguments inside `params`:

- `programs` — the mission and standing rules; each is
  `{"name", "content_type": "instruction"|"playbook", "content"}`. There is no
  separate `instruction` / `goal` / `brief` argument.
- `whoami`, `focus` — one-line identity and current assignment, visible to peers.
- `collaborators` — the reason peers it may contact. Omit it to leave every reason
  worker visible; pass `[]` to isolate it. Capability workers are unaffected.
- `model` / `provider` and the budget knobs (`budget_soft`, `budget_hard`,
  `tail_tokens`, `compact_directive`) — optional.
- `label` / `tags` / `description` are display metadata and sit next to `params`,
  not inside it.

Anything the type does not read is rejected rather than ignored, which is why the
contract is worth reading instead of guessing.

## Retiring task executors

All lifecycle events take one `worker_id`:

- `suspend` stops a task executor but keeps its declaration; `resume` starts it
  again.
- `restart` rebuilds it from the declaration — use it after `update` changes
  `params`, which otherwise apply on the next start.
- `destroy` stops it and removes its declaration, state, bus connection and
  identity. Irreversible.
- `archive` stops it, drops its bus identity and moves the declaration aside,
  keeping it restorable.
- For a timeboxed task, a timer can fire to the task executor or to the coordinator
  at the deadline; the recipient then asks the host to suspend it. A suspended
  worker does not wake itself.

## Pitfalls

- ❌ Spawning task executors without a bounded slice → duplicated work and
  conflicting answers.
- ❌ Assigning work without a trigger → the task executor never wakes.
- ❌ Assigning work without a reporting contract → silence, or a surprise at the
  end.
- ❌ Polling a task executor with "are you done?" → append-mode input queues more
  rounds.
- ❌ Spawning a swarm at once → context and cost explosion.
- ❌ Letting a task executor own the synthesis → nobody can reconcile the pieces.
