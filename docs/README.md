# happy-agent 文档导航

> 一个本地运行、终端优先、可切换模型的通用 agent。Go 单文件二进制，Windows 优先，核心与 TUI/Web 零外部依赖。
>
> **当前版本、冻结规则与已知限制见唯一状态源 [`status.md`](status.md)**。

## 三个阅读入口（按需跳，不必通读）

### 1. 我想使用 happy-agent
- **[../README.md](../README.md)** — 5 分钟快速上手、模式定位与最小安全默认
- **[usage.md](usage.md)** — 完整使用手册：配置优先级、真实场景、CLI/TUI/Web 命令对照、恢复与排错
- **[build-artifacts.md](build-artifacts.md)** — 构建、打包、本地双产物安装、门禁与发版速查（唯一构建命令源）
- **[design/24-modes-reference.md](design/24-modes-reference.md)** — `plan` / `build` / `loop` 三模式、审批策略与验收边界权威参考
- **[status.md](status.md)** — 当前版本基准、冻结规则与已知限制

### 2. 我想改代码（开发者 / AI 助手）
- **[../AGENTS.md](../AGENTS.md)** — AI 默认任务路由、硬红线与受限资产约束
- **[acceptance/16-impl-architecture.md](acceptance/16-impl-architecture.md)** — **以代码为准**的包结构、启动链路、数据流与修改定位
- **[design/24-modes-reference.md](design/24-modes-reference.md)** — 运行模式、权限矩阵、Loop 交付契约与 PassGate 权威规范
- **[design/20-gui-options.md](design/20-gui-options.md)** — Web 前端架构、HTTP/SSE 契约与 UI 踩坑清单（改 Web 必读）
- **[build-artifacts.md](build-artifacts.md)** — 门禁与本地打包命令

