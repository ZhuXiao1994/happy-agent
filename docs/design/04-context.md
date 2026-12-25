# 04 · 上下文工程

> **这是决定 agent 好坏的第一因素。** 模型能力固定时，能塞进上下文的信息质量和数量决定成败。
> 本文档定义三层机制：repo map（静态压缩）、compaction（动态压缩）、subagent（任务隔离）。

## 1. 上下文预算模型

一次请求的 token 由以下部分构成：

```
┌─────────────────────────────────────────────┐
│ System Prompt        ~2,000 tok（固定）      │
│ Tool Schemas         ~1,500 tok（固定）      │
│ Repo Map             ~3,000 tok（可选，缓存）│
│ ─────────────────────────────────────────── │
│ 对话历史        剩余全部（动态）              │
│ Reserve（输出预算）  ~8,000 tok（预留）      │
└─────────────────────────────────────────────┘
```

```go
type Budget struct {
    Window        int  // 模型窗口
    SystemFixed   int  // system prompt + tools 的实测 token
    RepoMap       int  // repo map 的实测 token
    OutputReserve int  // 留给模型输出的空间

    // 历史可用的上限
    // Available = Window - SystemFixed - RepoMap - OutputReserve
}

// 触发压缩的阈值：不要等到 100%
const CompactThreshold = 0.80
```

**为什么在 80% 触发而不是 95%？**
压缩本身要花一次调用和上下文空间。留给压缩的余量必须包含"压缩请求自己的输入"。另外，不同 tokenizer 的估算误差有 5-10%，80% 是安全线。

### 1.1 token 计数

精确 token 计数需要各模型的 tokenizer，代价很高。我们的策略：

1. **优先用 API 返回的 `usage`**（每次响应都有准确的 input_tokens），用它校准估算器。
2. **估算器**：英文 `len(s)/4`，中文按 `len(runes)*1.5`，代码按 `len(s)/3.5`。
3. **校准**：每次拿到真实 usage 后，计算 `estimate/actual` 的比例，滚动平均后应用到后续估算。

这样在 3-5 轮之后估算误差能收敛到 5% 以内，足够触发压缩判断。

## 2. Repo Map（静态压缩）

### 2.1 目标

用 ~3K token 让模型知道"整个项目有哪些符号、在哪、谁调谁"，从而**不必**靠逐个读文件来建立认知。

### 2.2 数据结构

```go
type RepoMap struct {
    Files []FileSyms
}

type FileSyms struct {
    Path  string
    Lang  string
    Syms  []Symbol
}

type Symbol struct {
    Name     string
    Kind     string   // func | method | type | struct | interface | class | const
    Signature string  // 完整签名（去掉函数体）
    Line     int
    EndLine  int
    // 该符号引用的其他符号名（用于构建调用图）
    Refs     []string
    // 该符号自身的重要性分数（见 §2.4）
    Score    float64
}
```

### 2.3 生成流程

```
① 枚举文件（git ls-files 优先，无 git 时用 glob + .gitignore 解析）
       ↓ 过滤：忽略 vendor/ node_modules/ .git/ dist/ 二进制 超过 1MB 的文件
② 按扩展名选 tree-sitter grammar
       ↓ Go / TS / JS / Python / Rust / Java / C / C++ / Markdown
③ 解析，抽取顶层符号定义（不含函数体）
       ↓ 用 tree-sitter query 匹配定义节点 + 引用节点
④ 构建引用图：symbol -> [referenced symbols]
       ↓
⑤ PageRank 排序（见 §2.4）
       ↓
⑥ 按预算截断，输出文本
       ↓
⑦ 缓存到 .happy/repomap.cache，key = git commit hash + 文件列表 hash
```

### 2.4 排序算法

直接抄 Aider 的思路（这是被验证过的）：

1. 构建有向图：节点 = 符号，边 = "符号 A 引用了符号 B"
2. 对图跑 PageRank（阻尼系数 0.85，迭代 50 次）
3. **个人化（personalization）**：把当前对话里出现过的文件名、用户消息里的标识符作为种子，给它们偏好权重
4. 按分数降序输出，直到达到 token 预算

```go
// 关键实现要点
// - 图可能很大，用稀疏表示（map[string][]int）而非矩阵
// - 引用解析用"按名字匹配"，不做真正的作用域分析（成本太高，收益小）
// - 同名符号（不同包里的 parse）会合并成一个节点，这是可接受的近似
```

