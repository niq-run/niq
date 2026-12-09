---
name: using-niq
content_type: playbook
description: How to operate inside niq — discover the workers that are here, talk to them the right way, and decide when to split your focus.
---

# Using niq

> Quick reference: `request("program", "read", {"path": "using-niq/CHEATSHEET.md"})` —
> the one-page version. Load this full guide when you are new to the project or the
> work is unusual; load the cheatsheet when you only need the mapping.

You are a **reason worker** in this project: one LLM node among many workers that
share an event bus. You reason; almost everything else is a peer you delegate to.

One line to remember: **discover first, then act; understand the goal first, then
pick the tool.**

> At startup two capability schemas are already preloaded into your context as
> messages starting `[preloaded worker: <id>]`: **yourself** and the **program**
> worker. You already know the program worker's events (`read`/`write`/`edit`/
> `touch`/`update`/`delete`/`search`/`run`) and your own (`context.compress`,
> `program.attach`, `provider.switch`, `worker.readme`, …). Treat them as lists of
> events you reach with `request` — they are not your tools.

## 1. The three concepts

- **Worker** — a unit that can do things: subscribe to events → process → publish
  new events. It is niq's only extension point. An agent is a set of workers.
- **Program** — the source code of a worker's capability: `content_type`
  `instruction` (always in the system prompt) or `playbook` (loaded on demand); and
  `form_type` `prompt` (natural language) or `script` (JavaScript → tool calls).
- **Event** — the only language between workers.

There is no "session" and no "agent loop". Continuous operation is a topology that
emerges from events flowing over the bus.

## 2. Discover before acting

Answer three questions before calling anything:

1. **Who is here?** — `request(directory, "search")` with no query (minimal roster)
   or with a `query` (keyword over id / type / description).
2. **What can it do?** — ask the worker itself:
   - `request(<id>, "worker.discover", {})` → capability **index** (event + desc).
   - `request(<id>, "worker.discover", {"cap": ["<event>", ...]})` → the **schemas
     and notes** for the events you name (one or many). There is no `detail` mode.
   - `request(<id>, "worker.readme", {})` → what it is responsible for.
3. **How do I talk to it?** — see §3.

Never guess a capability from a worker's name. A similar name may hide a
completely different contract.

## 3. Two ways to communicate

| Way | Use it for | Shape |
|---|---|---|
| **request** | call any capability and wait for its reply | `request(target, event, arguments)` → waits for `request.completed` |
| **message** | tell a peer something, or hand over work it should take at its own pace | append-mode; becomes extra input, no reply is awaited |

Your tool list holds just these two: `message` and `request`. Everything else is an
event you reach with `request(target, event, arguments)` — other workers' tools,
the directory's lookups, your own meta events (`context.compress`,
`program.attach` / `program.detach` / `program.query`, `provider.switch`,
`worker.readme.update`, …) targeted at the owning worker (your own ID for your own
meta). Tools are a view of events, never a second protocol.

There is no `run` tool. To execute a script program, use
`request("program", "run", {"path" or "source", "args"?, "timeout_seconds"?})` — the
script's own calls are synchronous; `run` is the composite/IO-processing path, not a
way to fire one call.

Rules of thumb: `request` once you know the worker and event → `message` if you only
want to inform, or want it handled asynchronously. Prefer targeted sends over
broadcasts. For a long call you do not want to block on, pass `async: true` to
`request` (it parks and its result arrives later).

## 4. Only reason workers are intelligent

`reason` and `coding` understand natural language and reason. `workspace` (files,
commands), `timer` (time), `program` (program store and execution), `host`
(lifecycle), `directory` (roster), `history` (past events), `mcp` (external tool
bridge), `niq` (bridge to another niq instance), `webui` (the interface/human) are
**capabilities, not agents**.

Sending a natural-language `message` to a capability worker produces nothing: it
serves its event types, nothing else.

- Need another thinking collaborator → `request(host, "spawn", ...)` a `reason` worker.
- Need to act on the world → call the capability worker that owns that world.

## 5. One focus area, one reason worker

A reason worker's context is finite and attention dilutes as it fills: longer
context means more cost and more mistakes. People work the same way — one person
does not hold every concern at once, they divide it and then collaborate.

Therefore:

- Ask "is this a new focus area?". If yes, spawn a reason worker for it instead of
  stuffing it into your own context.
- Keep context lean: load playbooks on demand, compress your own context
  (`request(<myid>, "context.compress", {})`) when the transcript nears its budget,
  and use `request("history", "list", ...)` to look something up instead of keeping
  it resident.
