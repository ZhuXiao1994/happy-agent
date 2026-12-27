# 24 · 运行模式（Mode）全景参考手册（以当前代码为准）

> **用途**：本文件是 `happy-agent` 当前 **3 个规范运行模式（`plan` / `build` / `loop`）**、旧别名兼容规则、正交权限矩阵及 PassGate 验收语义的单一权威参考文档，**严格以代码实际实现为准**（已核对至 `v1.14.4` / `cc2e55f`，当前项目整体状态见 [`../status.md`](../status.md)）。
>
> **目标读者**：供项目作者与其他 AI 模型快速审阅当前模式体系的设计意图、代码落地细节、模块交互边界及已知差异。
>
> **历史设计文档**：早期的四模式设计见 [14-modes.md](14-modes.md)；`loop` 立项见 [23-loop-mode.md](23-loop-mode.md)；`v1.14` 验收记录见 [30-v1.14-mode-convergence-acceptance-report.md](../acceptance/30-v1.14-mode-convergence-acceptance-report.md)；`v1.14.1` 收口见 [31-v1.14.1-evidence-gate-acceptance-report.md](../acceptance/31-v1.14.1-evidence-gate-acceptance-report.md)；`v1.14.2` 收口见 [32-v1.14.2-pass-gate-hardening-acceptance-report.md](../acceptance/32-v1.14.2-pass-gate-hardening-acceptance-report.md)。若旧文档与本文有出入，**以本文及代码为准**。

---

## 1. 设计理念与三模式收敛总览

`v1.14` 将对外主界面收拢为 **3 个正交、语义清晰的规范模式（`plan` / `build` / `loop`）**，并与独立权限控制（`Ask / Auto` × `Workspace / Global`）解耦：

| 规范模式 | 定位 | 暴露工具集 | 外层循环 / 复核机制 | 默认审批与边界 | 终止语义 |
|---|---|---|---|---|---|
| **`plan`** | 只读规划与调研，先出方案不动盘 | 只读过滤：`Read`/`Glob`/`Grep` + 只读 `Bash`（隐藏 `Write`/`Edit` 等） | 无（单次 `Session.Run`） | 强制 **`ReadOnly`**（覆盖已保存 `Auto`/`Global`，写操作与非只读命令硬拒且 0 弹窗） | 自然完成或通用终止条件 |
| **`build`** | 日常开发执行（学习、修复、CRUD），最快直通交付 | 全部工具 | **无**（单次 `Session.Run`，**0 次额外 Goal/Judge 调用**） | 使用当前保存的 `Ask`/`Auto` 与 `Workspace`/`Global` | 自然完成（`VerifyNone`，不冒充 Loop PASS） |
| **`loop`** | 生产交付级验证与迭代（Goal 契约 + Check + Judge） | 主会话全部工具；Judge 仅暴露受限只读工具（`Read`/`Glob`/`Grep`） | `RunResumableTask`：固定 `TaskSpec`（默认 `R1` + 约束）→ 主执行 → 可选 `--check` →（Check PASS 才调）独立 Judge → 定向修复 | 会话内切换保留当前 `Ask`/`Auto` 与边界；未显式指定审批直接启动 `--mode loop` 仍兼容默认 `Auto` | 显式四态 `PASS / FAIL / UNKNOWN / BLOCKED`，与 `StopReason` 分离（CLI 退出码 `0` 不代表 `PASS`，需看验证状态）；默认 **5 轮**（上限 **20 轮**），停滞自动收敛 |

### 旧模式与命令兼容映射（`internal/core/mode_v2.go`）

| 旧名称 | 映射后的规范模式 | 兼容行为 |
|---|---|---|
| `default` | `Build`（`Ask`） | 保持原询问审批行为 |
| `yolo` | `Build`（`Auto`） | 保持原工作区内自动放行行为 |
| `goal` | `Loop`（`legacyGoal=true`） | **不静默升级**：恢复旧 Goal 检查点或显式 `/mode goal` 时保留原有 `self` / `check` 语义，不强加额外 Judge |

