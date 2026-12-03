# history — past events, read-only

`history` is a read-only introspection worker over the injected
`event.EventStore`. It answers two questions no live peer can: *what happened
here before* (across restarts) and *what was in that one big event*. It never
writes to the store; its only unsolicited bus traffic is the `worker.ready`
announcement peers learn it from, and its whole domain is the `Store` its
builder injects.

## The shape

Two tool events, each named by its own type, both returning the same record
shape so one piece of caller code reads either reply:

| Tool | Says | Answers |
|---|---|---|
| `history.list` | *browse* | a compact, per-item-truncated page of past events |
| `history.get` | *drill in* | one event, or one request→response pair, in full |

`history.list` maps its arguments onto `event.QueryOpts`: a `worker` id (plus
optional `role` = `sent`/`received`), `since`, `types`, `trace_id`,
`request_id`, `before`/`after` anchors, `limit` and `desc` (default newest
first), plus per-call `max_bytes` and `truncate`. The store does the filtering;
the worker only shapes the page. A full page (`count == limit`) carries
`next_cursor` (the last event's id) and `next_cursor_param` — `before` when
descending, `after` when ascending — so the caller continues in the same
direction.

Truncation is all-or-nothing per item (`trim`): a payload under `max_bytes`
comes back as an object; a larger one is *omitted*, not cut, and flagged
`payload_omitted` with a `payload_preview` for recognition — a half object
would parse for nobody. `history.get` is exempt: it takes exactly one of `id`
or `request_id`, resolves it through the store, and returns every match with
the full payload. An unknown id or empty request id fails the call.

```go
cfg := history.Config{ID: "history", Bus: ch, Store: evStore}
w := history.New(cfg)
// peer: event.New(history.TypeHistoryList, "reason",
//     map[string]any{"worker": "analyst", "types": []any{"bash"}, "limit": 20})
```

Tunables are `MaxListEvents` (default 50) and `MaxListItemBytes` (default
2000); both are clamped, and `history.get` ignores them.

## Boundaries and place in the ladder

A `workers` product that embeds `baseworker.BaseWorker` and imports only
`itfs` and `kit`. It is stateless (`Snapshot`/`Restore` are no-ops) and its
read side is injected by the assembly layer, which is what keeps it a pure
read service.

- **Present state is not its job.** "Who is online now" is the directory
  worker; asking here would answer the wrong tense.
- **It does not narrow for you.** `history.get` returns payloads verbatim and
  can be large; browsing is `history.list`'s job, and the guides say so.
- **It never writes.** No append, no delete — the store is append-only and
  owned elsewhere.
