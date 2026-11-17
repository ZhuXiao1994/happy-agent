# 02 · Agent 主循环

> 主循环是整个系统的引擎。本文档定义它的状态机、消息模型、终止条件和错误恢复。
> **实现约束：`internal/core/loop.go` 不超过 500 行。** 超了说明职责没拆对。

## 1. 状态机

```
                    ┌──────────────────────────────────────┐
                    │                                      │
                    ▼                                      │
   ┌────────┐   ┌──────────┐   ┌─────────────┐   ┌────────┴────────┐
   │  Idle  │──▶│ Think    │──▶│ ToolPhase   │──▶│  (回到 Think)   │
   └────────┘   └──────────┘   └─────────────┘   └─────────────────┘
        ▲             │               │
        │             │ 无 tool_call  │ 工具结果全部回填
        │             ▼               │
        │        ┌──────────┐         │
        └────────│ Done     │◀────────┘
                 └──────────┘
```

| 状态 | 含义 | 转出条件 |
|---|---|---|
| `Idle` | 等待用户输入 | 收到用户消息 → `Think` |
| `Think` | 等待模型响应（流式中） | 收到完整响应：有 tool_call → `ToolPhase`；无 → `Done` |
| `ToolPhase` | 执行工具 | 全部工具完成 → `Think`；被拒绝且有 deny → 视情况 `Done` |
| `Done` | 本轮结束，回到 `Idle` | — |
| `Aborted` | 用户取消 / 不可恢复错误 | — |

**`ToolPhase` 完成后必须回到 `Think`**，这是 agent 与 chatbot 的唯一本质区别。不要试图在工具执行后直接结束。

## 2. 消息模型

消息类型是系统的数据契约。**定义在 `core/message.go`，provider 层负责映射到自己协议的格式。**

```go
package core

type Role string

const (
    RoleUser      Role = "user"
    RoleAssistant Role = "assistant"
    RoleTool      Role = "tool"      // 工具结果
)

type Message struct {
    Role Role

    // 文本内容。user 消息和 assistant 的最终回答用这个。
    Text string

    // Assistant 发起的工具调用。一个 assistant 消息可含多个。
    ToolCalls []ToolCall

    // 只有 Role==RoleTool 时有值：对应哪个调用、结果是什么。
    ToolResult *ToolResult

    // 元数据，不发给模型，用于 UI 渲染和统计。
    Meta Meta
}

type ToolCall struct {
    ID   string          // provider 返回的 id；本地模型没有则本地生成
    Name string
    Args json.RawMessage
}

type ToolResult struct {
    CallID  string
    Content string   // 给模型的文本
    IsError bool
}

type Meta struct {
    Timestamp   time.Time
    Model       string
    InputTokens int
    OutputTokens int
    Duration    time.Duration
    CacheHit    bool          // 是否命中 provider 的 prompt cache
    Synthetic   bool          // true = 本消息由 harness 生成（如压缩摘要、系统提醒）
    Hidden      bool          // true = UI 不渲染（如 subagent 注入的中间结果）
}
```

### 2.1 关键约束

**约束 1：一次 assistant 响应的文本和工具调用必须在同一条消息里。**
拆成两条会导致部分 provider 报 400（tool_call 必须紧跟前文），也会丢失"模型说了什么才决定调什么"的上下文。

**约束 2：每个 ToolCall 都必须有对应的 ToolResult，且 ToolResult 必须紧跟在 assistant 消息后。**
如果某个工具因为拒绝/超时没有真正执行，**也要生成一条 IsError 的 ToolResult**，内容是拒绝原因。绝不能只跳过——否则下一次请求会因消息序列不合法而失败。这是新手最常见的 bug。

**约束 3：`Synthetic` 消息不能伪装成 user 消息发给模型。**
压缩摘要、系统提醒要用 provider 支持的对应角色（一般是 user + 特殊包裹），并在文本里明确标记 `<system-reminder>` 之类的边界，防止模型把它当成用户指令。

## 3. 主循环伪代码

