# 25 · 模式体系 v2 评审稿：权限档位 × 执行工作流（历史评审稿）

> **历史评审稿（archive/historical）**：本提案的核心正交设计与三模式收敛已在 `v1.14` 落地，**现行权威文档请看最新 [`24-modes-reference.md`](24-modes-reference.md)**。
>
> **写作背景（历史元数据）**：撰写时状态为“评审稿（未实施）”，所引用的前置阅读为**历史版本**的 `24-modes-reference.md`（当时描述五模式并包含已移出的历史 `§7` 待评审点，并非现行 `24` 的章节结构）。以下保留原稿供决策溯源。
>
> **一句话结论**：底层工程（代码级权限、`core` 零 UI 依赖、干净视角 Critic、快照 `/undo`）不会过时；需要重构的是**分类方式**——当前一个 `mode` 枚举同时管了「权限」与「工作流」两件事，在长时自主、多 agent 并行的趋势下会越来越别扭。

---

## 1. 现状诊断：一个开关管了两件事

把五个模式按「实际含义」拆开：

| 实际含义 | `plan` | `default` | `yolo` | `goal` | `loop` |
|---|---|---|---|---|---|
| **权限**（谁批准动作） | 只读 | 询问 | 自动 | 自动（写死） | 自动（写死） |
| **工作流**（怎么推进） | 单次 | 单次 | 单次 | 判据迭代 | 审稿迭代 |

由此产生三类问题：

1. **组合缺失**。以下合理需求目前都无法表达：
   - 跑 `goal`，但 `git push` 等不可逆操作前仍要问我（询问 + goal）；
   - 只读调研后把方案打磨到位（只读 + loop）。
2. **24 §7 问题 1 的根因就在这里**。权限依附于模式名，运行时切换只更新了 `Gate.mode`，没换 `approver`，导致运行时切到 `yolo`/`goal`/`loop` 后仍会对 `confirmPatterns`/`EnvVarPaths` 弹窗，`default` 与 `yolo` 的差异几乎只剩 MCP 外部工具一项。
3. **扩展会组合爆炸**。未来加入后台任务、多 agent 并行、定时任务时，每加一个工作流都要再决定「它的权限是什么」，模式数量随之膨胀。

---

## 2. 提案 A：拆成两根正交轴

```
权限档位 (Permission)：  read-only | ask | auto
执行工作流 (Workflow)：  once | iterate          （iterate 的验证方式见提案 B）
                         （预留：parallel | background | scheduled …）
```

| 轴 | 值 | 语义 | 对应旧模式 |
|---|---|---|---|
| 权限 | `read-only` | 隐藏写工具 + `Gate` 硬拒写 + 只读命令白名单 | `plan` |
| 权限 | `ask` | 工作区常规读写放行；`confirmPatterns`/`EnvVarPaths`/MCP 外部工具询问 | `default` |
| 权限 | `auto` | 上述询问项全部免询问；**硬 Deny、系统保护目录、边界越界保持不变** | `yolo` |
| 工作流 | `once` | 单次 `Session.Run` | `plan`/`default`/`yolo` |
| 工作流 | `iterate` | 生成 → 验证 → 修改 → 再验证 | `goal`/`loop` |

**约束**：

- 权限档位**只由 `perm` 层决定**，`approver` 必须随档位切换（运行时与启动时行为一致），彻底修掉 24 §7 问题 1。
- 硬红线 2（破甲不影响程序做什么）、硬红线 5（放宽上限必须配等价兜底）不受影响：`auto` 的兜底是硬 Deny + 边界 + 快照。
- `Boundary`（`workspace`/`global`）、`Thinking`、`Pojia` 三根轴保持独立，不并入。

### 2.1 向后兼容：旧模式名保留为快捷别名

| 旧名 | 展开为 |
|---|---|
| `plan` | `read-only × once`（+ 规划提示，见 §4） |
| `default` | `ask × once` |
| `yolo` | `auto × once` |
| `goal` | `auto × iterate(check=…)` |
| `loop` | `auto × iterate(judge=critic)` |

配置文件、`HAPPY_MODE`、`--mode`、`/mode`、Web 按钮继续接受旧名；新增 `--perm` / `--workflow`（或 `/perm`、`/flow`）用于显式组合。

---

## 3. 提案 B：goal 与 loop 合并为「可插拔验证器」的迭代引擎

两者本质相同，区别只在**谁来验证**：

| | 当前验证者 | 弱点 |
|---|---|---|
| `goal` | 模型自填 `<goal_check>` | 模型可以自称已完成，没有外部核对 |
| `loop` | 干净视角 Critic（`Tools: nil`） | 不能读 diff、不能跑测试，事实性错误查不出；且只能用主模型 |

### 3.1 验证器类型

| 验证器 | 机制 | 适用 |
|---|---|---|
| **`check`（命令验证）** | 由程序自己运行 `--check "go test ./..."`，看退出码（输出截断后回灌给模型）。**不信模型自报** | 有确定判据的任务；最可靠的完成信号 |
| **`self`（自报）** | 保留现有 `<goal_check>` 协议 | 判据无法命令化时的兜底 |
| **`judge`（模型评审）** | 现有 Critic，增强为：① 可带**只读工具**（`Read`/`Grep`/`git diff`）；② 可配**独立审稿模型**与 `ReasoningEffort` | 质量打磨、方案/文档类任务 |
| **组合** | `check` 通过后再交 `judge` 把关质量 | 代码改造类任务 |

