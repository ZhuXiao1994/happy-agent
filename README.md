# happy-agent

一个本地运行的命令行编程 agent。Go 实现，单二进制，Windows 优先。

## 快速开始

```powershell
# 构建
go build -o happy.exe ./cmd/happy

# 检查环境
.\happy.exe --doctor

# 交互模式
.\happy.exe

# 单次任务
.\happy.exe "把这个包里的日志换成 slog"
```

## 配置

`~/.happy/config.toml`（用户级）或 `<工作区>/.happy/settings.toml`（项目级）：

```toml
default_provider = "commandcode"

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
| `happy "任务"` | 单次任务后退出 |
| `--mode <m>` | `plan` / `default` / `yolo` / `goal` |
| `--root <path>` | 指定工作区根 |
| `--last` | 恢复上次活跃会话 |
| `--pojia` / `--no-pojia` | 开启 / 关闭破甲 |
| `--yolo` | 跳过权限确认（危险命令仍拦截） |
| `--boundary <b>` | `workspace`（默认）/ `global` |
| `--provider <name>` | 切换供应商 |
| `--doctor` | 环境自检 |
| `--dump-config` | 打印合并后的配置 |
| `--verbose` | 显示 repomap / 会话 / mcp 诊断信息 |

## 交互命令

| 命令 | 作用 |
|---|---|
| `/mode [plan\|default\|yolo\|goal]` | 切换模式 |
| `/perm [global\|workspace]` | 切换文件边界 |
| `/pojia [on\|off]` | 切换破甲 |
| `/help` | 帮助 |
| `/quit` | 退出 |

## 四个模式

| 模式 | 读写 | 询问 | 终止 |
|---|---|---|---|
| `plan` | 只读 | — | 计划产出 |
| `default` | 读写 | 要问 | 自然完成 |
| `yolo` | 读写 | 不问 | 自然完成 |
| `goal` | 读写 | 不问 | 判据满足 / 上限 |

`goal` 需要给判据，例如：

```powershell
.\happy.exe --mode goal "修到 go test ./... 全绿"
```

模型每轮末输出 `<goal_check>` 判定，harness 据此决定继续或结束。

## 工具

内置 6 个：`Read` / `Edit` / `Write` / `Bash` / `Glob` / `Grep`。
外部能力通过 MCP 接入（工具名形如 `server__tool`）。

## 安全

- **路径边界**：默认只限工作区；`global` 下读放开、写越界必须逐次授权
- **系统保护**：`C:\Windows`、`Program Files` 等目录**写永久禁止**
- **危险命令**：`rm -rf /`、`curl | sh`、`sudo` 等**任何模式都拦截**（含 yolo）
- **快照回滚**：每次写入前保存原内容

## 破甲

默认**关闭**，需显式 `--pojia` 或 `/pojia on`。

破甲只影响「模型说什么」（不拒答、不降级），**不影响「程序做什么」**——权限、路径守卫、危险命令拦截全部照常生效。

## 开发

```powershell
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go build ./...
go vet ./...
go test ./...
```

架构文档在 [`docs/`](docs/README.md)，实现进展在 [`PROGRESS.md`](PROGRESS.md)。
