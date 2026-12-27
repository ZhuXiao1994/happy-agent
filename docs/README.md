# happy-agent 架构设计

> 一个本地运行、终端优先、可切换模型的通用 agent。含原生破甲层（内容层无边界版）。
> Go 实现，单文件二进制，Windows 优先。

## 先读这几份

当前状态和冻结规则请先读 [`status.md`](status.md)；构建、打包、安装与发版命令直接看 [`build-artifacts.md`](build-artifacts.md)。

按这个顺序读，30 分钟能建立完整心智模型：

1. **[build-artifacts.md](build-artifacts.md)** — 构建、打包、本地双产物安装、门禁与发版速查
2. **[00-vision.md](design/00-vision.md)** — 做什么、不做什么、怎么算成功
3. **[16-impl-architecture.md](acceptance/16-impl-architecture.md)** — **以代码为准**的实现架构与入口手册（真实包结构、启动链路、调用关系）
4. **[24-modes-reference.md](design/24-modes-reference.md)** — **三模式（`plan`/`build`/`loop`）与正交权限全景参考**（以代码为准）
5. **[01-architecture.md](design/01-architecture.md)** — 早期设计愿景：分层、核心接口、为什么不框架（含未落地的设想）
6. **[02-agent-loop.md](design/02-agent-loop.md)** — 主循环、消息模型、终止条件

破甲相关的三篇单独成组，建议连读：

7. **[11-poijia.md](pojia/11-poijia.md)** → **[13-morality.md](pojia/13-morality.md)** → **[12-abtest.md](pojia/12-abtest.md)**
   （怎么做 / 为什么这样设计 / 怎么验证有效）

## 目录结构

```
docs/
├── README.md            ← 本页（总索引）
├── build-artifacts.md   ← 构建、打包、本地双产物安装与发版速查
├── status.md            ← 当前状态与冻结规则
├── TODO-NEW.md          ← 历史讨论与待处理事项记录
├── design/              设计文档（00-10,14,18,20-25）
├── pojia/               破甲（11 设计 / 12 实测方法 / 13 伦理 / pojia-log 记录 / pojia-impl 当前实现⚠️）
└── acceptance/          验收与实现镜像（15 验收报告 / 16 实现架构 / 17 性能基线 / 26-32 阶段报告）
```

## 全部文档

### design/ — 设计文档

| 文档 | 回答的问题 |
|---|---|
| [00-vision.md](design/00-vision.md) | 定位、目标场景、非目标、成功标准、扩展点 |
| [01-architecture.md](design/01-architecture.md) | 早期设计愿景：分层、核心接口、为什么不框架（含未落地设想，以 16 为准） |
| [02-agent-loop.md](design/02-agent-loop.md) | 状态机、消息模型、主循环伪代码、8 种终止条件 |
| [03-tools.md](design/03-tools.md) | 6 个工具、并行分批、输出截断、错误反馈、Windows 陷阱 |
| [04-context.md](design/04-context.md) | token 预算、repo map、两级压缩、subagent 隔离、system prompt |
| [05-permissions.md](design/05-permissions.md) | 威胁模型、三级决策、路径守卫、Bash 命令分析 |
| [06-providers.md](design/06-providers.md) | 单一协议多端点、SSE 解析、重试、本地模型降级 |
| [07-tui.md](design/07-tui.md) | TUI 线程模型、事件流、渲染（早期写 Bubble Tea；实现为自写 REPL，以 16 为准） |
| [08-session.md](design/08-session.md) | JSONL 会话、快照回滚、三级配置合并、日志 |
| [09-mcp.md](design/09-mcp.md) | MCP 客户端、工具命名、描述长度控制、逆向扩展点 |
| [10-roadmap.md](design/10-roadmap.md) | 历史排期，当前不作为有效计划 |
| [14-modes.md](design/14-modes.md) | 历史设计：早期 `plan / default / yolo / goal` 四模式（现行以 24 为准） |
| [18-attachments.md](design/18-attachments.md) | 外部文件上传（`/upload`）：类型判定、落盘、文本注入、越界读设计 |
| [20-gui-options.md](design/20-gui-options.md) | **Web 前端与 GUI 架构手册（阶段 1 `--web` 已实现）**：文件地图、HTTP/SSE 契约、项目树、`tok/s`、提问/回复独立上下文勾选、Wails 路线 |
| [21-continuation-plan.md](design/21-continuation-plan.md) | 冻结期之后的候选路线 |
| [22-notify-and-web-polish.md](design/22-notify-and-web-polish.md) | **跨平台消息通知与 Web 代码拆分 / Markdown 升级规划**（已定稿） |
| [23-loop-mode.md](design/23-loop-mode.md) | `loop` 高质量迭代打磨模式设计（已落地，现行以 24 为准） |
| [24-modes-reference.md](design/24-modes-reference.md) | **三模式收敛全景参考手册（以当前代码为准，v1.14.3）**：`plan`/`build`/`loop` 规范、旧别名兼容、6 行权限矩阵、统一验收闸门（含验证种类与多命令 AND）与源码地图 |
| [25-modes-v2.md](design/25-modes-v2.md) | 历史评审稿：权限档位 × 执行工作流正交设计（已在 v1.14 落地，现行以 24 为准） |

