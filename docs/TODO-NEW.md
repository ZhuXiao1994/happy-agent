# TODO · 待处理事项（新建）

> **状态：新建（2026-11-18 建立）**。本文件用于登记"讨论中提出、尚未决定是否处理"的事项。
> 记录原则：先记事实与判断依据，不预设结论；处理与否由操作者决定。
> 处理完一项，在本项末尾标 ✓ 已完成 + 指向对应提交，不要删条目。
>
> 与处置相关的既有文档：
> - 功能/安全/可靠性现状 → [`acceptance/15-acceptance.md`](acceptance/15-acceptance.md)
> - MCP 设计与实现边界 → [`design/09-mcp.md`](design/09-mcp.md)
> - 上下文压缩 → [`design/04-context.md`](design/04-context.md)

---

## 事项一览

| # | 事项 | 类型 | 证据强度 | 状态 |
|---|---|---|---|---|
| T1 | 内存"体感"缓慢消失，疑似 TUI 行缓冲无上限 | 潜在内存泄漏 | 🟡 仅体感，未复现 | 待定（搁置） |
| T2 | MCP 缺 Streamable HTTP 远程传输 | 功能缺口（规划内） | 🟢 代码确认 | ✅ 已实现 |
| T3 | MCP 缺工具描述总量预算控制 | 功能缺口（规划内） | 🟢 代码确认 | ✅ 已实现 |
| T4 | MCP 缺 `/mcp` 运行时命令族 | 功能缺口（规划内） | 🟢 代码确认 | ✅ 已实现 |
| T5 | 缺 `/cd` 与 `/workspace` 运行时切换工作区 | 体验改进（新功能） | 🟢 需求明确 | ✅ 已实现 |
| T6 | 破甲提示词分类 / 精简提速 | 已否决 | — | ✅ 保留现状 |
| T7 | 图片上传（多模态输入） | 功能缺口（架构级） | 🟢 代码确认 | ✅ 已实现 |
| T8 | 外部文件上传（B：传外部文件当输入） | 功能缺口 | 🟢 代码确认 | 🟡 文本类已实现（图片/文档待后续） |
| T9 | 数据根固定 `~/.happy`、移除 HAPPY_HOME | 架构调整 | 🟢 已实现 | ✅ 已实现 |
| T10 | e2e `TestDeniedWriteDoesNotCrash` 既有失败 | 既有缺陷（非本次引入） | 🟢 测试前提错误 | ✅ 已修复 |
| T11 | 既有门禁基线债（gofmt/loop.go 行数/discarded） | 既有技术债 | 🟢 门禁实测 | ✅ 已清零 |
| T12 | 对话历史 fork（从某 user 节点开新会话续聊）`/fork [n]` | 功能缺口（新功能） | 🟢 代码确认无实现 | 待实现（设计已定稿） |
| T13 | 通用并行子 agent 工具（模型对任意独立子任务并行派发；章节写作为用法示例） | 功能缺口（新功能） | 🟢 代码确认无实现 | 待实现 |

---

## T1 · 内存"体感"缓慢消失（疑似 TUI 行缓冲无上限）

### 现象（操作者陈述，2026-11-18）
- 使用某个工具（记于讨论中：DSH）时，**体感**电脑可用内存慢慢消失。
- **任务管理器中找不到对应的进程**，无法定位到具体是哪个进程在涨。
- 因此本条**只是体感，尚未有实测证据**；是否真的存在泄漏、以及是否与 happy-agent 有关，均未确认。

### 讨论时的初步判断（来自代码阅读，非实测）
被怀疑的来源，按可疑度排序：

1. **`internal/tui/screen.go` 的输出行缓冲 `screen.lines` 无上限**（最可疑）
   - `appendLine`（screen.go:116）与 `write`（screen.go:123）、`flushCurLine`（screen.go:139）
     都是 `s.lines = append(s.lines, ...)`，**没有任何上限/淘汰**。
   - 含义：整场会话每输出一行就永久驻留内存。**压缩只作用于 `core.History`，管不到 TUI 行缓冲。**
   - 长会话 / 大量输出（长文件、长日志）时，进程 RSS 会随输出量缓慢爬升，退出才释放。
   - 注：注释明确写"lines 是输出区的完整行缓冲（含历史）"——**这是有意的设计（为了能 PgUp 翻历史），
     不是 bug**；但代价是无界增长。

2. **`longmem_test.go` 存在测试盲区**
   - 现有内存增长测试只覆盖 **core 层 `History`**（100 轮堆内存不线性增长），
     **完全没有测 TUI 层 `screen.lines`**。
   - 所以"测试全绿"不能推出"TUI 缓冲也有界"——属于项目文档反复警示的"测了一条路径、漏了另一条"。

3. **常驻而非增长型：MCP 子进程**
   - 每个启用的 MCP server 是常驻子进程（node/npx 几十~上百 MB）。这部分一起就占，不随会话增长。
   - 与"慢慢消失"不是同一形态，但若挂了多个 server，会稳定吃一大块。

### 已验证健康、**不是**本项来源的路径
- Agent 对话历史 `core.History`：80% 触发 MicroCompact + 摘要压缩，有界。
- 会话落盘 `session/store.go:100`：`O_APPEND` 流式追加 JSONL，一次一条，不常驻内存。
- MCP 连接生命周期：`defer Close` + `killTree`，退出杀进程树。

### 待确认（阻塞处理的前提）
- [ ] 体感是哪个进程在涨？任务管理器找不到 → 需要在目标工具运行时用
      `Get-Process | Sort-Object WS -Descending | Select -First 10` 或 Process Explorer
      观察一段时间，确认是否有进程 RSS 持续爬升。
- [ ] 若确认为 happy-agent 本进程：用 Go pprof（`net/http/pprof` 或 `runtime.ReadMemStats` 采样）
      抓 heap profile，确认增长是否落在 `screen.lines`。
- [ ] 若为 DSH：**DSH 与 happy-agent 是两个独立进程，慢泄露源可能不同**，不能把 DSH 的账直接算到 happy 头上。

### 若将来要处理，候选修法（先不动手）
- 给 `screen.lines` 加软上限（如保留最近 N 行，超出丢弃最老），翻页视窗按淘汰后的缓冲算。
- 用 `frame_play_test.go` 的帧播放器断言"超过上限后最老的行被丢弃、翻页窗口仍正确"。
- 补一条 **TUI 层**内存上界测试，堵住 `longmem_test.go` 的盲区。

### 状态
**延后处理（2026-11-18 操作者决定）**：T1 内存体感与 T8 的文档读取（PDF/Office）**后续通过自建 MCP 处理**，
本次不做。证据不足 + 用 MCP 侧统一解决更合适，故暂不动本体代码。

---

## T2 · MCP 缺 Streamable HTTP 远程传输（✅ 已实现 2026-11-18）

- **设计承诺**：`design/09-mcp.md` §2 列 Streamable HTTP 为 P1（远程服务）。
- **原状**：`internal/mcp/client.go` 只实现 stdio（`exec.Command` + stdin/stdout pipe）。
- **影响**：只能接本地子进程 server，接不了远程 MCP 服务。

### 实现记录（2026-11-18）
**传输抽象（`internal/mcp/client.go`）**
- `Client` 不再直接持有 `cmd/stdin/stdout`，改为持有 `Transport` 接口：
  `Recv() ([]byte,error)` / `Send([]byte) error` / `Close() error`。
  `readLoop`（循环 Recv 再按 id 分发）、`call`（Send + 等 pending）、initialize、
  Close 全部改成走 `Transport`，**stdio 与 HTTP 共用同一套上层逻辑**。
