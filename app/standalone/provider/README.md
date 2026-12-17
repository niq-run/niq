# provider — provider configuration semantics for the standalone form

`provider` turns a parsed `provider.json` into decisions: given a `*Config` it
resolves the entry and model a project uses (`Find`, `Default`), reports
whether anything usable exists (`Configured`), builds the wire client (`Build`),
serves the catalog and per-worker bindings (`Manager` / `Binding`), and refuses startup
when an LLM is required but none is configured (`EnsureLLMConfigured`).

It is a pure value layer. `store/provider.go` owns the file (`LoadProvider`,
`SaveProvider`, `EnsureProviderExample`) and passes in a parsed `*Config` or a
`Loader`. Nothing here opens a file or owns an instance: a `Build`ed client
belongs to its caller, and `core/kit/provider/*` supplies the HTTP dialects.

## Configuration shape

`Config` is the file: an optional `Active` name plus `Providers`. An `Entry`
carries `Name`, `Type`, credentials (`APIKey`, `Headers`), `BaseURL`, a default
`Model`, a configured `Models` list, and provider-wide defaults (`ContextWindow`,
`MaxOutput`, `InputTypes`) inherited by models that declare none. `Models` reads
`["a","b"]` and `[{"name":"a","context_window":8}]`, writing the string form
back only when no model carries metadata, so a capability is never flattened.

## Resolution

| function | answers |
|---|---|
| `Find(cfg, name)` | the entry with that name, or `false` |
| `Default(cfg)` | `Active` if it resolves, else the first entry; `false` for nil/empty |
| `Configured(cfg)` | whether any entry has a non-empty `api_key` |
| `Entry.ResolveDefaultModel()` | `Model`, else `Models[0].Name`, else `""` |
| `Entry.ListModels()` | the `Models` names, else `[Model]`, else `nil` |

## Build

`Build` copies the entry, pins `Model` to `ResolveDefaultModel`, resolves
`api_key` and every header value through the shared credential rule (`vault.Expand`:
a whole-string `vault://NAME` / `env://NAME` / `file:///path` reference, an inline `${env://NAME}`
placeholder, or the legacy `${env://VAR}` / `$VAR` form), then dispatches on `Type`:

| `Type` | adapter | base URL / model defaults |
|---|---|---|
| `claude`, `anthropic` | `anthropic.New` | `api.deepseek.com/anthropic`, `claude-sonnet-4-20250514` |
| `openai-responses`, `responses`, `deepseek-responses` | `openairesponses.New` | `api.deepseek.com`, `deepseek-flash` |
| `deepseek` | `openai.New` | `api.deepseek.com/v1`, `deepseek-flash` |
| anything else | `openai.New` | `openai-compatible` → `api.deepseek.com/v1`, else `api.openai.com/v1`; `gpt-4o` |

An empty key falls back to `ANTHROPIC_API_KEY` on the claude branch, else
`OPENAI_API_KEY`; custom headers are applied after the built-in auth headers.

Model calls also carry automatic observability headers from `llm.RequestMeta`:
`User-Agent: niq`, W3C `traceparent` (trace-id from the niq trace), `x-niq-trace-id`,
`x-session-id` / `x-niq-session-id` (project-scoped worker session), `x-request-id`
(per HTTP request) and `x-niq-request-kind`. Set `"auto_headers": false` on an entry
to disable them. Custom header values may use request-scoped templates
`${worker.id}`, `${session.id}`, `${trace.id}`, `${request.id}`, `${request.kind}`
and are applied last, so they can override any automatic header.

## Reasoning-effort capabilities

The canonical effort vocabulary is `none, minimal, low, medium, high, xhigh, max,
ultra`. A provider entry may declare a default allowed subset in
`reasoning_efforts`; a non-empty per-model `reasoning_efforts` overrides that
default, while an empty per-model list inherits it (both empty means every
canonical level is allowed). `modelsFor` folds the effective subset into each
model's `ModelInfo.ReasoningEfforts`: the worker clamps the stored preference to
it and the UI offers only the allowed levels. `reasoning: false` on a provider
or model disables thinking entirely.

## Catalog, bindings, and the startup gate

`NewManager(load, resolve)` owns the global catalog: one parsed `provider.json`
snapshot, refreshed by a poll (`Run`), plus `List` and `Lookup`. It holds no
client and no per-worker selection. "Global" is scope, not a process singleton:
each project process builds its own Manager over the same user-level file.

`Manager.NewBinding(name, model)` returns one worker's `llm.Binding`: its own
selection (`Current` / `Use`) over the Manager's metadata, and `NewClient`,
which builds a client from the current entry. A reason worker calls `NewClient`
before every LLM request, so an edited endpoint or a rotated secret applies to
the next call without a restart. A provider or model that no longer exists is
reported at `Use`, not buried in a request.

`EnsureLLMConfigured(cfg, workers, path)` demands a provider only when a
`reason` or `coding` worker is declared, failing with an error naming `path`;
seeding the example file is the caller's job.

## Files

| File | Responsibility |
|---|---|
| `providercfg.go` | The value model and its JSON forms (`Entry`, `ModelSpec`, `Models`), `Config`/`Loader`, the example skeleton, and `Find`/`Default`/`Configured`/`Build` with reference resolution. |
| `providers.go` | `EnsureLLMConfigured`, the model-list helpers (`modelsFor`), and their per-model metadata folding. |
| `manager.go` | The global catalog: config snapshot, refresh poll, `List`/`Default`/`Lookup`, validation. |
| `binding.go` | One worker's selection over the catalog (`List`/`Current`/`Use`/`NewClient`). |
| `providercfg_test.go` | `Default`/`Find`/`Configured`/example-template behaviour, and the `Models` round-trip that keeps per-model metadata. |
| `providers_test.go` | The gate's worker-set cases, `modelsFor`'s configured-list-skips-API contract against a stub `/models` server, and `InitialProviderInfo`'s selection table. |

## Invariants

- No file IO, no lifecycle: `store/provider.go` serializes `Config`, and this
  package only ever receives a `*Config` or a `Loader`.
- Dependency inverted on purpose: `store` imports `Config` to serialize it,
  `provider` imports only `core`, and its `Loader` is implemented by the assembly.
- `Configured` reads `api_key` literally, so a reference counts even when the
  target is unset; the reference is validated where a declaration is written,
  and resolved when a client is built.
- A non-empty `Models` list is authoritative and suppresses discovery; the API is
  consulted only for an empty list, and never without the timeout.