### 3.2 迭代引擎统一行为

- 终止条件统一：验证通过 / `blocked` / 轮数上限 / 时长上限 / 预算 / 无进展 / 取消。
- **防回归**：`judge` 对比新旧两稿，新稿不优于旧稿时保留旧稿（回应 24 §7 问题 4 的「改坏」风险）。
- **Critic 输入粒度**：有只读工具后，摘要只需给出改动文件列表，Critic 按需自取 diff，不再受 2400 字节截断限制。
- 事件流沿用 `EvGoalProgress`/`EvLoopProgress`，可逐步合并为 `EvIterateProgress{Verifier, Phase, Round, …}`。

> [!NOTE]
> `core` 不得 import `tools`（硬红线 1）。Critic 的只读工具应通过 `LoopConfig` 已有的工具注入接口传入受限子集，而不是在 `core` 内直接引用。

---

## 4. 提案 C：`plan` 补上「规划提示 + 批准后执行」的交接流程

当前 `plan` 只做了权限收缩，缺两块：

1. **规划提示**：仿照 `BuildGoalSystem` 增加轻量 `BuildPlanSystem`，告知模型处于只读规划状态，要求产出结构化方案（目标、改动清单、风险点、验证方式）。
2. **交接流程**：方案定稿 → 用户批准 → 自动切到 `ask`（或用户选择的档位）并以方案为上下文执行。可选：批准时把方案中的验证方式直接设为 `iterate(check=…)`。

---

## 5. 行业趋势对照

| 趋势 | 当前状态 | 评估 |
|---|---|---|
| 长时自主运行（小时级） | goal 墙钟写死默认 20 分钟；`goalObjective` 只在内存，刷新即丢 | ❌ 需持久化目标/迭代状态到会话 JSONL，支持断点续跑；上限改为可配或按预算 |
| 用沙箱 / 检查点代替频繁审批 | 有文件快照与 `/undo`；无 git worktree 级隔离 | ⚠️ 基础已具备；`auto` 档可选建在隔离工作树上 |
| 程序验证结果，不信模型自报 | goal 依赖自报文本标签 | ❌ 见提案 B 的 `check` |
| 多 agent 并行 / 后台任务 | 无 | ⚠️ 两轴结构下新增一个工作流值即可；单枚举结构下扩展困难 |
| 关键节点自定义逻辑（hooks） | 无 | 可选，非本稿范围 |
| 审稿过程可回放 | `loopSteps` 只在 SSE/DOM 中 | ⚠️ 写入会话 JSONL 元数据，`/api/history` 回放审稿卡片 |

### 5.1 命名冲突提醒

部分主流 agent 产品中的 `/loop` 表示「按时间间隔重复执行一个提示」，与本项目「审稿打磨」语义不同。建议工作流值命名为 `refine`/`review`，`loop` 仅作为旧别名保留。（外部产品命令可能有变化，实施前请核实。）

---

## 6. 落地顺序（遵循「一次改一个功能点」）

| 步骤 | 内容 | 风险 / 收益 | 主要改动面 |
|---|---|---|---|
| 1 | **修权限一致性 bug**：运行时切模式同步替换 `approver`；明确 `ask` 与 `auto` 的边界 | 风险最高，优先 | `cmd/happy/main.go` `applyPermMode`、`live.go`、`perm/pipeline.go` |
| 2 | **goal 加 `check` 验证器**：`--check <cmd>` / `/mode goal --check …` | 收益最大、改动最小 | `core/goal.go`（通过注入的执行函数跑命令，避免 import `tools`） |
| 3 | **plan 加 `BuildPlanSystem` + 批准后执行** | 中 | `core`、TUI、Web 模式栏 |
| 4 | **Critic 增强**：只读工具子集 + 独立审稿模型/推理深度 + 防回归对比 | 中 | `core/loop_refine.go`、`config` |
| 5 | **持久化**：目标状态与审稿历史写入会话 JSONL，Web 回放 | 中 | `session`、`web_host.go`、`stream.js` |
| 6 | **拆两轴**：新增 `--perm`/`--workflow`，旧五名降为别名；Web 改为两组选择器 | 改动最大，最后做 | `config`、TUI、Web 全链路 |

每步完成后按 AGENTS.md 要求：跑 `go test ./...`，改 `webui/` 需重新 `go build`，交给用户实测后再进入下一步。

---

## 7. 待作者决策的问题

1. `ask` 档位下，工作区内写文件是否继续直接放行（现状），还是恢复询问？这决定 `ask` 与 `auto` 的实际差距。
2. 运行时从 `ask` 切到 `auto` 是否需要一次性二次确认（防误触）？
3. `check` 验证器的命令是否需要白名单或走 `Gate.CheckCommand`？（建议走，保持权限单一入口。）
4. Critic 的独立模型配置放在 `[modes.loop]` 还是新的 `[verifier]` 段？
5. 两轴拆分后，Web 端是「两组按钮」还是「保留五个预设 + 高级展开」？后者心智负担更低。
