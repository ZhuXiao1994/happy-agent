# 我们 vs DeepSeek Harness：上下文压缩对照

> 纯文档，用于记录两套实现的差异，供后续决定是否移植时参考。**不描述任何代码改动，不改现有行为。**
>
> 对照对象：
> - 我们：`happy-agent` 的 `internal/core/{compact.go,loop.go}`、`docs/design/04-context.md`
> - 参照：本地源码 `C:\Users\94438\Documents\code\my\ai\deepseek-harness`（`packages/compaction/*`），核心实现读的是 `compaction-basic/src/{index.ts,config.ts,region.ts,summarizer.ts}`
>
> 本文每一句结论都对照过上述 TS 源码，不是二手总结。凡引用行号，指 `compaction-basic/src/` 下的文件。

---

## 1. DSH 的模块结构（真实）

DSH 把压缩做成 **capability seam（可替换接缝）**，分四包 + 两个可选依赖：

| 包 | 角色 | 谁在跑 |
|---|---|---|
| `compaction`（`ctx.compaction`） | Service Definition：接口 `CompactionEngine` | 抽象层 |
| `compaction-basic` | Service Provider：默认实现（阈值/保留/摘要/恢复） | 真实逻辑全在这 |
| `command-compact` | Consumer：`/compact` 手动入口 | 调 `compactNow()` |
| `compaction-tool-result-pruner` | **可选**程序裁剪（`ctx.toolResultPruner`） | 抹工具输出大块 |
| `compaction-image-offload` | 可选图片卸载 | 与文本压缩正交 |
| `token-meter`（`ctx.tokenMeter`） | 单例计量：估算 + 重放折叠 | 所有价格判断都过它 |

关键：`toolResultPruner` 是**可选挂载**的。没装就纯靠模型摘要；装了才有「程序先裁、省不下再摘要」那条链。

我们的对应：`tinybudget/compact.go` 的 `Compactor` 把「程序裁剪」写死内建在 `MicroCompact` 里，摘要走 `Summarizer` 接口。**我们是一体式，DSH 是可插拔 seam。**

---

## 2. 触发时机（我们 1 种，DSH 3 种）

DSH 的自动触发注册在 `index.ts` 的 `_registerAutomaticCompaction()`：

| 触发点 | 事件 | 语义 | 阈值 |
|---|---|---|---|
| 1. 每步前压力 | `agent/pre-step` → `compactIfNeeded(agent,'pressure')` | 常规压力压缩 | 正常阈值 |
| 2. 换模型前 | `agent/request`（prepend 包裹路由） | 历史超过新模型阈值则压；压不下去**报错拒绝切换**（`MODEL_SWITCH_COMPACTION_FAILED`） | 正常阈值 |
| 3. 上下文溢出兜底 | `agent/request-error`，`failure.code==CONTEXT_WINDOW_EXCEEDED_CODE` | provider 明确报溢出才触发，**绕过阈值**强制压，受 `maxOverflowRetries`（默认 1）限制 | 绕过 |

我们只有一种：`ensureBudget` 在每次请求前判断 `NeedsCompact(msgs, budget)`，到 80% 才压。**没有换模型检查、没有溢出兜底重试。**

---

## 3. 触发阈值公式（核心差异）

### DSH（`config.ts:172-197`）

```ts
messageBudgetTokens  = contextWindow - reservedCompletionTokens
pressureBudgetTokens = messageBudgetTokens - headroomTokens
thresholdTokens = floor(min(
    contextWindow * thresholdRatio,   // 0.8 × 窗口
    pressureBudgetTokens              // = W - 输出预留 - headroom
))
retainTokens = policy.retainTokens ?? floor(messageBudgetTokens * retainRatio)  // 0.16
```

- `reservedCompletionTokens` = 该请求的 maxTokens（输出预留，`index.ts:68`）——**把输出空间从输入预算里扣掉**
- `headroomTokens` 默认 65536——**额外安全余量**，防 tokenizer 估算误差 + 压缩请求自己的输入
- 双重上限：`0.8W` 和 `W - 输出 - headroom` 取小，二者任一都算安全线

### 我们（`loop.go:123`, `compact.go:141`）

```go
NeedsCompact: tokensOf(msgs) >= int(budget * 0.80)   // 单一阈值
target      = int(budget * 0.6)                      // 压缩目标：砍到 60%
```

**差异**：我们没有输出预留、没有 headroom、没有「按需压到阈值下」——而是**固定砍到 60%**。

### 1M 窗口下具体数值

设 window=1048000、输出预留=128000、headroom=65536：

