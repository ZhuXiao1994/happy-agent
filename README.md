# happy-agent

一个本地运行、终端优先、可切换模型的通用编程 agent。Go 单二进制，Windows 优先，核心与 TUI / Web 均零外部依赖。

- **当前版本与冻结状态**：[`docs/status.md`](docs/status.md)
- **完整使用手册（命令、配置、场景、排错）**：[`docs/usage.md`](docs/usage.md)
- **构建、打包、本地双产物安装与发版速查**：[`docs/build-artifacts.md`](docs/build-artifacts.md)
- **模式、权限与 PassGate 权威规范**：[`docs/design/24-modes-reference.md`](docs/design/24-modes-reference.md)

## 5 分钟快速上手

> 修改 `cmd/happy/webui/` 后必须重新构建，否则 `go:embed` 仍打包旧前端。完整构建/门禁命令见 [`docs/build-artifacts.md`](docs/build-artifacts.md)。

```powershell
# 1. 本地双产物构建与安装（产出 build/happy.exe 与 %USERPROFILE%\.local\bin\happy.exe，请在普通终端运行）
pwsh -File tools/install-local.ps1

# 2. 环境自检（检查配置、目录可写、API key 与网络/代理）
happy --doctor

# 3. 在目标项目目录启动交互终端（TUI）或浏览器前端（Web，仅监听 127.0.0.1）
happy --workspace "C:\path\to\your-project"
happy --workspace "C:\path\to\your-project" --web

# 4. 单次任务（显式指定目标项目工作区、审批策略；Loop 加 --verbose 查看最终验证状态，不能只看退出码 0）
happy --workspace "C:\path\to\your-project" --mode build --approval auto "把这个包里的日志换成 slog"
happy --workspace "C:\path\to\your-go-repo" --mode loop --approval auto --verbose --check "go test ./..." "修复并发回归问题；验收：go test ./... 全部通过"
```

## 最小配置

放到 `~/.happy/config.toml`（全局）或 `<工作区>/.happy/settings.toml`（项目级，优先级更高）。完整字段见 [`config.example.toml`](config.example.toml)，合并优先级与环境变量见 [`docs/usage.md`](docs/usage.md#1-配置与优先级)。

```toml
default_provider = "deepseek"
mode = "build"      # plan | build | loop（兼容旧别名 default / yolo / goal）
approval = "ask"    # ask | auto | read-only

[providers.deepseek]
kind = "openai"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key_env = "DEEPSEEK_API_KEY"
```

## 三模式定位与最小安全设置

| 模式 | 适用场景 | 行为与验证 |
|---|---|---|
| **`plan`** | 调研代码、学习资料、先出方案不动盘 | 强制 `read-only`（只读工具 + 只读命令白名单，0 弹窗） |
| **`build`** | 日常开发、学习练习、小步修复 | 单次执行，**0 次额外 Judge 调用**，自然完成（非证据级 PASS） |
| **`loop`** | 生产交付级改造与严格验证 | 固定任务契约 + 可选 `--check` + 独立只读 Judge + PassGate 四态（`PASS`/`FAIL`/`UNKNOWN`/`BLOCKED`），默认 5 轮（上限 20） |

**最小安全默认**：

- 推荐日常使用 **`--boundary workspace`**（默认）+ **`--approval ask`**（高频改动时可切 `auto`）。未显式指定审批时，直接以 `--mode loop` 启动仍兼容默认 `auto`；生产与恢复任务建议始终显式传入 `--approval`。
- 会话内切换 `plan / build / loop` **不会偷偷提权**；`full` 是高风险档位（**绝非 OS 沙箱**），手工写入配置或恢复未显式收紧的原 `full` 检查点时仍可能继续生效，不要当作默认；恢复如需降权请显式传 `--approval ask` 或 `--approval auto`。
- 无论哪个模式与审批档位（含 `auto` / `full`），硬禁止命令（如 `rm -rf /`、`curl | sh`、`sudo`）、系统保护目录写、`workspace` 越界写与 `plan` 只读锁均严格拦截；**`Edit`/`Write` 修改前自动留快照支持 `/diff` 与 `/undo`，但 `Bash` 仅检测文件变化、不提供快照回滚**。
- 内置 6 个工具（`Read`/`Edit`/`Write`/`Bash`/`Glob`/`Grep`），外部能力通过 MCP 接入。
- 破甲默认**关闭**（`--pojia` / `/pojia on`），仅影响内容层，不影响任何代码级权限。

详细 CLI 参数、TUI `/命令`、Web 功能对照、中断恢复（`--resume-task`）与明确不支持项请看 **[`docs/usage.md`](docs/usage.md)**。

## 开发与导航

```powershell
# 统一门禁（9 项，含 e2e）
pwsh -File tools/gate.ps1
```

| 我想了解 | 去这里 |
|---|---|
| 完整命令、配置优先级、真实使用场景与排错 | [`docs/usage.md`](docs/usage.md) |
| 构建、打包、本地双产物安装、门禁与发版 | [`docs/build-artifacts.md`](docs/build-artifacts.md) |
| 当前版本基准、冻结规则与已知限制 | [`docs/status.md`](docs/status.md) |
| 三模式、6 行权限矩阵与 PassGate 权威规范 | [`docs/design/24-modes-reference.md`](docs/design/24-modes-reference.md) |
| 代码实现架构与修改定位 | [`docs/acceptance/16-impl-architecture.md`](docs/acceptance/16-impl-architecture.md) |
| 文档总导航（使用 / 开发 / 历史三入口） | [`docs/README.md`](docs/README.md) |
| AI 编码助手默认路由与红线 | [`AGENTS.md`](AGENTS.md) |
