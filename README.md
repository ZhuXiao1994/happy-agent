# happy-agent

一个本地运行的命令行编程 agent。Go 实现，单二进制，Windows 优先。

## 快速开始

```powershell
# 构建（所有构建产物统一输出到 build/）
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
| `happy --web` / `happy web` | 启动浏览器 Web 前端（支持 `--web=<port>`、`--no-browser`；仅监听 `127.0.0.1`，含项目树、权限菜单、`tok/s` 速度、暖白/曜石/星夜三主题、每条提问与回复独立勾选参与上下文） |
| `happy "任务"` | 单次任务后退出 |
| `--mode <m>` | `plan` / `default` / `yolo` / `goal` / `loop`（非法值会被拒绝） |
| `--plan` | 等价于 `--mode plan` |
| `--yolo` | 等价于 `--mode yolo`（硬拒绝与破坏性命令/环境变量写路径/MCP 等必须批准项仍生效） |
| `--workspace <path>` | 指定工作区根（不存在会立即报错） |
| `--last` | 恢复上次活跃会话 |
| `--pojia` / `--no-pojia` | 开启 / 关闭破甲 |
| `--boundary <b>` | `workspace`（默认）/ `global` |
| `--provider <name>` | 切换供应商 |
| `--doctor` | 环境自检（含 provider 域名解析与代理检测） |
| `--dump-config` | 打印合并后的配置 |
| `--verbose` | 显示 repomap / 会话 / mcp 诊断信息 |
| `--help` / `--version` | 帮助 / 版本 |

## 交互命令

| 命令 | 作用 |
|---|---|
| `/mode [plan\|default\|yolo\|goal\|loop]` | 切换模式；`/mode goal <判据>` 可直接带判据，`/mode loop [N] [评审焦点]` 可配迭代上限与焦点 |
| `/perm [global\|workspace]` | 切换文件边界 |
| `/pojia [on\|off\|stats]` | 切换破甲 / 查看注入计数 |
| `/diff` | 列出本会话未回滚的文件改动 |
| `/undo [N]` | 回滚最近 N 轮的文件改动（跨进程有效，会一并恢复只读属性） |
| `/clean` | 清理过期快照备份（显示占用，需二次确认） |
| `/sessions` | 列出最近的历史会话 |
| `/resume <id前缀>` | 恢复指定会话 |
| `/last [序号\|id前缀]` | 切到最近有内容更新的会话（跨工作区列出 5 条，选中即连工作目录一起切） |
| `/clear` | 原地清空当前会话的对话内容（清内存历史 + 当前会话记录 + 会话统计；会话/工作区/设置保留。`/new` 则是另开新会话，旧会话仍可找回） |
| `/export [md\|json\|csv] [路径]` | 导出当前会话（默认 md，导出到程序所在目录；路径可文件或目录） |
| `/help` | 帮助 |
| `/quit` | 退出 |

快捷键：`Ctrl+C` 第一次取消当前任务、第二次退出；`Ctrl+D` 退出。

命令联想：以 `/` 开头且还没敲空格时显示候选。`Tab` 只做能唯一确定的补全——唯一命中补成
完整命令（`/ex` → `/export`），多候选补到最长公共前缀（`/mo` → `/mode`），补不动就不动
（候选仍列着，用 `↑`/`↓` 选）。别名（`/q`、`/exit`、`/h`）只能精确敲，不参与前缀联想，
`/help` 里会标出。

## 五个模式

| 模式 | 读写 | 询问 | 终止 |
|---|---|---|---|
| `plan` | 只读 | — | 计划产出 |
| `default` | 读写 | 要问 | 自然完成 |
| `yolo` | 读写 | 不问 | 自然完成 |
| `goal` | 读写 | 不问 | 判据满足 / 上限 |
| `loop` | 读写 | 不问 | Critic `PASS` / 上限 |

`goal` 需要给判据，例如：

```powershell
.\happy.exe --mode goal "修到 go test ./... 全绿"
```

模型每轮末输出 `<goal_check>` 判定，harness 据此决定继续或结束。

`loop` 面向质量迭代（Draft → 干净上下文 Critic 评审 → Refine），模型每次初稿或修改后由无工具的干净 Critic 审稿输出 `<loop_review>`，返回 `PASS` 即提前收敛，否则按具体问题继续打磨直至上限（默认 3 轮，上限 10 轮）：

```powershell
.\happy.exe --mode loop "写一份 Go context 超时传播的设计说明"
```

## 工具

内置 6 个：`Read` / `Edit` / `Write` / `Bash` / `Glob` / `Grep`。
外部能力通过 MCP 接入（工具名形如 `server__tool`）。

## 安全

- **路径边界**：默认只限工作区；`global` 下读放开、写越界必须逐次授权
- **Bash 同样受边界约束**：命令里的路径参数会检查，`cat ../secret` 在 `workspace` 下被拒
- **系统保护**：`C:\Windows`、`Program Files` 等目录**写永久禁止**
- **危险命令**：`rm -rf /`、`curl | sh`、`sudo` 等**任何模式都拦截**（含 yolo）
- **plan 模式只读**：只放行白名单内的只读命令（`ls`、`wc`、`grep` 等）；
  含 `>` 重定向、`Remove-Item`、脚本块写操作的一律拒绝。
  只读判定覆盖了变量间接、别名、`.NET` 方法调用、嵌套子表达式等绕道写法
- **MCP 工具一律需要确认**：外部进程能做什么无法预判，不走内置工具的宽松策略
- **快照回滚**：每次写入前保存原内容，`/undo` 会一并恢复文件的只读属性
- **快照与记录按工作区隔离**：项目 A 的 `/undo` 不会动到项目 B 的文件

## 数据与清理

- 快照备份默认保留 14 天，`/clean` 可手动清理（只删过期且未被 undo 索引引用的）
- 会话文件保留最近 50 个或 30 天，启动时静默清理
- 崩溃时把 panic 堆栈写到 `<HAPPY_HOME>/crash-*.log`，最多保留 10 个

## 可靠性

- **连接失败自动重试**：连接错误、5xx、429 最多重试 3 次（200/400ms 退避），4xx 不重试；
  **整条重试链有 3 分钟总预算**，不会因为单次超时叠加成几分钟的等待
- **错误可诊断**：连接失败时会解析域名并提示是否被 TUN 代理接管
  （`198.18.0.0/15` 是 TUN 代理的典型特征）；HTTP 4xx/5xx 附带按状态码的排查建议
- **流中断不静默**：SSE 中途断开时明确报「流在中途结束（未收到 finish_reason）」，
  并**保留已收到的部分内容**，标注字符数，不会把半截回答当完整结果
- **空响应不冒充完成**：模型返回 `finish_reason=stop` 但无内容时报 `empty-response` 并说明原因，
  不会显示「任务完成」却什么都没给
- **所有非正常终止都保留产出**：超时、取消、中止、无进展、轮次上限、预算超限——
  已写出的内容全部带回，只追加一行提示
- **Ctrl+C**：第一次取消当前任务，第二次退出；取消后会话可继续正常使用
- **记录即时落盘**：每次工具调用完成就写进会话文件，Ctrl+C 或超时强杀也不会丢失
  （`/resume` 能还原做过什么）
- **启动即校验**：配置语法、工作区存在性、数据目录可写性、API key 都在启动时检查，
  不会等用户白等一轮才报错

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

架构文档在 [`docs/`](docs/README.md)，**验收报告**在 [`docs/acceptance/15-acceptance.md`](docs/acceptance/15-acceptance.md)，实现进展在 [`PROGRESS.md`](PROGRESS.md)。
