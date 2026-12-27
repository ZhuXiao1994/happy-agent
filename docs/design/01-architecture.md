# 01 · 总体架构与包结构（历史设计愿景）

> **历史设计文档（archive/historical）**：本文件记录项目启动初期的分层设想与包结构规划（其中 Bubble Tea、`planner.go`、`lenient.go`、`tui/app.go` 等未按此命名落地，且 Web 前端 `--web` 为后期演进）。**以代码为准的真实包结构、启动链路与调用关系请看 [`../acceptance/16-impl-architecture.md`](../acceptance/16-impl-architecture.md)**。以下保留原稿供设计原则与历史溯源。

## 1. 设计原则

1. **核心与外壳分离**。`core` 不知道 TUI 存在，TUI 不知道 LLM 协议细节。二者通过事件流单向通信。
2. **不用 agent 框架**。见 §7。
3. **接口都在消费方定义**，不在实现方定义（Go 惯例）。谁用谁定，避免抽象泄漏。
4. **单一数据流**。请求从上往下流传，事件从下往上冒。禁止 UI 直接调用工具或 provider。
5. **显式优于隐式**。不搞反射注册、不搞全局单例、不搞 init() 副作用。所有依赖在 `main` 里组装。
6. **可测试性优先**。工具层、循环层必须能在无网络、无 TUI 的情况下单测。

## 2. 分层视图

```
┌─────────────────────────────────────────────────────────────┐
│  L4  入口层    cmd/happy/                                    │
│      解析参数 → 读配置 → 组装依赖 → 启动 REPL 或单次任务      │
└──────────────────────────┬──────────────────────────────────┘
                           │
┌──────────────────────────▼──────────────────────────────────┐
│  L3  表现层    internal/tui/                                 │
│      Bubble Tea Model。只做两件事：                          │
│      ① 把用户输入转成 core.Command                            │
│      ② 订阅 core.Event 并渲染                                │
│      不做任何业务判断，不发 LLM 请求，不碰文件                │
└──────────────────────────┬──────────────────────────────────┘
                           │  Command ↓        Event ↑
┌──────────────────────────▼──────────────────────────────────┐
│  L2  编排层    internal/core/            ← 系统心脏          │
│      ┌─────────────────────────────────────────┐            │
│      │ session.go   会话生命周期 / 状态机        │            │
│      │ loop.go      Agent 主循环                │            │
│      │ context.go   消息历史 + 压缩调度          │            │
│      │ planner.go   工具调用分批（串行/并行）     │            │
│      │ reporter.go  事件发射                    │            │
│      └─────────────────────────────────────────┘            │
└──────────────────────────┬──────────────────────────────────┘
                           │
┌──────────────────────────▼──────────────────────────────────┐
│  L1  能力层                                                  │
│  ┌─────────────┐ ┌──────────┐ ┌────────┐ ┌────────────────┐ │
│  │ internal/   │ │ internal/│ │internal│ │ internal/mcp/  │ │
│  │ llm/        │ │ tools/   │ │/perm/  │ │ MCP 客户端     │ │
│  │ Provider    │ │ 6 个工具  │ │ 权限   │ │ (v1.5)         │ │
│  └─────────────┘ └──────────┘ └────────┘ └────────────────┘ │
│  ┌─────────────┐ ┌──────────┐ ┌──────────────────────────┐  │
│  │ internal/   │ │ internal/│ │ internal/prompt/         │  │
│  │ repomap/    │ │ session/ │ │ system prompt 模板       │  │
│  │ tree-sitter │ │ 持久化   │ │                          │  │
│  └─────────────┘ └──────────┘ └──────────────────────────┘  │
└─────────────────────────────────────────────────────────────┘
```

**依赖方向严格单向：L4 → L3 → L2 → L1。** L1 之间只允许 repomap→tools（tools 调 repomap 查符号），其他禁止横向依赖。

## 3. 包结构

