# 06 · Provider 双路由

> 目标：一套代码同时支持云端 API 与本地模型，且**本地模型降级时不崩**。
> 核心决策：**只实现一个协议（OpenAI 兼容 chat/completions），用能力表消化差异。**

## 1. 为什么只实现一个协议

现实情况：

| 端点 | 是否 OpenAI 兼容 |
|---|---|
| DeepSeek API | ✅ |
| OpenAI API | ✅ |
| Moonshot / 智谱 / 通义 / 硅基流动 | ✅ |
| Ollama (`/v1/chat/completions`) | ✅ |
| vLLM / llama.cpp server / LM Studio | ✅ |
| Anthropic Claude 原生 | ❌ 需适配层 |
| Google Gemini 原生 | ❌ 需适配层 |

**结论：99% 的目标端点都兼容。** 只为 Anthropic 留一个适配层（因为 Claude 在复杂重构任务上确实强，值得多写 300 行）。

实现顺序：
1. `internal/llm/openai` —— 覆盖全部兼容端点（**第 1 周就做**）
2. `internal/llm/anthropic` —— 只在真的有 Claude key 时做（**第 5 周可选**）

## 2. SSE 流式协议实现要点

**不要依赖第三方 SDK 的流式封装**。协议本身很简单，自己写更能控制错误恢复（见 §4）。

### 2.1 请求

```http
POST {base_url}/chat/completions
Authorization: Bearer {api_key}
Content-Type: application/json

{
  "model": "deepseek-chat",
  "messages": [{"role":"system","content":"..."}, ...],
  "tools": [{"type":"function","function":{"name":"Read","description":"...","parameters":{...}}}],
  "stream": true,
  "stream_options": {"include_usage": true},
  "max_tokens": 8192,
  "temperature": 0
}
```

### 2.2 响应解码要点

| 要点 | 说明 |
|---|---|
| `data:` 前缀 | 每行以 `data: ` 开头，`data: [DONE]` 结束 |
| 可能多行同事件 | 按 SSE 规范，空行分隔事件；不要只读单行 |
| `delta.content` 可能为 null | 工具调用块里是 null，不要当错误 |
| `delta.tool_calls[].index` | **同一轮的多个工具调用按 index 拼接**，不同 index 是不同调用 |
| `delta.tool_calls[].function.arguments` | 分批到达的字符串，逐块 append 后才是完整 JSON |
| `finish_reason` | `stop` / `length`（→ max_tokens）/ `tool_calls` / `content_filter` |
| `usage` | 只在最后一块（含 `include_usage` 时）出现；**有些兼容端点不返回** |

### 2.3 工具调用增量拼装

这是最容易写错的地方：

```go
type toolCallBuf struct {
    ID   string
    Name string
    Args strings.Builder
}

// 按 index 累积
bufs := map[int]*toolCallBuf{}
for delta := range stream {
    for _, tc := range delta.Choices[0].Delta.ToolCalls {
        b := bufs[tc.Index]
        if b == nil {
            b = &toolCallBuf{}
            bufs[tc.Index] = b
        }
        if tc.ID != "" { b.ID = tc.ID }
        if tc.Function.Name != "" { b.Name += tc.Function.Name }   // 注意是 +=
        b.Args.WriteString(tc.Function.Arguments)
    }
}
```

**注意 `Name += tc.Function.Name`**：有些端点（尤其是本地模型和部分兼容网关）会把函数名也分块发送。用 `=` 会得到残缺的名字。

### 2.4 流内错误

```json
{"error": {"message": "...", "type": "content_filter"}}
```

流中途也可能推送 error 对象。必须检查每一块是否含 `error` 字段，出现即终止并上报（不要继续读）。

## 3. 能力表

```go
type Caps struct {
    SupportsTools     bool  // 是否支持 function calling
    ParallelToolCalls bool  // 是否支持一轮多个工具调用
    StreamToolArgs    bool  // 工具参数是否流式到达（false 则一次性全给）
    NativeJSONSchema  bool  // 是否支持 response_format json_schema
    ContextWindow     int
    MaxOutput         int
    // 工具调用的降级模式，见 §5
    ToolMode ToolMode
}

type ToolMode int
const (
    ToolModeNative ToolMode = iota  // 原生 tools 字段
    ToolModePrompt                  // 提示词教它输出 XML，程序解析
)
```

