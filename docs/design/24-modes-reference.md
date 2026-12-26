# 24 · 运行模式（Mode）全景参考手册（以当前代码为准）

> **用途**：本文件是 `happy-agent` 当前 **5 个运行模式（`plan` / `default` / `yolo` / `goal` / `loop`）**及内部正交模式 v2 建模的单一权威参考文档，**严格以代码实际实现为准**（同步至 `v1.13`）。
>
> **目标读者**：供项目作者与其他 AI 模型快速审阅当前模式体系的设计意图、代码落地细节、模块交互边界及已知差异，便于评估后续重构或优化方向。
>
> **历史设计文档**：早期的四模式设计与演进理由见 [14-modes.md](14-modes.md)；`loop` 模式的立项规划见 [23-loop-mode.md](23-loop-mode.md)。若旧文档与本文有出入，**以本文及代码为准**。

---

## 1. 设计理念与五模式全景总览

`happy-agent` 是一个本地运行、单二进制（Go 零外部依赖）、支持 TUI 与内嵌 Web 前端（`happy --web`）的通用编程与分析 Agent。

系统没有把“是否追问、是否自动优化、是否允许写入”做成隐式开关，而是收拢为 **5 个显式、持久的运行模式**，按「写能力 → 自主推进强度 → 质量打磨强度」构成光谱：

| 模式 | 设计定位 | 暴露工具集 | 写操作/命令拦截 | 外层循环 / 复核机制 | 终止条件 |
|---|---|---|---|---|---|
| **`plan`** | 只读规划与调研，先聊方案不动盘 | **只读过滤**：`Read`/`Glob`/`Grep` + 只读 `Bash`（隐藏 `Write`/`Edit` 等非只读工具） | `perm.Gate` 硬拒写操作与非只读命令；`perm.Guard` 强制 `readOnly=true` | 无（单次 `Session.Run`） | 模型自然完成或触发通用终止条件 |
| **`default`** | 日常谨慎交互模式 | 全部工具（含读写、Bash、MCP） | 工作区内常规读写放行；危险命令硬 Deny；高危确认命令/环境变量路径/MCP 外部工具走审批 | 无（单次 `Session.Run`） | 模型自然完成（可多步调工具，**并非一轮一停**） |
| **`yolo`** | 高频、快速、低打扰执行 | 全部工具 | 三类决策一致（R-01）：工作区内常规写入自动放行；硬 Deny 与越界不变；`confirmPatterns` / `EnvVarPaths` / MCP 外部工具均为 `TierMustApprove` 必须人工确认 | 无（单次 `Session.Run`） | 模型自然完成（最快最干脆，不催不审） |
| **`goal`** | **完成度驱动（Pass/Fail）**：面向明确验收标准的自主长跑 | 全部工具 | 同 `yolo`（硬 Deny / 越界 / `TierMustApprove` 不变） | 正式入口经 `runIterativeTask` → `Session.RunResumableTask`（兼容 `Session.RunGoal`）：支持 `GoalConfig.Check`（`--check`）客观验证与四阶段检查点持久化 | `status: met`（且若有 `check` 必须通过） / `blocked` / 非 `completed`（含 `aborted`、`check-timeout`、`budget-exceeded`）/ 轮次上限（200）/ 时长上限（20m）/ 取消 |
| **`loop`** | **质量上限驱动（Draft → [Check] → Critique → Refine）**：迭代打磨答案 | 主会话全部工具；**Judge 默认注入继承权限的只读 `CriticTools`（`Read`/`Glob`/`Grep`）** | 同 `yolo`（支持 CLI `--approval read-only` 独立只读审稿） | 正式入口经 `runIterativeTask` → `Session.RunResumableTask`（兼容 `Session.RunLoopRefine`）：初稿 →（可选 `--check`）→ 独立 Judge（含 `EvidenceLedger` diff/日志与第 2+ 轮对照）→ `<loop_review>` + 四阶段检查点 | 校验+审稿 `PASS`（且真实磁盘指纹匹配） / 达最大优化轮数（默认 3，终稿未复审诚实标 `UNKNOWN`）/ `BLOCKED` / `aborted` / `check-timeout` / 时长上限 / 预算耗尽 / 取消 |

