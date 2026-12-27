# happy-agent

一个本地运行的命令行编程 agent。Go 实现，单二进制，Windows 优先。

## 快速开始

> **完整构建、打包、本地双产物安装与发版速查**见 [`docs/build-artifacts.md`](docs/build-artifacts.md)。
> 修改 `cmd/happy/webui/` 后必须重新构建，否则 `go:embed` 仍打包旧前端。

```powershell
# 推荐：本地双产物构建与安装（同时产出 build/happy.exe 与 %USERPROFILE%\.local\bin\happy.exe，请在普通终端运行）
pwsh -File tools/install-local.ps1

# 仅构建仓库内产物
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go build -o build/happy.exe ./cmd/happy

# 检查环境
.\build\happy.exe --doctor

# 交互模式（终端 TUI）
.\build\happy.exe

# 交互模式（浏览器 Web 前端）
.\build\happy.exe --web
# 或：.\build\happy.exe web   /   .\build\happy.exe --web=7788

# 单次任务
.\build\happy.exe "把这个包里的日志换成 slog"
```

## 配置

`~/.happy/config.toml`（用户级）或 `<工作区>/.happy/settings.toml`（项目级），完整示例见 [`config.example.toml`](config.example.toml)：

```toml
default_provider = "commandcode"
mode = "build"         # plan | build | loop（兼容旧别名 default/yolo/goal）
approval = "ask"       # ask | auto | read-only

[providers.commandcode]
kind = "openai"
base_url = "https://api.commandcode.ai/provider/v1"
model = "deepseek/deepseek-v4.1-flash"
api_key_env = "COMMANDCODE_KEY"      # 推荐：key 不进文件

[providers.deepseek]
kind = "openai"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key_env = "DEEPSEEK_API_KEY"

[modes.loop]
max_rounds = 5
max_minutes = 20

# 可选：按角色指定模型（main / explore / summarizer / judge）
# [roles.judge]
# provider = "deepseek"
# model = "deepseek-chat"
# thinking = "medium"

# MCP servers（可选）
[[mcp.servers]]
name = "filesystem"
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "."]
enabled = false
```

## 命令行参数

| 参数 | 作用 |
|---|---|
| `happy` | 交互模式（欢迎页 + REPL） |
| `happy --web` / `happy web` | 启动浏览器 Web 前端（支持 `--web=<port>`、`--no-browser`；仅监听 `127.0.0.1`，含项目树、`Plan/Build/Loop` 三模式、统一权限菜单、`tok/s` 速度、暖白/曜石/星夜三主题、每条提问与回复独立勾选参与上下文） |
| `happy "任务"` | 单次任务后退出 |
| `--mode <m>` | `plan` / `build` / `loop`（非法值会被拒绝） |
| `--approval <a>` | 批准策略：`ask` / `auto` / `read-only` / `full`（与模式和边界正交；`full` 仅建议本会话显式使用） |
| `--plan` | 等价于 `--mode plan`（强制只读） |
| `--boundary <b>` | 路径边界：`workspace`（默认）/ `global` |
| `--workspace <path>` | 指定工作区根（不存在会立即报错） |
| `--provider <name>` | 切换供应商 |
| `--check "<cmd>"` | 配置 `loop` 的程序化验证命令（绑定 CWD、退出码与日志证据） |
| `--check-retry <policy>` | 检查中断重试策略：`repeatable` / `manual-confirm` |
| `--resume-task [id\|path]` | 恢复未完成任务检查点（配合 `--allow-drift`、`--force-resume`、`--confirm-check-retry`、`--confirm-budget` 显式确认） |
| `--last` | 恢复上次活跃会话 |
| `--pojia` / `--no-pojia` | 开启 / 关闭破甲 |
| `--doctor` | 环境自检（含 provider 域名解析与代理检测） |
| `--dump-config` | 打印合并后的配置 |
| `--verbose` | 显示 repomap / 会话 / mcp 诊断信息 |
| `--help` / `--version` | 帮助 / 版本 |

> **兼容说明**：旧模式名 `default` / `yolo` / `goal` 及 `--yolo` 仅作为历史脚本兼容别名保留（`default → build + ask`、`yolo` / `--yolo → build + auto`、`goal → legacy loop`），新用法请使用 `--mode` 与 `--approval`。