### 2.5 输出格式

```
Project map (symbols, most relevant first):

src/parser.go:
  func Parse(src []byte) (*AST, error)
  func (p *parser) parseExpr() ast.Expr
  type AST struct
  type parser struct { ... }

src/ast.go:
  type Expr interface
  type BinaryExpr struct
  ...

src/parser_test.go:
  func TestParse(t *testing.T)
```

**格式要求**：
- 按文件分组，文件内按行号顺序（可读性）
- 文件按最高符号分数排序（相关性）
- 方法用 `(receiver) name` 形式，与代码一致
- **不输出行号**——行号会让模型错误引用，且文件一改就废

### 2.6 什么时候不生成 repo map

| 情况 | 行为 |
|---|---|
| **默认就不生成**（里程碑 215） | 默认 `context.repo_map = false`，完全不扫描；需要时显式开启 |
| 仓库文件数 < 20 | 不生成，直接不需要 |
| 用户消息是纯对话/提问 | 仍然生成（帮助回答"这项目是干嘛的"） |
| 已缓存且 git 状态未变 | 直接用缓存，不重新解析 |
| 模型窗口 < 16K（本地小模型） | 跳过 repo map，把预算全给历史 |
| profile = writing | 换成"书籍结构大纲"，不走 tree-sitter |

> **为什么默认关（里程碑 215，操作者决策）**
>
> 1. 实现与文档设计有差距：只认六种扩展名（`.go/.py/.ts/.js/.rs/.java`，C#/C++ 项目地图为空），
>    排序是"符号数降序"而非 §2.5 的 PageRank。
> 2. 收益错位：repo map 是 Aider 式设计（编辑前自己选文件）；happy 是工具循环形态，
>    模型可自行 Grep/Glob，索引只省最初 1~2 轮探索。
> 3. 代价确定：本仓库实测 455 文件 → 12,049 字符（≈4,000 token，超 3,000 预算）；
>    主目录启动实测扫 169,788 文件、3m49s、零输出（表现为"卡死"）。
> 4. 扫描本身有风险，关掉即消除"启动必须先扫全盘"这一整类问题。
>
> 已加兜底：即便开启，`repomap.Build` 也有 20,000 文件 / 4 秒上限，超限置 `Truncated`
> 并在 stderr 与渲染文本中明示，不再静默扫到底。

### 2.7 增量更新

避免每次文件变动都全量重建：

- 缓存结构：`map[absPath]FileSyms` + 每个文件的 `mtime+size` hash
- 每轮结束时检查：哪些文件被本轮的 Edit/Write 改过 → 只重解析这些
- git 状态变化（commit/checkout）→ 全量失效

**预期性能**：5000 文件的项目，冷启动解析 < 3s，增量更新 < 50ms。

## 3. Compaction（动态压缩）

### 3.1 触发条件

```go
func (c *ContextManager) EnsureBudget(ctx context.Context) error {
    used := c.history.TokenCount()
    limit := int(float64(c.budget.Available()) * CompactThreshold)

    if used < limit {
        return nil
    }
    // 第一级：微裁剪（不需要模型参与）
    if ok := c.history.MicroCompact(limit * 9 / 10); ok {
        return nil
    }
    // 第二级：摘要压缩（需要一次模型调用）
    return c.compact(ctx)
}
```

### 3.2 第一级：MicroCompact（确定性，免费）

**先做不花钱的事**。按以下顺序，直到降到目标：

| 步骤 | 动作 | 典型收益 |
|---|---|---|
| M1 | 删除超过 10 轮的 `Read` 结果（工具结果替换为 `[file content omitted, was 412 lines]`） | **大**，Read 结果占历史 60%+ 的 token |
| M2 | 折叠旧的 `Bash` 输出（保留首 5 行 + 末 10 行） | 中 |
| M3 | 删除 `Grep`/`Glob` 的重复结果（同一 pattern 多次调用的旧结果） | 中 |
| M4 | 合并连续相同错误的重试结果（保留最后一次） | 小 |

**M1 是最重要的优化。** 一次任务里读 20 个文件、每个 200 行，就是 4 万 token。而这些内容通常在读到之后 2-3 轮内就"用完了"（已经提取出所需信息）。及时丢弃能极大延长会话寿命。

