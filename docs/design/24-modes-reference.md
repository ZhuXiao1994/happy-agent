# 24 · 运行模式（Mode）全景参考手册（以当前代码为准）

> **用途**：本文件是 `happy-agent` 当前 **5 个运行模式（`plan` / `default` / `yolo` / `goal` / `loop`）**的单一权威参考文档，**严格以代码实际实现为准**（截至 `feat/v1.7-loop-mode`）。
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
| **`yolo`** | 高频、快速、低打扰执行 | 全部工具 | 硬 Deny 与越界保护不变；启动 `--yolo`/`--mode yolo` 用 `AutoApprover`；MCP 外部工具免询问 | 无（单次 `Session.Run`） | 模型自然完成（最快最干脆，不催不审） |
| **`goal`** | **完成度驱动（Pass/Fail）**：面向明确验收标准的自主长跑 | 全部工具 | 同 `yolo`（硬 Deny 与越界保护不变） | 外层 `Session.RunGoal`：将判据注入 System Prompt，每轮解析 `<goal_check>` | `status: met` / `blocked` / 轮次上限（200）/ 时长上限（20m）/ 连续无进展 / 取消 |
| **`loop`** | **质量上限驱动（Draft → Critique → Refine）**：迭代打磨答案 | 主会话全部工具；**Critic 无工具** | 同 `yolo`（硬 Deny 与越界保护不变） | 外层 `Session.RunLoopRefine`：初稿 → 独立干净上下文 Critic 审稿 → 解析 `<loop_review>` → 实质缺陷才打磨 | Critic 判定 `PASS`（提前收敛）/ 达最大优化轮数（默认 3，上限 10）/ 时长上限（20m）/ 预算耗尽 / 取消 |

> **一句话区分最易混淆的三个模式**：
> - **`yolo`**：别问我，也别反复催模型，做完就干脆停（适合学习问答、小改动、快速试错）。
> - **`goal`**：围绕明确的 Pass/Fail 判据（如“修到 `go test ./...` 全绿”）持续推进，回答「**做没做完**」。
> - **`loop`**：无需写死二元判据，引入独立视角的审稿人挑实质短板并重写打磨，回答「**好不好、还能不能更好**」。

---

## 2. 模式与其他运行维度的正交关系

`happy-agent` 运行时有 **4 根独立控制轴**，彼此尽量正交，只有明确声明的覆盖规则才会交叉：

| 控制轴 | 可选值 | 职责 | 与 Mode 的交互规则 |
|---|---|---|---|
| **Mode（运行模式）** | `plan` / `default` / `yolo` / `goal` / `loop` | 管「能不能写、怎么推进、怎么算完」 | 切换模式**保留**其他轴的设定；但 `plan` 会强制压制写能力（见 §3.1） |
| **Boundary（文件权限边界）** | `workspace`（默认） / `global` | 管「能碰哪些目录」 | **独立于 Mode**。`workspace` 严禁越界读写；`global` 允许跨目录，但系统保护目录（如 `C:\Windows`、`C:\Program Files`）在**所有模式**下永久硬 Deny |
| **Thinking（推理深度）** | `off` / `low` / `medium` / `high` / `max` | 透传 `ReasoningEffort` 给上游模型 | 独立于 Mode；跨重启持久化于 `<HAPPY_HOME>/think`（注：Critic 调用当前未显式透传 `ReasoningEffort`） |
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
  - 启动时传入 `--yolo` 或 `--mode yolo` 会装配 `tui.AutoApprover{}`；在 `perm.Gate.CheckForeignTool` 中 `ModeYolo` 跳过 MCP 外部工具确认。
  - **不可逾越的硬底线**：
    - 危险命令硬 Deny（如 `rm -rf /`、格式化磁盘等）**依然拦截**；
    - 系统保护目录写入与 `workspace` 边界越界**依然拦截**；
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
  1. **干净视角 Critic（去确认偏见）**：
     - 每次审稿通过 `callCritic` 直接发起独立单轮 `Model.Stream` 请求，**不传递主会话历史、不暴露任何工具（`Tools: nil`）、不发 `EvTextDelta`**（审稿原始块绝不泄露到正文）；
     - 输入仅包含：审稿轮次、用户原始请求、可选 `Focus` 焦点、本轮精简工具执行摘要（`summarizeRecentTools`，截断上限 2400 字节）、以及当前 `bestDraft`；
     - 系统提示词明令：**只抓实质性短板**（逻辑/事实错误、遗漏关键前提或边界、代码隐患/未验证改动、结构严重失焦），**严禁为改而改或吹毛求疵**。
  2. **结构化审稿协议与保守兜底**：
     ```text
     <loop_review>
     verdict: PASS | REVISE
     summary: <一句话总结审稿结论>
     issues:
     - <具体可执行的改进点>
     </loop_review>
     ```
     `ParseLoopReview` 容忍大小写、代码围栏和缺闭合标签；若解析失败或 `REVISE` 但无有效 `issues`，**保守按 `PASS` 收敛**，防止空转烧 token。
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
| **CLI 参数** | `happy --mode <m>`（快捷：`--plan`、`--yolo`） | 单次任务文本即判据 | 沿用配置默认轮数与时长 |
| **TUI 命令** | `/mode`（交互菜单）或 `/mode <m>`（支持唯一首字母 `p/d/y/g/l`） | `/mode goal <判据>` 或无参追问 | `/mode loop [N] [审稿焦点]`，如 `/mode loop 5 重点查并发` |
| **Web 前端** | 输入框底部 5 枚英文模式按钮（带中/英 hover tooltip） | 选中 `Goal` 后自动以当前提问为判据 | 选中 `Loop` 后旁侧显示 `×3` 胶囊，点击在 `2 / 3 / 5` 间循环切换（`POST /api/mode`） |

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
| `loop` 审稿打磨引擎 | `internal/core/loop_refine.go` | `LoopRefineConfig`, `ParseLoopReview`, `RunLoopRefine`, `buildCriticRequest`, `callCritic` |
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