### 3.1 内置能力表

```go
var known = map[string]Caps{
    "deepseek-chat":     {SupportsTools: true, ParallelToolCalls: false, ContextWindow: 64_000, MaxOutput: 8_192},
    "deepseek-reasoner": {SupportsTools: true, ParallelToolCalls: false, ContextWindow: 64_000, MaxOutput: 8_192},
    "gpt-4o":            {SupportsTools: true, ParallelToolCalls: true,  ContextWindow: 128_000, MaxOutput: 16_384},
    "claude-*":          {SupportsTools: true, ParallelToolCalls: true,  ContextWindow: 200_000, MaxOutput: 8_192},
}
```

**未知模型走探测**：启动时发一个最小请求（`max_tokens: 16`），测试工具调用是否可用，结果缓存在配置目录。探测失败不要报错，回退到 `ToolModePrompt`。

> 这一步在多模型切换时很有价值，但要**做成可关闭的**——探测会花一次调用。默认只在首次遇到该模型名时探测。

### 3.2 `deepseek-reasoner` 的特殊性

reasoning 模型的注意事项：
- 不支持 `temperature`、`top_p`（传了也不报错，但无效果）
- 思考过程在 `reasoning_content` 字段，**不要放进历史**（会大幅增加成本且干扰后续轮次）
- **不支持并行工具调用**，也不支持在一次响应里既给思考又给工具调用的复杂组合

**编码场景的模型分工建议**（写进配置默认值）：

| 用途 | 模型 | 理由 |
|---|---|---|
| 主循环（改代码） | `deepseek-chat` | 快、便宜、工具调用稳定 |
| 复杂重构 / 疑难 bug | `deepseek-reasoner` 或 Claude | 需要推理 |
| 上下文压缩 | `deepseek-chat` | 纯摘要任务，不需要推理 |
| subagent 探索 | `deepseek-chat` | 读代码找信息，不需要推理 |

## 4. 重试与降级链

```
请求
 ├─ 429 / 5xx / 超时 ──► 指数退避重试（1s/2s/4s + 抖动），最多 3 次
 ├─ 400 含 "context" ──► 强制压缩后重试 1 次 ──► 仍失败则报错
 ├─ 400 含 "tool" ────► 降级 ToolModePrompt 后重试 1 次
 ├─ 401 / 403 ─────────► 立即失败，提示检查 key
 ├─ 404 模型不存在 ────► 立即失败，列出配置里可用的模型名
 └─ 流中断 ────────────► 丢弃半截内容，重试 1 次
```

### 4.1 关键：流中断必须丢弃半截内容

```go
// ❌ 错误：把半截回答当成完整回答继续
if err != nil { return partialText, nil }

// ✅ 正确：流中断 = 这次响应无效，重试
if err != nil && !errors.Is(err, context.Canceled) {
    return TextResult{}, fmt.Errorf("stream interrupted: %w", err)
}
```

半截回答进了历史之后，模型会以为"我已经说完了"，后续全部错乱。

## 5. 本地模型降级（核心难点）

> ⚠️ **v1 未实现（U1），且已决定不做。** 本节 5.1–5.4 描述的是**设计存档**，代码中尚未落地：
> `ToolModePrompt` 提示词降级、宽容 JSON 解析（`lenient.go`）、能力探测与缓存、
> 400 含 "tool" 时降级重试——**均无实现**。`internal/.../client.go` 仍在走原生
> tool calling，遇到不支持该协议的本地小模型（≤14B）会拿不到工具调用。
> 云端大模型不受影响。
>
> **决策依据（2026-11-17，操作者判断）**：≤14B 本地模型做工具调用实际不可用，
> 最低需 qwen 27B/35B 量级才值得做。**故 U1 明确不做（非待办遗漏）。**

