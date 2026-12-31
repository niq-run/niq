# store/migrate — the only reader of older file formats

`store/migrate` converts the pre-schema-2 layout into the current one, and is
the only package allowed to know what that layout looked like. It also carries
the later in-place rewrites (name normalization, retired params, moving state
snapshot fields into declarations, identity split). The runtime reads the
current layout exclusively, so compatibility branches never reach the worker
model, project storage or template reads.

## When it runs: once, at startup

Compatibility migration is a startup pass, not a read hook: the gateway seeds
and migrates the shared templates and scans every project directory in
`gateway.Run`, and a project process ensures its own directory in
`RunProject`. `LinkProject` and `CreateProject` also ensure their directory
before returning. `store` and `template` reads do no migration at all.

Every migrated directory carries one marker file, `<dir>/.compatibility`,
holding the decimal `CompatibilityVersion` (migrate.go). It is a single number
covering every file shape in that directory — `project.json`, `workers.json`,
`workers.archived.json`, `identities.json`, worker `state.json` snapshots and,
for a templates directory, every `template.json`. When a new one-time rewrite
is added, bump `CompatibilityVersion` once in `migrate.go`.

`EnsureProject` / `EnsureTemplates` first read the marker and return if it is
at or above `CompatibilityVersion`; that is the steady-state cost of a project
start. Only a missing or older marker takes the per-directory `.migrate.lock`,
runs the idempotent steps, and writes the new marker atomically. `EnsureProjects`
runs `EnsureProject` over each project under the projects root; one broken
project is logged and reported without preventing the others.

A derivative `state.json` that is unreadable (e.g. caught mid-write) is still
skipped without failing startup, but a skipped state move leaves the marker
unadvanced: the next startup retries it. When migration code is retired at
release, the marker file and the compatibility gate are removed with it.

## What a legacy project becomes

| Before | After |
|---|---|
| `project.json` with `workers`, `archived` and typed worker fields | `project.json` with metadata only |
| worker entries inside the metadata | `workers.json` and `workers.archived.json`, one `WorkerSet` each |
| inline `publish` / `subscriptions` / `credential`, and `id/identities.json` | `<project>/identities.json` (public identity + ACL); the legacy credential field is dropped (not migrated) |
| `id/root_secret` | `root_secret` at the project root (unused by the new bus auth) |
| — | `migration-report.json` with the active and archived counts and the orphan ids |

A worker's typed fields, `env` and unknown top-level keys all fold into
`params` (identity and metadata keys are dropped with a log instead), and a
conflicting duplicate is an error rather than a silent override. `managed` /
`remote` resolve to a placement when none is declared, `unmanaged-process`
keeps no `params`, and legacy credentials are dropped rather than migrated
(old worker credentials are not carried into the gateway credential store;
they must be re-issued). Identities that belong to no worker are dropped and
reported, not carried along.

## Assembly-injected builtins

`host`, `directory`, `history`, `timer` and `program` are no longer declarative
worker types: the assembler injects them directly with fixed ids and code-owned
ACLs. Migration therefore strips legacy declarations of those types from both
`workers.json` and `workers.archived.json`, from converted projects and from
on-disk templates (including legacy template bodies). Their state directories
under `workers/<id>/` are kept so snapshots such as armed timers survive the
transition. Identities for fixed builtin ids are left for the assembly to
refresh at boot; identities of removed custom ids (e.g. `timer2`) are retired.
The step is idempotent; `CompatibilityVersion` 6 gates its one-time run (which also upgrades the default mcp/workspace publish grants from the legacy approval events to `elicitation.request`).

## Convert once, with a marker

The legacy conversion gate is `schema_version >= 2` plus a `workers.json` on
disk; schema-2 metadata with no declaration file gets an empty `workers.json`,
not a second conversion. On top of that, the project's `.compatibility` marker
records that every compatibility step for the current `CompatibilityVersion`
has completed; a marked directory is not opened again on later startups. A
first pass costs one read of `project.json` and each declaration file, plus the
state snapshots scanned by the state-to-params moves, then writes nothing on
subsequent starts. Backups are taken before the first rewrite
(`project.json.bak`, `identities.json.bak`). The only files removed are the old
`id/identities.json` (and an `id/` left empty) and a redundant legacy
`root_secret` when the root copy already exists.

## Shared vault schema migration

`EnsureSecrets(vaultDir)` performs the one-time rewrite of the shared vault
(`~/.niq/common/vault`) from legacy raw-string files to `niq.secret.v1`
structured envelopes (`kind=token`, preserving each trimmed value and name so
`vault://NAME` stays valid). It is called by the gateway at startup and by
`RunProject` before workers start. Its marker lives next to the vault
(`common/.vault.compatibility`), never inside the vault listing, and uses the
same atomic marker/lock discipline as project migration. Structured entries
already present keep their kind/data; no content sniffing is done.

## Files

| File | Responsibility |
|---|---|
| `migrate.go` | `CompatibilityVersion` / `.compatibility` marker, `EnsureProject`, `EnsureProjects`, `EnsureTemplates`, `EnsureSecrets`, `convertWorker`, placement and identity conversion, `migrateInlineIdentities`, retired type/id renaming, and direct-builtin declaration/identity cleanup. |
| `migrate_test.go` | The full legacy-project conversion, template conversion, marker fast path, startup directory scan, unreadable-state retry, and the idempotence of name normalization. |

## Invariants

- **Runtime code never sees a legacy shape.** Conversion is a startup
  precondition, not a per-read repair pass.
- **One marker covers every file shape in a directory.** Bump
  `CompatibilityVersion` for a new step; never add a second per-file marker.
- **Every conversion is idempotent**, and re-running it changes no bytes.
- **A skipped state move does not advance the marker**, so the next startup
  retries instead of losing the move.
- **User prose is never rewritten.** Retired names are fixed in declaration and
  ACL fields; free text is left for a human.
- **A broken template worker is skipped, a broken project worker fails.** The
  template loop logs and continues; the project loop returns the error.
