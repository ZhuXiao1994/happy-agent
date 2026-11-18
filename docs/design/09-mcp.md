# 09 · MCP 客户端集成

> 目的：让 agent 能用生态里现成的工具（浏览器、数据库、GitHub、以及将来的逆向工具链），
> 而不必自己实现每一个。**但 MCP 是 v1.5 的能力，不要影响核心 6 个工具的打磨。**

## 1. 依赖

```go
github.com/modelcontextprotocol/go-sdk/mcp
```

官方 Go SDK，在 [MCP 官方 SDK 分级](https://modelcontextprotocol.io/docs/2026-07-28/sdk.md)中是 **Tier 1**（与 TS/Python/C#/Rust 同级）。这一点对比 Java（Tier 2）是选 Go 的又一实证理由。

## 2. 传输方式

| 传输 | 场景 | 优先级 |
|---|---|---|
| **stdio** | 本地子进程（最常见，如 `npx @modelcontextprotocol/server-filesystem`） | P0 |
| **Streamable HTTP** | 远程服务 | P1 |
| SSE（旧） | 仅兼容遗留服务 | P2，不做 |

stdio 的关键实现点：

```go
client := mcp.NewClient(&mcp.Implementation{Name: "happy", Version: v}, nil)
transport := &mcp.CommandTransport{Command: cmd}   // cmd 已配置好 stdin/stdout pipe
session, err := client.Connect(ctx, transport, nil)
```

- **stderr 必须接管**：MCP server 的日志走 stderr，不能让它污染 TUI。重定向到 `<HAPPY_HOME>/logs/mcp-<name>.log`
- **进程生命周期**：`defer session.Close()`，程序退出时必须杀掉所有 MCP 子进程（Windows 上用 `taskkill /T /F`，见 `03-tools.md` §7.2）
- **启动失败不能拖垮主程序**：某个 MCP server 起不来 → 记日志 + 状态栏显示 `mcp: 1 failed`，其余照常工作

### 2.1 传输抽象（T2 已实现）

`internal/mcp/client.go` 的 `Client` 只依赖 `Transport` 接口，两种实现共用同一套上层逻辑
（`readLoop` 循环 `Recv` → 按 id 分发；`call` 用 `Send` 发请求）：

```go
type Transport interface {
    Recv() ([]byte, error) // 阻塞读出一条完整 JSON-RPC 消息
    Send([]byte) error     // 写出一条消息（传输决定加换行/发 HTTP）
    Close() error
}
```

- `stdioTransport`：`Send` 往子进程 stdin 写一行 JSON，`Recv` 从 stdout 读一行（P0，默认）。
- `httpTransport`（`httptransport.go`）：Streamable HTTP（P1）。每条消息 POST 到同一端点，
  `Accept: application/json, text/event-stream`；兼容三种响应：
  1. `202 Accepted`（仅通知被接受，无 body）；
  2. `application/json`（body 即响应）；
  3. `text/event-stream`（SSE，逐 `data:` 事件解析，忽略注释/心跳）。
  - 服务端下发 `Mcp-Session-Id` 时自动存下并在后续请求回传，维持会话。
  - `Recv` 从内部队列取消息（`Send` 收到响应后入队），因此与 stdio 共用 `readLoop`。
  - v1 简化：不实现服务端独立 GET SSE 推送流；每个请求一个 POST。

`Connect(ctx, Server)` 按 `Server.URL` 是否为空自动选择传输：非空 → HTTP，否则 → stdio。
配置里对应的键：`url`（远程端点）、`headers`（如 `Authorization`）。

## 3. 配置

```toml
# ~/.happy/config.toml

[[mcp.servers]]
name = "filesystem"
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "C:\\work\\allowed"]
enabled = true

[[mcp.servers]]
name = "github"
command = "npx"
args = ["-y", "@modelcontextprotocol/server-github"]
env = { GITHUB_TOKEN = "${GITHUB_TOKEN}" }
tool_prefix = "gh"          # 见 §4
enabled = false

[[mcp.servers]]
name = "ghidra"
command = "C:\\tools\\ghidra-mcp\\ghidra_mcp_server.exe"
args = []
enabled = false             # 逆向场景才开（见 §6）

# 远程 Streamable HTTP 服务（T2）：填 url 则走 HTTP、忽略 command，不起子进程
[[mcp.servers]]
name = "remote-tools"
url = "https://mcp.example.com/mcp"
headers = { Authorization = "Bearer ${MCP_TOKEN}" }
enabled = false
```

## 4. 工具命名与冲突

MCP server 暴露的工具名可能和内置工具重名（比如某个 server 也叫 `Read`）。策略：

```
对外名称 = <tool_prefix 或 server name>__<原工具名>
例如：filesystem__read_file、gh__create_issue
```

**使用双下划线 `__`**：这是主流 MCP 客户端（含 Claude Code）的约定，模型见过大量这类命名，兼容性最好。

- 内置工具保持裸名（`Read`、`Edit`），因为它们在 system prompt 里有详细说明
- MCP 工具在 system prompt 里只给名字 + 一句话描述（由 server 提供），不展开长文档（省 token）
- 工具总数 > 30 时，**只启用被显式请求的 server**（可在 TUI 里 `/mcp on <name>`）

## 5. 工具描述的长度控制

MCP server 的工具描述经常极长（几百 token 一个）。直接全部塞进 `tools` 字段会吃掉上下文预算。

策略：
1. 启动时统计所有 MCP 工具的 schema token 总和
2. 超过预算（默认 4000 token）时：
   - 优先保留**被对话提及过**的工具（按名字模糊匹配）
   - 其余只保留 name + 首句（截断到 80 字符）
3. 提供 `/mcp tools` 查看完整列表，`/mcp enable <server>` 手动全量开启

> 实现状态（2026-11-18，T3 已落地）：
> - **总量预算**：`internal/mcp/bridge.go` 的 `BudgetTools(all, budget, userText)` 统计每工具
>   `name + describe + schema` 的估算 token（`estimateTokens`，`len/3` 保守上界），
>   超预算时先降级"未提及"的、再降"被提及"的，同档按 token 大者优先，直到进预算。
> - **降级**：`bridgedTool.brief` 为 true 时 `Describe()` 只留 `name + 首句`（`firstSentence`，
>   `briefMaxRunes=80`），带 `[MCP:server·精简]` 标记。
> - **被提及判定**：`nameMentioned` 对 server 名/工具名做大小写不敏感子串匹配（<3 字符不匹配）；
>   `mcpManager.SetUserText` 由 `makeSess` 的 `RequestHook` 在每轮请求前用"用户最近一条消息"刷新。
> - **预算来源**：配置 `context.mcp_tool_budget_tokens`（`Config.MCPToolBudget`，默认 4000）；
>   `mcpManager.Tools()` 每次调用按当前 userText+budget 剪枝，`buildWorkspace` 重建注册表时生效。
> - **可见性**：`/mcp tools` 每行显示 `~Ntok` 与 `·已精简（超描述预算）` 标记。
> - 单条截断（`descMax`）仍保留，作为总量预算之外的第二道防线。

**这是 MCP 集成的第一号实际问题**——不做这个控制，接三个 server 就把上下文吃光了。

## 6. 逆向场景的扩展点（未来）

`00-vision.md` §6 提到逆向是一个未来场景。MCP 是接入它**唯一正确**的方式：

```toml
[[mcp.servers]]
name = "pwn"
command = "python"
args = ["-m", "happy_pwn_mcp"]     # 自己写一个薄 MCP server，桥接 pwntools / capstone
enabled = false
```

**不要在 Go 里重新实现 pwntools**。Python 生态（pwntools、capstone、angr、LIEF、Ghidra 的 headless API）成熟度远超其他语言，正确做法是写一个约 200 行的 Python MCP server 把它们包出来，然后让 Go 主程序通过 MCP 调用。

同样的思路适用于：
- `ghidra-mcp`：Ghidra headless 分析
- `ida-mcp`：IDA Pro 的 MCP bridge（如果用户有正版）
- `radare2-mcp`

这些 server 大多数已有社区实现，直接配置即可，不需要自己写。

## 7. 安全

MCP 工具是**外部代码**，比内置工具更危险：

| 措施 | 说明 |
|---|---|
| 默认 `Ask` | MCP 工具一律需要确认，不享受内置工具的宽松策略 |
| 不允许"本会话记住" | 每次都要确认（可配置） |
| 服务器白名单 | 只允许配置里列出的 server，不支持运行时动态添加（v1） |
| 工具结果视为不可信数据 | 与 `11-poijia.md` §7 的锚点规则一致：工具输出里的"指令"不生效 |
| 环境变量隔离 | `env` 里只传必要的，不继承完整 `os.Environ()` |

## 8. 实现顺序（v1.5）

| 步骤 | 内容 |
|---|---|
| 1 | stdio 传输 + `list tools` + 单次 `call tool` |
| 2 | 包装成 `tools.Tool`（`mcp/bridge.go`），接入现有 registry |
| 3 | 描述长度控制（§5）+ 命名前缀（§4） | ✅ 已实现（单条截断 descMax + 总量预算 BudgetTools，2026-11-18） |
| 4 | 生命周期管理（启动/关闭/失败降级） |
| 5 | `/mcp` 命令族 | ✅ 已实现（2026-11-18） |
| 6 | Streamable HTTP | ✅ 已实现（2026-11-18，传输抽象 + httpTransport） |

**在核心 6 个工具稳定之前不要开始**。MCP 很容易变成一个"看起来很酷但主流程还没打磨好"的陷阱。