> **一句话区分最易混淆的三个模式**：
> - **`yolo`**：别问我，也别反复催模型，做完就干脆停（适合学习问答、小改动、快速试错）。
> - **`goal`**：围绕明确的 Pass/Fail 判据（如“修到 `go test ./...` 全绿”）持续推进，回答「**做没做完**」。
> - **`loop`**：无需写死二元判据，引入独立视角的审稿人挑实质短板并重写打磨，回答「**好不好、还能不能更好**」。

---

## 2. 模式与其他运行维度的正交关系

`happy-agent` 运行时有 **4 根独立控制轴**，彼此尽量正交，只有明确声明的覆盖规则才会交叉：

| 控制轴 | 可选值 | 职责 | 与 Mode 的交互规则 |
|---|---|---|---|
| **Mode（运行模式）** | `plan` / `default` / `yolo` / `goal` / `loop` | 对外 5 档预设；内部经 `core.ExpandModePreset` 展开为 `PermissionLevel × WorkflowKind × VerifierKind` 正交 `ExecutionProfile`（`internal/core/mode_v2.go`） | 切换模式**保留**其他轴设定；高级用户可用 `--approval read-only\|ask\|auto` 与 `--check "<cmd>"` 独立覆盖而不破坏 `Boundary` |
| **Boundary（文件权限边界）** | `workspace`（默认） / `global` | 管「能碰哪些目录」 | **独立于 Mode**。`workspace` 严禁越界读写；`global` 允许跨目录，但系统保护目录（如 `C:\Windows`、`C:\Program Files`）在**所有模式**下永久硬 Deny |
| **Thinking（推理深度）** | `off` / `low` / `medium` / `high` / `max` | 透传 `ReasoningEffort` 给上游模型（统一由 `core.NormalizeThinkingLevel` 校验） | 独立于 Mode；跨重启持久化于 `<HAPPY_HOME>/think`；`[roles.judge]` 可为独立审稿配置专属模型与思考深度 |
| **Pojia（破甲内容层）** | `off` / `on` | 仅影响内容层（模型说什么），**绝不影响操作层权限** | `yolo`/`goal`/`loop` 下操作层权限不变；主会话拒绝自愈仍生效；独立 Critic 调用不挂载破甲 Guard |

---

## 3. 五模式逐一源码级拆解

### 3.1 `plan`（只读规划）

- **核心思路**：「消除写决策点」+「代码级兜底拦截」双保险。
- **实现机制**：
  1. **工具集过滤**：`core.LoopConfig.PlanMode = (mode == "plan")`。每轮请求模型前，`internal/core/loop.go` 调用 `Tools.SpecsReadOnly()`。在 `internal/tools/tool.go` 中，`SpecsReadOnly()` 仅保留 `t.Parallel() == true` 的只读工具（`Read` / `Glob` / `Grep`）以及 `Bash`，隐藏 `Write`、`Edit` 等写工具。
  2. **权限层双锁**：`cmd/happy/main.go` 的 `applyPermMode` 同步执行 `gate.SetMode(perm.ModePlan)` 与 `guard.SetReadOnly(true)`。
     - `perm.Gate.CheckWrite`：直接返回错误，绝不弹确认框。
     - `perm.Gate.CheckCommand`：仅放行 `perm.IsReadOnlyCommand(cmd) == true` 的只读命令（如 `git status`、`rg`、`Get-Content`），且仍经过硬 Deny 检查与路径边界检查；任何可能改状态的命令直接拒绝。
  3. **模式切换恢复**：切离 `plan` 时，`applyPermMode` 将 `guard.SetReadOnly(false)` 并同步新 `Mode`，原有 `workspace`/`global` 边界保持不变。

### 3.2 `default`（标准模式）

