# Reason worker 上下文压缩架构

[English](compaction.md) · **简体中文**

> 状态：as-built（2026-12-31）。对应 `core/workers/reason`。
>
> 相关代码：`reason.go`、`compactor.go`、`compaction.go`、`defaults.go`、`capability.go`、`contextstatus.go`、`activity.go`、`transcript/`。
> 运行细节与不变量另见 [`core/workers/reason/README.md`](../../../core/workers/reason/README.md)。

---

## 1. 范围与目标

Reason worker 的上下文压缩（compaction）用于把 transcript 中较老的历史折叠成一份 digest，同时保留最近的消息（tail），让 worker 能继续工作而不超出模型窗口。

设计目标：

1. **异步侧压缩（side compaction）**：摘要生成在 transcript 之外进行；压缩期间 live transcript 仍可接收输入、工具结果和 round 输出，完成后按安全边界折叠，不丢并发事件。
2. **统一入口**：所有触发（模型工具、硬/软预算、preflight、overflow、手动）都汇聚到自发送的 `context.compress` 事件，经同一个 `handleContextOp` 处理。
3. **单一 flight**：同一 worker 同时最多一个 compression flight；其它触发只能 join 或得到 refused，不会并发生成多份摘要。
4. **可恢复、可诊断**：每次结果都有明确 outcome（applied / stale / skipped / failed）、完成/失败提示、事件广播和日志。
5. **阻塞式让位可控**：在发送前不可安全发送的情况下，round 以 `attemptCompacting` 让位给压缩，由压缩完成后的 wake 恢复；普通侧压缩则允许其它工作继续进行。
6. **代际隔离**：usage 携带压缩代际，避免压缩前的旧 usage 在压缩后继续触发压缩。

核心不变量：

- transcript 在压缩期间不被锁死；fork 后的摘要计算不持有 `w.mu`。
- 折叠只能作用于安全前缀：`safe = min(in-flight round cursor, first pending placeholder)`。
- 已失效的 fork（generation 不匹配）结果为 stale，不应用任何修改。
- 无实际折叠（cut = 0）不改变 transcript、不推进 transcript generation，保留 prompt cache。
- 压缩上下文只通过 `context.compress` 事件进入；worker 不保留“为什么触发”的隐藏状态（reason 随事件 payload 传递）。
- 自动压缩失败不会形成无限重试环：连续失败达到阈值后进入退避。

---

## 2. 总览架构图