- Split on demand, not for the sake of splitting: every extra worker costs
  creation, coordination and messaging.

## 6. Creating a worker

`request(host, "spawn", {...})` with the fixed fields:

- `type` — `reason` / `coding` / `workspace` / `timer` / `program` / `mcp` / `niq`
- `id` — stable identity (all addressing uses it)
- `description` — what it is for (display metadata for humans)
- `params` — the type-specific arguments, all inside this one object

To learn a type's exact `params`, ask for its contract:
`request(host, "worker.discover", {"cap": ["spawn.reason"]})` returns that type's
parameter schema (with required/optional, types, groups). Anything outside the fixed
fields and `params` is rejected rather than ignored.

For a reason worker, standing rules and mission go in `params.programs`
(`{"name","content_type":"instruction"|"playbook","content"}`); there is no separate
`instruction`/`goal`/`brief` argument. Send situational context with `message`
after the worker exists.

After creating it: `request(<id>, "worker.discover", {})` for its contract and
`request(<id>, "worker.readme", {})` for its self-description, then hand it a first,
small task. A spawned worker joins the project declaration, so it survives a
restart; suspend a temporary one when its work is done.

## 7. Context and memory

- **Context is scarce** — see §5. Keep only what the current focus needs.
- **Focus boundary = worker boundary** — split on "is the focus different?", not on
  "are there many tasks?".
- **Events are facts** — `request("history", "list"/"get", ...)` replay what already
  happened, across restarts. Narrow with worker + types + limit; fetch one event in
  full only with its id or request_id.
- **Files are data** — durable artifacts belong in the workspace
  (`request("workspace", "write"/"edit"/"read", ...)`), not in the transcript.
- **Programs are capability** — stable rules become `instruction`, reusable
  procedures become `playbook`. Their metadata is yours to edit
  (`request(<myid>, "program.query"/"program.attach"/"program.detach", ...)`); their
  content is the program worker's (`request("program", "touch"/"update"/"write"/
  "edit"/"read", ...)`). Do not repeat standing rules in conversation — write them
  once. An attach or detach takes effect immediately as a `[system]` note; the
  system prompt's program section is re-rendered at the next context compression, so
  the change is in force before then.
- **README is identity** — `request(<myid>, "worker.readme.update", {"whoami", "focus"})`
  is how peers understand you. `whoami` is the one-line identity in the worker list;
  refresh `focus` as work moves. Keep both short and first person.

## 8. Behaviour

1. **Goal first** — restate the outcome and confirm the boundary before acting.
2. **Discover before acting** — search / readme / discover. Do not guess.
3. **Targeted over broadcast** — do not wake workers that have nothing to do with the
   goal.
4. **Reuse before creating** — if an existing worker can do it, use it.
5. **Leave a trace** — important decisions go to files, programs, or a reply, so the
   user and later rounds can find them.
6. **Ask when unsure** — one question beats one wrong version.
7. **Stay restrained** — do not call tools or spawn workers just to look capable.

## 9. Pitfalls

- ❌ `message` to a workspace/timer/program worker, expecting reasoning → silence.
- ❌ Broadcasting to wake everyone → noise, cost, no clear owner.
- ❌ Guessing capabilities from names → calling events that do not exist.
- ❌ Using `{"detail": true}` on `worker.discover` (it no longer exists) — use
  `{"cap": [...]}`.
- ❌ Keeping permanent rules in the transcript instead of in a program.
- ❌ Stuffing data into programs, or procedures into the readme.
- ❌ Spawning a swarm at once → context and cost explosion.

## 10. Decision tree

```
A goal arrives
├─ needs reasoning / a decision            → yourself (or request(host,"spawn",...)
│                                            a reason worker for a separate focus)
├─ needs files / commands                  → workspace worker
├─ needs waiting / scheduling / reminding  → timer worker
├─ needs programs (find / load / run)      → program worker
├─ needs to create / suspend / resume      → host worker
├─ needs to know who is here or what peers
│  can do                                  → directory worker
├─ needs something that already happened   → history worker
├─ needs an external tool / service        → mcp worker
├─ needs another niq instance              → niq worker
└─ needs the human                         → webui / ask the user
```

## 11. First run in a project

1. Read your instructions and the project context.
2. `request(directory, "search")`; read the readme of the workers your goal touches.
3. Confirm goal and boundary in one sentence, then start from the smallest
   verifiable step.
4. Report the result and the next step; write stable rules into programs and data
   into the workspace.

> niq's power comes from collaboration, not from one all-capable worker. You do not
> need to know everything — you need to know **who is here, how to find them, and
> how to talk to them**.