- **核心思路**：工作区内流畅开发，高危与越界动作保留人工确认。
- **实现机制**：
  - 走单次 `Session.Run(ctx, text)`，内置多步工具循环，直到模型无工具调用自然停止，或触发以下通用终止条件（`internal/core/loop.go`）：
    - `max-turns`（默认 200 步）
    - `turn-timeout`（默认 30 分钟墙钟）
    - `budget-exceeded`（如配置了 `limits.max_budget_usd`）
    - `no-progress`（连续无进展探测）
    - `canceled`（用户 Ctrl+C / Web 停止） / `aborted`（审批选择“拒绝并停止”） / `empty-response` / `error`
  - **现行权限规格（`internal/perm/pipeline.go`）**：
    - `workspace` 边界下：工作区内 `Write`/`Edit` 和普通写命令（`confirmReasonDefault`）直接放行（带快照可 `/undo`），工作区外一律拒绝。
    - `global` 边界下：非系统保护目录直接放行；系统保护目录永久 Deny。
    - 命中 `confirmPatterns`（如 `git reset --hard`、`git push`、`npm publish` 等不可逆命令）、含环境变量路径（`EnvVarPaths`）的写命令、以及全部 MCP 外部工具（`CheckForeignTool`），触发人工确认（`g.ask`）。

### 3.3 `yolo`（全自动直通）

- **核心思路**：面向简单任务、快速试错与个人高频使用，去除多余确认和额外复核往返，最快交付。
- **实现机制**：
  - 同样走单次 `Session.Run(ctx, text)`，**不增加任何外层追问或二次审稿**。
  - 启动 `--yolo` 与 `--mode yolo` 完全对称（R-01）；不再按模式替换 `AutoApprover`，统一由 `perm.Gate` 按三类决策（`TierAutoApprovable` / `TierMustApprove` / `TierHardDeny`）控制，CLI / TUI / Web 三端一致。
  - **不可逾越的硬底线**：
    - 危险命令硬 Deny（如 `rm -rf /`、格式化磁盘等）**依然拦截**；
    - 系统保护目录写入与 `workspace` 边界越界**依然拦截**；
    - `confirmPatterns`（如 `git reset --hard`、`git push`）、`EnvVarPaths` 与外部 MCP 工具均为 `TierMustApprove`，任何非 `plan` 模式下都须人工确认（非交互终端安全拒绝）；
    - 文件写入快照机制照常运行，事后仍可 `/undo`。

### 3.4 `goal`（目标判据驱动）

- **核心思路**：针对「有明确 Pass/Fail 验收标准」的长任务，防止模型半途声称已完成，通过结构化自检推进直到达标。
- **实现机制（`internal/core/goal.go`）**：
  1. **判据注入**：通过 `BuildGoalSystem(baseSystem, objective)` 在 System Prompt 末尾附加 `<goal_mode>` 指令，要求模型每轮回复末尾输出：
     ```text
     <goal_check>
     status: met | not_met | blocked
     evidence: <一句话说明验证依据>
     </goal_check>
     ```
  2. **流式过滤**：`Session.RunGoal` 开启 `s.hideGoalCheck = true`，避免内部 `<goal_check>` 协议块直接暴露在用户流式正文里，并在每轮结束后由 `StripGoalCheck` 剥离。
  3. **外层循环控制**：
     - 解析到 `status: met` → 立刻结束，返回成功；
     - 解析到 `status: blocked` → 结束并附带 `[goal 报告] 受阻：<evidence>`；
     - 解析到 `not_met` 或缺失 `<goal_check>` 块 → 自动注入续推提示词，继续下一轮 `s.Run`；
     - 每轮发出 `EvGoalProgress` 事件汇报 `🎯 goal 进度 [turn outer/maxOuter]`。
  4. **兜底上限**：默认最大外层轮次 `200`（`MaxTurns`）、墙钟上限 `20 分钟`（`limits.goal_max_minutes`）、无进展探测及 `ctx` 取消；超时或触顶时保留上一轮有效产出 `lastOutput` 并累计全程 token。
  5. **判据设定方式**：
     - CLI：`happy --mode goal "判据与任务"`；
     - TUI：`/mode goal <判据>` 直接设定；无参 `/mode goal` 后会追问一句，把下一条输入存为判据；
     - Web：未预填判据时，将本轮用户输入文本自动作为本次 `goalObjective`。