```mermaid
flowchart TD
  subgraph TG["触发源"]
    SOFT["软预算 85%<br/>handleContextBudget<br/>每个 crossing 提醒一次"]
    HARD["硬预算 97%<br/>handleContextBudget<br/>reason = budget"]
    PHARD["preflight 硬预算<br/>prepareReasoning<br/>usage 同代且达到 hard"]
    PFIT["preflight 窗口塞不下<br/>contextPreflightLocked<br/>over + shrinkable"]
    OVER["Provider ErrorContextLength<br/>overflow"]
    MODEL["模型调用 context_compress 工具"]
    MANUAL["手动或 API context.compress<br/>reason = manual"]
  end

  subgraph SCHED["调度门"]
    GATE["tryReason gate<br/>restored=true<br/>not reasoning<br/>unhandled 或 urgent<br/>urgent 或 tools resolved<br/>preload done"]
    PREP["prepareReasoning<br/>snapshot transcript<br/>roundGen / roundCompactionGen<br/>clearUnhandled<br/>build request + breakdown"]
    SEND["发送 LLM 请求"]
    FINISH["finishReasoning<br/>记录 usage + 预算判断"]
    YIELD["结束本轮 attemptCompacting<br/>不发送 LLM 请求"]
    ERR["结束并报错"]
  end

  GATE -->|开一轮| PREP
  PREP --> PHARD
  PHARD -->|命中，结束本轮| YIELD
  PHARD -->|未命中| PFIT
  PFIT -->|塞不下且可缩| YIELD
  PFIT -->|塞不下且不可缩| ERR
  PFIT -->|可发送| SEND
  SEND --> FINISH

  FINISH --> USAGE["记录 usage<br/>lastUsageTokens = input + output<br/>lastUsageCompactionGen = roundCompactionGen"]
  USAGE --> GENCHK{"roundCompactionGen<br/>等于 compactionGen"}
  GENCHK -->|否，期间发生过 fold| IGNORE["usage 保留但忽略预算动作"]
  GENCHK -->|是| RATIO{"usage / window"}
  RATIO -->|达到 soft 且未提醒| SOFT
  RATIO -->|达到 hard| HARD
  RATIO -->|低于阈值或已提醒| NORMAL["正常结束"]

  SOFT -->|建议提示加 enqueue| GATE

  subgraph CTX["context.compress 事件"]
    EMIT["handleContextOp<br/>directive = base + caller focus + hints"]
    BEGIN{"beginCompactionLocked"}
    JOIN["已有 flight 则 join<br/>model 得到 ack already running<br/>auto 写 joined note"]
    REFUSE["失败退避中则 refuse<br/>model 得到 unavailable ack 并 enqueue<br/>preflight 或 overflow 则 fatal"]
    START["启动唯一 flight<br/>compaction req + fork<br/>fork at writeAt = round cursor fence<br/>go runCompaction"]
  end

  YIELD --> EMIT
  HARD --> EMIT
  OVER --> EMIT
  MODEL --> EMIT
  MANUAL --> EMIT

  EMIT --> BEGIN
  BEGIN -->|已有 flight| JOIN
  BEGIN -->|失败退避中| REFUSE
  BEGIN -->|空闲| START

  subgraph BG["后台 compaction flight 同一时间最多 1 个"]
    FORK["Fork 只读快照<br/>safe = min round cursor and pending placeholder"]
    PROJ["projection ladder<br/>full -> trimmed -> tight -> minimal -> emergency<br/>裁剪 tool_result / tool_args / text"]
    SUMM["summarizer LLM<br/>system preamble + directive<br/>user previous_summary + transcript"]
    FOLD["foldCompactedTranscript<br/>FoldHead 安全前缀<br/>digest + workspace guides + tailTokens"]
    OUT{"outcome"}
    FORK --> PROJ --> SUMM --> FOLD --> OUT
  end

  START --> FORK

  OUT -->|applied| APPLIED["applied<br/>cut / kept / projection<br/>transcript gen++<br/>compactionGen++<br/>failures = 0"]
  OUT -->|stale| STALE["stale note<br/>结果丢弃，不唤醒"]
  OUT -->|skipped| SKIP["skipped note<br/>preflight 或 overflow 则 fatal"]
  OUT -->|failed timeout panic| FAILED["failed note<br/>failures++ 进入退避<br/>preflight 或 overflow 则 fatal"]

  APPLIED --> FINC["finishCompaction<br/>清 flight + 写 notes<br/>更新失败或成功账本"]
  STALE --> FINC
  SKIP --> FINC
  FAILED --> FINC

  FINC --> WAKE{"out.wake 且非 suppressWake<br/>且 ctx alive"}
  WAKE -->|是，enqueue 后 tryReason| GATE
  WAKE -->|否，保持空闲| IDLE["idle"]

  subgraph FACTS["worker.activity.status / changed - 只返回事实"]
    ACT["compacting<br/>reasoning<br/>pending_tools / tracked_tools<br/>unhandled / urgent<br/>rate_limit_pending / remaining"]
  end

  START -.-> ACT
  FINC -.-> ACT
  GATE -.-> ACT
```

---

## 3. 状态模型

压缩相关状态都受 `w.mu` 保护（transcript 自身在其内部锁下并发安全）。

