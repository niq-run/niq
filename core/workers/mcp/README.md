# mcp — built-in remote MCP proxy worker

`mcp` is a built-in Go worker that connects to remote **MCP** servers (Streamable
HTTP, via the official `modelcontextprotocol/go-sdk` v1.9.x) and proxies their
tools onto the niq bus: the servers are already deployed elsewhere, and niq acts
as the client. Local/stdio MCP servers are deliberately out of scope — niq is
decoupled from the filesystem, and local tooling belongs in a workspace (for
example as a workspace skill), not in this worker.

The client is dual-era: it negotiates **stateless MCP** (`2026-07-28`) through
`server/discover` and per-request `_meta` (no `initialize` handshake, no
`Mcp-Session-Id`), and falls back to the legacy `initialize` handshake
(`2025-11-25` and earlier) for existing remote servers.

A remote tool is invoked through the same request/response convention as any
other capability: the caller names the tool, the worker forwards the call to the
remote session, and the result comes back as `request.completed` /
`request.failed` under the caller's echoed `RequestId`.

## Event surface

| Event | Purpose |
|---|---|
| `mcp.server.list` | List the effective servers (name, url, protocol, status, cached tool count; once connected also `protocol_version` and `server_info` from `initialize`/`server/discover`). |
| `mcp.tool.list` | List one server's tools (`{ server }`): name and one-line description only. |
| `mcp.tool.desc` | Describe tools (`{ server, tools: [...] }`): an array in request order of each tool's input schema and, when declared, output schema. |
| `mcp.tool.call` | Call a remote tool (`{ server, tool, arguments }`). |
| `mcp.server.add` | Add a server at runtime, prime its tools (connect + list), persist (`{ name, url, headers?, protocol?, allowed_tools? }`). |
| `mcp.server.remove` | Remove a server, disconnect, withdraw its tools, persist (`{ name }`). |
| `mcp.server.update` | Change a server's url/headers/protocol/allowed_tools, drop the old session, re-list (async), persist (`{ name, ... }`). |
| `mcp.event.list` | List one server's MCP Events types (`{ server }`). Requires protocol `2026-07-28+` and `io.modelcontextprotocol/events`. |
| `mcp.event.subscribe` | Subscribe the CALLING worker to one remote event using **poll** delivery (`{ server, event, arguments?, cursor?, max_age_ms?, max_events? }`), returning `subscription_id`. |
| `mcp.event.unsubscribe` | Cancel one of your subscriptions and stop its poll loop (`{ subscription_id }`). |
| `mcp.event.subscriptions` | List active subscriptions and their poll state (`{ server? }`). |
| `approver.set` | Hand the MCP elicitation approver role to another worker, persisted in `params.approver` (`{ approver }`; empty disables). |
| `elicitation.response` | The responder's answer to a pending MCP elicitation (`{ request_id, action: accept|decline|cancel, note?, content? }`). |
| `worker.readme` | Return this worker's usage guide plus a snapshot of its servers (the agent-facing "skill card"). |

### MCP Events (poll)

When a server advertises `io.modelcontextprotocol/events`, subscriptions are
bound to one server and one subscriber worker:

- Poll loop follows `nextPollMs` (floor 1s, default 30s), drains immediately on
  `hasMore`, backs off on errors, deduplicates `eventId` (bounded window), and
  advances the opaque cursor. `truncated` is reported in status and on events.
- Each occurrence is a **directed** `mcp.event` notification to the subscribing
  worker — never a broadcast — with payload
  `{ server, subscription_id, event_id, name, timestamp, data, cursor }`.
- Only poll delivery is implemented (push/webhook are future work).
  Subscriptions are runtime state (not persisted; a restart starts from now).
  `worker.gone`, `mcp.server.update/remove`, unsubscribe and `Stop` cancel the
  poll loops.

### Elicitation approval (approver)

