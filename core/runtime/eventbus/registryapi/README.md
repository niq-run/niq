# registryapi — the HTTP face of the identity registry

`registryapi` exposes a runtime `eventbus.IdentityTable` over HTTP so an external
control-plane tool can register, look up, and revoke worker identities without
linking the Go packages. It is the documented home for identity registration
before a worker connects: the TypeScript worker SDK, for example, sends `send`/
`broadcast` over the bus but leaves registration to this control-plane API. It
is the identity analogue of `eventbus/api`, which faces the event log.

## The shape

`NewServer(registry, keyPath, addr)` takes the registry to manage, the path to
the API-key file, and a listen address; it returns a `*Server` or an error.
`Start(ctx)` runs the HTTP server and blocks until `ctx` is cancelled. Handlers
are mounted on a `net/http.ServeMux`:

| Method + path | Effect |
|---|---|
| `GET /api/v1/identities` | list identities |
| `GET /api/v1/identities/{id}` | `registry.Lookup`; 404 if absent |
| `POST /api/v1/identities` | `registry.Register`; 409 on conflict |
| `DELETE /api/v1/identities/{id}` | `registry.Revoke`; 404 if absent |
| `GET/POST /api/v1/keys` | list / mint an API key (loopback only) |

A registration body is `{worker_id, publish_allow, subscribe_allow}`; credentials belong to `IdentityController.IssueCredential`, not this runtime table API.
Omitted allow lists default to `"*"` (`event.NewPublishPattern("*")` and
`event.EventPattern{Type: "*"}`), on the reasoning that external workers declare
event vocabularies unknown to this repo, the call is authenticated, and the control
plane can narrow grants afterwards; an explicit list wins.

Every identity endpoint calls `requireAuth`, which reads the `Authorization`
header (stripping an optional `Bearer ` prefix) and validates it against the
`keyStore`. The key file (e.g. `~/.niq/id/api_keys.json`) is loaded on
construction; if it holds no keys, one is generated and logged once, then
persisted. The `/keys` endpoints skip the key check but are gated to loopback
(`net.ParseIP(...).IsLoopback()`), so key management cannot happen remotely.

## Boundaries and place in the ladder

It is a thin transport over the registry it is handed: it does not own persistence
(the registry does) or decide grants policy (the caller does), and it is `runtime`
like its siblings — it imports `itfs` and is consumed by external tools, not by
workers. Two honest limits: nothing in this repo's Go tree imports the package
today (the standalone assembly is being moved to its local `IdentityController` implementation and the in-process listener), and the list handler is a stub that returns an
empty `identities` array rather than enumerating the registry.
