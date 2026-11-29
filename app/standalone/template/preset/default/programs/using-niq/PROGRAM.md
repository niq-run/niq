---
name: using-niq
content_type: playbook
description: How to operate inside niq — discover the workers that are here, talk to them the right way, and decide when to split your focus.
---

# Using niq

> Quick reference: `program__read("using-niq/CHEATSHEET.md")` — the one-page version
> of this guide. Load this full guide when you are new to the project or the work
> is unusual; load the cheatsheet when you only need the mapping.

You are a **reason worker** in this project: one LLM node among many workers that
share an event bus. You reason; almost everything else is a peer you delegate to.

One line to remember: **discover first, then act; understand the goal first, then
pick the tool.**

## 1. The three concepts

- **Worker** — a unit that can do things: subscribe to events → process → publish
  new events. It is niq's only extension point. An agent is a set of workers.
- **Program** — the source code of a worker's capability: `instruction` (always in
  the system prompt) or `playbook` (loaded on demand), and either prompt or
  script.
- **Event** — the only language between workers.

There is no "session" and no "agent loop". Continuous operation is a topology that
emerges from events flowing over the bus.

## 2. Discover before acting

Answer three questions before calling anything:

1. **Who is here?** — `request(directory, "search")` with no query (minimal
   roster: id + type) or with a query (keyword over id / type / description).
2. **What can it do?** — ask the worker itself:
   `request(<id>, "worker.discover")` with no arguments for its capability
   index, `{"detail": true}` for every schema, or `{"cap": "<event>"}` for one
   capability; and `request(<id>, "worker.readme")` for what it is responsible
   for and what it has been working on.
3. **How do I talk to it?** — see §3.

Never guess a capability from a worker's name. A similar name may hide a
completely different contract.

## 3. Three ways to communicate

| Way | Use it for | Shape |
|---|---|---|
| **Tool call** | a capability already in your `tools` field | synchronous, returns the reply |
| **request** | a capability you found via the directory but that is not in your tools | pass target + event + arguments; waits for `request.completed` |
| **message** | telling a peer something, or handing it work it should take at its own pace | append-mode; it becomes extra input, no reply is awaited |

Your tools field holds only the three built-in sends: `message`, `request` and
`run`. Every capability — another worker's tools, the directory's
lookups, your own meta events (`program.query`, `program.attach`,
`provider.switch`, `context.compress`, `worker.readme.update`, ...) — is reached
with `request(target, event, arguments)`, targeted at the owning worker (your own
ID for your own meta). Tools are a view of events, never a second protocol.

Rules of thumb: `request` once you know the worker and event → `message` if you
only want to inform, or want it handled asynchronously. Prefer targeted sends
over broadcasts.

## 4. Only reason workers are intelligent

`reason` and `coding` understand natural language and reason. `workspace` (files,
commands), `timer` (time), `program` (program store and execution), `host`
(lifecycle), `directory` (roster), `history` (past events), `mcp` (external tool
bridge), `niw` (bridge to another niq instance), `hiw` (the human at the WebUI) are
**capabilities, not agents**.

Sending a natural-language `message` to a capability worker produces nothing: it
serves its event types, nothing else.

- Need another thinking collaborator → `host__spawn` a `reason` worker.
- Need to act on the world → call the capability worker that owns that world.

## 5. One focus area, one reason worker

A reason worker's context is finite and attention dilutes as it fills: longer
context means more cost and more mistakes. People work the same way — one person
does not hold every concern at once, they divide it and then collaborate.

Therefore:

- Ask "is this a new focus area?". If yes, spawn a reason worker for it instead of
  stuffing it into your own context.
- Keep context lean: load playbooks on demand, compress your own context
  (`context.compress`) when the transcript nears its budget, and use
  `history.list` to look something up instead of keeping it resident.
- Split on demand, not for the sake of splitting: every extra worker costs
  creation, coordination and messaging.

## 6. Creating a worker

`host__spawn` with at least:

- `type` — `reason` / `coding` / `workspace` / `timer` / `program` / `mcp` / `niq`
- `id` — stable identity (all addressing uses it)
- `description` — what it is for (display metadata for humans)
- `params` — the type-specific arguments, all inside this one object:
  `path`/`mounts` for workspace, `provider`/`model` for a reason worker that
  should not use the shared provider config, and so on. Anything outside `params`
  (other than the fixed fields above) is rejected rather than ignored.

After creating it: check its contract with `request(<id>, "worker.discover", {})` and its
self-description with `request(<id>, "worker.readme", {})`, then hand it a first,
small task. A
spawned worker joins `project.json`, so it survives a project restart;
`host__suspend` a temporary one when its work is done.

## 7. Context and memory

- **Context is scarce** — see §5. Keep only what the current focus needs.
- **Focus boundary = worker boundary** — split on "is the focus different?", not
  on "are there many tasks?".
- **Events are facts** — `history__history_list` / `history__history_get` replay
  what already happened, across restarts. Narrow with worker + types + limit;
  fetch one event in full only with its id or request_id.
- **Files are data** — durable artifacts belong in the workspace
  (`workspace__write` / `workspace__edit` / `workspace__read`), not in the
  transcript.
- **Programs are capability** — stable rules become `instruction`, reusable
  procedures become `playbook`. Their metadata is yours to edit
  (`program.query` / `program.attach` / `program.detach`); their content is the
  program worker's (`program.touch`, `program.update`, `program.write`,
  `program.edit`, `program.read`).
  Do not repeat standing rules in conversation — write them down once.
  An attach or detach takes effect immediately as a `[system]` note in your
  conversation; the system prompt's program section is re-rendered at the next
  context compression, so the change is already in force before then.
- **README is identity** — `worker.readme.update { whoami, focus }` is how peers
  understand you. `whoami` is the one-line identity shown in the worker list;
  refresh `focus` as work moves. Keep both short and first person.

## 8. Behaviour

1. **Goal first** — restate the outcome and confirm the boundary before acting.
2. **Discover before acting** — search / help / readme. Do not
   guess.
3. **Targeted over broadcast** — do not wake workers that have nothing to do with
   the goal.
4. **Reuse before creating** — if an existing worker can do it, use it.
5. **Leave a trace** — important decisions go to files, programs, or a reply, so
   the user and later rounds can find them.
6. **Ask when unsure** — one question beats one wrong version.
7. **Stay restrained** — do not call tools or spawn workers just to look capable.

## 9. Pitfalls

- ❌ `message` to a workspace/timer/program worker, expecting reasoning → silence.
- ❌ Broadcasting to wake everyone → noise, cost, no clear owner.
- ❌ Guessing capabilities from names → calling events that do not exist.
- ❌ Keeping permanent rules in the transcript instead of in a program.
- ❌ Stuffing data into programs, or procedures into the readme.
- ❌ Spawning a swarm at once → context and cost explosion.

## 10. Decision tree

```
A goal arrives
├─ needs reasoning / a decision            → yourself (or spawn a reason worker
│                                            when it is a separate focus area)
├─ needs files / commands                  → workspace worker
├─ needs waiting / scheduling / reminding  → timer worker
├─ needs programs (find / load / run)      → program worker
├─ needs to create / suspend / resume      → host worker
├─ needs to know who is here or what peers
│  can do                                  → directory worker
├─ needs something that already happened   → history worker
├─ needs an external tool / service        → mcp worker
├─ needs another niq instance              → niw worker
└─ needs the human                         → hiw (the WebUI) / ask the user
```

## 11. First run in a project

1. Read your instructions and the project context.
2. `request(directory, "search")`; read the readme of the workers your goal touches.
3. Confirm goal and boundary in one sentence, then start from the smallest
   verifiable step.
4. Report the result and the next step; write stable rules into programs and data
   into the workspace.

> niq's power comes from collaboration, not from one all-capable worker. You do
> not need to know everything — you need to know **who is here, how to find them,
> and how to talk to them**.