| 状态 | 位置 | 含义 |
|---|---|---|
| `contextWindow` | BaseReasonWorker | 当前模型有效上下文窗口；0 表示不启用预算判断 |
| `budgetSoft` / `budgetHard` | BaseReasonWorker | 软/硬预算比例；默认 0.85 / 0.97 |
| `tailTokens` | BaseReasonWorker | 压缩后保留的最近消息预算 |
| `lastUsageTokens` | BaseReasonWorker | 最近一轮 provider 报告的 usage（Input + Output） |
| `lastUsageCompactionGen` | BaseReasonWorker | 产生该 usage 的请求所属的压缩代际 |
| `budgetReminded` | BaseReasonWorker | 当前是否已经发过 soft 提醒（crossing 内只发一次） |
| `contextUsage` | BaseReasonWorker | 最近完成 round 的完整 accounting（会进 snapshot，用于 `context.status`） |
| `roundGen` | roundState | 本轮请求快照时的 transcript generation |
| `roundCompactionGen` | roundState | 本轮请求快照时的压缩代际 |
| `roundCursor` / `roundAnchor` | roundState | 本轮输出应插入的游标及锚点有效性 |
| `compaction` | compactionState | 当前 in-flight flight；nil 表示无压缩 |
| `compactionFailures` | compactionState | 连续失败次数 |
| `compactionCooldown` | compactionState | 失败退避截止时间 |
| `compactionGen` | compactionState | 压缩代际；每次成功应用 fold 递增 |
| `lastAttempt` | roundState | 最近一次尝试的结局；压缩让位写 `compacting` |
| `ActivityFacts.Compacting` | ActivityFacts | `compaction != nil` 的只读事实 |

说明：`compaction` flight 本身不持久化；进程重启后不会恢复 in-flight 压缩。transcript 和 `contextUsage` 等按 snapshot 恢复。

---

## 4. 触发路径

| 触发 | 位置 | `context.compress` reason | 失败/结束行为 |
|---|---|---|---|
| 软预算 ≥ 0.85 | `handleContextBudget`（round 结束） | 模型随后调用 `context_compress` 工具 | 见 §4.1 |
| 硬预算 ≥ 0.97 | `handleContextBudget`（round 结束） | `budget` | 自动路径，不打断当前 round |
| preflight 硬预算 | `prepareReasoning`（发送前） | `preflight` | round 以 `attemptCompacting` 结束，不发请求 |
| preflight 窗口塞不下 | `prepareReasoning`（发送前） | `preflight` | 同上；不可再缩则 fatal error |
| provider 返回 `ErrorContextLength` | stream start/overflow | `overflow` | round 结束为 `reason.end(compacting)`，不发错误 |
| 模型调用 `context_compress` | `handleToolCalls` → capability | `model` | 工具调用被 ack；完成后 model wake |
| 手动 / API `context.compress` | 外部事件 | `manual` | 只压缩，不额外唤醒 round |

### 4.1 软预算（0.85）

`handleContextBudget` 在 ratio ≥ `budgetSoft` 且 `!budgetReminded` 时：

- 置 `budgetReminded = true`；
- 向 transcript 追加一条 `RoleUser` 的系统提示（作为本轮最后一次 transcript 写入，位于 assistant tool_call 和 tool placeholder 之后，不破坏配对）；
- `enqueue()` 一轮让模型有机会看到；
- 之后 usage 低于 soft 时清 `budgetReminded`。

当前提示文本：

```text
[system] Context usage is at 85% of the model window (X/Y tokens), at or above the soft compaction threshold. Recommended: compact older history before continuing by calling the context_compress tool. To perform compression, call context_compress with {} (or {"directive":"..."} to specify what the summary must preserve). A plain-text acknowledgement does not reduce context and will end the turn without compressing.
```

要点：

- 只是**推荐**，不是强制；
- 明确执行方式是调用 `context_compress`；
- 明确纯文本回复不会压缩且会结束 turn。

### 4.2 硬预算（0.97）

`handleContextBudget` 的 usage 判断遵循 §8 的代际规则。ratio ≥ `budgetHard` 时：

- 若 `w.compaction != nil`：记录日志后直接返回，不重复发 `context.compress`；
- 否则：清 `budgetReminded`，调用 `invokeContextCompress(ctx, ReasonBudget)` 发送事件。

该路径不阻塞当前已结束的 round，也不暂停已有待处理事件；但下一轮发送前会经过 §4.3 的 preflight 硬预算检查。

### 4.3 Preflight 硬预算检查

`prepareReasoning` 在构造完本轮 request/breakdown 之后、原有窗口检查之前检查：

```text
contextWindow > 0
lastUsageTokens > 0
lastUsageCompactionGen == compactionGen
lastUsageTokens / contextWindow >= budgetHard
```

命中时：

