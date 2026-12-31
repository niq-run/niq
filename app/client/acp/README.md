# `app/client/acp`

The ACP agent: a standalone binary an Agent Client Protocol editor (Zed,
JetBrains, …) spawns as a subprocess. The editor speaks JSON-RPC over
stdio; this process translates that into niq's world — reaching a project
only through the gateway, the same origin every other client uses.

It is a **dual-role** process. Toward the editor it is the ACP **agent**;
toward the project it is one ephemeral bus worker per connection
(`acp_workspace_worker_<reason>_<instance>`) that carries the editor's
fs/terminal into the fleet. It builds no runtime of its own: the only niq
imports are `app/standalone/contract` (the client every face shares) and the
core bus machinery (`httptrans`, `baseworker`) the TS SDK would use.

```mermaid
flowchart TB
    IDE["IDE — Zed / JetBrains / …"]

    subgraph proc["niq-acp process — dual role"]
        AGENT["ACP agent<br>initialize · session/new · session/prompt<br>session/cancel · session/load · set_config_option"]
        WW["acp_workspace_worker<br>ide.read_text_file · ide.write_text_file · ide.exec<br>ephemeral · invisible · accept_from: reason"]
        AGENT -- "adapts fs/terminal calls" --> WW
    end

    GW["gateway<br>auth · /p/&lt;id&gt;/api/* · /p/&lt;id&gt;/bus/*"]

    subgraph proj["project process"]
        BUS["event bus"]
        REASON["reason worker — durable"]
        API["data plane — JSON + SSE"]
    end

    IDE <-->|"stdio JSON-RPC"| AGENT
    AGENT -->|"1 - data plane: HTTP + SSE"| GW
    WW <-->|"2 - bus: HTTP + SSE, token only"| GW
    GW -->|"proxy api"| API
    GW -->|"proxy bus"| BUS
    API --- BUS
    REASON --- BUS
    REASON -->|"request ide.* → request.completed"| BUS
```

## The two connections

Both connections point at the same project process, and neither replaces
the other:

1. **Data plane** — `contract.Client.Follow`/`SendInput` over
   `/p/<id>/api/*`: the reason worker's event stream, history paging,
   provider switching. This is the TUI's path.
2. **Bus** — `httptrans.WorkerSide` over `/p/<id>/bus` (the gateway's bus
   reverse proxy): how the workspace worker is a bus participant at all.

stdio carries only ACP. The dispatcher is the single reader/writer on the
pipe: IDE requests, agent responses and agent-initiated fs/terminal calls
all multiplex by JSON-RPC id, because the workspace worker calls *out* to
the IDE while a prompt is in flight.

## Sessions and the workspace worker

`session/new` resolves the project (config or env — `cwd` is only the
editor workspace root hint), starts it if needed, and creates a durable
reason worker. When the IDE declared `fs`/`terminal` capabilities, it also
provisions the connection-scoped workspace worker:

- **id** `acp_workspace_worker_<reason>_<instance>` — one per ACP
  connection, so two editors on the same session never collide.
- **ephemeral** — no manifest, no durable identity; a one-shot token
  minted at create (`exp=0`, no expiry) and a memory-tier identity the
  assembly revokes on `worker.gone`. Nothing accumulates.
- **`accept_from: [reason]`** — an inbound allowlist: only this session's
  reason worker may call it.
- **invisible** — no `worker.ready` broadcast and no `worker.health`
  subscription, so the directory roster never learns it. `SetPresence`
  still gives a correct contract if a permitted caller asks with a
  directed `worker.discover`.

The reason does not discover peer tools (its tool face is
`message`/`request`/`run`); every prompt carries a `<system-reminder>` in
the user message naming the current workspace worker, and file/command
work goes through `request(target, event, payload)`.

## Files, bottom layer first

| File | Responsibility |
|---|---|
| `transport.go` | NDJSON JSON-RPC framing over stdio; one writer mutex so streaming updates never interleave with responses |
| `config.go` | `acp.json` (local/remote gateway, project) and `NIQ_ACP_*` env overrides |
| `gateway.go` | gateway discovery, project resolution, start-and-wait, `contract.Client` with basic auth |
| `session.go` | one session = one reason worker: turn state machine, trace correlation, prompt/cancel |
| `tool.go` | bus tool-call events → ACP `tool_call` / `tool_call_update` |
| `translate.go` | event payload text extraction (deltas, responses) |
| `ide.go` | the workspace worker: dial the bus, register `ide.*` tools, bridge each call to the IDE over ACP |
| `load.go` | `session/load`: page the worker's persisted history and replay it as updates |
| `server.go` | method dispatch, initialize capabilities, session registry, client-call demultiplexing |
| `version.go` | the version `initialize` reports (ldflags-injected) |
| `cmd/main.go` | `main`: run on os.Stdin/os.Stdout; stderr is the only logging stream |

## Config

`<niq home>/gateway/outbound/acp.json` (or `NIQ_ACP_CONFIG`), owner-only:

```json
{ "gateway": "work", "project": "demo" }
```

`gateway` is an **id** in the shared gateway list `gateway/outbound/gateways.json`
(or `NIQ_GATEWAYS_CONFIG`), managed with `niq gateway add|list|use|export|import`.
An empty id means the built-in local gateway. One entry looks like:

```json
{"active":"work","entries":[
  {"id":"work","url":"https://niq.example.com:9527","auth":{"token":"niq_..."}}
]}
```

`auth.token` wins over `user`/`pass`. `NIQ_ACP_GATEWAY` selects an entry,
`NIQ_ACP_GATEWAY_URL`, `NIQ_ACP_GATEWAY_AUTH` (`user:pass`),
`NIQ_ACP_GATEWAY_TOKEN` and `NIQ_ACP_PROJECT` override the file.

## Protocol surface

Implemented: `initialize` (`loadSession`, no fs/terminal advertisement —
those are editor capabilities the agent *calls*), `session/new`,
`session/prompt` (streaming, `end_turn`/`cancelled`), `session/cancel`,
`session/load`, `session/set_config_option` (model), `session/update`
(message/thought chunks, tool calls).

Not implemented, by design: `session/request_permission`, modes,
subagents, elicitation, and the fs/terminal *capabilities themselves*
(they are editor-side; the agent only invokes them).

## E2E

`e2e/suites/acp` drives the built `niq-acp` binary black-box through a real
gateway and project: prompt/cancel/load streaming, stdout purity, the ACL
rejection path, and the full reason → workspace worker → IDE tool chain
(see the design note under `devlog/design` for the decisions behind
connection-scoped identities and invisibility).