**M1 的安全性**：模型如果还需要文件内容，会重新 `Read` 一次——这比一直占着上下文便宜得多。同时要在丢弃位置留标记，让模型知道"这里原本有内容"。

### 3.3 第二级：摘要压缩（需要模型）

```go
const compactPrompt = `Summarize the conversation above into a structured handoff note.
Use EXACTLY this format, no other text:

## Goal
<what the user is trying to accomplish, 1-2 sentences>

## Work completed
<bullet list of concrete changes made, with file paths and what changed>

## Files touched
<bullet list: path — current state / what it contains now>

## Decisions made
<bullet list of design decisions and the reason, if any>

## Open problems
<bullet list of what is broken / unfinished / uncertain>

## Next step
<the single next action>

Constraints:
- Be concrete. Include exact file paths, function names, error messages.
- Do not invent information not present in the conversation.
- Do not include file contents.`
```

### 3.4 压缩流程

```
① 保存历史尾部 N 轮（默认保留最后 3 轮完整消息）
② 把前面的消息 + compactPrompt 发给模型（用一个便宜的模型，如 deepseek-chat 而非 reasoner）
③ 得到摘要，构造新历史：
   [ system-reminder(user): "<handoff note>\n>> 以上是此前对话的摘要 <<" ]
   + [ 保留的尾部 N 轮 ]
④ 校验消息序列合法性（§3.5）
⑤ 落库，发 Event{Kind: Compacted, Before: 12000, After: 3500}
```

### 3.5 压缩后的序列合法性（必须检查）

压缩最容易破坏 INVARIANT：**tool_call 必须紧跟对应的 tool_result**。

压缩后可能出现：保留的尾部第 1 条是 `tool` 消息，但它对应的 `assistant(tool_call)` 被压掉了 → 请求 400。

```go
// 压缩后必须清理
func sanitize(msgs []Message) []Message {
    // 1. 删除开头孤立的 tool 消息（找不到对应 assistant tool_call）
    // 2. 删除 assistant tool_call 但后面没有对应 tool 结果的（改为删除 tool_call）
    // 3. 保证不出现连续两条同 role 的 assistant 消息（部分 provider 不接受）
}
```

**这个函数必须有独立测试**，它是最容易出 bug 又最难在开发期发现的地方（只有长会话才会触发）。

### 3.6 摘要的二次压缩

长期会话（100+ 轮）会压缩很多次。**不要压缩上一次的摘要**（信息会衰减成"什么都没说"）。

做法：**摘要累积**。每次压缩时，把「上一次的摘要」作为输入的一部分，让模型合并新旧摘要：

```
上一次的交接笔记：
<old summary>

后续对话：
<messages since last compact>

→ 输出合并后的新交接笔记
```

这样无论压缩多少次，摘要始终是完整、结构化的任务状态。

### 3.7 手动触发压缩（`/compact`）

`ensureBudget` 只在上下文到 80% 阈值（§1）时才自动压缩。但用户有时想在长任务中途
**主动**给历史瘦身，不想等到撞预算——`/compact` 就是这条手动入口。

与自动压缩的区别：**不看阈值，调用就一定尝试压缩**。策略（`core.Session.ForceCompact`）：

1. 目标 = `max(4000, 当前 token × 0.5)`——直接砍到一半左右，比自动压缩更狠。
2. 先走 MicroCompact（免费、确定性裁剪，§3.2），保留尾部按 token 预算。
3. 仍超目标且配了摘要模型时，再走模型摘要（付费，§3.3）。
4. 历史本来就 ≤ 目标 → 无操作，提示"无需压缩"（避免白抹 Read 结果）。

返回 `CompactResult{Before, After, Changed, Summarized}`，UI 展示 `before → after token`；
底栏 `ctx` 用量同步刷新为压缩后的值。历史太短不会压——与 `ensureBudget` 的
`minUsefulBudget=4000` 保护同理。

### 3.8 压缩质量重构（借鉴 DSH）

触发阈值（80%）不变。重构的是「一旦决定压，就压得对」的六件事：

1. **保留尾部按 token 预算**（`Compactor.RetainRatio`，默认 0.16），不再按轮数
   `KeepRecentTurns`。长短轮混合时保留量稳定。
2. **切分边界保证 tool 配对平衡**（`SplitForSummaryByTokens` / `MicroCompact` 的
   `toolPairingBalancedBeforeIndex`）：从源头不产生孤立 tool 消息，`Sanitize` 退化为保险。
