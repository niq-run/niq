# Architecture docs

**English** · [简体中文](README.zh-CN.md)

This directory holds **deployment-agnostic core architecture** and architecture notes for each deployment form.

- [overview.md](overview.md) — top-level system architecture: interaction entries, both deployment forms, shared core, and external capabilities/persistence.
- [core.md](core.md) — deployment-agnostic core architecture: worker entity model and contracts, parts, runtime mechanisms, and worker implementations.
- [standalone.md](standalone/standalone.md) — standalone single-machine form: assembly, local controllers, process model, identity, and runtime path.
- [standalone/gateway.md](standalone/gateway.md) — gateway control plane: HTTP surface, client/worker credential realms, project and bus proxies, UI mounting, and host-owned resources.
- [distributed.md](distributed.md) — distributed form: service boundaries, worker-directory, worker-runtime, mailbox activation path, and skeleton status.
- [reason/compaction.md](reason/compaction.md) — reason worker context compaction: triggers, single-flight flow, transcript fork/fold, generation handling, wake, and status facts.
- [reason/durable.md](reason/durable.md) — reason worker durable state: snapshot boundaries, durable-change signalling, snapshot/restore semantics, lifecycle checkpoints, store format, and lazy restore.

Convention: any change that affects component boundaries, dependency direction, startup/inbox/lifecycle mechanics, or deployment-form assembly must update the matching document here (including diagrams).

Help/usage docs live in [../help/](../help/).