### 3.5 `loop`（独立 Critic 质量迭代）

- **核心思路**：解决「普通模式答案不够极致，但简单追问“还有什么问题”又容易导致模型迎合性瞎改、越改越啰嗦」的矛盾。
- **实现机制（`internal/core/loop_refine.go`）**：

```mermaid
flowchart TD
    A["用户提问"] --> B["初稿阶段：主会话 Session.Run（可调工具）"]
    B --> C{"round <= max_rounds?"}
    C -- 否 --> H["发 max_rounds 事件\n收拢历史，交付 bestDraft"]
    C -- 是 --> D["发 reviewing 事件\n调用干净视角 Critic（无工具、无辩护历史）"]
    D --> E{"解析 <loop_review>"}
    E -- "PASS / 解析失败 / issues 为空" --> F["发 pass 事件（提前收敛）\n收拢历史，交付 bestDraft"]
    E -- "REVISE 且 issues 非空" --> G["发 revise 事件\n主会话 Session.Run 吸收改进清单打磨"]
    G --> I{"打磨成功?"}
    I -- 是 --> J["更新 bestDraft，refinedRounds++"] --> C
    I -- 取消/超时/预算用尽/异常 --> K["保留上一轮完整 bestDraft 返回"]
```

- **关键工程设计**：
  1. **干净视角 Judge + 证据账本 + 可选只读核查（R-06 & 阶段三/四）**：
     - 每次审稿发起独立审稿调用（支持 `[roles.judge]` 独立模型与推理深度），不继承主会话辩护历史；启用 `JudgeReadOnlyTools` 时仅暴露 `Read`/`Glob`/`Grep` 做只读核验；
     - 输入包含：审稿轮次、用户原始请求、可选 `Focus` 焦点、`EvidenceLedger` 提供的文件改动 diff 与带版本戳的验证日志（自动标出过期 `STALE` 验证）、以及第 2 轮起的上一稿/本稿对照信息（`buildComparisonSection`）；
     - 若配置了 `--check "<cmd>"`（CLI 或 Web `×3` 浮层），采用 **`check+judge` 联动**：客观命令经受保护的 `ToolRunner(Bash)` 运行，只要打磨改了代码就强制重跑 `check`，绝不拿旧绿灯当最新结论。
  2. **结构化审稿协议与诚实四态（R-02）**：
     - 产出明确 `VerifyStatus`（`PASS` / `FAIL` / `UNKNOWN` / `BLOCKED`）：审稿接口失败、协议解析失败、`REVISE` 但无有效 `issues`、或触达 `max_rounds` 终稿未复审，一律诚实标为 `UNKNOWN`（不再静默报绿 `PASS`）；
     - 若打磨阶段改过磁盘文件后中途取消/失败回退旧文字，明确追加告警提示工作区文件未自动回滚（R-03）。
  3. **上下文不污染（历史收拢）**：
     - 进入 `RunLoopRefine` 前保存 `baseMsgs` 快照；打磨期间主会话可看到前序草稿与工具输出以精准修改；
     - 只要实际发生了 ≥1 轮打磨，退出前将 `s.history` 收拢为 `baseMsgs + [原始用户消息, 最终定稿助手消息]`，后续多轮对话只保留最高质量定稿，既省上下文又避免 Web 轮次拆分把审稿指令误当成新提问。
  4. **成本计量与中断保底**：
     - 所有主会话与 Critic 调用的 Input/Output Token 均累加进 `TurnResult` 与 `CostTracker`；
     - 轮数上限默认 `3`（可配 `1~10`），墙钟上限默认 `20 分钟`；
     - 中途用户取消（Ctrl+C / Web 停止）、超时或异常时，**完整保留最近一版已生成的 `bestDraft`**，绝不交付半截输出。

---

## 4. 配置、切换与多端入口对比