本地模型（尤其是 ≤14B）的真实问题不是"不聪明"，而是**结构化的工具调用协议不走**。

### 5.1 `ToolModePrompt` 的设计

当 `SupportsTools == false` 或原生调用解析失败时，切换到提示词模式：

在 system prompt 末尾追加：

```
<tool_protocol>
To call a tool, output EXACTLY this block and nothing else:

<tool_call>
{"name": "Read", "arguments": {"path": "src/main.go"}}
</tool_call>

You may output multiple blocks. After a tool result arrives, continue.
Do NOT wrap the block in markdown code fences.
</tool_protocol>
```

响应解析：正则提取 `<tool_call>...</tool_call>`，逐个 JSON 解析，然后**从文本里剥离这些块**。

### 5.2 宽容 JSON 解析（`lenient.go`）

本地模型输出 JSON 的十种坏法，必须都处理：

| 坏法 | 例子 | 修法 |
|---|---|---|
| markdown 包裹 | ` ```json\n{...}\n``` ` | 剥离 fence |
| 单引号 | `{'path': 'a.go'}` | 转双引号（注意别破坏字符串内容里的撇号） |
| 尾逗号 | `{"a":1,}` | 删除 |
| 未转义换行 | `{"code": "line1\nline2"}` | 转义字符串内的裸换行 |
| 前后夹带废话 | `Sure! Here is the call: {...} Hope this helps` | 提取第一个平衡的 `{...}` |
| 参数用字符串包了整体 | `{"arguments": "{\"path\":\"x\"}"}` | 二次解析 |
| 中文标点 | `{"path"："a.go"}` | 全角转半角 |
| 缺引号 key | `{path: "a.go"}` | 给裸 key 补引号 |
| 嵌套未闭合 | `{"path": "a.go"` | 补齐括号后重试 |
| JSON 数组包了一层 | `[{"name":...}]` | 取第一个元素 |

**宽容解析是纯函数，必须有 20+ 个测试用例**（`lenient_test.go`）。这里出 bug 会导致工具静默不调用，极难排查。

### 5.3 模型专用提示词模板

不同开源模型的 ChatML / 工具格式不同。配置文件留出覆写：

```toml
[providers.qwen-local]
base_url = "http://localhost:11434/v1"
model = "qwen2.5-coder:14b"
tool_mode = "prompt"          # native | prompt | auto
prompt_template = "chatml"    # chatml | llama3 | hermes | custom
custom_template_file = ""     # 覆盖内置模板
```

### 5.4 本地模型的会话策略差异

| 项目 | 云端 | 本地（≤14B） |
|---|---|---|
| Repo map | 启用 | **关闭**（吃掉太多预算且小模型读不懂） |
| 上下文压缩阈值 | 80% | **60%**（小模型长上下文质量断崖式下降） |
| 每轮工具数上限 | 无 | **3**（超过就乱调） |
| 并行工具 | 视能力 | **禁用**（小模型给出的并行调用往往有依赖关系） |
| Subagent | 启用 | **禁用**（成本不可控） |

这些差异通过 `Caps` + `Profile` 的组合实现，不要写死在代码里。

## 6. Prompt Caching（成本优化）

云端 provider 大多支持前缀缓存（DeepSeek 自动，Anthropic 需显式 `cache_control`）。对 agent 极其重要——因为**system prompt + tools + repo map 在整场会话里固定不变**，这部分每次请求都要重发。

优化策略：
1. **保持前缀稳定**：system prompt 里不要放时间戳、随机数这类每次都变的内容。动态信息放到**历史之前的第一条 user 消息**里。
2. 历史尽量**只追加不修改**（压缩会破坏缓存，所以压缩要"一次压到位"而不是频繁小压）。
3. DeepSeek 命中缓存时 input token 价格约 1/10，对长会话影响巨大。
4. 状态栏显示 `cache: 92%` 帮助用户判断配置是否合理。

> `04-context.md` §3.2 的 MicroCompact 会改写历史尾部 → 破坏缓存。因此 **MicroCompact 只应删改"较旧"的部分**，不能碰最后几轮。这是与成本优化的直接冲突点，实现时要在这二者间取平衡。