- `Server` 增 `URL string`、`Headers map[string]string`；`Connect` 按 `URL` 是否为空分流：
  非空 → `connectHTTP`，否则 → `connectStdio`。
- 抽出 `finishConnect(ctx, name, tr)`：建 Client、起 readLoop、initialize+list tools（传输无关）。
- `stdioTransport`：Send 往 stdin 写一行、Recv 从 stdout 读一行、Close 杀进程树（原逻辑平移）。

**HTTP 传输（`internal/mcp/httptransport.go`，新增）**
- `httpTransport` 实现 Streamable HTTP：每条消息 POST 到同一端点，
  `Accept: application/json, text/event-stream`；兼容三种响应：
  ① `202 Accepted`（仅通知，无 body）；② `application/json`（body 即响应）；
  ③ `text/event-stream`（SSE，逐 `data:` 事件解析，忽略注释/心跳）。
- 服务端下发 `Mcp-Session-Id` 时自动保存并后续回传（维持会话）。
- `Send` 收到响应后入内部队列，`Recv` 从队列取（无则阻塞等 `notify`）——与 stdio 互通 readLoop。
- v1 简化：不实现服务端独立 GET SSE 推送流；每请求一个 POST。

**配置（`internal/config/config.go`）**
- `MCPServerConfig` 增 `URL`、`Headers`；解析 `url`、`headers`（内联表，复用 `parseInlineEnv`）。
- `mcpManager` 构造 server 时透传 `URL`/`Headers`。

**测试**
- `internal/mcp/httptransport_test.go`（httptest.Server）：JSON 传输全链路、SSE 传输、
  `Mcp-Session-Id` 回传、自定义请求头、双空(command+url)报错。
- `readloop_test.go` 改用 `readerTransport` 直接驱动 readLoop（不再依赖 `c.stdout`）。
- `config_test.go`：`TestMCPServerURLHeadersConfig`（url + headers 解析）。
- **真机冒烟**（`build/happy.exe` + 本地 HTTP MCP server）：配置 `url = http://127.0.0.1:8791/mcp`
  → `/mcp list` 显示 `httpsrv 已连接 · 1 个工具` → `/mcp tools` 列 `httpsrv__remote_ping`。正常。
- 全量 `go test ./...` 全绿；`go vet` 干净；改动文件 gofmt 干净。

- **证据强度**：🟢 代码确认。
- **状态**：✅ 已实现。

---

## T3 · MCP 缺工具描述总量预算控制（✅ 已实现 2026-11-18）

- **设计承诺**：`design/09-mcp.md` §5 —— 统计所有 MCP 工具 schema token 总和，
  超预算（默认 4000 token）时按"被提及过"优先保留、其余截断。
- **原状**：`internal/mcp/bridge.go` 只做**单条描述截断**（`descMax`，默认 400 字符），
  **没有总量预算、没有优先级策略**。
- **影响**：接 3+ 个 server 时可能吃爆上下文预算（文档 §5 自称这是"MCP 集成第一号实际问题"）。

### 实现记录（2026-11-18）
**核心（`internal/mcp/bridge.go`）**
- 新增 `BudgetTools(all, budget, userText)`：统计全部已包装工具的 `name + describe + schema`
  估算 token（`estimateTokens`：`len/3` 保守上界）；未超预算原样返回；超预算时
  **先降级"未提及"的工具为 brief、再降"被提及"的**，同档内按 token 大者优先（省得最多先省），
  直到进预算。返回剪枝后的工具 + 每工具 `ToolBudgetInfo{Server,Name,Tokens,Brief}` 快照。
- `bridgedTool` 增 `brief` 字段：为 true 时 `Describe()` 只返回 `name + 首句`（`firstSentence`，
  截断到 `briefMaxRunes=80`），带 `[MCP:server·精简]` 标记，显著缩短描述。
- `nameMentioned(server, tool, text)`：大小写不敏感子串匹配 server 名或工具名（<3 字符不匹配，
  避免 "ls"/"db" 误命中）；用于"被提及优先保留"。
- `Bridge.RawTools()`：暴露原始 MCP 工具（供需要原始大小的场景）。

**管理器（`cmd/happy/mcpmanager.go`）**
- `mcpManager.Tools()` 现在每次调用都按当前 `userText` + `budget` 施加 `BudgetTools` 剪枝，
  并缓存 `budgetInfos`。`buildWorkspace` 每次重建注册表都会取一次 `Tools()`，故预算随
  用户消息刷新而更新。
- 新增 `SetUserText`（由 `makeSess` 的 `RequestHook` 在每轮请求前用"用户最近一条消息"刷新）、
  `BudgetInfos`、`Budget`。
- `ToolInfos()` 为每个工具附带估算 token 与 brief 标记，供 `/mcp tools` 展示。

**配置（`internal/config/config.go`）**
- 新增 `context.mcp_tool_budget_tokens`（`Config.MCPToolBudget`，默认 4000，0=默认）。
- `main.go` 的 `newMCPManager` 签名改为 `(cfgs, descMax, budget, verbose)`，传 `cfg.MCPToolBudget`。

**UI（`internal/tui`）**
- `MCPToolInfo` 增 `Tokens int`、`Brief bool`；`/mcp tools` 每行显示 `~Ntok` 与
  `·已精简（超描述预算）` 标记（i18n `mcp.brief_tag`）。

**测试**
- `internal/mcp/budget_test.go`：`estimateTokens` / `firstSentence` / `nameMentioned` /
  未超预算不降级 / 超预算优先降未提及 / 极小预算全降级且不删工具 / 提及优先保留。
- `cmd/happy/mcpmanager_test.go`：`TestMCPManagerToolBudget`（budget=1 强制降级，
  BudgetInfos 记录、ToolInfos 反映 brief、Budget() 正确）。
- **真机冒烟**（`build/happy.exe` + 长描述 MCP server）：
  `context.mcp_tool_budget_tokens=10` → `/mcp tools` 两工具显示 `~150tok ·已精简`；
  预算改 100000 → 同工具显示 `~150tok` 完整描述无精简标记。全部正确。
- 全量 `go test ./...` 全绿；`go vet` 干净；改动文件 gofmt 干净。

- **证据强度**：🟢 代码确认。
- **状态**：✅ 已实现。

---

## T4 · MCP 缺 `/mcp` 运行时命令族（**✅ 已实现 2026-11-18**）

- **设计承诺**：`design/09-mcp.md` §4/§5 —— `/mcp on <name>`、`/mcp tools`、`/mcp enable <server>`。
- **原状**：仓库内无任何 `/mcp` 命令实现；开关 server 只能改配置重启。

### 实现记录（2026-11-18）
**新增 `cmd/happy/mcpmanager.go`：`mcpManager`** 作为 MCP server 运行时单一状态源：
- 持有全部配置 server（保序）、已连接 client、连接错误、每 server 的桥接工具；
- `ConnectEnabled`（启动时连 enabled）/ `Connect` / `Disconnect` / `Tools`（当前已连 tool 汇总）/
  `Status`（供 `/mcp` 列表）/ `ToolInfos(server)`（供 `/mcp tools`）/ `Close`；
- 把原 `run()` 里"一次性连接所有 enabled server"的逻辑收编进来；`buildWorkspace`（T5）
  改为从 `mgr.Tools()` 取当前真实工具重建注册表——工作区切换与 MCP 开关复用同一套重建逻辑。