1. `budgetReminded = false`；
2. 记录日志，说明是请求压缩还是等待已有 flight；
3. `endRoundLocked(context.Background(), wake=false, attemptCompacting, false)`；
4. 如果当前没有 compaction flight，发 `context.compress`（reason=`preflight`）；已有 flight 时不重复发事件；
5. 广播 `reason.start` 和 `reason.end(stop_reason=compacting)`；
6. 返回 `req = nil`，`reason()` 退出，**不发送 LLM 请求**。

目的：provider 报告的 usage 可能高于本地 token estimator 的估算，仅靠窗口检查会漏掉已经越过硬预算的请求。

### 4.4 Preflight 窗口检查

`contextPreflightLocked(promptTokens)` 使用硬预算线作为上限：

```text
limit = floor(contextWindow * budgetHard)
reserve = maxOutput，未声明时用 preflightOutputReserve = 4096
```

判定顺序：

1. `promptTokens + reserve <= limit` → 可发送；
2. `promptTokens < limit` 且剩余 ≥ `preflightMinOutput = 512` → 不压缩，只把输出 cap 钳制到 `limit - promptTokens`；
3. 否则计算 `nonTranscript = max(0, promptTokens - transcriptTokens)`：
   - `nonTranscript + tailTokens + preflightMinOutput > limit` → 无法通过压缩解决，本轮以明确错误结束（建议换更大窗口或调小 tailTokens）；
   - 否则 `over=true, shrinkable = transcriptTokens > tailTokens` → 结束当前 round 为 `attemptCompacting`，发 `context.compress`（reason=`preflight`），等待 wake。

### 4.5 Provider Overflow

流式启动/读取遇到 `ErrorContextLength` 时，`llmerror.go` 发 `context.compress`（reason=`overflow`），本轮以 `errCompactionDeferred` 收尾：广播 `reason.end(stop_reason=compacting)`，`endRoundLocked(wake=false, attemptCompacting, false)`，等待压缩完成后重试。

### 4.6 模型工具调用

`context_compress` 是 reason worker 的 self capability（capability event `context.compress`）。模型调用时：

- 工具调用有正常 placeholder 和 tracker；
- `handleContextOp` 根据 `RequestId != ""` 识别为 model 路径，`reason=model`；
- `beginCompactionLocked` 成功则 `ackCompactionLocked` 返回“compaction started ... 不需要等待”；
- 已存在 flight 则返回 already running ack；
- 退避拒绝则返回 unavailable ack 并 `enqueue()` 让模型看到拒绝原因；
- ack 本身不调用 `enqueue()`；成功压缩的 completion note 会唤醒。

### 4.7 手动 / API 触发

外部直接发送 `context.compress`（reason=`manual` 或无 tool-call request id）走自动路径：

- 启动/join flight；
- 完成后 applied 分支 `wake = req.reason != ReasonManual`，因此手动压缩不额外启动 round；
- 失败/跳过也不会像 `preflight` / `overflow` 一样广播 fatal（它们是维护操作）。

---

## 5. `context.compress` 处理与单 flight 协调

### 5.1 `handleContextOp`

`handleContextOp` 负责：

1. 组装 summarizer directive：
   - base：`compact_directive` override，否则 `FallbackCompactDirective`；
   - 若 payload 带 `directive`，追加 `\nCaller focus: <directive>`；
   - 追加 `programDigestHint`；
   - 若存在 applied/pending workspaces，追加 `workspaceDigestHint`。
2. 解析 reason；model 路径由 `evt.RequestId` 强制为 `ReasonModel`；
3. 调用 `beginCompactionLocked(req)`；
4. 按 model / auto 路径分别 ack 或写 note。

### 5.2 `beginCompactionLocked`

返回 `(started, refused)`：

- `w.compaction != nil` → `(false, false)`：加入已有 flight；
- `w.compactionFailures >= maxCompactionFailures(3)` 且仍在 `compactionCooldown` → `(false, true)`：refused；
- 否则创建 `compaction{req, fork}`：
  - `writeAt = -1`，除非 `isReasoning && roundAnchor`，此时为 `roundCursor`（fence：正在进行的 round 输出位置不可越过）；
  - `fork = w.transcript.Fork(writeAt)`；
  - `w.compaction = c`；
  - `go w.runCompaction(parent, c)`。

### 5.3 通知与 ack