## 7. 配置文件

```toml
# ~/.happy/config.toml

default_provider = "commandcode"

# 聚合网关（可直填 api_key；也可用 api_key_env 走环境变量）
[providers.commandcode]
kind = "openai"
base_url = "https://api.commandcode.ai/provider/v1"
model = "deepseek/deepseek-v4.1-flash"
api_key = "<直接填写，或改用 api_key_env>"

[providers.deepseek]
kind = "openai"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key_env = "DEEPSEEK_API_KEY"   # 推荐：key 不进配置文件
context_window = 64000
max_output = 8192

[providers.ollama]
kind = "openai"
base_url = "http://127.0.0.1:11434/v1"
model = "qwen2.5-coder:14b"
tool_mode = "prompt"
context_window = 32768

[roles]
main     = "deepseek"
compact  = "deepseek"
explore  = "deepseek"
# 想省钱：compact 和 explore 可以指向便宜的模型
```

### context_window 自动探测（里程碑 222）

上下文窗口（底栏 `上下文 已用/上限` 的上限、自动压缩预算基数）**不再写死 64000**：
配置里没写 `context_window` 时，happy 会探针网关 `/models` 响应里该模型的上下文长度。

**触发时机**：
- **启动**：当前 provider 的 `ContextSize == 0`（未知）时探一次（4s 超时）；
- **`/model` 切换模型**：新模型上限可能不同，每次都探；重选当前模型也探
  （提示"模型已是 X（已重新探测上下文窗口）"，不再报"已经是 X"）；
- **`/provider` 新增/编辑 provider**：选完模型后探测并写入 `context_window`；
- **`/provider` 切换 / 设为默认 / 编辑当前 provider**：优先用目标 provider 配置里的值，
  为 0 时现场探针（不会沿用上一个 provider 的窗口）。

**数据来源**：部分网关（openkodo / OpenRouter / amr-link 等）在模型对象里带上下文长度：
顶层 `context_length` / `context_window` / `context_limit` / `max_context_length`，
或 `metadata.*` / `top_provider.*` 下的同名字段。

- **标准 OpenAI 不提供**：官方 `/v1/models` 只有 id/object/created/owned_by。
- **探不到怎么办**：`ContextSize` 保持 0（未知）。底栏**不再显示**编造的 64k——
  只显示已用量（没有 `/上限` 与百分比）；自动压缩预算用保守兜底 64000×70%
  （仅供内部预算，不写回配置、不显示）。配置里手写 `context_window` 仍然有效。
- **探测失败不覆盖**：`/model` 切换时若探针失败，保留现有 `ContextSize`
  （可能来自手写配置）；切换 provider 时会显式切到目标 provider 的值。
- 手写 `context_window` 仍有效；`/provider` 编辑探测成功时会覆盖它。


**`api_key_env` 而不是 `api_key`**：密钥永不进配置文件。若环境变量缺失，给出明确的设置指引（Windows 用 `setx`，Unix 用 `export`）。

## 8. 测试要求

| 测试 | 方法 |
|---|---|
| SSE 解析 | 用 `httptest` 回放真实录制的响应（各 provider 各录一份） |
| 工具调用增量拼装 | 构造 `index` 交错、`name` 分块、`args` 分块的极端流 |
| 宽容 JSON | 20+ 个坏输入用例 |
| 重试链路 | 假 server 依次返回 429/500/200，断言总共 3 次 |
| 流中断 | 中途关闭连接，断言返回错误而非半截内容 |
| 上下文超限 | 假 server 返回 400 + context 错误，断言触发压缩后重试 |
| 无 usage 端点 | 断言 token 估算器被启用且不 panic |
| 本地模型 prompt 模式 | 假响应含 `<tool_call>` 块，断言被正确提取并剥离 |

**录制响应**：第一次接入某 provider 时，用 `curl` 录一份真实响应存到 `testdata/`，之后所有解析测试都基于它。这比手写 JSON 可靠得多。