| | 阈值 | 保留近端 | 压缩目标 |
|---|---|---|---|
| DSH | `min(0.8W=838400, W-128000-65536=855464)` = **838400** | `0.16×(W-128000)` ≈ **147200 token 原文** | 压到 838400 以下为止（按需） |
| 我们 | `0.8×budget`（budget 若设 1048000 则 838400） | **按轮数：最近 3 轮** | `0.6×budget` = **628800**（固定砍 25%） |

结论：
1. **触发点**：1M 下两者都落在 838K（`0.8W` 主导），DSH 并没把触发点往后挪多少——**「80% 偏早」这点 DSH 也没根治**。
2. **但缓解手段 DSH 齐全我们全缺**：headroom 保输出、retain 按 token 保 147K 原文（而非按轮数）、压到阈值下即止（而非固定砍 40%）。
3. **手动压缩**：DSH 的 `compactNow()`（`/compact` 对应）用 `retainTokens=0`（`index.ts:436`），即**只保留必须的工具配对边界、其余全压摘要**——比我们砍一半更彻底。

---

## 4. 程序裁剪 vs 模型摘要（两级分工）

### DSH 的真实顺序（`compactPressure`，`index.ts:334-389`）

```
1. measurement = tokenMeter.measure(session)
2. spec = resolveCompactSpec(...)              // 算 thresholdTokens / retainTokens
3. if totalTokens < thresholdTokens: return null    // 没到阈值，不动
4. 若挂了 toolResultPruner:
       toolResultPruner.pruneSession(session)       // ← 免费程序裁剪
       measurement = tokenMeter.measure(session)    // ← 重新计量
5. if totalTokens < thresholdTokens: return null    // ← 裁剪后降下来就不调模型！(index.ts:364-368)
6. 循环 compactionRetries+1 次:
       range = selectCompactableRange(session, measurement, retainTokens)
       compactRegion(range)                          // ← 才调模型摘要
       measurement = tokenMeter.measure(session)
       if totalTokens < thresholdTokens: return
```

**这一步是 DSH 省钱的核心：程序裁剪一次，如果够降到阈值下，就完全不触发模型摘要。** 这说明「模型压缩靠谱所以全交给模型」是错觉——DSH 自己也是**程序优先、模型兜底**。

### 我们的顺序（`ensureBudget`，`loop.go`）

> 注：本节记录**重构前**的旧实现，用于说明差距来源。重构后（见 `docs/design/04-context.md` §3.8）
> 已改为「保留尾部按 token 预算 + 压到阈值即止 + 摘要必须更小 + 失败恢复 + 动态路由」。

```
1. 到 80% 才进入
2. MicroCompact(msgs, target=budget*0.6)     // 内建程序裁剪（旧：固定砍到 60%）
3. if 仍 > target 且配了 Summarizer:
       compactWithSummary()                    // 模型摘要
```

结构同构，但差异在：
- 我们**总是**先 MicroCompact（不能关）、DSH 的 pruner 是**可选**的
- 我们的 target 是**固定 0.6**，DSH 是**压到 threshold 以下即止**
- 我们剪完不「重新计量后判断是否已够」——而是直接进二段判断 `> target`
- 我们没有 `compactionRetries` 多重压缩循环

---

## 5. 保留策略（retain）

### DSH（`region.ts:118-156` `selectCompactableRange`）

- 从 surface **尾部往前累加 token**，累到 `>= retainTokens` 停 → 这段**逐字保留**
- 再往前退，直到 **`toolPairingBalancedBefore` 为真**（保证不切断一个 step 的 tool_call/result 配对）→ `keepFromIdx`
- 压缩区间 = `[firstNonSystemIndex, keepFromIdx-1]`
- surface 节点 0 若是 `system/message`，**永不进压缩区间**（system prompt 永远保留）

### 我们（`compact.go:30-44`）

- 从尾部数 **user 消息轮次**，保留最近 `KeepRecentTurns=3` 轮
- 工具配对靠压缩后 `Sanitize()` **事后修复**（发现孤立 tool 消息就丢、发现 assistant 有 tool_call 无结果就去掉 call）

**差异**：
- DSH 按 **token 预算**保留（近端 147K），我们按 **轮数**保留——轮数在长短轮混合时很不稳（一轮里塞 200K 工具输出 vs 一轮就一句话，保留粒度天差地别）
- DSH **选区间时就保证配对平衡**，我们**压完再修复**——后者可能丢信息（Sanitize 会整条丢孤立 tool 消息）
- DSH system prompt 结构性排除，我们靠 `KeepRecentTurns` 边界 + 策略不删 user 间接处理

---

## 6. 摘要 Prompt（`summarizer.ts:35-70`）

`COMPACTION_INSTRUCTION` 要求输出**八个固定 section**（顺序不变，空则写 `(none)`）：