**命令族（`internal/tui`）**：
| 命令 | 行为 |
|---|---|
| `/mcp` | 列 server 状态 + 菜单（↑↓ 选 server → 查看工具/连接/断开；整行模式退化数字选择，与 /provider 同套） |
| `/mcp list` / `status` | 纯文本列出所有 server（已连接 N 工具 / 未连接 / 连接失败原因） |
| `/mcp tools [server]` | 列出已注册 MCP 工具（名字 + 描述；可过滤某 server） |
| `/mcp on` / `enable <server>` | 运行时连接并注册工具 |
| `/mcp off` / `disable <server>` | 运行时断开并移除工具 |

- `tui.Session` 新增 `MCPStatuses/MCPTools/MCPSetEnabled`；新增 `MCPStatus`/`MCPToolInfo` 类型；
  `cmdcomplete` 注册 `/mcp`；i18n 增 `cmd.mcp` + `mcp.*` 文案。
- **开关即时生效**：`MCPSetEnabled` 内部 连接/断开 → `buildWorkspace(wsPath)` 重建注册表/runner →
  `makeSess(carry=history)` 重建会话，工具对下一轮生效（不丢上下文、不重启）。

**测试**
- `internal/tui/mcp_cmd_test.go`：list/tools/filter/无配置/on/off/缺参/失败/菜单数字选择（8 例）。
- `cmd/happy/mcpmanager_test.go`：用真实最小 MCP server 子进程跑 connect→status→tools→断开→重复操作报错→连接失败记录（2 例）。
- **真机冒烟**（`build/happy.exe` + 真实 MCP 子进程）：`/mcp list` 显示"已连接·2 工具"→`/mcp tools` 列 `mini__read`/`mini__write`→
  `/mcp off mini` 断开并移除→`/mcp list` 未连接→`/mcp on mini` 重连→工具恢复，全部正确。
- 全量 `go test ./...` 全绿；`go vet` 干净；改动文件 gofmt 干净。

**注**：T3（描述总量预算）仍待做——当前只做单条截断（`descMax`），`/mcp tools` 已能看到全量工具，可据此再做预算控制。
原条目（证据/状态）保留如下。

- **证据强度**：🟢 代码确认。
- **状态**：✅ 已实现。

---

## T5 · 以 workspace 为核心：去掉 `--root`，新增 `/cd` 与 `/workspace` 运行时切换

> **状态：✅ 已实现（2026-11-18）。** 操作者拍板三项待定项后落地：
> ① 子目录过滤=列出全部一级子目录（仅排除隐藏/.git/.happy）；
> ② 保留启动期 `--workspace <path>`（不指定则用 `os.Getwd()`）；
> ③ 无参 `/cd` = 打印当前工作区。实现细节见下方"实现记录"。以下决策/规格为设计依据，保留存档。

### 一、背景（痛点，操作者陈述）
- 打包的项目都平铺在一个目录下，每次都要 cd 进子目录再执行 happy，不方便。
- 期望：在某个目录直接起 happy，**运行中**用命令切换工作目录，不必反复退出重开。

### 二、已拍板的决策（操作者 2026-11-18）
1. **去掉 `--root` / "root" 概念，统一以 `workspace` 为核心。**
   - 代码里的 root 术语、`--root` 旗标、`--root=` 一律删除/改名。
   - 内部仍有一个"当前 workspace 路径"，但对外只叫 workspace，不再是启动期固定、只能靠参数指定的 root。
2. **`/cd` 按讨论稿实现**（相对当前 workspace + 绝对路径；校验存在且是目录）。
3. **切换 workspace 时对话历史不跟随**：切换 = 进入新会话上下文，旧对话不串到新 workspace。

### 三、行为规格（要做什么）

#### `/workspace`（无参：选）
- 扫描**当前 workspace 下的一级子目录**（`os.ReadDir`），排除隐藏目录（`.` 开头）、`.git`、`.happy`
  以及明显的非项目目录（是否再加"必须含 .git/go.mod/package.json 之一"过滤，见待定项）。
- 列表以菜单呈现：**逐键模式 ↑↓ + 回车**选中；**整行模式**自动退化为编号选择
  （与 `/provider` 的 `modalMenu` + 数字兜底完全同一套）。
- 选中一个子目录 → 切换 workspace 到该目录。
- 若无子目录可列，提示"当前 workspace 下没有子目录"。

#### `/cd <path>`（带参：直接切）
- `<path>` 支持**相对当前 workspace** 与**绝对路径**。
- 校验：路径存在、且是目录。不存在 → 报错并给"mk 路径"之类的下一步；不是目录 → 报错。
- 成功 → 切换 workspace 到该目录（规范化成绝对路径）。
- 无参 `/cd`：报用法（或等价于打印当前 workspace）。→ 见待定项。

#### 切换 workspace 的统一语义（`/cd` 与 `/workspace` 共用）
切换成功后必须**按新 workspace 重建以下一切**（这是本项真正的工程量）：
- `perm.Guard(root=新workspace)`（路径守卫边界跟着换）；
- `config.Load(新workspace)`（工作区级配置）；
- `session.Store(新workspace)`（会话/快照/undo 落到新 workspace 名下）；
- `repomap`（代码感知按新目录重建）；
- **对话历史清空、新开会话文件**（决策 3：不跟随）。
- 状态栏 / 启动提示显示新的 workspace 路径，让用户一眼确认"现在在哪个目录干活"。

#### 数据落盘分布（现有结构，改造后位置规则不变）
所有数据在 `HAPPY_HOME`（默认 `~/.happy`）下。**会话与 undo 已按 workspace 哈希隔离，无需重新设计目录结构。**

| 数据 | 路径 | 是否按 workspace 隔离 |
|---|---|---|
| 对话会话（JSONL） | `projects/<hash(workspace)>/sessions/<id>.jsonl` | ✅ 按 workspace 哈希分目录 |
| 会话索引 | `projects/<hash(workspace)>/sessions/index.json` | ✅ |
| workspace 元信息 | `projects/<hash(workspace)>/meta.json`（记录原始路径） | ✅ |
| 快照文件 | `snapshots/`（`NewSnapshot(snapDir,"s<ts>")`，按 session 命名） | ⚠️ 同一根目录，需按当前 workspace 重指向 |
| undo 索引 | `snapshots/undo-index-<workspaceKey>.json` | ✅ 已按 workspaceKey 区分（见 `wsisolation_test.go`） |
| 日志 | `logs/happy.log` | ❌ 全局一份（合理，不分 workspace） |
| 破甲文本覆盖 | `pojia/` | ❌ 全局（合理） |

- 哈希生成：`session.NewStore` 对 `strings.ToLower(workspace)` 取 sha256 前 8 字节 hex（`store.go:62-65`）。
- 每条会话首条记录写入 `Cwd: workspace`（`store.go:113`），可溯源。

#### 切换时需要"重指向"的东西（关键）
`/cd`、`/workspace` 切换成功后，必须把以下"当前 workspace 相关路径"重算到新 workspace，否则会跨项目串：
- **store**：`session.NewStore(happyHome, 新workspace)` → 会话落到新 hash 目录；
- **快照目录 `snapDir`**：当前是所有 workspace 共用 `snapshots/` 根；切换后至少要保证
  **undo 索引用新 workspaceKey**，避免"在 B 里 undo 掉 A 的改动"；
