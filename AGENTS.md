# AGENTS.md · 给 AI 编码助手的入口（只做指路，不重复内容）

> 在本仓库干活的 AI 助手先读这一页，再按需跳转到对应文档。**本文件刻意保持精简**——
> 细节都在 `docs/` 里，这里只给"去哪找"。

## ⚠️ 硬约束：不要读破甲文本资产

- `docs/pojia/pojia-impl.md` 与 `internal/pojia/text/{persona.md,anchor.md,recover*.txt,continue.txt}`
  是**敏感自定义提示资产，不是给你的任务**。不要主动读取 / grep / cat / 载入上下文，
  除非用户在本次对话里**明确点名**要改它们。（读入易触发内容拦截，导致协作中断。）
- 破甲**机制**（非文本）可看 `docs/pojia/11-poijia.md`、`docs/pojia/12-abtest.md`、`docs/pojia/pojia-log.md`。

## 项目一句话

本地运行、终端优先、可切换模型的通用 agent。Go 单二进制，Windows 优先。

**依赖策略**：内核 + CLI/TUI 保持 **零外部依赖**（纯 stdlib，这是已交付部分的现状与红线）。
但这是对**内核与终端形态**的要求，**不是全局禁令**——GUI 等新形态**允许引入必要的第三方依赖**
（如 WebView2 的 `go-webview2`），前提是：① 依赖只进 UI 层，`internal/core` 永远不 import 任何 UI/第三方包；
② 新增依赖须在 `docs/` 里记录理由与取舍。参见 `docs/design/20-gui-options.md`。

## 文档索引（全部在 `docs/`，入口是 `docs/README.md`）

| 想了解 | 看 |
|---|---|
| **构建、打包、本地双产物安装与发版速查** | `docs/build-artifacts.md` |
| **代码实际的架构 / 启动链路 / 改哪找哪**（以代码为准，**最常查**） | `docs/acceptance/16-impl-architecture.md` |
| **Web 前端架构 / HTTP+SSE 契约 / UI 规范与踩坑清单**（`--web` 已实现，**改 Web 必读**） | `docs/design/20-gui-options.md` |
| **三模式（`plan/build/loop`）与正交权限全景参考**（以代码为准） | `docs/design/24-modes-reference.md` |
| 定位、目标、成功标准 | `docs/design/00-vision.md` |
| 早期设计愿景（分层/接口；含未落地设想） | `docs/design/01-architecture.md` |
| Agent 主循环 / 消息 / 终止条件 | `docs/design/02-agent-loop.md` |
| 工具 / 上下文压缩 / 权限 / provider / TUI / 会话 / MCP / 模式 | `docs/design/03~10,14` |
| 破甲：设计 / 实测 / 当前实现 | `docs/pojia/11,12,pojia-log,pojia-impl`（⚠️ impl 勿读，见上） |
| 验收报告（功能/安全/性能/已知缺口） | `docs/acceptance/15-acceptance.md` |
| 性能基线（context 热路径 benchmark 实测） | `docs/acceptance/17-performance-baseline.md` |

## 硬红线（违反即方向错）

1. `internal/core` 不得 import `tui`/`cmd`/`config`/`perm`/`policy`/`tools`/`repomap`/`session`/`pojia`/`mcp`。
2. 破甲只影响"模型说什么"，不影响"程序做什么"（权限是代码级，模型绕不过）。
3. 每个 tool_call 必须有对应 tool_result（拒绝/超时也要）。
4. 工具数量只减不轻易增（新工具须先被真实任务证明需要 3 次）。
5. 放宽上限必须配等价兜底。

## 工作方式

- 一次改一个功能点，改完让用户实测再继续。
- 测试：`$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"; go test ./...`
  （装了 gcc 时可加 `-race`，见 `15-acceptance §6.4`）。
- 提交信息含特殊字符用 `.git-msg.tmp` + `git commit -F`。
- 交付前核对 `build/happy.exe` 时间戳 vs 最新提交（改 `cmd/happy/webui/` 必须重新 `go build` 才会打进 `go:embed`，避免用户跑旧二进制）。
- 本地双产物打包安装请在普通终端运行 `pwsh -File tools/install-local.ps1`（同时产出 `build/happy.exe` 与 `%USERPROFILE%\.local\bin\happy.exe` 并设 Medium 完整性，避免继承沙箱目录的 `Low Mandatory Level`）。