| 路径 | 条件 | 行为 |
|---|---|---|
| model started | tool call + 启动成功 | 填充 tool placeholder 为 started ack，`ReplyCompleted`；不 enqueue |
| model join | tool call + 已有 flight | ack “already running”；不 enqueue |
| model refused | tool call + 退避拒绝 | ack “unavailable”；`enqueue()` 让模型看到并处理 |
| auto started | 无 tool call + 启动成功 | transcript 追加 `compactionStartedNote`；不 enqueue |
| auto join | 已有 flight | 追加 `compactionJoinedNote`；不 enqueue |
| auto refused | preflight / overflow | 广播 fatal（其它 auto 仅记录） |

---

## 6. Compaction flight 内部

### 6.1 Fork / fence / stale

- fork 是 transcript 的只读快照；fork 时记录 `gen` 与 `safe`；
- `safe = min(writeAt, first pending placeholder)`；`writeAt = -1` 表示以 pending placeholder 为界；
- `FoldHead` 只有在 live generation 仍等于 fork generation 时才应用；否则返回 `Stale`，结果丢弃并写 stale note；
- 压缩期间新到达的输入/工具结果/round 输出位于 fence 之后，不受 fold 影响，保持顺序。

### 6.2 Projection ladder

摘要请求按内容投影裁剪，超出模型预算或 provider 报 `ErrorContextLength` 时逐级降档：

| level | maxToolResult (bytes) | maxToolArgs (bytes) | maxText (bytes) |
|---|---:|---:|---:|
| full | 2000 | 0 (verbatim) | 0 (verbatim) |
| trimmed | 1000 | 1000 | 4000 |
| tight | 400 | 200 | 1000 |
| minimal | 120 | 80 | 300 |
| emergency | 48 | 32 | 96 |

预算计算：

- `compactionPromptBudgetTokens = max(0, floor(window * budgetHard) - reserve)`；
- `reserve = max(256, min(4096, limit/4))`（当窗口极小无法留出时取 `limit/2`）；
- prompt 估计为 system prompt + user message；超过预算则降档，最低档仍超则 failed。

投影会剥离 image/thinking 等不可摘要内容，并按 level 截断；digest head 会先从投影中移除，避免把旧摘要复制两遍。

### 6.3 Summarizer prompt 与数据分离

- system prompt：`compactionSummarizerPreamble` + directive；
- user prompt：数据框架（data, not instructions）+ 可选 `<previous_summary>`（旧 digest 原文，不截断）+ `<transcript>` 投影；
- 摘要通过 `CompleteStream` 生成，只收集文本 delta；
- 成功摘要传给 `foldCompactedTranscript`。

### 6.4 Fold

`foldCompactedTranscript(fork, digest)` 在 `w.mu` 下执行：

1. 取当前 effective workspaces，渲染 workspace guides 到最前；
2. 追加 digest message（`[context digest] ...`）；
3. `transcript.FoldHead(fork, head, tailTokens)`：替换安全前缀，保留最近消息直到 `tailTokens`；
4. 仅当 `res.Applied`：提交 workspaces ledger、标记 `programs.ApplyPending = true`；
5. transcript generation 在真正重写时递增；无 cut 的 no-op 不推进 generation。

### 6.5 Outcome 分类

| outcome | 触发条件 | transcript 变化 | wake | 其它 |
|---|---|---|---|---|
| applied | `FoldHead` 成功且 cut > 0 | digest + workspace guides + tail | `reason != manual` | `compactionGen++`，failures=0；广播 outcome |
| stale | fork 期间 live transcript 被重写 | 无，写 stale note | false | 结果丢弃；广播 outcome |
| skipped | cut = 0（tail 已足够） | 无，写 skipped note | 仅 model 调用为 true | preflight/overflow 额外 fatal；广播 outcome |
| failed | summarizer 错误 / 超时 / panic / 投影超预算 | 无，写 failed note | 仅 model 调用为 true | failures++、进入退避；preflight/overflow 额外 fatal；广播 outcome |

### 6.6 失败与安全边界