3. **压缩目标是"降到阈值以下即止"**，用 `CompactionRetries`（默认 1）迭代，不再固定砍到 60%。
4. **摘要必须更小**（`trySummarize`）：新历史不小于原历史就放弃本次摘要，防越压越大。
5. **摘要失败恢复**：首次失败时把保留预算减半重试一次。
6. **动态摘要路由**（`LoopConfig.SummarizerFor`）：优先用"当前模型"摘要，回退到固定 Summarizer。

对照 DSH 的完整差异见 [`compaction-vs-dsh.md`](../acceptance/compaction-vs-dsh.md)。

> **待实测备注（2026-11-14）→ 已于 A3 闭环**：六项正确性原有单元测试
> （`internal/core/compaction_overhaul_test.go`）。A3 阶段补了**端到端 80% 触发实测**：
> `internal/core/autocompact_e2e_test.go`
> - `TestAutoCompact_FiresAt80Percent`：50% 预算不压、**79% 不压 / 81% 压**（精确边界，
>   直接测 `NeedsCompact`）、90% 必压到阈值以下；并用变异验证（把阈值 0.80 改成 0.70，
>   79% 用例立即变红）证明边界判定真实生效；
> - `TestAutoCompact_TurnStillWorksAfterCompact`：压缩后 `Run()` 仍能完成一轮、
>   序列合法（tool 消息均有配对）。
>
> 仍需"真模型 1M 窗口自然撑到 80%"的实机观察（受窗口限制难以自然触达），
> 但触发/收缩/序列/续跑四件事已由上述测试端到端锁定。降门槛复现方法保留如下：
> 1. **临时调小 `context_window`**：`ContextBudget` 默认取 `context_window × 70%`
>    （`main.go`），把该 provider 的 `context_window` 改成小值（如 `20000`，
>    则预算 14000、80% 阈值 11200）后正常聊几句就会触发自动压缩；也可在配置里
>    直接设 `context.budget = <tokens>`（`config.toml`，覆盖默认 70% 推算）。
>    注意预算低于 `minUsefulBudget=4000` 时压缩被禁用，所以别设太小。
> 2. **用 `/compact` 手动触发**：手动入口不依赖阈值，直接验证压缩动作本身。
>
> 验证要点：① 触发后只压到 80% 线下即停（不是砍到 60%）；② 保留的近期原文按 token
> 量稳定在 `budget × 0.16` 附近；③ 压缩后无孤立 tool 消息；④ 摘要不比原文大；
> ⑤ 若一次压不下去会再压一轮（`CompactionRetries`）；⑥ 底栏 `ctx` 数值同步下降。

## 4. Subagent（任务隔离）

### 4.1 解决的问题

"帮我找一下这个功能在哪实现的" —— 这类探索任务需要读 20 个文件，产生 5 万 token，但**结论只有 3 行**。如果全塞进主上下文，主任务直接被挤爆。

Subagent 的价值不是"并行"，而是**上下文隔离**。

### 4.2 设计

```go
type SubagentSpec struct {
    Name     string       // "explore"
    System   string       // 专用的 system prompt
    Tools    []string     // 只读工具集
    Limits   Limits       // 更小的轮次上限
    Model    string       // 可用更便宜的模型
    // 关键：返回值只是文本，不继承父上下文
}

type SubagentResult struct {
    Report    string  // 结构化报告
    Files     []string // 它读过/提到过的文件（供父 agent 决定要不要读）
    Tokens    int
}
```

调用方式：**不用 tool_call，用 profile 切换 + 内部嵌套调用**。

```go
// 父 agent 的工具集里有一个 Task 工具
Task{
    Description: "find where JWT validation happens",
    Type:        "explore",   // 选择哪种 subagent profile
}
```

### 4.3 Subagent 的 system prompt（explore 型）

```
You are an exploration subagent. Your job is to find information in the
codebase and report it back concisely.

You have read-only tools. You CANNOT modify files.
Explore thoroughly but efficiently: use Grep to locate candidates, then Read
only the necessary ranges.

Your final answer MUST be a structured report:
## Answer
<direct answer to the question, 1-3 sentences>
## Evidence
<bullet list: file:line — what it shows>
## Files worth reading
<bullet list of paths the caller should read for details>

Be concise. Your entire report must be under 500 words.
Do not include large code blocks.
```

