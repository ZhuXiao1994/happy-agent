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

## 任务路由（按任务只读 1–2 份文档，禁止默认遍历全库）

> 检索预算：每个任务默认只读 2–3 份相关文档；**不要默认加载 `PROGRESS.md`、`docs/TODO-NEW.md` 或历史设计稿（`01/10/14/21/23/25`）**，仅在需要追溯历史决策时按需查阅。完整索引见 `docs/README.md`。

| 任务类型 | 先读文档 | 再定向查源码 / 测试 |
|---|---|---|
| 当前版本、冻结规则、待办 | `docs/status.md` | — |
| 运行模式、权限与路径边界 | `docs/design/24-modes-reference.md` | `internal/core/mode_v2.go`、`internal/perm/pipeline.go` 与权限矩阵测试 |
| Loop 交付假 PASS / PassGate | `docs/design/24-modes-reference.md` | `internal/core/pass_gate.go`（先跑独立回归复现，再定向读实现） |
| 会话恢复、检查点、压缩 | `docs/acceptance/16-impl-architecture.md` + `docs/design/08-session.md`（§1.5） | `internal/core/checkpoint*.go`、`cmd/happy/task_runner.go` 与 CLI 恢复测试 |
| Web / TUI 界面问题 | `docs/design/20-gui-options.md`（Web）或 `docs/acceptance/16-impl-architecture.md`（TUI §2） | 对应入口与前端元素 ID，不读早期 Bubble Tea / GUI 愿景 |
| 构建、双产物安装、门禁与发版 | `docs/build-artifacts.md` | `tools/gate.ps1`、`tools/install-local.ps1`（不必读 `PROGRESS.md`） |
| 破甲机制（非文本资产） | `docs/pojia/11-poijia.md` / `12-abtest.md` / `pojia-log.md` | ⚠️ 禁读 `pojia-impl.md` 与 `internal/pojia/text/*` |
| 追溯历史决策或阶段验收 | `docs/README.md` 历史区对应归档/验收报告 | 默认不进上下文，按需点查 |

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