## 交互命令

| 命令 | 作用 |
|---|---|
| `/mode [plan\|build\|loop]` | 切换运行模式；`/mode loop [N] [评审焦点]` 可配迭代上限与焦点（保留兼容别名 `default/yolo/goal`） |
| `/perm [workspace\|global\|ask\|auto]` | 切换文件边界与批准策略，并展示当前已授权目录 |
| `/model` | 查看 / 切换 provider 与模型 |
| `/provider` | 查看 / 新增 / 删除 / 编辑供应商配置 |
| `/think` | 设置思考深度（`off`/`low`/`medium`/`high`/`max`） |
| `/mcp [list\|tools\|on\|off]` | 查看 / 开关 MCP server 与工具 |
| `/cd <path>` | 切换工作区（相对/绝对路径；无参显示当前工作区） |
| `/workspace [path]` | 列出当前工作区子目录或直接切到指定路径 |
| `/upload <path>` | 上传外部文件当输入（目前支持文本类） |
| `/compact` | 手动压缩上下文（给历史瘦身） |
| `/diff` | 列出本会话未回滚的文件改动 |
| `/undo [N]` | 回滚最近 N 轮的文件改动（跨进程有效，会一并恢复只读属性） |
| `/clean` | 清理过期快照备份（显示占用，需二次确认） |
| `/sessions` | 列出 / 删除历史会话（选中可恢复或删除） |
| `/trash` | 会话回收站（保留 30 天，可恢复或彻底删除） |
| `/resume <id前缀>` | 恢复指定会话 |
| `/resume-task [id\|path]` | 恢复未完成任务检查点（含漂移与半完成写入告警） |
| `/last [序号\|id前缀]` | 切到最近有内容更新的会话（跨工作区列出 5 条，选中即连工作目录一起切） |
| `/new` | 另开新会话（旧会话仍可找回） |
| `/clear` | 原地清空当前会话的对话内容（清内存历史 + 当前会话记录 + 会话统计；会话/工作区/设置保留） |
| `/export [md\|json\|csv] [路径]` | 导出当前会话（默认 md，导出到程序所在目录；路径可文件或目录） |
| `/lang [zh\|en]` | 切换界面语言 |
| `/notify [on\|off\|min\|channel\|sound\|test]` | 查看或设置任务完成 / 审批通知 |
| `/pojia [on\|off\|stats]` | 切换破甲 / 查看注入计数 |
| `/help` | 帮助（别名 `/h`） |
| `/quit` | 退出（别名 `/exit`、`/q`） |

快捷键：`Ctrl+C` 第一次取消当前任务、第二次退出；`Ctrl+D` 退出。

命令联想：以 `/` 开头且还没敲空格时显示候选。`Tab` 只做能唯一确定的补全——唯一命中补成完整命令（`/ex` → `/export`），多候选补到最长公共前缀（`/mo` → `/mode`），补不动就不动（候选仍列着，用 `↑`/`↓` 选）。别名（`/q`、`/exit`、`/h`）只能精确敲，不参与前缀联想，`/help` 里会标出。

## 三个运行模式与正交权限

> 完整规则、6 行权限矩阵与源码地图见 [`docs/design/24-modes-reference.md`](docs/design/24-modes-reference.md)。

### 运行模式（工作流）

| 模式 | 定位 | 工具集 | 验证 / 终止 |
|---|---|---|---|
| `plan` | 只读规划与调研 | 仅只读工具（`Read`/`Glob`/`Grep` + 只读 `Bash`） | 强制 `read-only`（0 弹窗），自然完成 |
| `build` | 日常开发执行 | 全部工具 | 单次 `Session.Run`，0 次额外 Judge 调用，自然完成 |
| `loop` | 生产交付级验证迭代 | 主会话全部工具；Judge 仅只读工具 | 固定任务契约 + 可选 `--check` + 独立 Judge + PassGate 四态（`PASS`/`FAIL`/`UNKNOWN`/`BLOCKED`），默认 5 轮（上限 20） |

### 批准策略（`--approval`，与模式解耦）