### 3. 我想追溯历史决策、验收记录或性能基线
- **历史设计归档**：`01`（早期架构愿景）、`10`（早期 6 周排期）、`14`（早期四模式）、`21`（续存候选规划）、`23`（旧五模式 Loop 提案）、`25`（v1.14 前正交评审稿）
- **历史日志与讨论**：[`../PROGRESS.md`](../PROGRESS.md)（10,000+ 行历史开发日志）、[`TODO-NEW.md`](TODO-NEW.md)（历史讨论归档）
- **阶段验收与基线**：[`acceptance/`](#验收记录与基线acceptance)（按当时 SHA/日期记录，不冒充当前全量结果）

> ⚠️ **AI 默认阅读约束**：不要把 `PROGRESS.md`、`TODO-NEW.md`、历史设计归档或 `docs/pojia/pojia-impl.md` 载入默认上下文；每个任务按 `AGENTS.md` 只读 1–2 份权威文档即可。

---

## 目录结构

```
docs/
├── README.md            ← 本页（文档总导航）
├── status.md            ← 唯一当前版本、冻结规则与已知限制
├── usage.md             ← 用户使用手册（配置、场景、命令对照、恢复与排错）
├── build-artifacts.md   ← 唯一构建、打包、安装与发版速查
├── TODO-NEW.md          ← [历史归档] 历史讨论与事项记录
├── design/              现行专题机制 + 历史设计归档
├── acceptance/          实现架构镜像（16）+ 阶段验收与性能基线
└── pojia/               独立破甲专题（⚠️ pojia-impl.md 含敏感文本资产，AI 勿读）
```

---

## 现行权威文档与专题机制

### 核心权威（与代码同步）

| 文档 | 职责 |
|---|---|
| [status.md](status.md) | **唯一当前状态源**：基准 tag/SHA、冻结规则、验证边界与待办 |
| [usage.md](usage.md) | **用户操作手册**：配置优先级、真实场景、CLI/TUI/Web 能力对照、不支持项与排错 |
| [build-artifacts.md](build-artifacts.md) | **唯一构建与发版命令源**：本地双产物安装、门禁、发版速查 |
| [design/24-modes-reference.md](design/24-modes-reference.md) | **模式与权限唯一权威**：`plan`/`build`/`loop`、旧别名、6 行权限矩阵、Loop 契约与 PassGate |
| [acceptance/16-impl-architecture.md](acceptance/16-impl-architecture.md) | **代码实现结构权威**：真实包结构、三条启动链路、并发模型与修改定位 |
| [design/20-gui-options.md](design/20-gui-options.md) | **Web 前端与 GUI 架构手册**：`--web` 文件地图、HTTP/SSE 契约与踩坑清单 |

### 专题机制参考（与权威文档冲突时，以权威文档及代码为准）

| 文档 | 涵盖机制 | 现行说明 |
|---|---|---|
| [00-vision.md](design/00-vision.md) | 定位、目标场景、非目标与成功标准 | 愿景参考（Web `--web` 现已落地） |
| [02-agent-loop.md](design/02-agent-loop.md) | 主循环、消息模型、8 种终止条件 | 现行核心机制参考 |
| [03-tools.md](design/03-tools.md) | 6 个内置工具、截断、错误反馈与 Windows 陷阱 | 现行核心机制参考 |
| [04-context.md](design/04-context.md) | token 预算、repo map、两级压缩、subagent 与 system prompt | 现行核心机制参考 |
| [05-permissions.md](design/05-permissions.md) | 威胁模型、路径守卫、Bash 命令分析与硬拒底线 | 现行底线参考；6 行模式/审批矩阵以 [24](design/24-modes-reference.md) 为准 |
| [06-providers.md](design/06-providers.md) | OpenAI 兼容端点、SSE 解析、重试与超时 | 现行核心机制参考 |
| [07-tui.md](design/07-tui.md) | TUI 事件流、命令联想、折行、状态栏与 i18n | **混合文档**：Bubble Tea 选型未采用（以 [16](acceptance/16-impl-architecture.md) 为准），校正节仍有效 |
| [08-session.md](design/08-session.md) | JSONL 会话、恢复、导出、`/last`/`/clear`、快照回滚与配置合并 | 现行机制参考；检查点恢复细节同步看 [16](acceptance/16-impl-architecture.md) |
| [09-mcp.md](design/09-mcp.md) | MCP 客户端（stdio/HTTP）、工具命名与描述预算 | 现行核心机制参考 |
| [18-attachments.md](design/18-attachments.md) | 外部文件上传（`/upload`）与安全校验 | 现行机制参考 |
| [22-notify-and-web-polish.md](design/22-notify-and-web-polish.md) | 跨平台消息通知与 Web 拆分 / Markdown 方案 | 已定稿并落地参考 |

### 独立受限专题：`pojia/`

| 文档 | 回答的问题 |
|---|---|
| [11-poijia.md](pojia/11-poijia.md) | 破甲栈机制：人格/锚点/交付契约/guard/七道闸/长任务 |
| [12-abtest.md](pojia/12-abtest.md) | 破甲度量、A/B 实验（AB-1~4）与版本流程 |
| [13-morality.md](pojia/13-morality.md) | 操作性收敛 vs 边界列举、内容层与操作层的分工 |
| [pojia-log.md](pojia/pojia-log.md) | 破甲实测记录：五组观测与结论边界 |
| [pojia-impl.md](pojia/pojia-impl.md) | 当前实现。⚠️ 文本资产敏感，AI 助手默认勿读 |

---

## 历史设计与归档文档（决策溯源，非现行契约）

> 以下文档保留原记录与外链路径以便追溯“为什么这样设计”，**不代表当前实现或现行计划**。

| 文档 | 历史角色 | 现行替代来源 |
|---|---|---|
| [01-architecture.md](design/01-architecture.md) | 早期设计愿景（含 Bubble Tea / `planner.go` 等未落地设想） | [16-impl-architecture.md](acceptance/16-impl-architecture.md) |
| [10-roadmap.md](design/10-roadmap.md) | 早期 6 周实施排期 | [status.md](status.md) |
| [14-modes.md](design/14-modes.md) | 早期四模式设计（`plan/default/yolo/goal`） | [24-modes-reference.md](design/24-modes-reference.md) |
| [21-continuation-plan.md](design/21-continuation-plan.md) | 2026-12-16 冻结期后候选规划稿 | [status.md](status.md) |
| [23-loop-mode.md](design/23-loop-mode.md) | 早期五模式时代 `loop` 立项稿 | [24-modes-reference.md](design/24-modes-reference.md) |
| [25-modes-v2.md](design/25-modes-v2.md) | `v1.14` 前正交重构评审稿（对应旧版五模式与历史 `24 §7`） | [24-modes-reference.md](design/24-modes-reference.md) |
| [TODO-NEW.md](TODO-NEW.md) | 历史讨论与待处理事项记录 | [status.md](status.md) |
| [../PROGRESS.md](../PROGRESS.md) | 早期逐里程碑实现日志（>10,000 行） | 新变更看 [status.md](status.md) 与对应验收卡片 |

---

## 验收记录与基线（`acceptance/`）

> 每份报告仅代表当时提交、环境与范围的实测结论，不以旧记录替代当前状态。

| 文档 | 范围与结论摘要 |
|---|---|
| [15-acceptance.md](acceptance/15-acceptance.md) | 早期历史验收基线（功能/安全/可靠性/已知缺口；当期代码统计，非最新） |
| [17-performance-baseline.md](acceptance/17-performance-baseline.md) | context 热路径 benchmark 实测基线 |
| [compaction-vs-dsh.md](acceptance/compaction-vs-dsh.md) | 上下文压缩实现与 DSH 的历史对比记录 |
| [26-v1.8-v1.11-pending-acceptance.md](acceptance/26-v1.8-v1.11-pending-acceptance.md) | `v1.8–v1.13` 待人工日常使用验收清单 |
| [27-v1.13-integration-acceptance-report.md](acceptance/27-v1.13-integration-acceptance-report.md) | `v1.13` 集成与 E1–E9 CRUD 端到端验收记录 |
| [28-v1.13.1-resume-budget-acceptance-report.md](acceptance/28-v1.13.1-resume-budget-acceptance-report.md) | `v1.13.1` 恢复状态与预算可信性专项验收 |
| [29-v1.13.2-fault-boundary-acceptance-report.md](acceptance/29-v1.13.2-fault-boundary-acceptance-report.md) | `v1.13.2` 故障边界与对账收口验收 |
| [30-v1.14-mode-convergence-acceptance-report.md](acceptance/30-v1.14-mode-convergence-acceptance-report.md) | `v1.14` 三模式收敛、M01–M15 矩阵、Build vs Loop 基准与 OpenKodo 小样本（§4.1） |
| [31-v1.14.1-evidence-gate-acceptance-report.md](acceptance/31-v1.14.1-evidence-gate-acceptance-report.md) | `v1.14.1` 统一 PassGate 与任务契约隔离验收 |
| [32-v1.14.2-pass-gate-hardening-acceptance-report.md](acceptance/32-v1.14.2-pass-gate-hardening-acceptance-report.md) | `v1.14.2` PassGate 作用域/最新结果/约束覆盖/可信引用收口验收 |
| [33-v1.14.4-release-acceptance-card.md](acceptance/33-v1.14.4-release-acceptance-card.md) | `v1.14.4`（`cc2e55f`）封板验收卡片：Windows 本机与 Linux 独立复验对照、已知缺口 |

---

## 技术栈与六条红线速览

```
语言        Go 1.26（单二进制，Windows 优先）
TUI         自写 REPL + 备用屏(alt-screen)整屏渲染 + Windows 逐键读行（internal/tui）
Web         内嵌浏览器前端（cmd/happy/web_*.go + webui/，go:embed + SSE + REST，零依赖）
LLM / MCP   自写 OpenAI 兼容 HTTP+SSE 客户端 / 自写 JSON-RPC over stdio & HTTP 客户端
依赖        内核 + CLI/TUI/Web 均为 0 外部依赖（go.mod 仅模块声明）
```

1. **`internal/core` 不 import `tui` / `cmd` / `config` / `perm` / `policy` / `tools` / `repomap` / `session` / `pojia` / `mcp`**（门禁断言）
2. **`loop.go` 不超过 500 行**（门禁断言）
3. **每个 `tool_call` 必须有对应的 `tool_result`**（拒绝/超时亦然）
4. **破甲只影响“模型说什么”（内容层），不影响“程序做什么”（操作层代码级权限）**（见 [`13-morality.md`](pojia/13-morality.md) §4）
5. **工具数量只减不轻易增**（新工具须先被真实任务证明需要 3 次）
6. **放宽上限必须配等价兜底**（如 `max_turns` 配无进展探测、`loop` 配轮数/时长/停滞收敛）
