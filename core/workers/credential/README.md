# credential — on-demand credential acquisition broker

`credential` is a built-in Go worker that completes credential acquisition flows
on request and stores the resulting structured secret in the shared secret
store. It does not own credentials: manual entries written through the
Credentials page/API and entries written by this worker use the same
`niq.secret.v1` schema.

Two kinds:

| Kind | Meaning | Flow |
|---|---|---|
| `token` | fixed token / API key / static secret | The worker returns a pending prompt; the WebUI secret-entry modal writes the value **directly** to the secret store; the worker validates the resulting `vault://NAME` reference. |
| `oauth` | delegated OAuth credential bundle | Generic OAuth without URL callbacks: RFC 8628 device authorization grant, or client credentials. Tokens are written as a structured `kind=oauth` secret and refreshed in place. |

Secret material never travels on the bus: requests carry metadata/references;
responses carry `status` + `secret_ref` / safe prompt metadata (`verification_uri`,
`user_code`, label, resource, issuer, expiry). `device_code`, `client_secret`,
access/refresh tokens stay inside the worker/store.

## Event surface

| Event | Purpose |
|---|---|
| `credential.ensure` | Ensure a secret exists: `kind=token|oauth`, `name`, optional metadata/OAuth config (`token_endpoint`, `client_id`, `client_secret_ref`, `device_authorization_endpoint`, `resource`, `issuer`, `scopes`, `grant`). Returns `{status:"ready", secret_ref}` or `{status:"pending", flow_id, ...}`. |
| `credential.status` | Flow status by `flow_id` (`pending|completed|failed|cancelled`, `secret_ref`, `error`). |
| `credential.refresh` | Refresh a `kind=oauth` secret via its stored refresh_token, updating the store in place. |
| `credential.cancel` | Cancel a pending flow. |
| `credential.prompts.list` | Safe list of pending token/device prompts for the WebUI modal. |
| `credential.prompt.complete` | The management API reports a token prompt saved (`secret_ref` only) or cancelled. |

## OAuth rules

- Only no-callback flows are implemented: `device` (RFC 8628) and
  `client_credentials`. `client_secret_ref` must be a credential reference
  (`vault://`, `env://`, `file://`), resolved locally via the shared resolver;
  literals are rejected.
- Device polling honors `interval`/`expires_in`, handles
  `authorization_pending`, `slow_down` (+5s), `access_denied`, `expired_token`,
  and retries transient errors until expiry.
- Refresh uses a per-secret lock (single-flight) and preserves refresh-token
  rotation; expired tokens are refreshed automatically on `ensure`; failed
  refresh falls through to a fresh authorization when config allows.
- Pending flows are in-memory/ephemeral. On worker stop or cancel the flow
  context is cancelled; completed results live in the secret store.

## Wiring

- Joined by the project assembly as app-hosted identity `credential` (no
  declaration, like `user`); exposed on the bus as a normal worker.
- Injected with the shared secret store's read/write capability and the shared
  resolver. The mcp worker reads secrets through its read-only view and only
  calls `credential.ensure`.
- Future distributed form: the same worker identity/API can be served by an
  independent credential service with its own database and webhook callbacks;
  the bus carries only status/references, while credential material would use a
  separate authenticated data plane.

## Files

| File | Responsibility |
|---|---|
| `worker.go` | Worker lifecycle, event extensions, token prompt flows, prompts list/complete, cancel/status |
| `oauth.go` | Device authorization + client credentials + refresh, token persistence into `kind=oauth` secrets |
| `credential_test.go` | Prompt flow, reuse of manual secrets, device flow pending/poll/prompt redaction, refresh, client credentials, literal-secret rejection |