1. `## Primary Request and Intent` — 用户原始+演变目标，关键处逐字引
2. `## Key Technical Concepts` — 技术栈/框架/模式/约定
3. `## Files and Code` — 精确路径 + 为何重要 + 关键改动/片段
4. `## Errors and Fixes` — 错误 + 如何解决 + 相关用户反馈
5. `## Pending Jobs` — 明确要求但未完的工作
6. `## Current Work` — 检查点时精确在做什么
7. `## Next Step` — 单个下一步动作，或 `(none)`
8. `## Critical Context` — 决策及理由、约束、偏好、开放问题、继续所需数据

硬规则：
- **保留精确信息**：文件路径、命令、错误串、标识符、数值、函数签名、语法片段
- **合并旧摘要**：若已有 `<compacted-summary>` 块，不逐字照抄，保留仍真的、丢弃过时的、合并新信息（对应 docs/04 §3.6 摘要累积）
- **不许提压缩这件事**
- 只输出检查点文本，不调工具

外框（`frameSummary`，`summarizer.ts:73-75,186`）：
- 摘要块用 `<compacted-summary>...</compacted-summary>` 包裹
- 前面加 `CHECKPOINT_PREAMBLE`：「这是自动生成的检查点，压缩了之前一段对话以释放上下文。把其中信息当作既定背景，在其上继续，不要复述，直接从后续消息继续，不要提及此检查点。」

**KV cache 优化（我们完全没有）**：`summarizer.ts:28-34` 注释明确——压缩指令是**作为最后一条 user 消息**追加在「重放的原对话前缀（system + tools + 历史消息）」之后，**而不是**单独的 summarizer system prompt。目的：让这次摘要调用成为上一次路由请求的**真前缀**，复用 provider 已预热的 KV cache，只有尾部压缩指令是全新输入。长会话下这是实打实的省钱。

---

## 7. 可恢复性 / 事务性（我们缺一个维度）

### DSH 的压缩事务（`region.ts:174-277` `compactSurfaceRegion`）

事件序列（都是 **log-only**，不改变发给模型的 surface，除了最后那次 replace）：

```
compaction/start   { turn }                    // ← 锁（number=自动轮次，null=手动独立）
   ↓ 摘要（异步）
compaction/summary { summary, rawOutput, shadowedRange, shadowedSeqs,
                     shadowedTokenCount, provider, model, usage }
   ↓
user/message       (checkpoint 消息)             // ← 唯一一次 surface 变更：surfaceOp:{op:'replace',startSeq,endSeq}
   ↓
compaction/end     { turn, error? }             // ← 释放锁
```

设计要点：
- **start 是锁，end 才释放**：崩溃在中间 → 留下「无 end 的 start」= **可检测的孤儿锁**，而不是谎报完成
- **原始历史不销毁**：全程是「追加事件 + 用一个 summary 节点 shadow/覆盖一段 surface」，`shadowedSeqs` 记账，原始事件永远在 session 日志里，可恢复、可确定性重放
- **失败分阶段**：`summary` vs `commit` 两类（`throwManualFailure`，`region.ts:280`）
- **摘要失败可恢复**（`region.ts:397-410`）：
  ```ts
  for (;;) {
      try { summaryResult = await summarize(input); break }
      catch (error) {
          if (aborted) throw
          if (!recover(error, agent, shadowedSeqs, signal)) throw  // 瀑布恢复钩子
          prepared = prepareCompaction(... 重新选区间 ...)          // 重新准备再试
      }
  }
  ```
  `recover` 走 `compaction/summary-error` waterfall 事件——**摘要失败能改输入重试**
- **摘要必须真的更小**（`region.ts:418-423`）：`framedSummaryTokenCount >= shadowedRouteTokenCount` 就抛错——**不会越压越大**

### 我们

- 压缩是 `history.ReplaceAll(...)` **直接覆盖内存历史**——原始消息没了，不可回溯
- 摘要失败 = 直接失败（`compactWithSummary` 返回 err，`ensureBudget` 忽略）
- 没有锁、没有事件日志、没有分阶段错误、没有「摘要必须更小」的检查

---

## 8. 摘要模型路由（我们固定，DSH 动态）

DSH（`index.ts:80-85` `conversationTarget`）：摘要用哪个模型，按优先级选
1. 最后一条 assistant 消息记录的路由（`answeredRoute`，即**最后真正答话的那个模型**）
2. 最新请求 header 的路由
3. agent options

理由（`index.ts:58` 注释）：最后答话的路由「已经接受过这段历史」，用它摘要最合理；避免用「首个请求就溢出的那个模型」来总结自己的溢出。

