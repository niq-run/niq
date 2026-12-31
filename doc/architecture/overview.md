# System overview architecture

**English** · [简体中文](overview.zh-CN.md)

niq is an agent runtime made of workers that collaborate through an event bus. At the top level it has four layers: interaction and extension entry points, deployment forms, shared core, and external capabilities plus persistence. The standalone and distributed deployment forms do not depend on each other and share the same core contracts and worker runtime mechanisms.

---

## System architecture diagram

```mermaid
flowchart TB
  classDef actor fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef form fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef core fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef external fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph USERS["Interaction and extension entry"]
    clients["Drive interaction and view collaboration results<br/>WebUI · TUI · CLI · desktop"]
    extwork["Join the bus as workers<br/>third-party / remote worker · SDK · other niq bus"]
  end

  subgraph FORMS["Deployment forms (choose one per deployment)"]
    subgraph SA["standalone · single-machine form"]
      gateway["Provide the single HTTP entry and control plane<br/>gateway: auth · UI · projects / templates / providers · /p/{id}/ proxy"]
      project["Run one project instance and assemble local workers<br/>project API · runAssembly · local processes and state"]
    end
    subgraph DIST["distributed · cluster form"]
      agent["Provide human entry and management surface<br/>agent (webui / HIW form) · console"]
      edge["Provide cluster access, routing, and query boundary<br/>event-router · events-api · bus-gateway"]
      services["Host distributed control and worker execution<br/>manifest · bus-identity · worker-directory · worker-runtime · reaper"]
    end
  end

  subgraph CORE["Shared core (deployment-agnostic)"]
    workerRuntime["Run workers, receive events, and manage activations<br/>baseworker · mailbox · lifecycle · transport"]
    bus["Route events and enforce subscription / ACL checks<br/>eventbus.Engine"]
    workers["Provide built-in capabilities and collaboration behavior<br/>reason · workspace · program · mcp · host<br/>directory · user · credential ..."]
    contracts["Define shared contracts and value types<br/>worker · bus · event · llm · program"]
  end

  subgraph EXT["External capabilities and persistence"]
    llm["Provide model inference and external tool capabilities<br/>LLM providers · MCP servers · filesystem / terminal / tools"]
    store["Persist declarations / identity / events / state<br/>local disk or Postgres · Redis · RocketMQ"]
  end

  clients -->|"HTTP / SSE / terminal"| gateway
  clients -->|"HTTP / SSE"| agent
  extwork <-->|"HTTP / SSE bus"| project
  extwork <-->|"SSE / WS"| edge

  gateway -->|"/p/{id}/ proxy · project control"| project
  agent -->|"control / query / events"| edge
  edge -->|"route / deploy / query"| services

  project -.->|"assemble and run"| workerRuntime
  services -.->|"wrap / drive"| workerRuntime
  project -.->|"assemble the bus"| bus
  services -.->|"route service wrapper"| bus
  workers -->|"run on runtime"| workerRuntime
  workerRuntime <-->|"event routing / delivery"| bus
  workers -->|"model / tool calls"| llm

  project -->|"save project state"| store
  services -->|"save cluster state / leases"| store

  class clients,extwork actor
  class gateway,project,agent,edge,services form
  class workerRuntime,bus,workers,contracts core
  class llm,store external
```

---

## How to read the diagram

- **Interaction and extension entry**: people and clients enter through WebUI / TUI / CLI / desktop; third-party or remote workers join over the standard bus protocol without entering niq internals.
- **Two deployment forms**:
  - **standalone**: gateway is the single-machine HTTP entry; each project is an independent process that assembles its own workers and stores state on local disk.
  - **distributed**: agent / console provide entry and management, event-router / events-api / bus-gateway provide boundaries, and manifest / bus-identity / worker-directory / worker-runtime / reaper provide cluster control and execution.
- **Shared core**: both forms reuse the same worker runtime, event bus, built-in workers, and shared contracts; forms own assembly, storage, identity, directory, and process/service lifecycle, while core is unaware of those differences.
- **External capabilities and persistence**: models, MCP, filesystem, and terminal are external capabilities; persistence can be local disk or Postgres / Redis / RocketMQ, chosen by the deployment form.

For module-level details and runtime paths see [standalone](standalone/standalone.md), [distributed](distributed.md), and [core](core.md).