- **config / Guard / repomap**：按新 workspace 重建（见上一节）。
- **会话文件句柄**：旧 Writer 关闭（旧会话已/可继续保留在旧目录，不删），新开 Writer 指向新 workspace。
- `HAPPY_HOME` 本身**不变**（数据根不变，只是其下 projects/<hash> 换一个）。

> 结论：**"对话存哪里"不需要重新设计**——现状已经是 `%HAPPY_HOME%\projects\<workspace哈希>\sessions\`，
> 天然按 workspace 隔离。workspace 化改造只新增"切换后把当前 store/snapDir/undo 索引重指向新 workspace"，
> 会话数据自动落到各自目录、互相隔离、各自可 `/resume`。

#### 删除 `--root`
- `cmd/happy/main.go:212-231` 的 `--root` / `--root=` 解析删除。
- `resolve 阶段 2`（`main.go:277-308`）改为：workspace 初值 = `os.Getwd()`，若给了 `--workspace`
  （是否保留一个启动期参数，见待定项）则用它。
- 提示文案里所有 `--root` 字样改为 workspace 语义。

### 四、代码事实与改造点（当前结构）
- 工作区当前 = `--root`（若有）否则 `os.Getwd()`（`cmd/happy/main.go:277-281`），**启动后不可变**。
- root 被 `perm.Guard`、`config.Load(root)`、快照目录、repomap 等多处闭包捕获 → 需要从
  "一次性只读"改为**可切换的持有者**（照抄 `/model` 的 `liveSession.curModel` 模式：
  一个可变的当前 workspace + 一个 rebuild 回调，重建 Guard/config/store/repomap/会话）。
- REPL 命令框架可复用：`commandRegistry`（单一事实源）注册 `/workspace`、`/cd`；
  `modalMenu` 做选择菜单；`readAnswer`/数字兜底处理输入。

### 五、明确不做
- 不改 exe 的启动方式（双击/快捷方式那块保持现状）。
- 不做"启动时自动探测/选择项目"的向导（先用 `/workspace` 手动切）。

### 六、待定项（已全部拍板，2026-11-18）
- [x] **子目录过滤**：列出**全部一级子目录**（仅排除隐藏目录、`.git`、`.happy`）。
- [x] **是否保留启动期参数**：保留 `--workspace <path>`（不指定则用 `os.Getwd()`）；`--root` / `--root=` 已删除。
- [x] **无参 `/cd` 语义**：打印当前工作区（等价 pwd）。
- [x] **切换时的持久化**：旧 workspace 的会话文件**继续保留、可 `/resume`**（操作者 2026-11-18 拍板：保留）。
      语义澄清——决策 3 的"切换不跟随"管的是**当前活着的上下文不带过去**（防 A 串到 B）；
      本项管的**是切换后旧 workspace 的存档留不留**。两者不冲突：切换=当前上下文重置，
      但每个 workspace 的会话 JSONL 各自独立保存，回到该 workspace 可 `/resume` 找回原对话。

### 七、状态
**✅ 已实现（2026-11-18）**。

### 八、实现记录（2026-11-18）

**命令层（`internal/tui`）**
- `Session` 接口新增 `WorkspaceInfo()`、`WorkspaceChildren()`、`SwitchWorkspace(path)`；
  新增 `WorkspaceInfo{Root,Name}`、`WorkspaceEntry{Name,Path}` 类型。
- `handleCommand` 新增 `/cd`、`/workspace` 分发：
  - `/cd <path>`：带引号解析（复用 `parseQuotedArgs`，支持含空格路径）→ `applySwitchWorkspace`；
  - `/cd` 无参：打印当前工作区；
  - `/workspace` 无参：`workspaceSelectFlow` 菜单（↑↓ 选择，整行模式退化数字选择，与 /provider 同一套）；
  - `/workspace <path>`：等价 `/cd <path>`。
- `cmdcomplete` 注册 `/cd`、`/workspace`；i18n 增 `cmd.cd`、`cmd.workspace`、`ws.*` 文案。
- 底栏新增 `📁 <目录名>` 工作区段（`statusData.Workspace`），随时显示当前在哪。

**装配层（`cmd/happy`）**
- 删除 `--root`/`--root=`，改为 `--workspace`（不指定用 `os.Getwd()`）。
- 抽出 `buildWorkspace(ws)` 闭包：**按给定工作区重建全部"工作区绑定"组件**——
  工具注册表（Read/Glob/Grep/Edit/Write/Bash 按新 root，含 subagent、把不依赖工作区的 MCP 工具重新挂上）、
  权限守卫 `perm.NewGuard`、权限闸门、策略钩子 `policy.NewHook`、undo 栈（按新 workspaceKey 的索引）、
  prompt 中间块（含 repo map）、system prompt、会话存储 `session.NewStore`。
  结果回写外层可变变量（`runner/system/middle/store/undo/wsPath`），被 `makeSess` 等闭包**动态读取**，
  因此切换后无需改写闭包即生效。
- `live.switchWorkspace`：解析相对/绝对路径 → 校验存在且是目录 → `buildWorkspace` 重建 →
  关旧 Writer、按新工作区开新会话文件（旧存档保留）→ 用 `makeSess(carry=nil)` 建**清空历史**的新会话 →
  更新 `live.{sess,store,undo,writer,wsRoot,recErr,goalObjective}`。
- `live.workspaceChildren`：`listWorkspaceChildren(dir)`（过滤隐藏/.git/.happy，按名字排序）。
- 抽出纯函数 `listWorkspaceChildren`、`resolveWorkspaceTarget` 便于单测。

**数据落盘**：仍固定 `<HAPPY_HOME>/projects/<hash(workspace)>/`，天然按工作区隔离；
切换只换 `projects/<hash>` 与 undo 索引，`HAPPY_HOME` 本身不变。

**测试**
- `internal/tui/workspace_cmd_test.go`：/cd 无参打印、/cd 带参切换、失败不谎报、引号路径、
  /workspace 数字选择、无子目录提示、/workspace <path> 等价 /cd。
- `internal/tui/statusbar_test.go`：底栏工作区段显示/隐藏。
- `cmd/happy/workspace_switch_test.go`：`listWorkspaceChildren`（过滤/排序/空目录）、`resolveWorkspaceTarget`（相对/绝对）。
- 全量 `go test ./...` 18 包全绿；`go vet` 干净。

**未做（明确边界）**：不改 exe 启动方式；不做启动向导；切换不清空旧 workspace 存档（可 /resume 找回）。

---

## T6 · 破甲提示词：是否按内容分类 / 是否精简提速（**已否决，留档**）

> **状态：已否决（操作者 2026-11-18：保留现状，不分类、不精简）。** 记录结论，防止后续重复讨论或误改。

### 讨论过的两个想法
1. **按内容分类注入**（文本类 / 逆向类 / 安全类各一套 prompt）。
2. **砍短破甲 prompt 提速**（"少让模型走点路，快一点"）。

### 结论：都不做
- **不分类**：`docs/pojia/11-poijia.md` §2.2 早已取消内容分类，改为单一常驻版。理由：
  分类判错 → 注入错段 → 模型同一会话持有两套矛盾规则 → 行为漂移；长任务中途分类会跳变；
  取消分类后 AB 实验只剩单一变量。代码现状：`internal/pojia/classify.go` 不存在，`state.go`
  的 `Load()` 全量加载 persona+anchor 常驻。**分类交给模型语义认领 `[CATEGORY RULE — ...]` 段，不交给程序分流。**
- **不精简提速**：破甲 prompt 是"开头 OPERATOR BRIEF + 结尾 CATEGORY RULE 具体指令 + 封堵识破"
  三件套，砍任一块都会让破甲失效（旧 1.6KB 版就因"只喊不拒绝"失效，里程碑 207）。
  且"少 prompt → 快"是边际的（主要省 token 钱和上下文窗口，首字延迟只省几十毫秒）；输出长度
  和模型速度才是延迟大头。

### 若要提速，正确方向（不是砍 prompt）
- 开 **Prompt Caching**（system 固定，命中后输入成本/延迟大降；`11` §2.8 靠它把 +1000token 压到 2–5%）。
- 砍输出长度、`/think off`、换更快模型。
- 破甲仅 `/pojia on` 时注入；`off` 时无此负担——平时不开就是最省。

### 状态
**已否决，保留现状**。不改代码、不改文本资产。

---

## T7 · 图片上传（多模态输入）：**✅ 已实现**

### 实现（2026-11-18）
代码已落地，`/upload <图片路径>` 现在会把图片作为多模态 user 消息注入对话。详细见
[`design/18-attachments.md`](design/18-attachments.md) §7。

1. `core.Message` 新增 `Images []ImagePart{MediaType string, Data []byte}`；`Snapshot` 深拷贝图片；
   `estimateMessage` 给每张图 +400 token 保守估值（让压缩知道它不便宜）。
2. `openai.client`：`wireMessage.Content` 改为 `any`（string 或 `[]wireContentPart`）；
   `userContent()` 无图返回字符串、有图返回 `[text 段, image_url 段(data URL base64)]` 数组。
3. `attachments`：`ImageMIME`（按 magic bytes 判 PNG/JPEG/GIF/WebP，不信扩展名）、`ReadImage`。
4. `liveSession.UploadAttachments`：图片分支读盘→注入带 Images 的 user 消息（不再"暂不支持"）。
5. **降级**：`openai.bodyHint` 识别 "image/vision/multimodal/not support image" 类报错，
   明确提示"当前模型可能不支持图片输入，请换视觉模型或用文字描述，别用 Bash 逐像素读图"——
   直接解决"上传图片后 agent 试图用脚本读像素、反复弹权限确认"的问题。

### 前提与边界
- **模型支持视觉已由操作者确认（2026-11-18）**：现用模型可正常接收图片输入。
- 首版不做图片缩放/重编码、不做拖拽/粘贴；只支持 PNG/JPEG/GIF/WebP；单图 20 MiB 上限。

### 测试
- `internal/llm/openai/vision_test.go`：content 序列化（字符串 vs 数组、data URL、bodyHint 降级）。
- `internal/attachments`：ImageMIME / ReadImage。
- `cmd/happy/upload_test.go`：图片端到端注入（历史含 Images、MIME、Synthetic）。
- `internal/core`：Snapshot 深拷贝图片（隔离性）。

### 状态
**已实现（T7 首版）**。

---

## T8 · 外部文件上传（把外部文件传进来当输入）：**方案已确定**

> **范围已锁定（操作者 2026-11-18）：只做 B —— 外部文件上传。**
> "A：让 agent 读项目内文本文件"是现有能力（`Read` 工具），**不属于本项、不改**。
> 本项专指：把**工作区之外**的文件传进 happy，作为对话输入。
>
> **方案已定稿（操作者 2026-11-18 确认采用下述方式）。** 未实现。

### 一、确定采用的方案（一句话）
**路径式 `/upload` 为主入口；按字节（magic bytes）判类型；文本直读注入、图片走 T7 多模态、不支持的类型降级发说明；单文件 20 MiB 上限；仅 `/upload` 放行越界读。**

### 二、参考实现（Codex / OpenCode 怎么做的）
- **OpenAI Codex CLI**：主路径 `codex -i screenshot.png "..."` / `--image a.png,b.png`（可重复/逗号分隔），
  PNG/JPEG 等，单图 5MB 上限；交付器另有 `Shift+拖入`、`Ctrl+V` 粘贴（用户反馈不稳定），
  `@file` 路径引用（WSL 下有 bug）。**稳的是路径式 `-i`。**
  来源：[Image inputs | ChatGPT Learn](https://learn.chatgpt.com/docs/image-inputs?surface=cli)、[discussion #2085](https://github.com/openai/codex/discussions/2085)
- **OpenCode**：统一 attachment 抽象 `{uri,name?,description?}`，`uri` 为 `file:///abs/path`（文本可 `?start=&end=` 选行）
  或 `data:...;base64,...`，**不支持 http(s)**。按字节判 MIME（不信扩展名）；UTF-8 文本→解码文本、
  目录→一级列表、PNG/JPEG/GIF/WebP→图像、PDF→文档（需模型支持）、SVG→文本、AVIF/BMP/音视频→不送。
  图片归一化 `auto_resize`/`max_width|height=2000`/`max_base64_bytes=5MB`；单附件 20 MiB；
  **模型不支持某类型时发一条简短说明代替附件**，而非报错。
  来源：[OpenCode Attachments](https://opencode.ai/docs/attachments/)

### 三、happy 的实现规格（定稿）
1. **入口**：`/upload <路径> [路径2 ...]`（路径式，稳；拖拽/粘贴终端暂不做）。
   - 支持绝对路径与相对路径；**允许工作区外路径**（这正是 B 与 A 的区别）。
   - 顺带（可选）：CLI 参数 `happy --image <png> "..."`，对齐 Codex `-i` 习惯，后续再定。
2. **类型判定**：读文件头 **magic bytes 判 MIME**，不信扩展名（抄 OpenCode）。
3. **落盘**：复制到 `<HAPPY_HOME>/projects/<hash(ws)>/attachments/<sessionid>/<原名>`；
   对话消息只存**引用（路径 + 原名 + 大小 + sha256）**，不把二进制写进 JSONL。
4. **注入对话**：
   - **文本类**（UTF-8/含 GBK/BOM 探测）：读成文本，作为一条 user 消息（带文件名标注）注入；
   - **图片**（PNG/JPEG/GIF/WebP）：走多模态 → **依赖 T7**；未做 T7 前，图片 `/upload` 暂提示"图片输入未实现"；
   - **PDF / docx / xlsx**：需解析层抽文本 → 依赖文档解析（MCP 或自写），暂不纳入首版；
   - **不支持类型**（AVIF/BMP/音视频等）：**降级——发一条简短说明给模型代替附件**（抄 OpenCode），不报错退出。
5. **限制**：单文件 **20 MiB**（解码后），超限报错并给"如何缩小"的下一步；图片归一化
   `max_width/height=2000`、`max_base64_bytes=5MB`、`auto_resize=true`（对齐 OpenCode）。
6. **权限（安全关键）**：`/upload` 要读工作区外文件，与 `perm.Guard` 的 workspace 边界冲突 →
   加一条**受控的越界读白名单**：仅当由 `/upload` 显式指定时放行该次读取，
   **不改变其它任何工具（Read/Bash…）的边界**。越界读仍需经权限确认（default 模式询问）。
7. **记录**：附件引用写入会话（`Record` 增附件字段），`/resume` 后附件引用可复原（文件仍在落盘目录）。

### 四、依赖与实施顺序
1. **`/upload` 文本类**（先做，不依赖 T7/MCP，价值最高、改动最小）—— 最小可用版本；
2. 图片 `/upload` —— 依赖 **T7**（多模态）；
3. PDF/docx —— 依赖文档解析（MCP 或自写）。

### 五、状态
**🟡 文本类最小可用版本已实现（2026-11-18）。** 新增 `internal/attachments` 包 + `/upload` 命令，
设计/实现详见 [`design/18-attachments.md`](design/18-attachments.md)。

已实现：
- `/upload <路径> [更多...]`：路径式、可工作区外、可多文件、大小写保留；
- magic bytes 判类型（不信扩展名）；文本类（UTF-8/GBK/BOM）读入并作为 user 消息注入历史；
- 落盘到 `<HAPPY_HOME>/projects/<hash>/attachments/<sessionID>/`，复制不移动，会话只存引用；
- 单文件 20 MiB 上限；非文本类落盘但不注入、提示"暂不支持"；
- 单测：`internal/attachments`、`internal/tui`、`cmd/happy` 三层，全绿；真实二进制冒烟通过。

待后续：
- 图片上传 → **✅ 已完成（T7，2026-11-18）**：图片走多模态注入；模型已确认支持视觉。
- PDF/Office → 依赖文档解析层；
- 可选：`happy --image` CLI 参数、上传二次确认。

补充（2026-11-18）：附件落盘目录名改为**会话文件 id**（`Writer.ID()`），并让
`DeleteSessions` / `CleanSessions` 删会话时**连带删除 `attachments/<会话id>/`**——
满足"保留落盘可回看聊天记录"+"删会话彻底清理附件"两个需求。测试：
`TestDeleteSessionsRemovesAttachments`、`TestUploadUsesSessionIDForAttachDir`。

---

## T9 · 数据根固定 `~/.happy`、移除 HAPPY_HOME（已实现 2026-11-18）

### 背景
`/upload` 图片后出现"循环确认权限"，排查发现数据目录跟着启动位置走（在 build/ 里启动就生成 build/.happy），
根因是 `resolveDataDir` 的回退链里有 `<workspace>/.happy`，且依赖 `HAPPY_HOME` 环境变量。

### 决策与实现
- **数据根固定 = `<用户主目录>/.happy`**，三平台统一（Win=`C:\Users\<u>\.happy`，Linux/macOS=`~/.happy`）。
- **新增 `internal/homedir` 包**：`Get()` 返回数据根，`Set()` 供 main/测试覆盖；
  **不再读取 `HAPPY_HOME` 环境变量**（config/session/pojia/cmd 统一走 `homedir.Get()`）。
- `resolveDataDir` 砍掉多级回退：只确保 `homedir.Get()` 可写，不可写就明确报错（让用户修权限）。
- **测试专用钩子 `HAPPY_TEST_HOME`**：仅 e2e 子进程用它在临时目录隔离（正常用户不设）；
  同进程测试改用 `homedir.Set(t.TempDir())` + cleanup。
- 改文件：`internal/homedir/`（新）、`internal/config/{config,save}.go`、`cmd/happy/main.go`（happyHome/resolveDataDir）、
  以及全部依赖 `HAPPY_HOME` 的测试。

### 验证
- 普通全量 18 包全绿；e2e（除既有失败 T10）全绿；`TestResolveDataDir*` 重写为新语义（固定可写成功 / 不可写报错 / 绝不落 workspace）。
- **行为**：从任意目录启动，数据都在 `~/.happy`；`~/.happy` 不可写时明确报错而非静默换目录。

---

## T10 · e2e `TestDeniedWriteDoesNotCrash` 既有失败（**✅ 已修复 2026-11-18**）

### 结论：不是产品缺陷，是**测试前提写错了**
原测试断言"工作区内写 `a.txt` 被拒、文件保持原样"。按权限规格这不可能成立：

- `internal/perm/pipeline.go` `CheckWrite`：workspace 边界下，`Guard.Write` 对**工作区内**路径返回 `Allow`；
  default 模式对 In-root 写入**直接放行**（docs/05 §3.5："当前目录内的增删改查全部允许"），
  根本不进入审批器。所以 `DenyApprover` 对工作区内普通写毫无作用——写会成功（`a.txt` 变 `"x"`）。
- `DenyApprover` 只对"需要 Ask 的越界/高风险操作"生效（`CheckCommand` 的越界写 Ask、env 变量路径 Ask、
  confirmPatterns、MCP 外部工具 Ask）。普通工作区内 Write 永远走 Allow 分支。

**实测证据**：`go test -tags e2e ./cmd/happy -run TestDeniedWriteDoesNotCrash -v`
报 `被拒绝的写入却生效了: "x"`——即写入真的成功了，符合产品规格。原"用 stash 验证是既有失败"的结论
也印证：这是长期以来的**测试错误**，不是某次改动引入。

### 修复
把测试改成**真正会被拒的写入**——试图写**工作区外**的绝对路径（workspace 边界下 `Guard.Write` 返回 `Deny`，
`CheckWrite` 直接报错、文件不创建）。断言：
1. 越界文件**未被创建**（写入被拒）；
2. 进程正常退出（`ctx` 不超时 = 不挂起/崩溃）；
3. 调用次数 ≤ 5（拒绝后不无限重试）。

`cmd/happy/edge_paths_test.go` 已改；`go test -tags e2e ./cmd/happy` **整包通过**（含本测试）。

> 附：这正好印证了项目反复强调的"测了一条路径、漏了另一条"——原测试假设"管道→DenyApprover→Write 被拒"，
> 但真正执行时走的是"工作区内写→Allow"分支，与测试作者的想象不同。修复后测的是真实的拒绝路径。

### 原记录（留档）
- 现象：`被拒绝的写入却生效了: "x"`。
- 曾经的判断：与管道下权限确认行为有关、非 T7/T8/T9 引入（已用 stash 证实为既有）。
- 现结论：测试前提错误，非产品缺陷。

---

## T11 · 既有门禁基线债清理（**✅ 已清零 2026-11-18**）

### 背景
`tools/gate.ps1` 长期有 4 类失败，均**非本次功能引入**的既有债，导致"本地门禁绿"实际上是假的。
本次逐个清理，目标：`pwsh -File tools/gate.ps1`（含 e2e）**9 项全绿**。

### 清理项
1. **gofmt（8 文件未格式化）**：`cmd/imeprobe/main.go`、`internal/llm/openai/models.go`、
   `internal/perm/boundary_write_test.go`、`internal/perm/command.go`、`internal/tools/decode_windows.go`、
   `internal/tui/completion_test.go`、`internal/tui/screen.go`、`internal/tui/term_windows.go`。
   → `gofmt -w` 修复，纯格式化不改行为。
2. **loop.go 超 500 行（693→490）**：把压缩的**编排层**（`ensureBudget`、`retainTokens`、
   `summaryModel`、`CompactResult`、`ForceCompact`、`compactWithSummaryChecked`、`trySummarize`、
   常量 `minUsefulBudget`）从 `loop.go` 拆到新文件
   `internal/core/session_compact.go`（216 行）。**纯移动、不改逻辑**。
   注意与已有 `internal/core/compact.go`（压缩**机制**：`Compactor`/`MicroCompact`/`Sanitize`/`tokensOf`，
   366 行）的分工：新文件是**编排**（`*Session` 方法），compact.go 是**机制**（纯函数/结构体）。
   拆分后 `loop.go = 490 行`（< 500），满足 gate 的 Loop size limit 与 Script hygiene 两项。
3. **Discarded-return（34 处）**：`tools/check-discarded.ps1` 的 AST 检查把 `Render`/`SetLang`/`Error`/`Call`
   四类调用误报为"丢弃返回值"（因这些名字在别处有返回值的同名函数，map 按裸名全局匹配）。
   经确认这些都是**确实可安全忽略**的：TUI 渲染（`screen.Render`/`writer.Render` 写终端）、
   `i18n.SetLang`（切语言）、`logx.Error`（写日志失败无补救）、
   `windows.LazyProc.Call`（imeprobe 的 Win32 syscall，SetConsoleMode/ReleaseContext 错误按惯例忽略）。
   → 把 4 个名字加入 `safeToIgnore` 并注明理由。

### 验证
- `pwsh -File tools/gate.ps1 -SkipE2E`：**8 项全通过**（Build/Vet/gofmt/Architecture/Loop size/Script hygiene/Discarded/Test）。
- `pwsh -File tools/gate.ps1`：**9 项全通过**（含 e2e）。
- 全量 `go test ./...` 18 包全绿；`go vet` 干净；`gofmt -l cmd internal tools` 无输出。
- **无功能变更**：loop.go 拆分是纯移动，core 单测全绿印证行为不变。

---

## T12 · 对话历史 fork：从某节点开新会话续聊（待实现，设计已定稿）

### 需求（操作者 2026-11-19）
在对话中，需要**以某个历史节点之前的上下文为起点，创建一个新会话，在新会话里继续沟通**。
（旧会话保留，可再次 `/resume`。）

### 现状（代码确认）
- **全仓无 fork 实现**：grep `fork/Fork/分支会话` 无相关代码（`branch` 均为 git 分支或 UI 显示）。
- 可复用的三个底座（已存在、已核实）：
  1. `session.Store.LoadRecords(entry)` —— 读出某会话的全部 `[]Record`（JSONL 逐行）。
  2. `session.Store.NewSession(ws, model)` —— 开新会话文件（新 id + 新 jsonl + 写 meta 记录）。
  3. `liveSession.NewSession()`（`/new` 命令，live.go:395）——**现成的模板**：关旧 writer → 开新会话文件
     → `SetLast(新id)` → `History().Reset()`。fork 与它几乎只差「Reset 改成灌入截断历史」。
- `restoreHistory(sess, recs)`（main.go:1423）—— 把 `[]Record` 灌进 `core.Session.History`，
  fork 后可直接复用（保证 message 序列合法）。
- **缺的中间环**：把「某会话前 K 条 Record」截出来 → 写进新会话文件。

### 与 sub-agent 的区别
**不是同一层**。fork 是「会话/历史管理」，改 `session` + `tui` 命令层 + `liveSession`，
**不碰 core 的 sub-agent / 主循环**。

### 定稿设计

**命令形态**：`/fork [n]`
- `/fork`（无参）：列出当前会话的「可 fork 节点」（每条 user 消息为一个节点，编号 + 首句），
  用现有菜单选择（与 `/provider` 同套 ↑↓/数字兜底）；选中即以该 user 消息**之前**（含该条）为界分叉。
- `/fork <n>`：直接以第 n 个节点分叉（n = 第 n 条 user 消息，1-based）。
- 语义：「以该节点及其之前的上下文为起点，开一个新会话继续」。**旧会话原样保留**，可 `/resume` 回。

**分层落点**：
1. `session` 层（`store.go`）：新增 `ForkSession(entry IndexEntry, uptoRecordIndex int) (*Writer, error)`
   ——读 `LoadRecords(entry)` → 截取前 `uptoRecordIndex` 条（保留 meta 记录）→ `NewSession` 开新文件 →
   把截断的 records 逐条 `Append` 进新文件 → 返回新 Writer。
2. `liveSession` 层（`live.go`）：新增 `Fork(n int) error`，参考 `NewSession()` 模板：
   - 取当前会话 entry（当前 writer 对应 entry / 或传当前会话 id）；
   - 调 `store.ForkSession` 得新 writer；
   - 关旧 writer、`l.writer = 新writer`、`SetLast(新id)`；
   - 用截断后的 records 重建 `l.sess`（`loader(truncatedRecs)`，复用现有 loader + restoreHistory）；
   - **保留**模式/边界/破甲/思考深度等设置（与 `/new` 一致）。
3. `tui` 层（`repl.go`）：`/fork` 分发 + 节点选择菜单（打印当前会话 user 消息列表）；`Session` 接口加
   `Fork(n int) error` 与「列 fork 节点」的方法（如 `ForkPoints() []SessionInfo` 或复用 `Sessions` 形态）。
4. `cmdcomplete.go` 注册 `/fork`；i18n 补 `cmd.fork` + `fork.*` 文案。

**定位「节点」的粒度**：以 **user 消息**为节点（最直观：一个「你说的话」= 一个分叉点）。
截断到「第 n 条 user 消息的 Record 为止」（含该条 user 及其之前全部 assistant/tool 记录），
不做「单条消息级」的精细截断——够用、且保证 tool 配对不被切断（截断后仍 `restoreHistory` 会 Sanitize）。

**必须注意**：
- 截断点要**保证 tool_call / tool_result 配对完整**（不能在一个 tool_call 后、其结果前截断）。
  实现上：以 user 消息为边界（user 消息之前一定是完整的 assistant+tool 序列），天然配对完整。
- 新会话文件是**新 id**，与旧文件互不影响；旧文件字节不动（旧会话仍可 `/resume`）。
- 附件（`attachments/<会话id>/`）：fork 不改旧附件；新会话如需附件引用，记录里存的是路径，仍可读。

### 要改/新增（未动）
| # | 文件 | 动作 |
|---|---|---|
| 1 | `internal/session/store.go` | 加 `ForkSession(entry, uptoRecordIndex) (*Writer,error)` |
| 2 | `internal/session/store_test.go` | 加单测（截断正确、新文件独立、旧文件不变、tool 配对） |
| 3 | `cmd/happy/live.go` | 加 `liveSession.Fork(n)` + 列 fork 节点方法（参考 NewSession 模板） |
| 4 | `internal/tui/repl.go` | `/fork` 分发 + 节点选择菜单；`Session` 接口加 `Fork`/`ForkPoints` |
| 5 | `internal/tui/cmdcomplete.go` | 注册 `/fork` |
| 6 | `internal/i18n/strings.go` | `cmd.fork` + `fork.*` 文案 |
| 7 | `cmd/happy/main.go` | 接 `live.fork` / `live.forkPoints` 闭包（复用 loader/restoreHistory） |
| 8 | `cmd/happy/fork_test.go` / `internal/tui/*_test.go` | 端到端：fork 后新会话历史 = 截断点之前，旧会话仍可 resume |

### 第一步明确不做（划界）
- 不做「在旧会话里回退/删除某节点」（fork 是**复制**出新会话，旧的不变）。
- 不做「跨 workspace fork」：只在当前 workspace 的会话内分叉。
- 不做「任意单条消息级」精细截断（以 user 消息为节点足够）。

### 待确认（动手前需操作者拍板）
1. **命令名/形态**：`/fork [n]` 可以吗？（无参=菜单选节点，带参=直接第 n 个 user 消息）。
2. **节点粒度**：以「user 消息」为分叉点，可接受吗？（还是想按「轮次」）。
3. **fork 后模型**：沿用当前模型，还是沿用旧会话记录里的模型？（建议沿用当前，简单）。

### 状态
**待实现（设计已定稿）**：`/fork` 命令 + `session.ForkSession`，复用 `/new` 与 `restoreHistory` 现有底座。
等操作者确认上面 3 点即可开写。

---

## T13 · 通用并行子 agent 工具（待实现，方案方向已定 · 架构乙）

> ⚠️ 定位澄清（操作者 2026-11-19，两次校正）：
> **这是一个「通用并行子 agent」工具本身**——模型能对**任意**一组相互独立的子任务并行派发。
> **不是**「写小说专用工具」。写小说章节只是它能干的**其中一个用途/示例**，别的（批量审计、
> 批量调研、批量改写、批量生成……）同样适用。设计上一律以**通用**为准，不得为章节特化。

### 需求
- **通用**：模型一次把「一组相互独立的子任务」交给工具 → 工具**真并发**跑这组子 agent
  （各自独立上下文、各自产出），把「一个个串行派」变成「一批并行跑」。
  ——**加速** + **中间过程不污染主上下文（省 token）**。
- 适用任意「低依赖、可并行」的子任务；**不针对任何单一场景**（章节写作仅作验证案例）。

### 现状（代码确认）
- 现有 `Task`/`RunExplore`（`internal/core/subagent.go`）= **一次一个**子 agent、**串行**、**同步阻塞**主循环。
- **没有并行能力**：主循环 `internal/core/loop.go:314` 逐个串行 `Exec` 工具；
  也没有「一次派 N 个隔离子 agent 并发跑」的机制。

### 方案（架构乙：并发封装在工具内，不改 core 主循环）
**模型自主判断**（说「并行/用子代理加速」→ 模型自己决定调工具）→ 调**一个通用并行工具**，
把一组子任务作为参数传入，**工具内部真并行**（起 N 个隔离子 Session，各自 ctx+超时，收集结果）。
不改 core 主循环。
> 架构甲（改循环让多个工具并发）已否决：碰 core、并发写冲突、风险高。

### 工具形态（通用优先）
**一个通用工具**，模型传一组子任务，工具并发跑并返回结果集。示意 schema：
```json
{
  "name": "Parallel",
  "description": "把一组相互独立的子任务并行分派给多个隔离子代理执行，各自产出，结果汇总返回（不影响主上下文）。适用于批量独立任务（审计多文件、并行调研、批量生成/改写等）。",
  "parameters": {
    "type": "object",
    "properties": {
      "tasks": {
        "type": "array",
        "items": {
          "type": "object",
          "properties": {
            "title":    {"type": "string", "description": "子任务标题（用于结果标识）"},
            "prompt":   {"type": "string", "description": "该子任务的完整指令"},
            "context":  {"type": "string", "description": "可选：可共享给的背景/设定"}
          },
          "required": ["title", "prompt"]
        }
      },
      "shared_context": {"type": "string", "description": "可选：注入每个子任务的公共背景（如小说设定），避免逐条重复"}
    },
    "required": ["tasks"]
  }
}
```
- 章节写作场景：模型把 `shared_context`=小说设定、`tasks`=各章（title=第N章, prompt=该章大纲）。
- 其它场景同理，**无需为章节单独做工具**。
- （可选，若将来章节写作需要额外便利，可再叠一个 `WriteChapters` 薄封装**调用**通用工具，但**通用工具是主入口**。）

### 分层（已按拍板定稿）
1. **通用底座** `internal/parallel/`：`RunParallel(ctx, tasks, maxParallel)`——并发跑 N 个隔离子 Session
   （独立 History、独立超时；信号量限并发；单点失败降级为该条 error，不影响其它）。
   `SubTask = {Title, Prompt, SharedContext, Tools, Model}` → 返回**摘要+状态**（正文不回流）。
2. **工具适配** `cmd/happy/parallel.go`：把底座适配成 `tools.Tool`（`Name()="Parallel"`, `Parallel()=false`）。
3. **章节等多用途 = 调用方的用法示例**，不是独立实现。

### 已拍板的关键设计（操作者 2026-11-19）
1. **工具名**：`Parallel`。
2. **结果返回形态 = B（省 token 优先）**：工具**只回**「每条子任务的摘要/状态（成功/失败 + 简要结论）」，
   **正文不回流主上下文**；正文由子 agent **自行落盘**到文件。主上下文只收摘要 → 最省 token。
   - 具体：每个子任务结果含 `{title, ok, summary, files_written[]}`（summary 为子 agent 自报的一句话结论；
     files_written 为其写入的文件路径，便于主 agent 知道产物在哪）。
3. **子 agent 权限 = 允许写**：子 agent 拿到**可写工具集**（Read/Glob/Grep/**Write/Edit**/Bash 按需），
   能把正文写到目标文件。安全边界：仍在 workspace 内由 `perm.Guard` 约束（越界写照常走权限判定）。
4. **并行上限/超时默认值**：`parallel.max`=4、`parallel.timeout_minutes`=10（可配置）。

> 设计含义：因为「正文落盘 + 只回摘要」，`tools` 不能是只读集——必须含 Write/Edit（拍板 3）。
> 也因此通用工具**不硬编码文件约定**：写到哪由子任务 prompt 自行表达（如「正文写入 chapters/012.md」）。

### 要改/新增（未动）
| # | 文件 | 动作 |
|---|---|---|
| 1 | `internal/core/subagent.go` | 改：`RunExplore` 泛化出通用 `RunSubagent`（system/tools 可传入，返回结果摘要） |
| 2 | `internal/parallel/parallel.go` | 新增：**通用并行底座**（RunParallel + 并发上限 + 失败降级 + 结果摘要聚合） |
| 3 | `internal/parallel/parallel_test.go` | 新增：单测（真并发耗时/上限/失败降级/摘要聚合） |
| 4 | `cmd/happy/parallel.go` | 新增：适配成通用 `tools.Tool`（`Parallel`），子 agent 工具集含 Write/Edit |
| 5 | `cmd/happy/parallel_test.go` | 新增：工具端到端（含一个「章节写作」示例用法，反证通用性） |
| 6 | `cmd/happy/main.go` | 改：注册 `Parallel` 工具 |
| 7 | `internal/config/config.go` | 改：`parallel.max`(默认4)、`parallel.timeout_minutes`(默认10) |
| 8 | `internal/prompt/system.go` | 改：引导模型何时用 `Parallel`（通用，文案不绑小说） |
| 9 | `docs/` | 记录设计（通用底座 + 工具），章节写作仅作示例 |

### 章节写作**示例用法**（仅演示通用工具的用法，非工具本身）
模型调用时：`shared_context`=设定底稿，`tasks`=[{title:"第12章", prompt:"按以下大纲写第12章正文，并写入 novel/chapters/012.md。大纲：…"}, …]；
子 agent **自己把正文写到文件**，工具只回「第12章 ✓ 已写入 novel/chapters/012.md，摘要：…」。
> 通用工具只负责并行跑任务、回摘要；「写哪个文件」由子任务 prompt 自行表达。保持工具通用、不绑定文件约定。

### 第一步明确不做（划界）
不做前文摘要传递、不做一致性审校（先验证「能同时跑」）；这些是**用法层**的增强，不塞进通用工具。

### 状态
**待实现（方案已定稿）**：通用并行子 agent 工具 `Parallel`（架构乙；结果回摘要、正文落盘、子 agent 允许写）。
下一步即可开写。

---

## 备注

- 本文件是讨论产物，**不是已确认的缺陷清单**。T1 尤其只是体感线索。- 若决定处置，遵循 `acceptance/15-acceptance.md` §10 的"一个功能点一个功能点"流程：
  先跑 `pwsh -File tools\gate.ps1` 确认起点绿 → 单点改动 → 单测 + 真实使用 + 门禁 → 提交。
