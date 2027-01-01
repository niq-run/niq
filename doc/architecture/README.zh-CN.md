# 架构文档

[English](README.md) · **简体中文**

这里放**与部署形态无关的核心架构**以及各部署形态的架构说明。

- [overview.md](overview.zh-CN.md) —— 系统整体架构：交互入口、两种部署形态、共享 core 与外部能力/持久化的顶层关系。
- [core.md](core.zh-CN.md) —— 不依赖部署形态的 core 架构：Worker 实体模型与契约、零件、运行时机制与 worker 实现。
- [standalone.md](standalone/standalone.zh-CN.md) —— standalone 单机部署形态：装配、本地控制器、进程模型、身份与运行链路。
- [standalone/gateway.zh-CN.md](standalone/gateway.zh-CN.md) —— gateway 控制面：HTTP 入口、客户端/worker 凭据 realm、项目与 bus 代理、UI 挂载与 host 资源。
- [distributed.md](distributed.zh-CN.md) —— distributed 部署形态：服务边界、worker-directory、worker-runtime、mailbox 激活链路与骨架状态。
- [reason/compaction.md](reason/compaction.zh-CN.md) —— reason worker 上下文压缩：触发路径、单 flight、transcript fork/fold、压缩代际、wake 与状态事实。
- [reason/durable.md](reason/durable.zh-CN.md) —— reason worker durable 状态：快照边界、持久化变更信号、Snapshot/Restore 语义、生命周期检查点、存储格式与懒恢复。

约定：任何影响组件边界、依赖方向、启动/收件/生命周期机制或部署形态装配的改动，都同步更新本目录下对应文档（含架构图）。

帮助/使用文档在 [../help/](../help/)。
