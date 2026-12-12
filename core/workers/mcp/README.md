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
| `mcp.tool.list` | List one server's tools (`{ server }`): name and one-line description only. |
| `mcp.tool.desc` | Describe tools (`{ server, tools: [...] }`): an array in request order of each tool's input schema and, when declared, output schema. |
| `mcp.tool.call` | Call a remote tool (`{ server, tool, arguments }`). |
| `mcp.server.add` | Add a server at runtime, prime its tools (connect + list), persist (`{ name, url, headers?, protocol?, allowed_tools? }`). |
| `mcp.server.remove` | Remove a server, disconnect, withdraw its tools, persist (`{ name }`). |
| `mcp.server.update` | Change a server's url/headers/protocol/allowed_tools, drop the old session, re-list (async), persist (`{ name, ... }`). |
| `worker.readme` | Return this worker's usage guide plus a snapshot of its servers (the agent-facing "skill card"). |

Discovery is always progressive: `mcp.server.list` → `mcp.tool.list(server)` →
`mcp.tool.desc(server, tools)` → `mcp.tool.call(server, tool, args)`. The list
is names and short descriptions only: a fully described registry is often too
large for a prompt, so schemas are fetched on demand and only for the tools
about to be called. `mcp.tool.desc` takes a `tools` array and returns the
definitions in request order in one round trip; an unknown or filtered-out name
gets a per-item `error` instead of failing the batch. There is no
exposure mode and no per-tool extension surface, so the LLM namespace stays
constant however many tools the remotes expose. Server management is always
available; a worker's server set is configuration.

## Configuration

Config lives in the worker's `params` map (flat, like the other workers):

```jsonc
{
  "type": "mcp",
  "id": "mcp",
  "params": {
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
  those names: others are dropped from `mcp.tool.list` and `mcp.tool.call`
  rejects them. Unset or empty = all tools on that server. The legacy
  worker-level `allowed_tools` remains as a fallback for servers that declare
  none.
- `readme` / `readme_append` (generic worker params) override or extend the
  `worker.readme` guide for this declaration, with `{{key}}` resolved from the
  params (e.g. `"readme": "You provide {{tool_name}} for this project"`). This
  is how a configured instance states its concrete duty instead of the generic
  type guide.
- The legacy nested `params.mcp = { servers, allowed_tools }` form is still
  accepted; flat keys win on a conflict. Retired `expose` / `fixed` keys are
  ignored (and stripped by the project migration).
- `protocol` is carried through and shown by `mcp.server.list`, but the client
  always speaks **Streamable HTTP** today.

## Persistence

The **declaration is the source of truth**: servers live in the worker's
`params` (`servers`), never in the worker's state.

- `mcp.server.add/remove/update` write through `PatchConfig`
  (the assembly's control plane), which validates the merge, seals any literal
  credential, and persists. The write happens **before** the in-memory change is
  reported as done, and a failed write rolls the change back.
- Header values are credential references; the control plane validates the merge
  and persists the declaration as written (see the header reference notes above).
- `Snapshot()` returns **nil** and `Restore()` ignores its input: there is no
  runtime copy to persist, so the state file can never carry a credential. An
  older build's snapshot is inert; those installs move their servers into
  `params` with a one-off operator migration rather than code kept here.

Cached tool lists are **not** persisted: they are derivative, re-fetched on
demand.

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
- The only extensions are the discovery/management events plus `worker.readme`;
  remote tools are never registered individually. `setTools` only fills the
  cache used by `mcp.tool.list`, `mcp.tool.desc` and the allowlist filter.
- Remote tool names never become bus event names, so they cannot collide with a
  management or discovery extension.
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
| `worker.go` | the worker: config, lifecycle (`Start`/`Stop`/`Snapshot`/`Restore`), the event loop, discovery/management handlers and the tool cache |
| `config.go` | `ServerConfig` / `Config`, `ParseConfig` (flat keys + legacy nested form); headers kept as references |
| `client.go` | the `serverClient` wrapper over the official go-sdk: Streamable HTTP transport with per-request header resolution, `ListTools` / `CallTool`, result rendering |
| `worker_test.go` | lifecycle, snapshot/restore, declaration writes, allowlist filtering, async dispatch |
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
