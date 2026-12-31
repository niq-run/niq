# Gateway architecture

**English** · [简体中文](gateway.zh-CN.md)

> Status: as-built (2026-12-31). Covers `app/standalone/gateway/` and `app/standalone/gateway/auth/`.
>
> Standalone assembly and the project process are described in [standalone.md](standalone.md); shared core contracts are in [core.md](../core.md).

---

## 1. Role and non-goals

`gateway` is the single HTTP surface of a standalone niq installation. Every interactive and programmatic client enters through one port: the embedded WebUI, the terminal UI, CLI/ACP clients, external workers dialing into a project's bus, and the gateway's own login page.

It is a **control plane**, not a worker runtime:

- it owns the HTTP surface, client authentication, UI mounts, control-plane APIs, project and bus reverse proxies, and the credential module;
- it manages project instances through `launcher` (start / stop / restart / list), but never runs a project inside the gateway process;
- it owns host-level configuration and shared resources (templates, provider config, shared vault, WebUI storage, gateway credential files); project runtime state, project manifests, bus identities, and project events stay in the project process and project directory;
- it does not implement the event bus, worker lifecycle, mailbox activation, or worker business capabilities. Those live in the project process.

A project instance is identified by the ports persisted in its `project.json`, not by process parentage. A project started by the gateway, by the CLI, or by hand is the same thing once its WebUI and bus ports are bound.

---

## 2. Overall architecture

```mermaid
flowchart TB
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef gateway fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef project fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  browser["Drive the product over HTTP / SSE<br/>WebUI · CLI · TUI · ACP"]
  extworker["Dial into a project bus with a worker credential<br/>external / unmanaged worker"]

  subgraph GW["Gateway process · single HTTP control plane"]
    gate["Single HTTP gate: CORS · client auth · exemptions<br/>gateway: BasicAuthExempt / authGate / cors"]
    control["Serve control-plane APIs and host resources<br/>gateway: projects · templates · providers · vault · storage · onboarding"]
    credadmin["Manage project-scoped inbound worker credentials<br/>gateway: worker_credentials.go"]
    ui["Mount and serve static UI bundles with ETag/gzip cache<br/>gateway: ui.go · ui_asset.go"]
    apiProxy["Proxy project API and SSE by persisted project port<br/>gateway: proxy.go newProjectProxy"]
    busProxy["Authenticate worker credential and proxy project bus<br/>gateway: proxy.go handleBusProxy"]
    credmod["Own client and worker credential stores, issue/verify/revoke<br/>gateway/auth: store.go · client.go"]
    hoststate["Resolve host paths and shared host stores<br/>store · migrate · template · credentials"]
  end

  subgraph PP["Project process · per-project runtime"]
    papi["Serve project WebUI/API and SSE on loopback<br/>project/api.Server"]
    pbus["Serve loopback-only event bus and SSE endpoints<br/>httptrans.NewTrustedServer · eventbus.Engine"]
    pcred["Ask the local gateway to issue/revoke worker credentials<br/>project/credentials.go → gateway/auth.Client"]
  end

  launcher["Start, stop, restart and list project instances<br/>app/standalone/launcher"]
  disk[("Persist host and project files<br/>niq home: gateway/inbound/auth · common · projects/<id>/...")]

  browser -->|"HTTP / SSE · /login · /p/{id}/..."| gate
  extworker -->|"/p/{id}/bus/{events,publish}"| gate
  gate --> control
  gate --> credadmin
  gate --> ui
  gate --> apiProxy
  gate --> busProxy
  gate --> credmod
  credadmin --> credmod
  busProxy --> credmod
  apiProxy -->|"loopback HTTP / SSE"| papi
  busProxy -->|"trusted loopback HTTP / SSE + X-Niq-Worker-ID"| pbus
  pcred -->|"loopback internal credential API"| credadmin
  control --> launcher
  control --> hoststate
  credmod --> disk
  hoststate --> disk
  launcher -->|"spawn / signal project process by persisted ports"| PP
  papi --> disk
  pbus --> disk

  class browser,extworker,launcher external
  class gate,control,credadmin,ui,apiProxy,busProxy,credmod,hoststate gateway
  class papi,pbus,pcred project
  class disk storage
```

Key separation:

- **Gateway process** exposes one port and proxies by contract; it never imports project runtime packages to execute workers.
- **Project process** owns the bus, identities, manifests, worker mailbox/lifecycle, and project API. It talks to the gateway for host-provided services (credential issuance/revocation) over loopback HTTP.
- **Disk** is shared only through explicit path owners (`store`, `template`, `project`, `gateway/auth`); each module reads/writes its own files.