### 4.4 反模式：不要用 subagent 做这些

| 不要做的事 | 为什么 |
|---|---|
| 用 subagent 做代码编辑 | 父子并发改文件必然冲突 |
| 让 subagent 继承父上下文 | 隔离失效，成本翻倍 |
| 用 subagent 做"并行写三个模块" | 单文件冲突、风格不一致、无法协调 |
| 嵌套超过 1 层 | 成本指数增长，收益递减 |

**v1 只提供一种 subagent：`explore`（只读探索）。** 其他类型等到观察到真实需求再加。

### 4.5 Token 成本

Subagent 的成本是真实的（独立的一次完整 agent 会话）。需要：
- 独立计入状态栏（`[subagent explore: 12.4K tok]`）
- 有硬上限（默认 30 轮 / 100K token）
- 在最终摘要里体现"这部分信息来自 subagent explore"

## 5. System Prompt 结构

上下文工程的另一半是 system prompt。**结构固定，内容可配置。**

```
┌─ 1. 身份与基调 ─────────────────── 1-2 句，不要花哨
├─ 2. 环境信息 ───────────────────── cwd、OS、shell、日期、git 状态
├─ 3. 工具使用规则 ───────────────── 最重要的部分，见 §5.2
├─ 4. 工作方式 ───────────────────── 探索→计划→改→验证 的循环
├─ 5. 代码约定 ───────────────────── 读 CLAUDE.md / AGENTS.md / .happy/rules.md
├─ 6. 安全约束 ───────────────────── 不许做的事
└─ 7. Repo Map ───────────────────── 见 §2.5
```

### 5.1 环境信息模板

```
<env>
Working directory: C:\Users\me\project
Platform: windows/amd64
Shell: pwsh
Date: 2026-11-08
</env>
<git>
Current branch: main
Main branch: main
Status: 2 modified, 1 untracked
Recent commits:
  a1b2c3d fix: handle nil config
  e4f5g6h feat: add retry logic
</git>
```

**git 状态信息极其重要**——模型据此判断"有没有人改过""是不是干净工作区"，能避免大量误操作。

### 5.2 工具规则（逐条写，不要概括）

以下是要写进 system prompt 的规则。**每一条都是踩过坑的**：

```
- Read a file before editing it. Never edit a file you have not read.
- Use Edit for modifications, Write only for new files. Write overwrites
  the whole file.
- When editing, provide enough context in old_string to make it unique.
- Use Grep or Glob to find code. Do not read files one by one to search.
- Do not use Bash for operations that Read/Edit/Write/Glob/Grep can do.
- Run tests after making changes when a test command exists.
- Never commit changes unless the user explicitly asks.
- Do not add comments explaining what the code does. Only add comments
  when the reason is non-obvious.
- Do not create new files unless necessary. Prefer editing existing files.
- If a task is ambiguous, ask before making large changes.
- Do not invent APIs. Check that a function exists before calling it.
```

### 5.3 工作方式（探索-计划-执行-验证）

```
<workflow>
For any non-trivial task:
1. Explore: understand the relevant code before changing it.
2. Plan: state briefly what you will change and why.
3. Execute: make the smallest change that achieves the goal.
4. Verify: run tests / build / linter if available. Fix what you broke.

Prefer several small correct edits over one large risky edit.
If you find the codebase does not match the user's description, say so
and ask before proceeding.
</workflow>
```

### 5.4 项目约定文件的发现

按优先级查找，找到即用（不合并，避免冲突）：

```
1. .happy/rules.md          （项目级，最高优先级）
2. AGENTS.md                 （行业约定）
3. CLAUDE.md                 （兼容）
4. CONTRIBUTING.md           （取"代码风格"章节）
```

限制总长度（默认 4K token），超出截断并提示。

## 6. 上下文相关的可观测性

用户必须能看见上下文在发生什么，否则出问题无从排查。

状态栏常驻显示：
```
deepseek-chat  ·  ctx 24.1K/64K (38%)  ·  turn 7/50  ·  $0.0031  ·  ⏱ 42s
```

命令支持：
- `/context` — 显示各部分 token 占比、历史消息条数、上次压缩时间
- `/repomap` — 打印当前 repo map 原文
- `/compact` — 手动触发压缩