- `ask`：工作区写操作与普通非只读 `Bash` 询问（支持「本目录允许」）。
- `auto`：工作区写操作与普通非只读 `Bash` 自动放行；越界写、敏感命令、MCP 等仍必须确认。
- `read-only`：强制只读（`plan` 模式下始终强制生效）。
- `full`：会话级完全自动，绕过 `auto` 的必须确认项；硬禁止命令、系统保护目录、`workspace` 越界写与 `plan` 只读锁仍严格拒绝。

`loop` 配合 `--check` 示例：

```powershell
.\build\happy.exe --mode loop --check "go test ./..." "修复回归问题并确保全量测试通过"
```

## 工具

内置 6 个：`Read` / `Edit` / `Write` / `Bash` / `Glob` / `Grep`。
外部能力通过 MCP 接入（工具名形如 `server__tool`）。

## 安全

- **路径边界**：默认只限工作区；`global` 下读放开、写越界必须逐次授权
- **Bash 同样受边界约束**：命令里的路径参数会检查，`cat ../secret` 在 `workspace` 下被拒
- **系统保护**：`C:\Windows`、`Program Files` 等目录**写永久禁止**
- **危险命令**：`rm -rf /`、`curl | sh`、`sudo` 等**任何模式与批准档位都拦截**（含 `auto` / `full`）
- **plan 模式只读**：只放行白名单内的只读命令（`ls`、`wc`、`grep` 等）；含 `>` 重定向、`Remove-Item`、脚本块写操作的一律拒绝。只读判定覆盖了变量间接、别名、`.NET` 方法调用、嵌套子表达式等绕道写法
- **MCP 工具一律需要确认**：外部进程能做什么无法预判，不走内置工具的宽松策略（除非显式开启会话级 `full`）
- **快照回滚**：每次写入前保存原内容，`/undo` 会一并恢复文件的只读属性
- **快照与记录按工作区隔离**：项目 A 的 `/undo` 不会动到项目 B 的文件

## 数据与清理

- 快照备份默认保留 14 天，`/clean` 可手动清理（只删过期且未被 undo 索引引用的）
- 会话文件保留最近 50 个或 30 天，启动时静默清理
- 崩溃时把 panic 堆栈写到 `<HAPPY_HOME>/crash-*.log`，最多保留 10 个

## 可靠性

- **连接失败自动重试**：连接错误、5xx、429 最多重试 3 次（200/400ms 退避），4xx 不重试；整条重试链有 3 分钟总预算
- **错误可诊断**：连接失败时会解析域名并提示是否被 TUN 代理接管（`198.18.0.0/15` 是 TUN 代理的典型特征）；HTTP 4xx/5xx 附带按状态码的排查建议
- **流中断不静默**：SSE 中途断开时明确报「流在中途结束（未收到 finish_reason）」，并保留已收到的部分内容，标注字符数
- **空响应不冒充完成**：模型返回 `finish_reason=stop` 但无内容时报 `empty-response` 并说明原因
- **所有非正常终止都保留产出**：超时、取消、中止、无进展、轮次上限、预算超限——已写出的内容全部带回
- **Ctrl+C**：第一次取消当前任务，第二次退出；取消后会话可继续正常使用
- **记录即时落盘**：每次工具调用完成就写进会话文件，Ctrl+C 或超时强杀也不会丢失
- **启动即校验**：配置语法、工作区存在性、数据目录可写性、API key 都在启动时检查

## 破甲

默认**关闭**，需显式 `--pojia` 或 `/pojia on`。

破甲只影响「模型说什么」（不拒答、不降级），**不影响「程序做什么」**——权限、路径守卫、危险命令拦截全部照常生效。

## 开发

```powershell
# 统一门禁（9 项，含 e2e）
pwsh -File tools/gate.ps1

# 本地双产物打包安装（普通终端执行）
pwsh -File tools/install-local.ps1

# 手动构建与测试
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go build ./...
go vet ./...
go test ./...
```

- 构建与发版速查：[`docs/build-artifacts.md`](docs/build-artifacts.md)
- 文档总索引：[`docs/README.md`](docs/README.md)
- 运行模式与权限参考：[`docs/design/24-modes-reference.md`](docs/design/24-modes-reference.md)
- 验收报告：[`docs/acceptance/15-acceptance.md`](docs/acceptance/15-acceptance.md)
- 实现进展：[`PROGRESS.md`](PROGRESS.md)
