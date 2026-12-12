# mcp — built-in remote MCP proxy worker

`mcp` is a built-in Go worker that connects to remote **MCP** servers (Streamable
HTTP, via the official `modelcontextprotocol/go-sdk`) and proxies their tools
onto the niq bus. It is the HTTP counterpart of the host's ephemeral stdio MCP
processes: here the servers are already deployed elsewhere, and niq acts as the
client.

A remote tool is invoked through the same request/response convention as any
other capability: the caller names the tool, the worker forwards the call to the
remote session, and the result comes back as `request.completed` /
`request.failed` under the caller's echoed `RequestId`.

## Event surface

| Event | Purpose |
|---|---|
| `mcp.server.list` | List the effective servers (name, url, protocol, status, cached tool count). |
| `mcp.tool.list` | List one server's tools (`{ server }`): name, description, input schema. |
| `mcp.tool.call` | Call a remote tool (`{ server, tool, arguments }`). |
| `mcp.server.add` | Add a server at runtime, prime its tools (connect + list), persist (`{ name, url, headers?, protocol? }`). |
| `mcp.server.remove` | Remove a server, disconnect, withdraw its tools, persist (`{ name }`). |
| `mcp.server.update` | Change a server's url/headers/protocol, drop the old session, re-list (async), persist (`{ name, ... }`). |
| `mcp.expose` | Read (`{}`) or switch (`{ mode }`) the exposure mode. |
| `worker.readme` | Return this worker's usage guide plus a snapshot of the current mode, allowed tools and servers (the agent-facing "skill card"). |

`mcp.server.add/remove/update` and `mcp.expose` are **only registered in dynamic
mode** (see below); `worker.readme`, `mcp.server.list`, `mcp.tool.list` and
`mcp.tool.call` are always registered.

## Exposure modes

`expose` selects the discovery surface:

- **`agentic` (default)** — one small, fixed surface: `mcp.server.list` →
  `mcp.tool.list(server)` → `mcp.tool.call(server, tool, args)`. The LLM
  namespace stays constant regardless of how many tools the remotes expose;
  tools are discovered on demand.
- **`ready`** — every cached remote tool is additionally registered as its own
  extension, `mcp.<server>.<tool>`, so peers discover them flat in
  `worker.ready`. At start the worker primes all servers' tool lists off the
  start path and re-announces; add/update/tool.list refresh and re-announce.

`mcp.expose { mode }` switches at runtime. Switching to `agentic` withdraws every
per-tool extension (the cached lists are kept) and re-announces; switching to
`ready` re-primes and re-announces. The mode is written into the declaration
(`params.expose`), so it survives a restart with the rest of the config.

## Fixed mode (config-only tool provider)

`fixed: true` turns the worker into a static tool provider:

- servers and expose come from config only;
- `mcp.server.add/remove/update` and `mcp.expose` are not registered — no runtime
  mutation, no mode switching;
- no runtime mutation is offered, so there is nothing to write back: the config
  is authoritative across restarts.

Typical fixed setup: `fixed: true` + `expose: "ready"` — connect at start,
flatten the configured servers' tools into the ready contract, done.

## Configuration

Config lives in the worker's `params` map (flat, like the other workers):

```jsonc
{
  "type": "mcp",
  "id": "mcp",
  "params": {
    "fixed": false,          // optional; true = config-only fixed tool provider
    "expose": "agentic",     // agentic (default) | ready
    "servers": [
      {
        "name": "github",
        "url": "https://api.githubcopilot.com/mcp",
        "protocol": "streamable-http",   // informative; the client speaks Streamable HTTP
        // a credential REFERENCE, never the secret:
        "headers": { "Authorization": "Bearer ${env://GITHUB_TOKEN}" },
        "allowed_tools": ["search", "create_issue"]   // optional, per server
      }
    ]
  }
}
```

- `servers[].headers` values are credential references, resolved by the host's
  shared vault rule at request time:
  - whole-string `env://NAME` / `vault://NAME` / `file:///path`;
  - inline `${env://NAME}`, `${vault://NAME}`, `${file:///path}` inside a
    template (`"Authorization": "Bearer ${env://GITHUB_TOKEN}"`).

  Because resolution happens per request, editing a vault entry (or the file a
  `file://` ref points at) applies to the next call — no worker restart.
  `env://` reads the **niq process's** environment; a variable exported in a
  shell after niq started is not visible to it (restart, or use a `file://` /
  `vault://` entry, or update the value through the Credentials page).