```
happy-agent/
├── go.mod                          module github.com/<user>/happy-agent
├── main.go                         仅 3 行：os.Exit(cli.Run())
├── cmd/
│   └── happy/
│       └── main.go                 参数解析、组装、启动
├── internal/
│   ├── core/                       ★ 系统心脏，禁止依赖 tui/cmd/config
│   │   ├── session.go              Session 类型、状态机、生命周期
│   │   ├── loop.go                 Run(): 主循环
│   │   ├── message.go              消息类型定义（见 02 §2）
│   │   ├── event.go                Event 类型定义（见 07 §3）
│   │   ├── command.go              Command 类型定义（见 07 §3）
│   │   ├── context.go              上下文窗口管理 + 压缩触发
│   │   ├── planner.go              工具调用分批策略
│   │   └── loop_test.go            用 fake provider 覆盖所有分支
│   │
│   ├── llm/                        LLM 抽象与实现
│   │   ├── provider.go             Provider 接口、Request/Delta、Caps
│   │   ├── registry.go             provider 注册表（按名字造实例）
│   │   ├── openai/                 OpenAI 兼容实现（覆盖 90% 场景）
│   │   │   ├── client.go
│   │   │   ├── stream.go           SSE 解析
│   │   │   ├── toolcall.go         工具调用增量拼装
│   │   │   └── lenient.go          ★ 宽容 JSON 解析（见 06 §5）
│   │   └── fake/                   ★ 测试用：脚本化响应
│   │
│   ├── tools/                      工具实现
│   │   ├── tool.go                 Tool 接口、Registry、Schema 生成
│   │   ├── read.go                 Read
│   │   ├── edit.go                 Edit（str_replace）
│   │   ├── write.go                Write
│   │   ├── bash.go                 Bash
│   │   ├── glob.go                 Glob
│   │   ├── grep.go                 Grep（调 ripgrep）
│   │   ├── truncate.go             ★ 输出截断统一策略
│   │   └── *_test.go               每个工具的真实文件系统测试
│   │
│   ├── perm/                       权限
│   │   ├── policy.go               规则类型、加载
│   │   ├── guard.go                路径守卫（工作区边界）
│   │   ├── command.go              命令分析（危险模式）
│   │   └── decision.go             Allow / Ask / Deny
│   │
│   ├── repomap/
│   │   ├── map.go                  repomap 数据结构
│   │   ├── parser.go               tree-sitter 封装
│   │   ├── rank.go                 符号重要性排序（PageRank）
│   │   └── cache.go                磁盘缓存（按 git commit 失效）
│   │
│   ├── session/                    持久化
│   │   ├── store.go                读写会话（JSONL）
│   │   ├── snapshot.go             文件快照
│   │   └── dir.go                  数据目录解析
│   │
│   ├── prompt/
│   │   ├── system.go               system prompt 组装
│   │   ├── templates/              各 profile 的模板（代码/小说/逆向）
│   │   └── tools_rules.go          工具使用规则片段
│   │
│   ├── config/
│   │   ├── config.go               配置文件结构 + 合并
│   │   └── discover.go             配置文件发现（多级）
│   │
│   ├── mcp/                        MCP 客户端（v1.5）
│   │   ├── client.go
│   │   └── bridge.go               把 MCP tool 包装成 tools.Tool
│   │
│   └── tui/                        Bubble Tea（见 07）
│       ├── app.go                  根 Model
│       ├── update.go               Msg 分发
│       ├── view.go                 布局
│       ├── comp/
│       │   ├── transcript.go       对话流渲染
│       │   ├── input.go            输入框
│       │   ├── diffview.go         diff 预览
│       │   ├── approve.go          权限确认弹窗
│       │   ├── status.go           状态栏（token/耗时/模型）
│       │   └── spinner.go
│       └── style/
│           └── theme.go            lipgloss 样式集中定义
└── docs/                           本目录
```

## 4. 核心接口

以下接口是系统骨架。**先定接口，再写实现。**

### 4.1 Provider（消费方：core）