并且支持 **per-model policy**（`modelPolicies[]`，按 provider/model 精确覆盖 thresholdRatio/retainRatio/headroom 等）。

我们：单一 `Summarizer` 字段，全局一套策略，不分模型。

---

## 9. 差距清单（一览）

| 维度 | happy-agent（我们） | DSH（参照实现） | 影响 |
|---|---|---|---|
| 结构 | 一体化 Compactor + Summarizer | 可插拔 seam，pruner 可选 | 我们难换实现 |
| 触发点 | 1 种（pre-request 压力） | 3 种（压力 / 换模型 / 溢出兜底） | 我们换模型、突发溢出无保护 |
| 阈值 | `tokens >= budget*0.8` 单位置 | `min(0.8W, W-输出-headroom)` 双上限 | 我们无输出预留、无 headroom |
| 保留近端 | 按**轮数** 3 轮 | 按 **token 预算** `0.16×(W-输出)` | 长短轮混合时我们保留粒度失控 |
| 压缩目标 | 固定砍到 `budget*0.6` | 压到 `threshold` 以下即止 | 我们固定砍 40%，可能过度压缩 |
| 程序裁剪 | MicroCompact 内建、必跑 | pruner 可选、裁后**重测，降下即止** | 结构同构，但细节我们更粗 |
| 工具配对 | 压后 `Sanitize` 修复 | 选区间时就 `toolPairingBalanced` 保证 | 我们可能整条丢信息 |
| 摘要失败 | 直接失败 | 瀑布 recovery + 重试循环 | 我们无恢复 |
| 原始历史 | `ReplaceAll` 覆盖，不可回溯 | 追加 shadow 事件，原日志保留可重放 | 我们不可恢复 |
| 摘要必须更小 | 无检查 | `framed >= shadowed` 抛错 | 我们可能越压越大 |
| 摘要模型 | 单一固定 | 按「最后答话路由」动态 + per-model policy | 我们不分模型 |
| KV cache | 无优化 | 摘要调用复用前缀缓存 | 我们每次摘要全量重发，更贵 |
| 手动 /compact | 砍一半（`max(4000, token*0.5)`） | `retainTokens=0` 只保配对边界，其余全压 | DSH 手动更彻底 |

---

## 10. 可借鉴项（仅记录，不实施）

按「改动小 → 收益大」排个序，供将来决定：

1. **摘要必须更小检查**（最小改动、最直接）：摘要后若不比被压内容小就放弃，避免「越压越大」。
2. **压缩后按 token 保留近端**：把 `KeepRecentTurns`（轮数）换成 `retainTokens`（token 预算）——解决长短轮混合时保留粒度失控。
3. **压到阈值以下即止 + compactionRetries 循环**：把「固定砍到 60%」改成「压一轮→重测→够了停，不够再压」，避免过度压缩。
4. **输出预留 + headroom**：阈值算 `min(0.8W, W-输出-headroom)`，给输出留够空间——这是 1M 下最实际的改进点。
5. **选区间时保证工具配对**：把 `Sanitize` 的事后修复前移成「选区间边界就平衡」。
6. **摘要失败恢复循环**：摘要抛错时改输入（如再裁一刀）重试，而不是直接失败。
7. **摘要路由动态化**：用「最后答话的模型」摘要，而非固定 Summarizer。
8. **KV cache 前缀复用**：摘要指令作为最后一条 user 消息追加在重放前缀后——省钱但改动较大。
9. **事件日志 + 可重放**：最大的架构改动，收益是可恢复性。
10. **`/compact` 更彻底**：手动压缩用 `retainTokens=0`。

---

## 附：关键源码位置

| 内容 | 文件:行 |
|---|---|
| 阈值公式 | `compaction-basic/src/config.ts:191-197` |
| 默认值（0.8/0.16/65536/retries） | `compaction-basic/src/config.ts:20-23,75-108` |
| 压力触发全流程（含裁剪后重测） | `compaction-basic/src/index.ts:334-389` |
| 三种自动触发注册 | `compaction-basic/src/index.ts:162-273` |
| 选区间 + 保留 + 配对平衡 | `compaction-basic/src/region.ts:118-156` |
| 事务 + 锁 + 失败分阶段 | `compaction-basic/src/region.ts:174-300` |
| 摘要恢复循环 + 必须更小 | `compaction-basic/src/region.ts:388-429` |
| 摘要 prompt（八段） | `compaction-basic/src/summarizer.ts:35-70` |
| KV cache 前缀复用说明 | `compaction-basic/src/summarizer.ts:28-34,143-161` |
| 手动压缩 retainTokens=0 | `compaction-basic/src/index.ts:425-477` |
| 摘要路由选择 | `compaction-basic/src/index.ts:58-85` |