- 切换模式（`Plan ↔ Build ↔ Loop`）**保留已保存的 `Approval` 与 `Boundary`**，绝不因切换 Mode 偷偷提权。
- 恢复检查点时区分「系统默认值」与「用户持久配置显式收紧」：`approval = "ask"` 或 `mode = "default"`/`"plan"` 会将旧 `auto` 检查点严格向下钳位为 `ask` / `read-only`；未显式覆盖时保留原授权，且与当前 `Boundary` 取交集。

---

## 2. 正交权限矩阵（Ask / Auto / Global / Plan）

`internal/perm/{pipeline.go,guard.go,command.go}` 实现的 6 行核心决策表：

| 操作类型 | `Ask` | `Auto` | `Full`（仅本会话） | `Plan` |
|---|---|---|---|---|
| 授权范围内的只读操作 | 直接通过 | 直接通过 | 直接通过 | 直接通过 |
| 工作区内修改文件（`Write`/`Edit`） | **询问**（`TierAutoApprovable`，支持「本目录允许」） | **自动通过** | **自动通过** | **拒绝**（0 弹窗） |
| 工作区内普通非只读 Bash | **询问**（`TierAutoApprovable`） | **自动通过** | **自动通过** | **拒绝**（0 弹窗） |
| `Global` 下工作区外写入（文件或 Bash） | **必须询问**（`TierMustApprove`） | **必须询问**（`TierMustApprove`） | **自动通过** | **拒绝**（0 弹窗） |
| 不可逆 / 敏感 / 副作用不确定命令、`EnvVarPaths`、MCP 外部工具 | **必须询问**（`TierMustApprove`） | **必须询问**（`TierMustApprove`） | **自动通过** | **拒绝**（0 弹窗） |
| 硬禁止命令、系统保护目录、`Workspace` 越界写 | **拒绝**（`TierHardDeny`） | **拒绝**（`TierHardDeny`） | **拒绝**（`TierHardDeny`） | **拒绝**（0 弹窗） |

- **「本目录允许」（`ChoiceAlwaysDir`）硬化**：通过 `g.resolve` 解析相对路径、符号链接与 Windows Junction，拒绝工作区外与系统保护目录，去重且**绝不豁免外部写、敏感命令、硬禁止与 Bash**。当前已授权目录通过 TUI `/perm` 与 Web `/api/state`（`grantedDirs`）可见。
- **单次非交互 CLI 安全红线**：`happy --mode build --approval ask "prompt"` 等单次非交互调用强制默认拒绝工作区写操作，绝不从管道 stdin 静默放行。
- **`Full`（完全自动）的边界声明**：`Full` 开启后会**绕过 `Auto` 原本必须人工审批的高风险操作**（`Global` 越界写、不可逆/敏感/副作用不确定命令、`EnvVarPaths`、MCP 外部工具）；硬禁止命令、系统保护目录、`Workspace` 越界写与 `Plan` 只读锁仍严格拒绝。TUI `/perm full` 与 Web 菜单切换不写入配置文件，但手工写入配置 / `HAPPY_APPROVAL=full` 或恢复未显式收紧的原 `Full` 检查点时仍会继续生效（恢复降权需显式传 `--approval ask` 或 `auto`）。不要把 `Full` 当作学习或生产默认档位；工具级 `Guard` 不是 OS 沙箱，不等价于操作系统隔离（显式 `Full` 授权也不能被混同为现有 `Ask`/`Auto` 约束）。

---

## 3. Loop 生产交付契约（`v1.14` 阶段 B & C）

