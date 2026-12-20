# standalone/credentials — shared structured secret store

One user-level store under `~/.niq/common/vault` (files mode 0600), shared by
every project on the machine. It backs:

- `vault://NAME` / `${vault://NAME}` credential references (legacy header and
  provider config use);
- structured secrets read by workers through `secret.Reader` and written by the
  credential worker / management API through `secret.Store`.

## Schema (`niq.secret.v1`)

Every entry file is a versioned JSON envelope:

```json
{
  "schema": "niq.secret.v1",
  "kind": "token",
  "data": { "value": "sk-..." },
  "updated_at": "2026-12-20T00:00:00Z"
}
```

Kinds:

- `token` — fixed token / API key / static secret.
  `vault://NAME` resolves to `data.value` exactly as legacy strings did.
- `oauth` — credential-worker-managed OAuth bundle:
  `provider`, `resource`, `issuer`, `grant`, `token_endpoint`,
  `device_authorization_endpoint?`, `scope`, `client` (`client_id`,
  `client_secret?`, `token_endpoint_auth_method`, `registration`), and
  `tokens` (`access_token`, `token_type`, `refresh_token?`, `expires_at?`,
  `scope?`). `vault://NAME` resolves to the current access token for legacy
  string callers; structured consumers use `secret.OAuthAccessToken`.

`List()` / `ListEntries()` reports only name, kind, schema, size and time —
never values. Writes are atomic (temp file + rename, 0600).

## Legacy compatibility and one-time migration

Before the schema, every vault file was a raw string. `Store.GetEntry` still
reads an unrecognized raw file as `kind=token` (no JSON sniffing: only an
explicit `niq.secret.v1` envelope is structured, so a JSON literal secret stays
a token). On startup, `migrate.EnsureSecrets(store.SecretsDir())` rewrites every
legacy file into a `kind=token` envelope once, preserving names/values and the
`vault://` behavior, guarded by a marker next to the vault directory
(`common/.vault.compatibility`) and a lock. Existing structured entries keep
their kind/data. Gateway and `RunProject` call it before workers start.