## 7. 当前实现的已知偏差与待评审优化点（供外部 AI 评审聚焦）

以下列出截至当前代码中**客观存在的粗糙点或设计权衡**，适合作为架构评审的切入清单：

### 问题 1：交互运行时切换 `default` vs `yolo` 的实际权限差异极小
- **代码现状**：
  - 仅在进程启动时传 `--yolo` / `--mode yolo|goal|loop`，`cmd/happy/main.go` 才会把 `approver` 设为 `tui.AutoApprover{}`。
  - 在 TUI 或 Web 中从 `default` **运行时切换**到 `yolo`/`goal`/`loop` 时，`Gate.approver` 仍是交互式审批器；同时由于现行权限规格已把工作区内常规读写与普通写命令在 `default` 下直接放行，导致运行时切到 `yolo` 后，只有 `CheckForeignTool`（MCP 外部工具）真正跳过了确认，遇到 `confirmPatterns`（如 `git push`）或 `EnvVarPaths` 仍会弹窗。
- **评审问题**：`default` 与 `yolo` 的边界应该如何重新划定？运行时切入 `yolo`/`goal`/`loop` 时，`Gate.ask` 对普通确认项（非硬 Deny、非越界）是否应真正免询问？还是反过来让 `default` 恢复对写文件的询问？

### 问题 2：`plan` 模式缺少显式 System Prompt 规划引导
- **代码现状**：`plan` 目前只靠 `SpecsReadOnly()` 隐藏写工具和 `perm.Gate` 拒写，没有向 System Prompt 注入规划角色提示（未明确告知模型当前处于只读规划模式、应产出结构化方案并列出改动清单/风险点）。
- **评审问题**：是否应像 `BuildGoalSystem` 一样增加轻量的 `BuildPlanSystem`，减少模型在 `plan` 模式下误判自己能改文件或输出松散闲聊的概率？

### 问题 3：`goal` 模式仍停留在 Prompt-tag 循环，且缺乏会话持久化与 Web 判据编辑
- **代码现状**：
  - `goal` 依赖 `<goal_check>` 文本块解析；`goalObjective` 仅保存在内存 `liveSession` 中，不落盘到会话 JSONL，刷新/恢复会话即丢失。
  - Web 端切到 `Goal` 模式没有独立的“设置判据”输入框，直接拿首条提问当判据，中途难以显式修改或清空判据。
- **评审问题**：是否有必要参考状态机/工具化思路（如让模型通过显式工具报告阶段进度与判据满足，并将目标状态持久化），还是保持当前轻量文本协议即可？

### 问题 4：`loop` 模式的 Critic 能力与持久化仍有扩展空间
- **代码现状**：
  1. **同模型审稿**：Critic 复用当前主模型，尚未支持配置独立的“强审稿模型 / 异构模型”（例如主模型用快速模型写稿+调工具，Critic 用深度推理模型把关，或支持为 Critic 开启 `ReasoningEffort`）。
  2. **审稿过程未持久化**：`loopSteps`（每轮 Critic 的 `summary` 和 `issues`）目前只存在于当次实时 SSE 流与前端 DOM 中；刷新页面或切换历史会话后，`GET /api/history` 仅回放最终定稿，审稿折叠卡片会消失。
  3. **代码任务下的工具上下文粒度**：目前通过 `summarizeRecentTools` 给 Critic 提供截断后最多 2400 字节的工具摘要，对涉及大段代码 diff 或完整测试日志的任务，Critic 可能看不到具体改动行。
  4. **Web 端暂无 `loopFocus` 入口**：目前仅 TUI 支持 `/mode loop 5 重点关注并发`，Web 端只暴露了 `×2/×3/×5` 轮数切换。
- **评审问题**：
  - Critic 的输入材料（尤其是代码改造类任务）应如何做到“既省 token 又不丢失关键 diff 事实”？
  - 审稿历史是否值得写入会话 JSONL 元数据以便回放？
  - 是否存在“审稿把答案改坏（回归）”的风险——是否需要让 Critic 做 A/B 对比或允许用户回退到上一稿？

### 问题 5：5 个模式是否存在概念重叠或心智负担？
- **评审问题**：`plan` / `default` / `yolo` / `goal` / `loop` 五者并列，对比主流 Agent（如 Claude Code / Codex / DeepSeek Harness 将「权限档位」与「任务工作流 `/plan` `/goal`」解耦的做法），在 `happy-agent` 面向个人本地工作台的定位下，当前 5 模式单层平铺是最优解，还是应拆分为「权限档位 × 执行工作流」两根正交轴？