```text
固定 TaskSpec（OriginalPrompt / Objective / 默认 R1 / 不可变约束 / ContractVersion）
                ↓
        主模型执行当前未完成事项
                ↓
        Check（若配置）：真实命令 / 绑定 CWD、退出码、日志引用、版本与磁盘指纹
          ├── FAIL → 直接反馈关键失败行回退修复（本轮 Judge 调用 = 0）
          ├── UNKNOWN / BLOCKED → 明确区分拒停/拒绝/取消/超时/权限阻塞
          └── PASS → Judge：核对 R1..Rn、约束、TEST_FILES_MODIFIED 与当前证据
                           ├── 有 MUST 缺陷（issues:）→ 定向修复
                           ├── 证据不足 / 缺必需程序化测试 → UNKNOWN / BLOCKED
                           └── 全部达标（即使有 optional: 建议）→ 立即 PASS 结束
```

### 关键机制

1. **目标契约与中途修订版本化（`internal/core/task_contract.go`）**：
   - 原始任务永远保留为必达项 `R1`；首个 `StageAwaitingModel` 落盘前即固化 `OriginalPrompt`、`Objective`、`R1`、`Constraints` 与 `ContractVersion`（并自动抽取提示中的“约束/不得/禁止”行）。
   - `RenderBrief` 在强制压缩时硬保留 `契约版本`、`原始目标`、`R1..Rn`、`C1..Cn`、`变更 vN`。
   - 恢复任务时追加目标/验收/约束会递增 `ContractVersion`，立即废止旧 `PASS`、旧检查缓存与旧 `GoalStatus`，强制重新验证。
2. **MUST 与 OPTIONAL 分离及扩展协议（`internal/core/loop_refine.go`）**：
   - `LoopReview` 支持 `verdict: PASS | REVISE | FAIL | UNKNOWN | BLOCKED`、`criteria:`、`issues:`（别名 `must_fix:`/`must:`）、`optional:`（别名 `suggestions:`/`nice_to_have:`）。
   - 必达项全部满足且仅剩 `optional:` 建议时立即返回 `PASS`（0 额外润色轮次）；非代码任务同理：实质逻辑缺陷/漏约束进 `issues:`，纯润色进 `optional:`。
   - `REVISE`/`FAIL` 但 `issues:` 为空时不会循环，也不会伪造 `PASS`（标为 `UNKNOWN`）。
3. **测试改动确定性审计（`internal/core/review_audit.go`）**：
   - `AuditTestFileChanges` 确定性扫描已修改/删除的测试源码与测试配置文件，检测删除、`t.Skip`/`@Disabled`/`.skip(` 等跳过标记、测试函数减少、断言减少及过滤配置新增；在 `RenderCriticEvidence` 中位于 Diff 之前高优先级注入 `TEST_FILES_MODIFIED` 审计段，由 Judge 独立判断合理性。
   - 正常新增回归测试标记为中性说明，绝不误判为失败。
4. **验证类型诚实区分与 Check 失败关键行保留**：
   - 无 `--check` 的审稿通过记录 `VerifyKind = "review-only"`，进度行明确显示「审查通过（未运行程序化检查）」。
   - `summarizeValidationOutput` 在失败时优先保留 `--- FAIL` / `FAIL:` / `panic:` / `undefined:` / `error:` 行（避免 `go test` 失败测试名被截断）。
5. **轮数与停滞收敛**：
   - 默认最大轮数 **5**（Web 快捷档 `×3 / ×5 / ×8`，上限 **20**）；受预算、墙钟时间（默认 20 分钟）与停滞规则共同约束。
   - 同一失败签名（来源 + 候选版本 + 归一化错误）连续出现 **2 轮** → 注入一次根因重分析指令；连续 **3 轮**仍无进展 → 以 `StopReason: "no-progress"` / `VerifyFail` 提前停止。