```go
package llm

// Request 一次模型请求。字段是 provider 无关的最小公共集。
type Request struct {
    Model       string
    System      string        // system prompt 单独列出，便于缓存和不同 API 映射
    Messages    []Message      // 不含 system
    Tools       []ToolSpec
    MaxTokens   int
    Temperature float64
}

// Delta 流式增量。一次响应由多个 Delta 拼成。
type Delta struct {
    Text      string       // 文本增量
    ToolCall  *ToolCallDelta // 工具调用增量，nil 表示本块无工具
    Usage     *Usage       // 通常在最后一块
    StopReason StopReason
    Err       error        // 流内错误（如内容过滤）
}

type Provider interface {
    Name() string
    Caps() Caps
    // Stream 返回一个只读通道，通道必然会被关闭。
    // ctx 取消时通道必须尽快关闭且不再发送。
    Stream(ctx context.Context, req Request) (<-chan Delta, error)
}
```

### 4.2 Tool（消费方：core）

```go
package tools

type Tool interface {
    Name() string
    // Schema 返回 JSON Schema，用于生成 API 的 tools 字段。
    Schema() json.RawMessage
    // Describe 返回给模型看的一句话说明（不是给人类看的）。
    Describe() string
    // Parallel 表示同一批调用中可以并发执行。
    // 只读工具返回 true；有任何副作用的返回 false。
    Parallel() bool
    Exec(ctx context.Context, args json.RawMessage) Result
}

// Result 是工具执行的统一返回。
// 关键设计：错误不通过 error 返回，而是作为 content 回给模型，
// 让模型有机会自我纠正（见 03 §5）。
type Result struct {
    Content  string  // 给模型看的文本
    Display  Display // 给 UI 用的结构化信息（diff、表格等），可 nil
    IsError  bool    // true 表示工具执行失败，但流程继续
}

type Display interface {
    Kind() string  // "diff" | "output" | "list" | "none"
}
```

### 4.3 Approver（消费方：core，实现方：tui）

权限确认天然需要阻塞等待 UI。用接口反向注入，避免 core 依赖 tui。

```go
package perm

// Approver 由 UI 层实现。core 只依赖这个接口。
type Approver interface {
    // Approve 阻塞直到用户做出决定。
    // ctx 取消时返回 DecisionDeny。
    Approve(ctx context.Context, req ApprovalRequest) Decision
}

type ApprovalRequest struct {
    Tool    string
    Args    json.RawMessage
    Preview string    // 人类可读的操作预览，如 diff
    Risk    RiskLevel // Low / Medium / High
}
```

### 4.4 Store（消费方：core）

```go
package session

type Store interface {
    // Append 追加一条事件到当前会话。必须尽快落盘（崩溃不丢已完成的轮次）。
    Append(ctx context.Context, ev Event) error
    // Snapshot 在执行有副作用的工具前保存被修改文件的原内容。
    Snapshot(ctx context.Context, paths []string) (SnapID, error)
    // Restore 回滚到某个快照。
    Restore(ctx context.Context, id SnapID) error
    // Load 恢复历史会话。
    Load(ctx context.Context, id SessionID) ([]Event, error)
}
```

### 4.5 Guards（L1 之间的约束）

用编译期断言防止越界依赖。`core` 包里加：

```go
// internal/core/no_ui_deps_test.go
//go:build test
func TestCoreHasNoUIPackageDeps(t *testing.T) {
    // 用 go list -deps 扫描 core 的依赖闭包，
    // 断言不包含 internal/tui、internal/cmd、internal/config
}
```

## 5. 数据流：一次完整的任务

以「把 foo.go 里的 panic 改成返回 error」为例：