---

## 3. Module map

| Module | Responsibility |
|---|---|
| `gateway` (`app/standalone/gateway`) | Process shell, `Options`/`Run`, route mux, CORS/client-auth middleware, listener bind/shutdown, reverse proxies, control-plane handlers, UI mounting, credential module wiring. |
| `gateway/auth` (`app/standalone/gateway/auth`) | Pure credential module: `client.json` (`basic`/`token` records) and `worker.json` (project-scoped worker credentials); digest storage, issue/verify/rotate/revoke, ephemeral worker map, atomic 0600 writes; loopback HTTP client for project processes. |
| `store` (`app/standalone/store`) | Single source of host paths (`ClientCredentialsPath`, `WorkerCredentialsPath`, templates/providers/vault/WebUI state, project paths) and legacy home-layout placement. |
| `migrate` (`app/standalone/store/migrate`) | One-time compatibility rewrites for templates, projects, and the shared vault. It does **not** migrate gateway credential files or legacy worker credentials. |
| `template` (`app/standalone/template`) | Template seeding/loading/writing; gateway exposes template CRUD and preview/import/export. |
| `credentials` (`app/standalone/credentials`) | Shared outbound vault backing `/api/vault` and provider model discovery; values are resolved by workers/runtime, never returned by list APIs. |
| `launcher` (`app/standalone/launcher`) | Project process lifecycle by persisted ports (list/start/stop/restart) and project-to-view decoration. |
| `project` (`app/standalone/project`) | Project metadata and API/bus process implementation; also hosts `project/credentials.go`, the gateway credential client used by a project process. |

Routes and HTTP concerns are split by file inside `gateway`: `gateway.go` (shell/routes), `auth.go` (client gate), `tokens.go` (token view), `session.go`/`login.go` (browser login), `proxy.go` (project + bus proxies), `worker_credentials.go` (inbound credential control), `projects.go`, `templates.go`, `providers*.go`, `vault.go`, `storage.go`, `themes.go`, `onboarding.go`, `ui.go`, `ui_asset.go`, `context.go`.

---

## 4. Startup and shutdown

`Run(opts)` performs a fixed startup sequence before serving:

1. `store.EnsureHomeLayout()` moves pre-gateway host files into the current `gateway/` layout.
2. `template.Seed` ensures built-in templates exist; `migrate.EnsureTemplates`, `EnsureProjects`, `EnsureSecrets` complete compatibility passes. Failures are logged and skipped so one broken directory does not prevent the control plane from starting.
3. `New(opts.Addr)` creates the gateway and its project/bus reverse proxies; `Mount` registers distribution-supplied static UIs.
4. `auth.Open(ClientCredentialsPath, WorkerCredentialsPath)` opens the shared credential module; `SetAuthStore` and a `TokenStore` compatibility view are installed.
5. `StartupAuth(addr, opts.Auth, ClientCredentialsPath)` loads or persists operator Basic Auth and decides whether auth is enabled. On a non-loopback bind without credentials, the gateway warns instead of blocking startup; a token-only deployment is reported as token-protected.
6. `Bind()` resolves the listen address (`:0` supported); `OnReady(resolved)` runs before serving so a daemon can record the bound address.
7. `Start(ctx)` builds the mux and serves until context cancellation, then calls `http.Server.Shutdown` with a 5-second timeout.

Default listen address is `127.0.0.1:9527`. Binding a non-loopback address is an explicit opt-in to exposing the HTTP surface. `Bind` returns a typed `PortInUseError` for `EADDRINUSE`; deciding whether to stop the holder or choose another port belongs to the CLI/daemon layer, not the gateway.

---

## 5. HTTP surface and request pipeline

The middleware chain is:

```
request → cors(...) → BasicAuthExempt(...) → mux.Handler
```

- `cors` sets permissive CORS headers and answers `OPTIONS` with 204. It is a browser compatibility wrapper, not an origin-access policy.
- `BasicAuthExempt` skips the **client realm** gate for two kinds of paths:
  - `/login`, `/logout` (auth UI itself),
  - `/p/{id}/bus/*` (the **worker realm** authenticates its own credential in `handleBusProxy`; requiring a second client credential would break worker connections).
- Every other path, including all control APIs and `/p/{id}/api/*`, passes through `authGate`.

Main route groups:

| Surface | Routes | Handler responsibility |
|---|---|---|
| Context/onboarding | `GET /api/context`, `GET/PUT /api/onboarding` | Mode marker (`control`) and first-run guide state. |
| WebUI storage/themes | `/api/storage...`, `/api/themes...` | Generic path+content storage for frontend state; legacy theme routes are compatibility shims over the same storage. |
| Templates | `/api/templates...` | List/detail/create/update/delete/import/preview templates; writes template directories through `template`. |
| Projects | `/api/projects...`, `/api/projects/dirs`, `/api/projects/link`, `/api/projects/{id}/start|stop|restart` | List views, server-side directory picker, link/create-and-start, lifecycle actions via `launcher`; never hosts project runtime. |
| Providers/vault | `/api/providers...`, `/api/vault...` | Provider config read/replace and live model discovery; shared outbound vault list/put/delete. |
| Client credentials | `/api/client-credentials...` | List client credentials, issue/rotate/revoke named API tokens, and set/delete operator Basic Auth (updates the live gate); secrets are returned once at issue only. |
| Inbound worker credentials | `/api/projects/{id}/worker-credentials...` (client), `/internal/projects/{id}/worker-credentials...` (loopback internal) | List/issue/revoke worker credentials; internal routes are restricted to loopback peers. |
| Project API proxy | `/p/{id}/api/*` | Forward to the project's loopback WebUI/API port; flush SSE immediately. |
| Project bus proxy | `/p/{id}/bus/{events,publish}` | Worker credential auth, project binding check, trusted identity header injection, SSE session tracking. |
| Project UI shell | `/p/{id}/*` (non-API) | Serve the embedded root SPA under the project prefix, even when the project is stopped; project API calls are the only proxied paths. |
| Login | `GET/POST /login`, `GET /logout` | Form-based browser login that sets HttpOnly cookies; avoids native Basic-auth dialogs in embedded WebViews. |
| Root UI | `/` | Longest-prefix UI mount from the distribution (`UIMount`), with `index.html` fallback for client-side routes. |

### Project and bus proxy behavior

- `handleProjectProxy` resolves the target **per request** from `project.LoadProject(id).Ports.WebUI` (address `127.0.0.1:<port>`); a restart on a new port is picked up without caching. Unknown IDs return 404; stopped/no-port projects return 502 for `/api/*`, while browser navigations get the embedded SPA shell so the UI can show its stopped state.
- `handleBusProxy` accepts only `/p/{id}/bus/events` and `/p/{id}/bus/publish`. It loads the project's persisted bus port, authenticates the worker credential, and only then forwards to `127.0.0.1:<port>` with `httputil.ReverseProxy` (`FlushInterval: -1` for SSE). The query/body credential is consumed at the gateway and removed from the upstream request; `X-Forwarded-*` is set by the proxy.

---

## 6. Credential architecture

The gateway owns two credential realms and keeps them separate. Both are backed by the single module `app/standalone/gateway/auth`; the project bus, `busidentity`, and project `identities.json` never store or verify credentials.

### 6.1 Storage model

Under `<niq home>/gateway/inbound/auth/`:

- `client.json` — gateway caller credentials with `kind`:
  - `kind="basic"`: operator Basic Auth pair (`user`, `pass`); replaced on change.
  - `kind="token"`: named long-lived API tokens; only a SHA-256 digest is stored (`subject` = token name, `hash` = digest). Issuing a token with an existing name rotates/replaces it; revoking removes it.
- `worker.json` — inbound worker credentials, one record per issued credential:
  - fields include `id`, `project_id`, `worker_id`, `hash`, `status` (`active`/`revoked`), `issued_by`, `created_at`, optional `expires_at`, `revoked_at`, `last_used_at`;
  - every record is **project-scoped**; there is no `managed`/`unmanaged` kind and no project service credential;
  - ephemeral worker credentials live only in the gateway process memory (`Store.ephemeral`) and never enter `worker.json`;
  - plaintext secrets are returned only at issue time.

Both files use atomic temp-file + rename writes with `0600` permissions. The store re-reads the files on operations so out-of-band CLI edits are observed; mutating operations serialize through a mutex. There is no automatic migration from legacy `gateway/inbound/auth.json`/`tokens.json` or from old project `identities.json` credential fields.

### 6.2 Client realm (who may call the gateway)

`authGate` runs for every non-exempt route:

1. **Loopback peers** (`127.0.0.0/8`, `::1`) pass without credentials; a single-machine operator is trusted.
2. If neither Basic Auth nor any API token is configured, auth is opt-in disabled and callers pass (the gateway warns on a non-loopback bind).
3. An `Authorization: Bearer <token>` header is judged **only** by the token store; a bad Bearer token does not fall back to Basic Auth.
4. Browser cookies are checked: a valid token cookie (`niq_token`) or a signed HMAC session cookie (`niq_session`). The session cookie is keyed by the current Basic Auth pair, so changing the password invalidates outstanding sessions; the token cookie carries the token because the store keeps only digests.
5. HTTP Basic Auth is compared in constant time (`secureEqual`).
6. Unauthenticated browser navigations receive a redirect to `/login?next=...`; other requests get `401` (with a Basic challenge when Basic Auth is enabled). `safeNext` clamps the post-login redirect to a same-origin path.

The login form and cookie endpoints are exempt from the gate so unauthenticated browsers can reach the form. `GET /login` presents token-only or username/password login depending on configured credentials; `POST /login` validates and sets a cookie; `GET /logout` clears both cookies.

### 6.3 Worker realm (how external workers reach a project bus)

External/unmanaged workers connect through `/p/{id}/bus/*`:

1. `handleBusProxy` extracts the credential from `Authorization: Bearer ...`, or the legacy `?credential=` query (events), or the JSON `credential` field (publish).
2. `auth.VerifyWorker(projectID, secret)` checks the project binding, active status, expiry, and constant-time digest match. A credential issued for project A never authenticates on project B's route, including from loopback.
3. The gateway removes any caller-supplied `X-Niq-Worker-ID` and the legacy credential parameter, then injects the verified `X-Niq-Worker-ID` before forwarding to the project's loopback bus.

The project bus is a loopback-only **trusted** server (`httptrans.NewTrustedServer`): it rejects non-loopback peers, requires an identity header or claimed worker id, requires the identity to be `Remote=true`, and trusts the gateway-injected identity. Local managed workers attach directly to the project loopback bus without a worker credential, so they never traverse the gateway. The bus no longer verifies signed tokens or uses `root_secret` for authentication.

### 6.4 Issuance, revocation and active streams

Credential lifecycle has two control surfaces:

- **Client credential control API** (global, subject to the client realm gate):
  - `GET /api/client-credentials` — list client credential metadata (basic and token entries; no passwords, hashes or secrets);
  - `POST /api/client-credentials` — issue/rotate a named token (`{"name":"..."}`); the one-time plaintext is returned as `credential`;
  - `DELETE /api/client-credentials/{name}` — revoke a named token;
  - `PUT /api/client-credentials/basic` — replace the operator Basic Auth pair (`{user, pass}`) and apply it to the live gate immediately (old Basic sessions are invalidated);
  - `DELETE /api/client-credentials/basic` — clear operator Basic Auth and disable the Basic gate.
- **Project worker credential control API** (project-scoped, subject to the client realm gate):
  - `GET /api/projects/{id}/worker-credentials` — list metadata (no secret);
  - `POST /api/projects/{id}/worker-credentials` — issue `{worker_id, ttl_seconds?, ephemeral?, issued_by?}`; default persisted TTL is 180 days; `ephemeral=true` forces memory-only lifetime; response includes the one-time `credential`;
  - `DELETE /api/projects/{id}/worker-credentials/{credentialID}` — revoke one credential;
  - `DELETE /api/projects/{id}/worker-credentials?worker_id=...` — revoke all active credentials for a worker.
- **Internal loopback API** (no client credential; loopback peer only):
  - `POST /internal/projects/{id}/worker-credentials` (issue),
  - `POST /internal/projects/{id}/worker-credentials/revoke` (by `worker_id` or `credential_id`).

Project processes use `gateway/auth.Client` through `project/credentials.go` for the internal calls. The project process discovers the gateway base URL in this order: `NIQ_GATEWAY_URL`, the bound address in `gateway/inbound/runtime.json`, then `http://127.0.0.1:9527`. Unmanaged/remote worker creation in `project/api` asks the gateway for a one-time credential after spawning the identity; if issuance fails, it compensates with a destroy call. Worker destroy revokes credentials, and `worker.gone` revokes ephemeral worker credentials asynchronously.

For `/events` SSE streams the gateway tracks a `workerSession` record (`project`, `credential_id`, `worker_id`, cancel function). Revoking by credential or worker id cancels matching sessions, which tears down the upstream stream. A revoked credential cannot open a new stream. `/publish` requests are authenticated independently on every request.

The **outbound** shared vault (`/api/vault`, `credentials.Store`) is a separate resource: it stores user secrets referenced by workers/providers (e.g. `vault://name`) and is not a gateway caller credential or worker connection credential.