6. **统一验收闸门与程序化证据（`v1.14.1`–`v1.14.4`，`internal/core/pass_gate.go`）**：
   - Judge 自报 `verdict: PASS` 只是候选结论；进入 PASS 分支前由 `EvaluatePassGate` 做确定性校验：`issues` 非空、必达项/约束在 `criteria` 中为 FAIL/UNKNOWN/BLOCKED、重复 ID 状态冲突、非法/未解析条目、逐项覆盖缺项、或缺少当前版本真实执行证据时，一律依据实际证据降级，**不允许丢弃问题**。
   - 新版证据协议（`TaskSpec.EvidenceProtocol >= 2`）要求 `R1..Rn`、`C1..Cn` 在 criteria 中逐项覆盖；仅存在不可变约束时不得借空 criteria 跳过评价；程序事实证据（`Evidence`）与模型自报引用（`ClaimedRefs`）严格分离，模型引用绝不覆盖真实日志。
   - **结构化验证要求（`v1.14.2`–`v1.14.4`）**：`VerificationRequirement` 显式区分验证种类（`Kind`: `test` / `build` / `check` / `unknown`），严禁构建或静态检查冒充测试；`AcceptanceItem.Requirements` 保存同一验收项中的全部并列显式命令并逐条 AND 校验（旧 `Requirement` 字段保留兼容并自动回填）；匹配命令/CWD/作用域时只取最新有效记录，不越过新失败回退旧绿灯；遇 `OR` 连接词、shell 控制链或未知种类时一律 fail closed 为 `UNKNOWN`。通用全量测试要求（含“全部/全量/all/full suite”等语义）标记 `Scope=["@all"]`：Go 命令强制覆盖 `./...`，非 Go 命令无法证明全量覆盖时 fail closed 为 `UNKNOWN`（普通局部通用测试义务仍保留局部作用域）。纯文档/方案类 review-only 任务在具备可核查内容证据时仍可 PASS。
   - 旧检查点缺省 `EvidenceProtocol=0`，只做防矛盾校验，**不静默升级**为新版证据级 PASS。
7. **任务契约生命周期隔离（`v1.14.1`，P1-03）**：
   - 同一 Session 中，新 `TaskID` 会初始化独立的 `TaskSpec`、`ReviewHistory` 与任务级验证状态（`EvidenceLedger` 重建并绑定新任务）；普通对话历史与权限配置保持不变。
   - 同 `TaskID` 的续跑/修订（`ResumeFrom`）保留原始契约与 `ContractVersion`；完成任务的审稿历史仅供查看，不注入新任务的必达清单。`CaptureUserPrompt` 只在锁定原始目标时抽取约束/验收，合成修复/修订提示不会污染契约。

---

## 4. 多端入口对照

| 入口 | 模式与权限控制 | Loop 参数与检查点恢复 |
|---|---|---|
| **配置文件**（`~/.happy/config.toml` / `<ws>/.happy/settings.toml`） | `mode = "plan\|build\|loop"`（兼容 `default/yolo/goal`），`approval = "ask\|auto\|read-only"` | `[modes.loop]\nmax_rounds = 5\nmax_minutes = 20` |
| **环境变量** | `HAPPY_MODE`、`HAPPY_APPROVAL` | — |
| **CLI 参数** | `happy --mode plan\|build\|loop`（兼容 `--plan`/`--yolo`/`default`/`goal`），`--approval read-only\|ask\|auto\|full` | `--check "<cmd>"`、`--check-retry repeatable\|manual-confirm`、`--resume-task [id\|path]`（支持 `--allow-drift`/`--force-resume`/`--confirm-check-retry`/`--confirm-budget`） |
| **TUI 命令** | `/mode` 展示 3 项（`plan`/`build`/`loop`），保留前缀兼容 `p/b/l/d/y/g`；`/perm [workspace\|global\|ask\|auto\|full]` 显示或切换边界与审批并列出已授权目录（只读请用 `/mode plan`，REPL 未实现 `/perm read-only`）；状态栏展示 `·询问`/`·自动`/`·完全自动`/`·只读` | `/mode loop [N] [焦点]`、`/resume-task` |
| **Web 前端** | 底部 3 枚模式按钮 `Plan / Build / Loop`；统一 `#perm-btn` 弹出双段菜单（Boundary + Approval + Plan 只读提示 + 已授权目录） | `#loop-menu` 快捷档 `×3 / ×5 / ×8`、自定义 `1–20`、`--check` 配置；`POST /api/approval`、`POST /api/checkpoint/resume`（含目标修订字段） |