| 入口 | 切换 / 配置方式 | `goal` 特有参数 | `loop` 特有参数 |
|---|---|---|---|
| **配置文件**（`~/.happy/config.toml` 或 `<ws>/.happy/settings.toml`） | `mode = "default"` 或 `[modes]\nmode = "loop"` | `[limits]\ngoal_max_minutes = 20` | `[modes.loop]\nmax_rounds = 3\nmax_minutes = 20` |
| **环境变量** | `HAPPY_MODE=plan\|default\|yolo\|goal\|loop` | — | — |
| **CLI 参数** | `happy --mode <m>`（快捷：`--plan`、`--yolo`；高级覆盖：`--approval read-only\|ask\|auto`；任务续跑：`--resume-task [id\|path] [--allow-drift] [--force-resume]`） | 支持 `--check "<cmd>"`（非迭代模式传 `--check` 显式报错 `exit 2`） | `--check "<cmd>"` 启用 `check+judge` 联动校验 |
| **TUI 命令** | `/mode`（交互菜单）或 `/mode <m>`（支持唯一首字母 `p/d/y/g/l`）；检查点续跑 `/resume-task [prefix] [--status] [--allow-drift] [--force]` | `/mode goal <判据>` 或无参追问 | `/mode loop [N] [审稿焦点]`，如 `/mode loop 5 重点查并发` |
| **Web 前端** | 输入框底部 5 枚英文模式按钮（带中/英 hover tooltip）；检查点 API `GET /api/checkpoint`、`POST /api/checkpoint/resume` | 选中 `Goal` 后自动以当前提问为判据（R-05：首条消息即携带 `<goal_mode>`） | 选中 `Loop` 后点击 `×3` 弹出配置浮层，可切换 `×2/×3/×5` 轮数并设置/清除客观校验命令（`check+judge`）；「设置 → 角色与费用」可配 `[roles.judge]` |

---

## 5. 事件流与前端/终端渲染协议

核心层（`internal/core`）完全不依赖任何 UI，只通过单向 `Event` 通道向外汇报模式专属进度：

| `core.EventKind` | 携带字段 | CLI (`renderEvent`) | TUI (`REPL.EventSink`) | Web SSE (`webEventFromCore` → `stream.js`) |
|---|---|---|---|---|
| `EvGoalProgress` | `Text.Delta` | 直接打印进度行 | 浅绿高亮打印 `🎯 goal 进度` | `type: "goal"` → 渲染 `.callout.info` 进度条 |
| `EvLoopProgress` | `Loop: *LoopProgressInfo` (`Phase`, `Round`, `MaxRounds`, `Verdict`, `Summary`, `Issues`) | 调用 `Loop.FormatLine()` 打印 `🔁 loop 审稿 [i/N]` | 紫/青高亮打印单行进度 | `type: "loop"` → 气泡顶部渲染可折叠 `.loop-card` 卡片；收到 `revise` 后等待新一轮打磨输出时自动替换旧草稿正文，仅保留最新定稿 |

跨平台通知（`internal/notify`）：单轮耗时超过阈值（默认 10s）完成或出错时推送系统通知；`loop` 模式下自动在通知正文追加「已完成 N 轮优化」或「审稿通过」。

---

## 6. 源码地图（按文件查找）