```
① 用户在 TUI 输入
      │
② tui 生成 core.Command{Kind: UserMessage, Text: "..."}
      │  （发到 core 的 command channel）
      ▼
③ core.Session.Run()：
     - 组装 Request（system prompt + repo map + 历史 + 工具 schema）
     - 发 Event{Kind: RequestStarted, Tokens: 12000}
      │
④ provider.Stream() → 逐块 Delta
      │
⑤ core 把 Delta 转为 Event{Kind: TextDelta} 发到事件通道
      │
⑥ tui 收到 TextDelta → 打字机渲染
      │
⑦ 模型返回 tool_call: Read{path: foo.go}
     core → planner 判定并行批次 → tools.Read.Exec()
      │
⑧ core 发 Event{Kind: ToolStarted / ToolFinished}
     tui 渲染工具卡片
      │
⑨ 模型返回 tool_call: Edit{old_string, new_string}
     core → perm 判定 → Ask → approver.Approve() 阻塞
     tui 弹 diff 预览 → 用户按 y
      │
⑩ core → snapshot 保存原文件 → tools.Edit.Exec()
      │
⑪ 模型返回纯文本（无工具调用）→ 循环结束
      │
⑫ core 发 Event{Kind: TurnFinished}
      tui 渲染最终回答 + 本次改动摘要
```

**关键点**：整个过程 core 只做一件事——推进状态机并发射事件。所有"人机交互"（确认、渲染、输入）都在 UI 层，通过接口回调进入。

## 6. 并发模型

```
main goroutine
  └── tui.Program.Run()          ← Bubble Tea 自己的事件循环
          │
          ├── core.Session goroutine   ← 独立，可被 ctx 取消
          │      ├── provider 流读取
          │      └── 工具执行（最多 N 个并发）
          │
          └── 事件通道（buffered chan Event, cap=64）
```

规则：
- **Bubble Tea 的 Model 只在主 goroutine 被修改**。core 的事件通过 `chan Event` 转成 `tea.Msg` 投递，绝不在子 goroutine 里改 Model。
- **core 的 goroutine 只有一个**。同一时刻只有一个 turn 在跑，防止并发修改会话历史。
- **工具执行用 `errgroup` 限制并发度**，默认 4。
- **所有 goroutine 必须响应 ctx.Done()**。Ctrl+C 一次取消当前 turn，两次退出程序。

## 7. 为什么不用 agent 框架

这是本项目最重要的一条决策，值得展开说明。

现有 Go agent 框架（eino、langchaingo 等）的共同问题：

1. **它们替你决定上下文裁剪策略。** 而上下文策略是 agent 好用的核心。藏在框架里的 pruning 逻辑你不能改，只能绕着走。
2. **抽象层让你读不懂自己的系统。** 出了问题（模型乱调工具、上下文爆炸）你要先读框架源码，再读自己的代码。单人维护的产品承受不起这个成本。
3. **框架的图编排（graph/chain）与 agent 循环本质冲突。** Agent loop 是一个带状态的不定长循环，硬套 DAG 会引入大量样板。
4. **迁移成本。** 框架升级会破坏你的 prompt 假设。而这些东西一旦上线就非常难改。

**我们只依赖**：
- `openai-go`（或直接手写 HTTP + SSE，见 06 §2）——协议层
- `modelcontextprotocol/go-sdk`——MCP 协议
- `charm.land/bubbletea/v2` + lipgloss + bubbles + glamour——TUI
- `go-tree-sitter/tree-sitter`——语法解析
- 标准库 `net/http`、`os/exec`、`encoding/json`、`context`

**自己写**：agent loop（约 400 行）、tool registry（约 200 行）、context 管理（约 300 行）、权限（约 300 行）。

总量不到 1500 行，但每一行你都能解释为什么这么写。

## 8. 错误处理约定

| 层 | 策略 |
|---|---|
| Provider 网络错误 | 指数退避重试 3 次（429/5xx/超时）；401/400 立即失败并给出可操作提示 |
| Provider 流中断 | 保留已收到的部分内容，标记该轮失败，允许用户 `retry` |
| 工具执行失败 | **不中断循环**，把错误信息作为 tool result 回给模型（见 03 §5） |
| 工具 panic | recover 后转为 `IsError` 结果，附堆栈前 20 行 |
| 上下文超限 | 触发压缩 → 重试 → 仍失败则报错并建议 `/clear` |
| 配置错误 | 启动即失败，错误信息必须包含**文件路径和行号** |
| 用户取消 | 任何位置 ctx.Done() 都必须干净退出，不留半写文件 |