---

## 5. 核心源码地图

| 职责 | 文件路径 | 关键符号 |
|---|---|---|
| 核心循环与 `PlanMode` 工具过滤 | `internal/core/loop.go` | `LoopConfig.PlanMode`, `Session.Run`（460/500 行） |
| 三模式收敛与兼容映射 | `internal/core/mode_v2.go` | `CanonicalMode`, `ExpandModePreset`, `ResolveModeTransition` |
| 目标契约与修订版本化 | `internal/core/task_contract.go` | `AcceptanceItem`（`Verification`/`Status`/`EvidenceRef`）, `GoalRevision`, `NormalizeTaskSpec`, `ApplyGoalRevision` |
| 统一验收闸门（一致性/覆盖/程序证据） | `internal/core/pass_gate.go` | `EvaluatePassGate`, `parseCriteriaEntry`, `parseVerificationRequirements`, `selectProgrammaticEvidence`, `commandMatchesRequirement` |
| 审稿协议、Prompt 与非检查点循环 | `internal/core/loop_refine.go` | `LoopReview`, `ParseLoopReview`, `RunLoopRefine`, `loopCriticSystemPrompt` |
| 测试改动审计与停滞收敛 | `internal/core/review_audit.go` | `AuditTestFileChanges`, `FormatTestAuditSection`, `AdvanceStagnation` |
| 可恢复任务检查点状态机 | `internal/core/checkpoint.go`, `checkpoint_persist.go` | `DurableCheckpoint`, `RunResumableTask` |
| 证据账本与验证摘要 | `internal/core/evidence.go` | `EvidenceLedger`, `RenderBrief`, `RenderCriticEvidence`, `summarizeValidationOutput` |
| 权限矩阵与目录授权硬化 | `internal/perm/{pipeline.go,guard.go,command.go}` | `ApprovalLevel`, `GrantDir`, `GrantedDirs`, `HasUncertainSideEffect` |
| CLI / TUI / Web 接线 | `cmd/happy/{main.go,live.go,task_runner.go,web_host.go,web_providers.go}` | `resolveResumePermission`, `handleApproval`, `handleCheckpointResume` |
| Web UI 前端 | `cmd/happy/webui/{index.html,assets/js/{composer,stream,state,main,i18n}.js,assets/css/composer.css}` | `#mode-seg`, `#perm-menu`, `#loop-menu` |

---

## 6. 剩余已知缺口与后续可选方向

1. **`plan` 模式显式 System Prompt 引导**：当前依赖工具过滤 + 权限硬拒保证只读，尚未追加轻量规划提示词。
2. **CLI 显式 `--loop-rounds`  flag**：当前 CLI 读配置 `modes.loop.max_rounds`（默认 5），TUI `/mode loop N` 与 Web `#loop-menu` 支持按次修改。
3. **Web 端检查点续跑与 `loopFocus` 弹窗可视化**：后端 API 已就绪，前端可按实际需求补充可视化面板。
4. **真实付费模型统计评测尚未完成**：`v1.14` 对照基准以模拟模型 + 真实 Go 工程为主；[`30` §4.1](../acceptance/30-v1.14-mode-convergence-acceptance-report.md#41-真实低成本模型小样本实测用户授权) 已记录 1 组用户授权的真实 OpenKodo 低成本小样本实测，但尚不足以代表多供应商/多任务的成功率或成本统计，完整统计评测须在用户明确授权后单独执行。