---

## 7. Project management and host-owned resources

- **Projects**: `projects.go` coordinates `launcher` for list/start/stop/restart, `project.CreateProject`/`LinkProject` for creation/linking, and `project.LoadProject` only to resolve persisted ports or validate existence. Start/stop responses distinguish not-found, not-running, and port/lifecycle failures.
- **Project UI/API**: only `/p/{id}/api/*` is proxied to the project WebUI/API. Every other path under `/p/{id}/` is served from the embedded root SPA bundle, so a stopped project still renders its shell; static asset responses use in-memory gzip + ETag caching (`ui_asset.go`).
- **Templates**: gateway exposes list/detail/create/update/delete/import/preview over `template` directories; template creation can copy a project's programs when requested.
- **Providers**: `GET/PUT /api/providers` views/replaces `common/providers/provider.json`; `POST /api/providers/models` performs live model discovery, resolving secret references through the vault exactly as a worker would.
- **Vault**: list returns metadata only; put/delete manage entries under the shared secrets store; workers resolve values at runtime.
- **WebUI state**: `/api/storage` is a generic path+content store for frontend-owned state (safe relative paths only); onboarding and theme endpoints sit on top of gateway-owned files/storage.
- **UI mounts**: distributions inject `UIMount` entries (prefix + `fs.FS`); `mountFor` selects the longest matching prefix and `serveFrom` falls back to `index.html` for browser navigation, while missing assets/APIs return false/404. The gateway has no compile-time dependency on any WebUI implementation.

---

## 8. Failure boundaries and invariants

- One HTTP surface and one client-auth gate: every UI and API path reaches the gateway port; the only auth bypasses are loopback trust, the login/logout form, and the worker-authenticated bus proxy.
- Client and worker realms never fall back to each other: a worker credential is not a client token/session, and a client token/basic credential does not open `/p/{id}/bus/*`.
- The external worker secret stops at the gateway: the upstream project bus receives only the verified `X-Niq-Worker-ID` on loopback and never stores or sees the worker credential.
- Gateway never runs project business logic: project API and bus are separate processes reached over loopback HTTP; a missing/stopped project yields a proxy/port error, not an in-process fallback.
- Credential files are owner-only (`0600`), write atomically, and contain no plaintext worker or token secret. Revocation is idempotent and closes matching live SSE streams.
- No credential migration is attempted: legacy gateway auth files and legacy project credential fields are intentionally not imported; users re-issue/reconfigure them.
- Current browser hardening is intentionally minimal: CORS is permissive (`*`) and there is no origin/`Sec-Fetch-Site` write guard yet; loopback is trusted and non-loopback access relies on the client gate.

---

## 9. Source map

| Path | Contents |
|---|---|
| `app/standalone/gateway/gateway.go` | `Options`, `Run`, `Gateway`, listener lifecycle, route registration, middleware chain, CORS. |
| `app/standalone/gateway/auth.go` | `AuthConfig`, `StartupAuth`, `ParseAuthSpec`, client auth gate, loopback detection, constant-time compare. |
| `app/standalone/gateway/tokens.go` | `TokenStore` view over client token records in `gateway/auth`. |
| `app/standalone/gateway/session.go`, `login.go` | Signed browser session cookie, login/logout handlers, token cookie, safe redirect. |
| `app/standalone/gateway/proxy.go` | Project API proxy, bus proxy, worker authentication, header injection, SPA fallback, SSE flush. |
| `app/standalone/gateway/client_credentials.go` | Client credential control API: operator Basic Auth and named API token list/issue/revoke. |
| `app/standalone/gateway/worker_credentials.go` | Worker credential client/internal APIs, session tracking/revocation closure. |
| `app/standalone/gateway/auth/store.go` | `client.json` / `worker.json` storage, issue/verify/revoke, ephemeral memory records. |
| `app/standalone/gateway/auth/client.go` | Loopback HTTP client used by project processes. |
| `app/standalone/gateway/projects.go`, `templates.go`, `providers.go`, `providers_models.go`, `vault.go`, `storage.go`, `themes.go`, `onboarding.go` | Control-plane resource handlers. |
| `app/standalone/gateway/ui.go`, `ui_asset.go` | UI mount routing, SPA fallback, cached gzip/ETag bundle serving. |
| `app/standalone/gateway/*_test.go`, `auth/*_test.go` | Route, auth, proxy, credential module, session, UI asset, and loopback/worker-realm tests. |
