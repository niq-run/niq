# builtin/workers — declarative types + direct builtin table

This directory has two tables over the worker implementations:

- `Register(ctx, reg)` registers the **declarative types a project may spawn**:
  `reason`, `workspace`, `niq`, `mcp`. Each has one file holding its spawn
  contract (`ParamSpec` list) and builder. The spawn contract and builder are
  registered together so `TestSpawnParamsCoverEveryBuilder` can verify in both
  directions.
- `Direct(ctx)` returns the **assembly-injected infrastructure builtins** in
  startup order: `host`, `directory`, `history`, `timer`, `program`. They have
  fixed ids/types, no manifest, no spawn contract and no project-editable ACL.
  The assembly calls `ControlPlane.RegisterBuiltins` with the result; migration
  removes legacy declarations of these types from projects and templates.

App-hosted `credential` and `user` workers are not built here: the project
assembly joins them directly and adds them to the read-only roster with
`RegisterHostedBuiltin`.

## Declarative types (`Register`)

| type | builder wires |
|---|---|
| `reason` | provider/model resolution, programs, event converters, budgets, bound workspaces (guides + preload), checkpoint hook |
| `workspace` | filesystem backend over its mounts; derives its id from the first mount when none is given |
| `mcp` | remote MCP servers with per-server tool allowlists and credential auth |
| `niq` | peer niq instance reached over HTTP |

## Direct builtins (`Direct`)

| id / type | builder wires |
|---|---|
| `host` | lifecycle control plane over the injected `WorkerBackend`; spawn contracts cover declarative types only |
| `directory` | read-only fleet roster (presence + health probes) |
| `history` | event store query worker |
| `timer` | scheduling worker; durable state checkpoints through the injected manager |
| `program` | project programs from `BuildContext.ProgramsRoot` (filesystem Store + QuickJS) |

All direct entries are protected; the control plane refreshes their bus
identities and ACLs from `Direct.Identity()` before starting them. With the
standalone inbox dispatcher configured, builders emit `BuildRuntime` and bind
the worker to an internal `WorkerEgressPort`; `specConnect`/`directConnect`
remain only as the legacy fallback for isolated tests without a dispatcher.

## Shared plumbing & files

| File | Responsibility |
|---|---|
| `workers.go` | package doc + declarative `Register`. |
| `direct.go` | `Direct(ctx)` table in startup order. |
| `spec.go` | `runtimeSpec` picks the internal `BuildRuntime` path when `BuildContext.Inbox` is set, else the legacy `Connect`/`Build` path. |
| `connect.go` | legacy `specConnect`/`aclFor`/`directConnect` fallback for isolated tests. |
| `params.go` | shared param readers (`ParsePrograms`, `parseMountsParam`, `parseEvents`, `pStrings`, `pInt`). |
| `reason_family.go` | reason provider/program/event inputs. |
| `reason.go`, `workspace.go`, `mcp.go`, `niq.go` | declarative contracts + builders. |
| `host.go`, `directory.go`, `history.go`, `timer.go`, `program.go` | direct builtin descriptors + builders (no spawn contracts). |
| `*_test.go` | documented declarative payloads / rejection, contract coverage, mount parsing, builder lifecycle, direct table coverage. |

## Invariants

- **No manifest, no store.** Builders read only injected `BuildContext` and
  their passed config; they never load a manifest themselves.
- **Direct builtins are not spawnable.** They do not appear in the registry,
  template or `workers.json`; removing/adding one is one table/code edit.
- **Declarative identity is seed-once; builtin identity is code-authoritative.**
  Editing a declarative grant persists, while builtin ACLs refresh every start.