MCP `elicitation/create` (MRTR `InputRequiredResult.inputRequests` on
`2026-07-28`, or the legacy server request) is bridged to the approval events
the user worker serves and WebUI renders — niq has no separate approval kernel:

- `params.approver` mirrors workspace: absent defaults to the user worker
  (`builtin.DefaultUserWorkerID`), explicit `""` disables the flow (immediate
  `decline`). `approver.set` hands the role over with the same rules
  (current-approver-gated, cannot self-assign, persisted through `PatchConfig`).
- On elicitation, the worker sends `elicitation.request` to the responder with
  `{ action:"mcp.elicitation", server, tool, mode, message, origin,
  requested_schema|url, request_id, reply }`, keeps the remote call parked
  (async, does not block the loop), and waits for `elicitation.response` from the
  approver that received it or the current approver.
- `approved:true` returns `ElicitResult{action:"accept"}` (form `content` is
  forwarded when supplied), `false` returns `decline`; the SDK MRTR middleware
  then retries the original request with `inputResponses` + `requestState`.
  Unauthorized/unknown decisions are ignored (and rejected when invoked as a
  capability call).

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
    ],
    "approver": "user"   // optional; absent defaults to the user worker, "" disables elicitation approval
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

### Per-server auth (`auth`) and the credential worker

Instead of static `headers.Authorization`, a server may declare:

```jsonc
{
  "name": "notion", "url": "https://mcp.example.com/mcp",
  "auth": {
    "type": "token",                    // fixed token: prompt when missing
    "name": "token/notion",             // secret name; default token/<server>
    "label": "Notion",
    "scenario": "MCP server auth"
  }
}
```

```jsonc
{
  "name": "demo", "url": "https://mcp.example.com/mcp",
  "auth": {
    "type": "oauth",                    // no callback URL: device flow or client_credentials
    "name": "oauth/demo",               // default oauth/<server>
    "provider": "demo", "resource": "https://mcp.example.com/mcp",
    "issuer": "https://as.example",
    "grant": "device",                  // device | client_credentials
    "device_authorization_endpoint": "https://as.example/device",
    "token_endpoint": "https://as.example/token",
    "client_id": "client-123",
    "client_secret_ref": "vault://oauth/demo/client-secret", // REFERENCE only
    "scopes": ["read", "write"]
  }
}
```

- The authorization header is resolved dynamically by `authTransport`:
  - read the structured secret (`kind=token` value, or `kind=oauth`
    `tokens.access_token`) from the shared secret store locally;
  - if missing/expired, call the credential worker's `credential.ensure` over
    the bus with non-secret metadata only;
  - on 401/403, ask once for refresh/reauth (`force_refresh`) and replay the
    request with the refreshed header.
- Credential values never cross the bus. `credential.ensure` returns only
  `status` + `secret_ref` (`vault://NAME`) / pending prompt metadata. Token
  entry prompts and OAuth device-code prompts are shown in the WebUI; token
  submission writes directly to the secret store through the project API.
- Pending token/oauth errors fail the current tool call with instructions
  (flow id, verification URL/user code); after the user completes the prompt,
  the next request succeeds.
- `client_secret_ref` must be a credential reference (`vault://`, `env://`,
  `file://`); a literal is rejected so it cannot leak on the bus.
- `mcp.server.add` / `mcp.server.update` accept and persist `auth` (a `null`
  auth clears it on update).

### Secret kinds and migration

Secrets in `~/.niq/common/vault` are versioned structured entries
(`niq.secret.v1`):

- `kind: "token"` — fixed token/API key/static secret (`data.value`);
  `vault://NAME` resolves to this value as before.
- `kind: "oauth"` — credential worker-managed bundle:
  provider/resource/issuer/client/tokens/expires_at/scope. `vault://NAME`
  resolves to the current access token for legacy header use; structured auth
  reads `data.tokens`.

