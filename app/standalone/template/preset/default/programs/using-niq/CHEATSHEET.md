# Using niq · cheatsheet

> One page. Full guide: `request("program", "read", {"path": "using-niq"})`.

> Startup preloads two capability schemas into your context as
> `[preloaded worker: <id>]` messages: **yourself** and **program**. Reach their
> events with `request`, not as tools.

## Three concepts

| Concept | What it is | In one line |
|---|---|---|
| **Worker** | A unit that can do things | subscribe → process → publish; the only extension point |
| **Program** | Source code of a capability | `instruction` (always on) / `playbook` (on demand); prompt or script |
| **Event** | The communication language | no session, no loop; the loop emerges from the topology |

## Three questions before acting

| Question | Call |
|---|---|
| Who is here? | `request(directory, "search")` (roster, or `{"query": ...}`) |
| What can it do? | `request(<id>, "worker.discover", {})` index, or `{"cap": ["<event>", ...]}` for schemas; `request(<id>, "worker.readme")` |
| How do I talk to it? | `request` / `message` |

## Two ways to communicate

| Way | When |
|---|---|
| `request` | you know the worker + event — the normal way to call anything (wait for reply; `async:true` to not block) |
| `message` | async note, or hand over work it should take at its own pace |

Your tool list holds only two built-in sends: `message`, `request`. Everything else —
other workers' tools, the directory's lookups, your own meta events — is
`request(target, event, arguments)` to the owning worker.

**No `run` tool.** Execute a script program with
`request("program", "run", {"path" or "source", ...})`.

## Worker types

| Type | Intelligent? | Purpose |
|---|---|---|
| `reason`, `coding` | ✅ | reasoning, decisions, collaboration |
| `workspace` | ❌ | file I/O, command execution |
| `timer` | ❌ | scheduling, reminders, tool timeouts |
| `program` | ❌ | program store: search / read / write / edit / run |
| `host` | ❌ | worker lifecycle: spawn / suspend / resume |
| `directory` | ❌ | the roster: list / search / capability info |
| `history` | ❌ | past events from the persisted bus |
| `mcp` | ❌ | external tool bridge |
| `niq` | ❌ | bridge to another niq instance |
| `webui` | ❌ | the human at the WebUI |

**Natural language to a non-reason worker = silence.**

## Creating a worker

`request(host, "spawn", {"type","id","description"?,"params"?})`. To learn a type's
exact params, `request(host, "worker.discover", {"cap": ["spawn.<type>"]})`.
Reason workers take their rules/mission in `params.programs` (no separate
`instruction`/`goal`/`brief`).

## Why multiple reason workers

- A reason worker's context is finite: a longer transcript means dilution, cost
  and mistakes.
- People are the same: nobody holds every concern at once — they divide and
  collaborate.
- **One focus area, one reason worker**; collaboration stitches the pieces back
  into a whole.
- Split on demand, not for the sake of splitting.

## Quick decision

```
Need reasoning                          → yourself
Need files / commands                   → workspace
Need scheduling / reminders             → timer
Need programs (find / read / run)       → program
Need to create / stop workers           → host
Need to know who is here                → directory
Need to recall what already happened    → history
Need external tools                     → mcp
Need another thinking agent             → request(host,"spawn",...) a reason worker
Need another niq instance               → niq
Need the human                          → webui / ask the user
```

## Seven principles

1. Understand the goal before acting
2. Discover before acting — never guess
3. Targeted over broadcast
4. Reuse before creating
5. Leave a trace for important decisions
6. Ask when unsure
7. Stay restrained

## First run

1. Read the instructions and the project context
2. `request(directory, "search")` + read the readmes of the workers your goal touches
3. Confirm goal and boundary with the user in one sentence
4. Start from the smallest verifiable step
5. Turn rules into programs; put data in the workspace
