# directory — fleet roster, read-only

`directory` is the neutral observer of the worker bus. It keeps one map of who
is currently online and answers a single tool event, `search`, that is either
the roster (no query) or a keyword filter over it. It owns no lifecycle
authority: it never starts, stops or spawns anything, and it learns only from
the bus.

## The shape

It consumes two kinds of presence and produces one answer:

| Event | Direction | What directory does |
|---|---|---|
| `worker.ready` | broadcast, consumed | record `{type, description}` for the sender |
| `worker.gone` | broadcast, consumed | drop the sender from the map (never itself) |
| `search` | its tool event, served | reply `request.completed` with the roster/hits |
| `worker.health` | request it broadcasts on `Start` | collect each `request.completed` answer as presence |

On `Start` it announces itself with `AnnounceReady`, records itself
(`rememberSelf` — a ready broadcast excludes its own sender, so without this
"who is here" would omit the one worker you are already talking to), then
broadcasts a `worker.health` request with a fresh request id
(`healthProbeID`) and `ExcludeWorkerID` set to itself. Workers that announced
before this directory subscribed answer that probe with a directed
`request.completed`, which is matched by id in `process`. Workers that arrive
later are seen through their own `worker.ready`. `worker.gone` deletes a
record; a gone notice naming the directory itself is ignored.

The snapshot is rebuilt from the bus on start, so `Snapshot`/`Restore` are
no-ops.

## `search`

One event covers both "who is here" and "which one do I mean", because the two
differ only in whether a filter was supplied:

- **no `query`** — the full roster as `{worker_id, type}`, sorted by id, never
  truncated; `limit` is ignored here.
- **`query`** — case-insensitive keyword match over id, type and description;
  every whitespace-separated term must match somewhere. Hits are slim
  (`worker_id`, `type`, `matched` — up to five field labels saying *why* it
  surfaced) and ranked by exact id > id prefix > id substring > type >
  description. `limit` defaults to 20, capped at 100; `total` counts matches
  before the limit.

Both modes accept `types` (include list) and `exclude_types` (drop list);
matching is case-insensitive and exclusion wins, so the two compose
predictably. The reply is `{query, total, workers[]}`; in roster mode `query`
is `""` and `matched` is absent.

```go
evt := event.New(directory.TypeSearch, "reason",
    map[string]any{"query": "web search", "limit": 10})
// → request.completed {query:"web search", total, workers:[{worker_id,type,matched}]}
```

## Boundaries

- **No contracts.** Search is presence only (id, type, description). A caller
  that wants a worker's capabilities asks the worker itself with
  `worker.discover`; a worker's `worker.readme` is never indexed.
- **No lifecycle.** It cannot suspend, spawn or stop anything, so a reason
  worker can never mistake the roster for authority over it.
- **Not persisted.** The map lives only as long as the bus does; it is rebuilt
  on every start.

## Place in the ladder

A `workers` product: it embeds `baseworker.BaseWorker`, gets its id and channel
injected via `Config` (`ID` / `Bus` / `Params`), and imports only `itfs` and
`kit`. It is the fleet's shared roster — the program worker asks it to tell
whether a script's `sdk.call` target exists, rather than keeping a second copy
that could drift.