`migrate.EnsureSecrets` converts every legacy raw vault file to a `kind=token`
envelope once at startup (gateway/project), keeping names/values (`vault://`
compatible), with a marker next to the vault directory; no content sniffing.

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
  always speaks **Streamable HTTP** today (the deprecated HTTP+SSE transport is
  not supported).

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
  informational for now. The SDK negotiates `2026-07-28` stateless mode first
  (per-request `_meta`, required `MCP-Protocol-Version`/`Mcp-Method`/`Mcp-Name`
  headers, `subscriptions/listen`, `ttlMs` cache hints) and transparently falls
  back to legacy `initialize`.
- The client declares an **empty capability set** instead of the SDK default:
  niq does not advertise the deprecated `roots` capability (nor sampling or
  elicitation), matching its filesystem-decoupled design.
- Header values are credential references resolved **per request** by the
  transport (`headersTransport.resolve`), so a rotated secret reaches the next
  call without reconnecting the session — this is why the resolver is injected
  (`WorkerConfig.Resolve`) rather than baked in at parse time.
- A failed list/call drops the session; the next call reconnects.
- `ListTools` caches `toolInfo` (name, description, input schema) per server.
  The cache honors the server's `ttlMs` hint when positive, and is invalidated
  and refreshed in the background on `notifications/tools/list_changed`
  (subscribed through the SDK; `subscriptions/listen` on `2026-07-28`, the
  legacy standalone SSE stream otherwise).
- `CallTool` renders the result as text (`TextContent`, falling back to
  marshaled structured content). A remote result with `isError: true` is
  surfaced as a tool failure (`request.failed`) rather than a successful text
  reply.

## Files

| File | Responsibility |
|---|---|
| `worker.go` | the worker: config, lifecycle (`Start`/`Stop`/`Snapshot`/`Restore`), the event loop, discovery/management handlers and the tool cache |
| `config.go` | `ServerConfig` / `Config`, `ParseConfig` (flat keys + legacy nested form); headers kept as references |
| `client.go` | the `serverClient` wrapper over the official go-sdk: Streamable HTTP transport with per-request header resolution, `ListTools` / `CallTool`, result rendering |
| `worker_test.go` | lifecycle, snapshot/restore, declaration writes, allowlist filtering, async dispatch |
| `config_test.go` | flat/legacy parsing, defaults, validation |
| `client_test.go` | the SDK client wrapper against a local test server |
| `events_client.go` | stateless Streamable HTTP JSON-RPC for MCP Events (`events/list`, `events/poll`) with per-request `_meta`/headers and `x-mcp-header` args |
| `events.go` | `mcp.event.*` extensions, poll loops, cursor/dedupe/backoff, directed `mcp.event` delivery and cleanup |
| `elicitation.go` | responder config role, `approver.set`, `elicitation.request`/`elicitation.response`, SDK `ElicitationHandler` bridge |
| `events_test.go` / `elicitation_test.go` | fake stateless events server, directed delivery/dedupe/cancel tests, approver flow and MRTR round-trip tests |

## Notes

- **Runtime add is privileged**: it lets a worker connect to an arbitrary URL and
  turn that server's tools into reason-callable capabilities. Scope it with bus
  subscribe/publish grants (e.g. only reason may call `mcp.server.*`).
- **Credentials**: headers are references (`env://` / `vault://` / `file://`),
  resolved per request through the host's shared secret rule. Nothing is
  rewritten on write: a reference is validated (a missing vault entry fails the
  declaration) and a literal is stored as given until the user converts it.
- **Not proxied yet**: MCP resources/prompts, the Events push/webhook delivery
  modes (`events/stream`, `events/subscribe`), the **Tasks** extension
  (`io.modelcontextprotocol/tasks`), and OAuth flows (only credential-reference
  headers are supported). The Go SDK covers the 2026-07-28 core; Events poll is
  worker-side stateless JSON-RPC, and Tasks would need the same raw RPC layer.