```go
func (s *Session) Run(ctx context.Context) error {
    for {
        // 0. 中断检查
        select {
        case <-ctx.Done():
            return ctx.Err()
        default:
        }

        // 1. 轮次上限保护（见 §4 C3）
        if s.turn >= s.limits.MaxTurns {
            s.emit(Event{Kind: TurnLimitReached})
            return nil
        }

        // 2. 上下文预算检查 + 压缩（见 04）
        if err := s.ctxMgr.EnsureBudget(ctx); err != nil {
            s.emit(Event{Kind: Error, Err: err})
            return err  // 不可恢复：上下文管理失败
        }

        // 3. 组装请求
        req := llm.Request{
            Model:    s.cfg.Model,
            System:   s.prompt.Build(),
            Messages: s.history.Snapshot(),
            Tools:    s.registry.Specs(),
        }

        // 4. 流式调用，实时转发事件
        resp, err := s.callLLM(ctx, req)   // 内部处理重试
        if err != nil {
            if isRetryable(err) && s.retries < 3 {
                s.retries++
                continue
            }
            s.emit(Event{Kind: Error, Err: err})
            return err
        }
        s.retries = 0

        // 5. 落库 assistant 消息（含 tool_calls）
        s.history.Append(Message{
            Role:      RoleAssistant,
            Text:      resp.Text,
            ToolCalls: resp.ToolCalls,
        })
        s.turn++

        // 6. 终止条件：没有工具调用
        if len(resp.ToolCalls) == 0 {
            s.emit(Event{Kind: TurnFinished, Final: resp.Text})
            return nil
        }

        // 7. 执行工具（分批，见 03 §3）
        results := s.planner.Execute(ctx, resp.ToolCalls)

        // 8. 回填结果——注意：每个 call 都要有结果，见 §2.1 约束 2
        for _, r := range results {
            s.history.Append(Message{Role: RoleTool, ToolResult: &r})
        }

        // 9. 回到 Think
    }
}
```

### 3.1 为什么循环里没有「规划」步骤

有些实现会在每轮前插入一个"先规划再执行"的额外 LLM 调用。**我们不做**，原因：

- 多一次调用 = 多一倍延迟和成本，收益很小
- 现代模型的 reasoning 已经隐含在输出里
- 显式规划会导致模型"规划完就当自己做完了"的幻觉

`planner.go` 里唯一需要"思考"的是**哪些工具可以并行**，那是确定性逻辑，不需要模型参与。

## 4. 终止条件（全部）

按优先级排列，全部**必须实现**：

| # | 条件 | 行为 | 带来 `TurnResult.Reason` | 状态 |
|---|---|---|---|---|
| **T1** | 模型返回无 tool_call 的响应 | 正常结束 | `completed` | ✅ 已实现 |
| **T2** | 用户按 Ctrl+C | 取消当前 turn，保留已完成的工作 | `canceled` | ✅ 已实现 |
| **T3** | 轮次达到 `MaxTurns`（默认 **200**） | 停并提示 | `max-turns` | ✅ 已实现 |
| **T4** | 连续 N 次工具调用全部失败 | 停并提示"卡住了" | `no-progress` | ⚠️ **已并入 T9**（见下） |
| **T5** | 累计成本超预算（`limits.max_budget_usd`，默认 0=不限） | 停并提示 | `budget-exceeded` | ✅ 已实现（默认关闭） |
| **T6** | 不可恢复错误（401、上下文无法压缩、磁盘满） | 立即停，返回错误 | `error` | ✅ 已实现 |
| **T7** | 用户拒绝权限且明确选择"停止" | **立即终止整个 turn** | `aborted` | ✅ 已实现 |
| **T8** | 模型输出 stop_reason = `max_tokens` | 注入"继续"，让模型接着说完 | （不改变 reason） | ✅ 已实现 |
| **T9** | **无进展**：连续 10 轮无进展 **且** 尝试次数 ≥ 40 | 停并报告卡点 | `no-progress` | ✅ 已实现 |

**关于 T4 与 T9 合并**：最初 T4 是「连续 5 次失败即停」，但真实基准（第 7 轮）暴露了它误杀正常工作——
agent 在探测环境时会连续失败多次（如缺 gcc 却反复试 `go test -race`），此时中止会打断它。

现在的规则是「连续 10 轮无进展 **且** 尝试次数达到 40 才判定卡死」，
既避免误杀探索行为，又能在真正原地打转时止损。

**关于 T7 的实现**：`perm.Gate` 在用户选择 `ChoiceStop` 时返回 `ErrUserStop` 哨兵，
工具层识别后置 `ToolOutcome.Stop = true`，主循环立即返回 `aborted`，
并**为剩余未执行的 tool_call 补上结果**以保证消息序列合法。

> **`default` / `yolo` 模式没有额外的轮数限制**（`14-modes.md` §1.1）：模型认为该继续就继续，
> 只在自然完成或触发上表条件时停。**不要把 `default` 做成"一轮一停"**——那是错的。
>
> **`goal` 模式**在 T1 时不直接终会话，而是交给 goal 判据判断（`14` §4.3）：判据满足 → 结束；
> 未满足 → 追加一条"继续"并进入下一轮；T3/T9 触发 → 停止并报告当前进度（不丢判据）。

## 5. 错误恢复策略

### 5.1 Provider 错误分类