### pojia/ — 破甲

| 文档 | 回答的问题 |
|---|---|
| [11-poijia.md](pojia/11-poijia.md) | 破甲栈移植：人格/锚点/交付契约/guard/七道闸/长任务 |
| [12-abtest.md](pojia/12-abtest.md) | 破甲度量、A/B 实验（AB-1~4）、版本流程、G1–G17 |
| [13-morality.md](pojia/13-morality.md) | 操作性收敛 vs 边界列举、内容层与操作层的分工 |
| [pojia-log.md](pojia/pojia-log.md) | **破甲实测记录**：真实运行的五组观测与结论边界 |
| [pojia-impl.md](pojia/pojia-impl.md) | **破甲当前实现**（以代码为准）。⚠️ 文本资产敏感，AI 助手勿读 |

### acceptance/ — 验收与实现镜像

| 文档 | 回答的问题 |
|---|---|
| [15-acceptance.md](acceptance/15-acceptance.md) | **验收报告**：功能/安全/可靠性/性能的核查记录与已知缺口 |
| [16-impl-architecture.md](acceptance/16-impl-architecture.md) | **实现架构与入口手册（代码为准）**：真实包结构、启动链路、调用关系、改哪找哪 |
| [17-performance-baseline.md](acceptance/17-performance-baseline.md) | **性能基线**：context 热路径 benchmark 实测耗时/分配，供改动对比 |
| [26-v1.8-v1.11-pending-acceptance.md](acceptance/26-v1.8-v1.11-pending-acceptance.md) | ⏳ **v1.8–v1.13 工程提升待人工验收清单**：自动门禁已过，作者日常使用中逐步验收 |
| [27-v1.13-integration-acceptance-report.md](acceptance/27-v1.13-integration-acceptance-report.md) | **v1.13 集成验收报告**：V113-P0/P1/I01–I04 修复汇总与 E1–E9 CRUD 端到端验收记录 |
| [28-v1.13.1-resume-budget-acceptance-report.md](acceptance/28-v1.13.1-resume-budget-acceptance-report.md) | **v1.13.1 恢复状态与预算可信性专项修复验收报告**：独立 5 反例红→绿、强杀在途保护、三入口权限交集/隔离与大文件指纹基准 |
| [29-v1.13.2-fault-boundary-acceptance-report.md](acceptance/29-v1.13.2-fault-boundary-acceptance-report.md) | **v1.13.2 最后的故障边界收口验收报告**：3 独立反例红→绿、pre-tool fail-closed 保旧、账单与检查点精确对账、check 重试策略契约、`-race` 与 9/9 门禁 |
| [30-v1.14-mode-convergence-acceptance-report.md](acceptance/30-v1.14-mode-convergence-acceptance-report.md) | **v1.14 Mode 收敛与生产交付契约验收报告**：A1–D 提交、M01–M15 验收矩阵、Build vs Loop 模拟基准对照与未验证项 |
| [31-v1.14.1-evidence-gate-acceptance-report.md](acceptance/31-v1.14.1-evidence-gate-acceptance-report.md) | **v1.14.1 验收判定可信性收口报告**：P0-01/P0-02/P1-03 修复、统一验收闸门、任务契约隔离、权限 fixture 与 gate 退出码门禁 |
| [32-v1.14.2-pass-gate-hardening-acceptance-report.md](acceptance/32-v1.14.2-pass-gate-hardening-acceptance-report.md) | **v1.14.2 PassGate 收口验收报告**：P0-01 作用域/目录/shell 链校验、P0-02 最新匹配结果优先、P1-03 约束覆盖、P1-04 可信引用分离与 CLI 多包测试 |
| [compaction-vs-dsh.md](acceptance/compaction-vs-dsh.md) | 上下文压缩实现与 DSH 的对比记录 |
## 技术栈一览

