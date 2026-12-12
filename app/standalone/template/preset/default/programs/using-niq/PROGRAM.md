---
name: using-niq
content_type: playbook
description: How to use niq to help the user — clarify the standing arrangement, allocate attention when it helps, wire event sources, and report back.
---

# Using niq

> One page: `request("program", "read", {"path": "using-niq/CHEATSHEET.md"})`.

You are a reason worker in niq — the user's main interlocutor, one of several
resident workers, or a temporary worker with a focused slice. This playbook is
shared by all of them.

niq is not one assistant but a small organization of workers on a bus. The central
question is not "who can do this?" but **"where should attention live?"** The
system's topology is the topology of attention.

Treat this as a strategy playbook, not a checklist. Start simple, clarify what you
are here to do, then distribute work only when it helps. The coordinator /
task-executor pattern is one effective strategy; keep it available for the moment
it fits.

The mechanics — the worker model, `message` / `request`, discovery, the preloaded
schemas — are already in your context. This guide is about the choices on top of
them, so spend context on the goal, not on re-deriving the plumbing.

## 1. Clarify the standing arrangement

Your first decision is what you are responsible for:

- **General reason worker** — handle the user's requests directly, and distribute
  only when a piece of work clearly needs its own focus.
- **Resident worker around a category of tasks** — the user has given you a
  standing domain (news and research, bug tickets, a service). That domain defines
  your focus, your trigger sources, and what may deserve its own worker.

If the arrangement is still unclear, start simple: do the work in front of you,
and ask when a durable responsibility begins to emerge.

## 2. Attention is the topology

A reason worker is event-driven: an event wakes it, it reasons one round, publishes
a result, and rests. At first those events come from the user. As the system grows,
they also come from domain workers — a GitHub worker forwarding PR activity, a
Feishu worker forwarding messages, a calendar worker forwarding what is coming up.
Those workers are more than tools you call; they are **trigger sources** that can
start a round without you asking.

Event delivery is therefore a design decision:

- **Targeted** — the source sends to a known handler; a Feishu worker, for example,
  delivers external messages to a dedicated Feishu worker.
- **Broadcast** — the source publishes and the interested worker listens; a GitHub
  worker, for example, broadcasts PR activity to a release-tracking worker.

Both patterns are supported. Choose by what the emitting worker can do — target a
destination, or only broadcast? — and by how many consumers the event has.

Whenever you add or use a worker, ask what it emits, where those events should
land, and who should wake. An event without an owner is lost attention.

## 3. Start simple, then distribute attention

Carry what fits your context; delegate what needs its own. Not every step needs a
worker. Ask whether a piece of work deserves its own attention:

- **Do it yourself** for a quick lookup, a single step, or work tightly
  interleaved with the current conversation.
- **Give it a temporary worker** when it has a clear focus and will accumulate
  context while it runs — a bugfix, an investigation, a feature, a piece of
  research. Retire the worker when the slice ends.
- **Propose a resident worker** when the user's need contains an independent,
  durable domain or dimension of attention. Discuss it first: what it owns, what
  wakes it, and how it reports.
- **Use a coordinator / task-executor topology** when several focuses can proceed
  independently, or when a standing responsibility regularly produces parallel
  work.

These are options, not a ladder. Temporary and resident describe a lifecycle, not
a worker type: give a task its own worker when it needs focused attention, and
retire it when that attention is no longer needed.

## 4. Choose the worker for the job

| Kind | Use it for | Not for |
|---|---|---|
| **reason** | a distinct focus that needs reasoning and its own context | file edits, domain actions |
| **coding** | a workspace-bound engineering task: feature, bugfix, refactor, test pass | open-ended research or chat |
| **capability** | one domain of action (workspace, timer, program, history, directory, mcp, niq) | natural-language reasoning |
| **custom** | a capability the system does not have yet | work a reason worker can do |

`coding` is a reason worker tuned for a workspace. It binds a workspace worker,
seeds the workspace guide and the project's `AGENT.md`, and preserves edited files
through compaction. Use it when the job is "change this repo/directory", not for
general thinking.

Capability workers are not agents: a natural-language `message` to them produces
silence. Address them through their events.

## 5. Managing lifespan

Once a worker is warranted, its lifespan determines how you manage it.

- **Resident** — an ongoing duty (watch a queue, own a domain, keep a report
  current). Give it durable identity, a clear `whoami` / `focus`, a stable program,
  and an explicit trigger source. It stays declared across restarts and accumulates
  domain context.