| 错误类型 | 例子 | 策略 |
|---|---|---|
| 可重试 | 429 限流、502/503、连接超时、流中途断开 | 退避重试 3 次（1s/2s/4s + 抖动） |
| 不可重试 | 401 鉴权失败、400 参数错误、404 模型不存在 | 立即失败，给可操作提示 |
| 上下文超限 | 400 且 message 含 "context length"/"too long" | 触发强制压缩后重试一次 |
| 内容过滤 | stop_reason = `content_filter` | 停，提示用户 |
| 流中断但已收到部分内容 | io.ErrUnexpectedEOF | **丢弃部分内容**重试（不要拼半截回答） |

### 5.2 工具错误 = 模型的输入

工具失败**不是**异常，是正常的交互回合。错误文本要写给模型看：

```go
// ❌ 差：模型无法据此纠正
return Result{IsError: true, Content: "error: file not found"}

// ✅ 好：包含可操作信息
return Result{IsError: true, Content: `File not found: src/parser.go
The file does not exist. Similar files in this directory:
  - src/parse.go
  - src/parser_test.go
Hint: use Glob to find files by pattern, or Grep to search content.`}
```

**每条错误信息都要回答：发生了什么、模型下一步该做什么。**

### 5.3 `max_tokens` 截断的处理

模型因输出长度上限被截断时：
1. 保留已收到的文本
2. **不追加 user 消息**，直接把 assistant 的部分输出作为历史，再请求一次
3. 模型会自然接着写

不要这样做：追问"请继续"——那会污染历史且浪费一轮。

### 5.4 工具 panic 隔离

```go
func safeExec(t Tool, ctx context.Context, args json.RawMessage) (res Result) {
    defer func() {
        if r := recover(); r != nil {
            res = Result{
                IsError: true,
                Content: fmt.Sprintf("Tool %s panicked: %v\n%s",
                    t.Name(), r, firstLines(debug.Stack(), 20)),
            }
        }
    }()
    return t.Exec(ctx, args)
}
```

工具 panic 不能让整个会话崩溃。用户在写代码，工具会经常遇到奇怪的文件。

## 6. Profile（场景切换机制）

虽然 v1 只做代码场景，但**架构上必须支持 profile**，否则未来加小说场景要重写。

```go
type Profile struct {
    Name         string
    SystemPrompt string          // 整个系统提示词模板
    Tools        []string        // 启用哪些工具（白名单）
    Permissions  perm.Policy     // 默认权限策略
    Limits       Limits          // 轮次/token 上限
    Context      ContextStrategy // 压缩策略
    Model        string          // 默认模型
}
```

v1 只内置 `coding`。预留：
- `writing`：工具只要 Read/Write/Edit/Grep，上下文策略改为"全书大纲常驻 + 章节摘要"，不需要 repo map
- `reverse`：工具要 Bash + 自定义二进制读取，权限更严，需要无人值守模式

**profile 通过配置文件选择**，不硬编码。见 `08-session.md` §4。

## 7. 可测试性要求

`internal/core/loop_test.go` 必须覆盖以下场景，全部用 `llm/fake` 提供脚本化响应，**无网络、无 TUI、无真实文件**：

| 测试 | 断言 |
|---|---|
| 单轮纯文本 | 一次 provider 调用，无工具执行 |
| 单次工具调用后结束 | 两次 provider 调用，消息序列为 `user → assistant(tool) → tool → assistant(text)` |
| 多工具并行 | 并行批次确实并发（用带计时的 fake tool 验证） |
| 工具失败后模型自我纠正 | 第二次调用可以看到错误内容 |
| T3 轮次上限 | 恰好执行 MaxTurns 次后停止 |
| T4 连续失败 | 第 5 次全失败后停止 |
| T9 无进展 | 空转 10 轮后停止并报告 |
| T2 用户取消 | ctx cancel 后 goroutine 干净退出，无泄漏 |
| 压缩触发 | 超过预算时 history 被替换为摘要，且 tool_call/result 不成对的情况被清理 |
| 权限拒绝 | 拒绝后仍生成 IsError 的 ToolResult |
| 流中断重试 | 部分内容被丢弃，重试成功 |
| `plan` 相位工具集 | `Specs()` 不含写工具（`14` M1） |
| `goal` 范围下 T1 | 判据满足才结束；未满足追加继续（`14` M14） |
| `default` 多轮 | 不因轮数自动停，可连续多轮（`14` M3） |

**这是本项目最重要的测试文件**。它比任何 UI 测试都重要，因为所有业务逻辑都在这里。

## 8. 与其他文档的接口

| 循环需要 | 来自 |
|---|---|
| `registry.Specs()` | `03-tools.md` §2 |
| `planner.Execute()` 分批策略 | `03-tools.md` §3 |
| `ctxMgr.EnsureBudget()` | `04-context.md` §3 |
| 权限判定 | `05-permissions.md` §3 |
| `callLLM` 的重试与降级 | `06-providers.md` §4 |
| `prompt.Build()` | `02` 本文档 §6 + `04-context.md` §2 |
| `history.Append` | `08-session.md` §1 |