- 单次压缩超时：`compactionTimeout = 3 * time.Minute`（测试可缩短）；
- panic 被 recover 并转换为 failed outcome，不影响 worker 主循环；
- 连续失败次数达到 `maxCompactionFailures = 3` 后，新 flight 被阻断 `30s / 60s / 120s`（逐次递增）；成功应用后 failures 清零；
- `stale` 不算失败；
- `skipped`/`failed` 的 preflight/overflow 会广播 fatal，因为此时没有其它路径会重试未发送的请求。

---

## 7. Wake 与调度

### 7.1 两个 wake 概念

- `endRoundLocked(ctx, wake, ...)` 的 `wake`：本轮结束后是否立刻调用 `tryReason`；
  - 压缩让位路径传 `false`，避免立即又开一轮；
  - 正常 round 结束传 `true`。
- `compactionOutcome.wake`：压缩完成后是否主动唤醒 worker；
  - `finishCompaction` 计算最终条件：
    ```go
    wake := out.wake && !w.suppressWake && wakeCtx.Err() == nil
    ```
  - 若 true：先 `w.enqueue()`，解锁后 `w.tryReason(wakeCtx)`。

### 7.2 outcome.wake 规则

- applied：`req.reason != ReasonManual`；
- skipped / failed：`req.reason == ReasonModel`（让模型知道结果）；
- stale：false；
- `suppressWake`（abort 沉默锁）为 true 或 run context 已取消时，任何 wake 都不生效。

### 7.3 `tryReason` gate

只有同时满足以下条件才开一轮：

1. worker 已恢复（`Restored()`）；
2. preload 已完成（若启用了 Start preload）；
3. `!isReasoning`；
4. `hasUnhandled()` 或 `hasUrgent()`；
5. 若没有 urgent，所有 pending tools 必须已 resolved。

压缩本身不直接修改 gate；它通过“不 wake + 无 unhandled”让 worker 停留，或通过 `finishCompaction` 的 wake 重新进入 gate。

### 7.4 “阻塞压缩”的准确含义

preflight / overflow 的让位是**协作式暂停**，不是一把覆盖所有事件的硬锁：

- 本轮以 `attemptCompacting` 结束且不 wake；
- 压缩 handler 在 auto 路径也不 enqueue；
- 没有新 unhandled 时，worker 就停在等待状态；
- 如果有新事件到达，它仍会被处理并写入 transcript，`tryReason` 可能尝试开一轮；但 `prepareReasoning` 会再次命中 preflight 硬预算/窗口检查，不发请求并再次让位；
- 压缩完成后 `finishCompaction` 的 wake 才让工作继续。

---

## 8. 压缩代际与 usage 账本

这是压缩和预算判断之间最重要的隔离机制。

### 8.1 代际字段

- `compactionGen`：worker 级压缩代际；每次 compaction **真正应用 fold**（`out.applied`）时递增；
- `roundCompactionGen`：本轮请求在 `prepareReasoning` 快照时的 `compactionGen`；
- `lastUsageTokens` + `lastUsageCompactionGen`：每次 round 返回后记录 usage，并附上产生该请求的压缩代际。

### 8.2 规则

1. `handleContextBudget` 总是把本轮 usage 记录到账本，并标记 `roundCompactionGen`；
2. 随后检查：
   ```text
   roundCompactionGen != compactionGen
   ```
   或 transcript generation 已变（`gen != roundGen`）时，说明该响应描述的是压缩/重写之前的提示词：
   - 记录保留；
   - 不执行 soft/hard 预算动作，不覆盖当前预算判断；
3. preflight 硬预算检查只在：
   ```text
   lastUsageCompactionGen == compactionGen
   ```
   时参考 `lastUsageTokens`；旧代际的“大”直接忽略，不触发压缩；
4. 因此压缩完成后，即使 `lastUsageTokens` 数值仍然很大，也不会误触发新的压缩；下一次真实 round 会刷新账本。

### 8.3 为什么不复用 transcript generation

`transcript.generation` 也用于 fork 失效和 round anchor，但它会在 `Restore` 时推进，语义是“transcript 结构已重写”，不专门表示压缩。压缩代际只由 compaction applied 推进，职责更窄、更准确。

---

## 9. 状态与可观测性

### 9.1 `worker.activity.status` / `worker.activity.changed`

`ActivityFacts` 只返回事实，不返回派生 verdict，也没有单独的“同步/异步压缩”枚举：