| 职责 | 文件路径 | 关键符号 |
|---|---|---|
| 核心循环与 `PlanMode` 工具过滤 | `internal/core/loop.go` | `LoopConfig.PlanMode`, `Session.Run` |
| `goal` 判据引擎 | `internal/core/goal.go` | `GoalConfig`, `BuildGoalSystem`, `ParseGoalCheck`, `RunGoal` |
| `loop` 审稿打磨、正交模式与校验器 | `internal/core/{loop_refine,mode_v2,verifier,evidence,checkpoint}.go` | `LoopRefineConfig`, `ExpandModePreset`, `ToolCheckRunner`, `EvidenceLedger`, `DurableCheckpoint` |
| 模式事件定义 | `internal/core/event.go` | `EvGoalProgress`, `EvLoopProgress`, `LoopProgressInfo` |
| 权限模式枚举与拦截 | `internal/perm/pipeline.go` | `ModePlan/Default/Yolo/Goal/Loop`, `Gate.CheckWrite/CheckCommand/CheckForeignTool` |
| 只读工具集过滤 | `internal/tools/tool.go` | `Registry.SpecsReadOnly` |
| 配置解析 | `internal/config/config.go` | `Config.Mode`, `GoalMaxMinutes`, `LoopMaxRounds`, `LoopMaxMinutes` |
| 启动装配与单次任务分发 | `cmd/happy/main.go` | `validateMode`, `applyPermMode`, `renderEvent`, `reasonText` |
| 运行时会话调度 | `cmd/happy/live.go` | `liveSession.Run`, `SetMode`, `SetGoalObjective`, `SetLoopRounds`, `SetLoopFocus` |
| Web 接口与 SSE 翻译 | `cmd/happy/web_host.go`, `web_providers.go`, `web_sse.go` | `webState`, `handleMode`, `webEventFromCore` |
| TUI 命令与状态栏 | `internal/tui/repl.go`, `statusbar.go`, `render.go` | `modeChoices`, `applyMode`, `modeSelectFlow`, `barSegments` |
| Web UI 模式栏与折叠卡片 | `cmd/happy/webui/index.html`, `assets/js/{composer,stream,state}.js`, `assets/css/{composer,chat}.css` | `#mode-seg`, `#loop-rounds-btn`, `onLoopProgress`, `.loop-card` |
| 核心测试矩阵 | `internal/core/loop_refine_test.go`, `internal/perm/boundary_write_test.go`, `cmd/happy/{modevalidate,rendercov,web}_test.go` | `L1–L7`、12 事件全覆盖、Web `/api/mode` 测试 |

---

## 7. 演进记录与剩余待评审点

> **已在 `v1.8`–`v1.13` 解决的评审与集成问题**（自动化门禁 9/9 通过，手工使用与真实付费 API 待逐步验收，见 `docs/acceptance/26-v1.8-v1.11-pending-acceptance.md` 与 `docs/acceptance/27-v1.13-integration-acceptance-report.md`）：
> - ~~问题 1（`default` vs `yolo` 审批漂移）~~ → **已收口（R-01）**：统一三类决策 `ApprovalTier`，移除按模式偷换 `AutoApprover`，三端一致。
> - ~~问题 4.1 / 4.3（同模型审稿、Critic 缺 diff/测试证据、无前后对照）~~ → **已落地（`v1.9`–`v1.13`）**：支持 `[roles.judge]` 独立模型+思考档、继承权限的只读 `CriticTools`、`EvidenceLedger` 真实磁盘指纹/diff/测试日志与 `STALE` 标记、`check+judge` 联动、第 2+ 轮对比审稿。
> - ~~问题 5（五模式与权限/工作流耦合）~~ → **已落地（`v1.11`–`v1.13`）**：内部正交建模 `ExecutionProfile`，兼容原有 5 档预设；`goal`/`loop` 均支持 `--check`（非迭代模式显式拒接 `exit 2`）。
> - ~~检查点与证据正式入口未接线（`v1.13`）~~ → **已落地**：`cmd/happy/task_runner.go` 统一接入 `RunResumableTask`，提供 CLI `--resume-task`、TUI `/resume-task`、Web `/api/checkpoint*` 恢复入口，并在恢复会话时同步加载 `.evidence.json`（含漂移/损坏提示）。

当前仍保留的开放优化点：
1. **`plan` 模式缺少显式 System Prompt 规划引导**：目前靠只读工具集 + 权限硬拒保证不动盘，尚未注入轻量的结构化规划提示（`BuildPlanSystem`）。
2. **`goal` 判据与 `loop` 审稿步骤的跨刷新持久化**：`goalObjective` 与前端 `loopSteps` 折叠卡当前仅驻留当次会话运行期（证据账本已落盘 `.evidence.json`，但刷新页面后审稿卡片明细不会重放）。
3. **Web 端 `loopFocus` 与检查点续跑可视化按钮**：后端 `/api/checkpoint` 与 `/api/checkpoint/resume` 已落地，前端弹窗/按钮级可视化入口可按实际长任务需求后续迭代。