- Values are stored exactly as declared: a reference stays a reference, and a
  literal is not converted on write (an older build's auto-sealing is gone).
  The control plane validates every reference at create/update time — a missing
  `vault://` entry or unreadable `file://` path fails the call — and a literal
  is accepted (moving it into the vault is a Credentials-page action, not a
  write-path side effect). Removing a server does not delete a credential: a
  value may be shared, and a worker does not own what it merely references.

- `servers[].allowed_tools`, when set, restricts that server's tool surface to
  those names: others are dropped from `mcp.tool.list` and the ready contract,
  and `mcp.tool.call` rejects them. Unset or empty = all tools on that server.
  The legacy worker-level `allowed_tools` remains as a fallback for servers that
  declare none.
- `readme` / `readme_append` (generic worker params) override or extend the
  `worker.readme` guide for this declaration, with `{{key}}` resolved from the
  params (e.g. `"readme": "You provide {{tool_name}} for this project"`). This
  is how a configured instance states its concrete duty instead of the generic
  type guide.
- The legacy nested `params.mcp = { expose, fixed, servers, allowed_tools }`
  form is still accepted; flat keys win on a conflict.
- `protocol` is carried through and shown by `mcp.server.list`, but the client
  always speaks **Streamable HTTP** today.

## Persistence

The **declaration is the source of truth**: servers and the exposure mode live
in the worker's `params` (`servers`, `expose`), never in the worker's state.

- `mcp.server.add/remove/update` and `mcp.expose` write through `PatchConfig`
  (the assembly's control plane), which validates the merge, seals any literal
  credential, and persists. The write happens **before** the in-memory change is
  reported as done, and a failed write rolls the change back.
- The worker seals headers itself on the way in (`Vault.Seal`), so a declaration
  written by the worker never carries a literal; the control plane's sealer is
  the second line of defence for declarations written elsewhere (UI, templates).
- `Snapshot()` returns **nil** and `Restore()` ignores its input: there is no
  runtime copy to persist, so the state file can never carry a credential. An
  older build's snapshot is inert; those installs move their servers into
  `params` with a one-off operator migration rather than code kept here.

Cached tool lists are **not** persisted: they are derivative, re-fetched at
start (`ready`) or on demand (`agentic`).

## Discovery and dispatch

- Capabilities are extensions: `WatchEntries` renders the registry into
  `worker.ready`, and `process` routes incoming events through
  `DispatchExtension`.
- Every extension is served **asynchronously** (`serve`): dispatch starts the
  handler on its own goroutine and the answer goes out over the bus when it
  finishes. A remote call can take minutes; the worker's single event loop — and
  with it every other request, including the purely local `mcp.server.list` —
  must not wait behind it. Concurrent calls to one server share its session,
  which the SDK multiplexes by JSON-RPC id; connecting and dropping a session
  are serialized per client, so a slow call costs nothing but its goroutine.
- In `ready` mode, `setTools` binds one extension per tool
  (`mcp.<server>.<tool>`) with the tool's description/schema, tracked per server
  in `toolEvents`; `setTools(server, nil)` withdraws exactly that server's
  extensions. Withdrawal needs no registry surgery beyond
  `BaseWorker.Unregister`.
- Reserved events: a remote tool whose sanitized event name would collide with a
  built-in one (`mcp.server.add`, `mcp.tool.call`, `mcp.expose`, …) is skipped and
  logged, so it can never clobber a management or discovery extension.
- Broadcast delivery needs subscriptions (`worker.discover`, `worker.ready`,
  `worker.gone` by default); tool invocations are directed and reach the worker
  regardless.

## Remote client

- One `serverClient` per server, created from config; the session is established
  lazily on the first list/call (`EnsureConnected`).
- The transport is the official SDK's Streamable HTTP client; `protocol` is
  informational for now.
- Header values are credential references resolved **per request** by the
  transport (`headersTransport.resolve`), so a rotated secret reaches the next
  call without reconnecting the session — this is why the resolver is injected
  (`WorkerConfig.Resolve`) rather than baked in at parse time.
- A failed list/call drops the session; the next call reconnects.
- `ListTools` caches `toolInfo` (name, description, input schema) per server.
- `CallTool` renders the result as text (`TextContent`, falling back to
  marshaled structured content).

## Files

| File | Responsibility |
|---|---|
| `worker.go` | the worker: config, lifecycle (`Start`/`Stop`/`Snapshot`/`Restore`), the event loop, discovery/management/expose handlers, the tool cache and its extension bindings |
| `config.go` | `ServerConfig` / `Config`, `ParseConfig` (flat keys + legacy nested form), expose modes; headers kept as references |
| `client.go` | the `serverClient` wrapper over the official go-sdk: Streamable HTTP transport with per-request header resolution, `ListTools` / `CallTool`, result rendering |
| `worker_test.go` | lifecycle, snapshot/restore, expose switching, ready-mode registration/withdrawal, fixed mode, header sealing |
| `config_test.go` | flat/legacy parsing, defaults, validation |
| `client_test.go` | the SDK client wrapper against a local test server |

## Notes

- **Runtime add is privileged**: it lets a worker connect to an arbitrary URL and
  turn that server's tools into reason-callable capabilities. Scope it with bus
  subscribe/publish grants (e.g. only reason may call `mcp.server.*`).
- **Credentials**: headers are references (`env://` / `vault://` / `file://`),
  resolved per request through the host's shared secret rule. Nothing is
  rewritten on write: a reference is validated (a missing vault entry fails the
  declaration) and a literal is stored as given until the user converts it.
- **Naming**: dynamic tool events are `mcp.<sanitized-server>.<sanitized-tool>`;
  sanitization is lossy, so distinct names can theoretically collide (the last
  registration wins within a server).