| 字段 | 含义 |
|---|---|
| `compacting` | 是否有 compaction flight（`w.compaction != nil`） |
| `reasoning` | 是否有 LLM round 在跑 |
| `unhandled` / `urgent` | 排队未处理/需抢占的工作数量 |
| `pending_tools` | 仍在等待的同步工具数量 |
| `tracked_tools` | 所有未完成调用（含 parked async）；含 event/target/park_cause/issued_at |
| `rate_limit_pending` / `rate_limit_remaining` | 429 退避状态 |

调用方可以根据事实推导：

- `compacting && (reasoning || pending_tools > 0 || async tracked tools...)`：压缩和别的处理重叠（后台侧压缩）；
- `compacting && !reasoning && pending_tools == 0`：当前在等压缩完成。

不存派生 mode 的原因：同一个 flight 在不同时刻可能既没有并发工作、也可以马上继续工作；事实组合比静态标签更可靠。

### 9.2 事件与日志

- 触发：`context.compress`（payload 至少含 `reason`，可带 `directive`）；
- 自动路径结果：`request.completed` / `request.failed`（payload：`reason`、`applied`、`cut`、`kept`、`projection_level`、`prompt_tokens`，失败含 `error`，必要时含 `fatal`）；
- 模型路径：正常 tool ack（`request.completed`，request_id=call id）；
- 日志标签：`pre-flight hard budget`、`pre-flight context ... requesting compress`、`context hard budget`、`context soft budget ... reminding`、`context compaction started/joined`、`transcript compacted`、`compaction failed`、`context compaction completed` 等。

---

## 10. 失败模式速查

| 场景 | 行为 |
|---|---|
| 已有 flight 时再次触发 | join，不启动第二个；model 得到 ack，auto 写 joined note |
| 连续失败 ≥ 3 | 拒绝新 flight，按 30s / 60s / 120s 冷却 |
| summarizer 超时 | 3 分钟超时 → failed；写 failed note，进入退避 |
| summarizer panic | recover 为 failed，worker 继续运行 |
| projection 最低档仍超预算 | failed；preflight/overflow 还会 fatal |
| transcript 在 flight 期间被重写 | 结果 stale，丢弃并写 stale note，不唤醒 |
| tail 已覆盖全部 transcript | skipped，不修改 transcript、不推进 generation |
| 压缩完成但 usage 仍是旧代际 | 记录保留，但软/硬预算与 preflight 均忽略该 usage |
| 压缩期间新事件到达 | 可写入 transcript；若进入 prepare 仍会先做 preflight 检查，不发送超预算请求 |

---

## 11. 代码地图

| 文件 | 职责 |
|---|---|
| `reason.go` | `prepareReasoning`（preflight 硬预算与窗口检查）、`finishReasoning`、`handleContextBudget`（soft/hard 判定与提醒）、round 生命周期 |
| `compaction.go` | `compaction` 结构、`beginCompactionLocked`、`runCompaction`、`finishCompaction`、ack/broadcast/backoff |
| `compactor.go` | `compactTranscript`、projection ladder、summarizer prompt、summarize、fold、outcome 与提示文本 |
| `defaults.go` | `context.compress` capability 注册与 `handleContextOp` |
| `capability.go` | `invokeContextCompress` 统一自发送入口 |
| `state.go` | round/pending/compaction/timer/rateLimit 状态分组 |
| `activity.go` | `ActivityFacts`、`worker.activity.status` / `changed` |
| `contextstatus.go` | `contextUsage`、`context.status` |
| `transcript/` | `Fork` / `FoldHead` / generation / snapshot 与结构修复 |
| `base.go` | 调度 gate `tryReason`、`endRoundLocked`、`roundInsertAt` |

---

## 12. 测试入口

- `context_preflight_test.go`：preflight 窗口判定、硬预算让位、旧压缩代际 usage 忽略；
- `reason_test.go`：soft/hard 预算、提醒文本、stale round usage、generation 行为；
- `compaction_test.go` / `compactor_test.go`：单 flight、join/refuse、ack、outcome、投影、fold/stale、超时/panic/退避、代际递增；
- `activity_test.go`：activity 事实与广播；
- `transcript/*_test.go`：Fork/FoldHead、generation、snapshot 与安全 fence。