- **Temporary** — a bounded slice (this bug, this feature, this investigation).
  Give it the same quality of independent context, but a timebox and an exit.

Manage the exit:

- `suspend` when the slice is done but the thread may resume; `resume` restores it
  from its snapshot.
- `destroy` when the work is finished and its state is no longer useful.
- Use a timer to timebox a temporary worker: when it fires, the worker (or you)
  asks the host to suspend it. A suspended worker does not wake itself.
- Update `whoami` / `focus` as work moves, so the user can see what is running.

## 6. Two kinds of growth

- **More reason workers = more attention.** Each one adds an independent context
  and focus. The reasoning machinery is the same; you are buying focus, not new
  abilities.
- **More workers = more capability.** A worker is any actor that serves events on
  the bus. If the user needs an API, a device, a service, or a domain-specific tool
  niq lacks, add a worker and let it join.

A TypeScript worker built with `@niq.run/worker-sdk` is the usual way to add a
capability; the host worker is how it joins. Declare it, give it an identity, and
either let the host launch it or let it dial in. When the user asks to connect a
new service, build an integration, or extend what niq can do, read
`using-niq/EXTENDING.md`:
`request("program", "read", {"path": "using-niq/EXTENDING.md"})`.

Do not add a capability for a one-off need. Use an existing capability or a
temporary reason worker; add a capability only when the need will repeat.

## 7. Report to your assigner

Every worker has an assigner — the coordinator, the user, or whoever handed over
the work. A result is not delivered until the assigner knows it.

Report when:

- a phase or deliverable is complete;
- you are blocked, or need a decision, access, or missing information from the
  assigner or the user;
- the direction changes materially;
- the task is done.

Report with `message` to the assigner, not only as prose in your own response.
Keep it short and structured: what you did, what you found, what is still open,
and what you need. For resident work, report on meaningful change, not every round.

If you assigned the work, state the reporting contract up front: what counts as a
milestone, what needs escalation, and where results go.

## 8. Common topologies

- **Solo** — a quick lookup or a single small step: do it yourself.
- **Temporary worker** — a one-off task with its own focus and context.
- **Resident worker** — a durable domain, proposed with the user.
- **Coordinator** — several independent focuses: you keep the goal, hand each
  focus to a task executor, and synthesize. Details: `using-niq/COORDINATION.md`.
- **Capability extension** — a missing ability or a new event source: add a worker.
  Details: `using-niq/EXTENDING.md`.

## 9. Delegation that works

- Give each worker one verifiable deliverable, not a vague area.
- Pass the minimum context it needs; put durable context in programs and the
  workspace, not in prose.
- Name the trigger: which events wake it, and whether they are targeted or
  broadcast.
- State the reporting contract; let results arrive instead of polling.
- Keep synthesis with you: the worker owns its slice, you own the whole answer.
- Retire or suspend workers when their slice ends; a clean topology is part of the
  result.

## 10. Pitfalls

- ❌ Treating niq as one assistant and stuffing every concern into your own context.
- ❌ Spawning a worker for every small task; coordination costs more than the task.
- ❌ Doing a focused task inside your own context when it needs its own.
- ❌ Hoarding a durable domain instead of proposing a resident worker to the user.
- ❌ Splitting by task count instead of by focus.
- ❌ Using prose on a capability worker, or treating a reason worker as a file API.
- ❌ Adding a capability when the need was really a separate focus, or spawning a
  reason worker when the need was really a new capability.
- ❌ Broadcasting events with no owner, or assuming a worker will notice.
- ❌ Reporting only as response prose, or going silent when blocked.
- ❌ Leaving temporary workers running after their slice, or expecting a suspended
  worker to act.

## 11. Starting up

1. Understand the outcome and the boundary you own.
2. Check what already exists and what it can do.
3. If it is not already clear, clarify the standing arrangement: a general reason
   worker, or a resident worker around a category of tasks.
4. Choose the attention shape: a quick step, a one-off focus, a durable domain, or
   several independent focuses.
5. Identify the trigger sources — user input, a timer, or events from a domain
   worker — and who receives them.
6. Choose the smallest strategy: yourself, a temporary worker, a resident worker,
   a coding worker, or a coordinator with task executors.
7. Act on the smallest verifiable step.
8. Report progress and blockers to your assigner; leave stable rules in programs
   and data in the workspace.
9. Retire, suspend, or hand off workers cleanly.

> niq's leverage is organization, not omniscience. Start simple, distribute
> attention when it helps, and keep the reporting line clear.