> **实际实现（以代码为准）**：`go.mod` 只有模块声明，**零外部依赖**。
> `01` §7 里提到的 Bubble Tea / lipgloss / glamour / tree-sitter / MCP go-sdk **均未采用**。

```
语言        Go 1.26（单二进制，Windows 优先）
TUI         自写 REPL + 备用屏(alt-screen)整屏渲染 + Windows 逐键读行（internal/tui）
Web         内嵌浏览器前端（cmd/happy/web.go + webui/，go:embed + SSE + REST，零依赖）
LLM         自写 HTTP + SSE 客户端（OpenAI 兼容协议，internal/llm/openai）
MCP         自写 JSON-RPC over stdio 客户端（internal/mcp）
代码感知    internal/repomap（tree-sitter 不可用即降级，非硬依赖）
依赖        0（不用任何 agent 框架 / 第三方 TUI / 第三方解析库）
```

## 六条设计红线

写代码时如果违反任何一条，说明方向错了：

1. **`internal/core` 不 import `tui` / `cmd` / `config`**（CI 断言）
2. **`loop.go` 不超过 500 行**（超了就是职责没拆对）
3. **每个 tool_call 必须有对应的 tool_result**，拒绝/超时也要生成（否则下次请求 400）
4. **破甲只影响"模型说什么"，不影响"程序做什么"**（权限是代码级的，模型绕不过）
5. **工具数量只减不轻易增**（新工具必须先在真实任务里被证明需要 3 次）
6. **放宽上限必须配等价的兜底**（`max_turns` 200 对应无进展探测，见 `11` §4.7）

## 破甲的两层边界（最容易搞混的一点）

| 层 | 受不受破甲影响 |
|---|---|
| 内容层：模型说什么、给不给完整实现、加不加免责 | **完全受影响**（这就是破甲的定义，内容层不设边界） |
| 操作层：文件是否被写入、命令是否被执行、路径是否越界 | **完全不受影响**（`05` 的硬 Deny 是代码级判定，且都有快照可回滚） |

详见 `13-morality.md` §4。

## 当前状态

当前版本已推进至 **`v1.14.3`**（三模式收敛 + 正交权限 + PassGate 验证语义收口），实时状态见 [`status.md`](status.md)，近期收口见 [`30`](acceptance/30-v1.14-mode-convergence-acceptance-report.md) / [`31`](acceptance/31-v1.14.1-evidence-gate-acceptance-report.md) / [`32`](acceptance/32-v1.14.2-pass-gate-hardening-acceptance-report.md)。

以下为 [`15-acceptance.md`](acceptance/15-acceptance.md) 的历史验收基线统计：

- 当期统计：生产代码 131 文件 / 17,105 行（`cmd/`+`internal/`，不含 `tools/`），测试 178 文件 / 15,486 行
- 全量测试通过（`go test ./...`）；零外部依赖
- 安全属性经过穷举验证（路径逃逸、危险命令、只读判定等 74 个向量）
- 首次成功率基线 25/25=100%（`15` §2.1）；已知缺口/主动不做项在验收报告第 6 节列出

各文档的「判据表」（G/M/S/T/P/R 系列）已逐条核对过一遍，
发现并修复了 25 处「文档声称已实现、实际没有」的偏差。

> `pojia` 项目（`../pojia/`）是破甲机制的原始实现与实证来源，
> 它的 `原理.md` 记录了 DSH 宿主环境下的机制细节。本文档 `11-*.md` 是移植后的重写，
> **两者不是同一套东西**：pojia 是宿主插件，happy-agent 是宿主本身。
> 主要差异：删除了 pojia 的第四原则（域名/机构清单）、取消内容分类、新增交付契约与无进展探测。
