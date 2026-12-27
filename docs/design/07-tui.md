# 07 · TUI 与事件流（混合文档：早期选型已弃用，校正节仍有效）

> **阅读提示（混合历史 / 现行机制）**：
> - **历史设想（未采用）**：§1（Bubble Tea / lipgloss / glamour 选型）、§2（Bubble Tea 线程模型）、§4.5（lipgloss 配色伪代码）、§5.1–§5.3（Bubble Tea 模态弹窗）、§7–§9（Bubble Tea 最小可用与测试）。实际 TUI 是**零外部依赖自写 REPL + alt-screen + Windows 逐键读行**，真实包结构与源码定位见 [`../acceptance/16-impl-architecture.md`](../acceptance/16-impl-architecture.md) §2。
> - **仍为现行机制（已按代码校正）**：§3（事件表及里程碑 140/221 校正）、§4.1 校正框（工具目标与输出预览）、§4.2–§4.2.1（快捷键与命令联想/Tab 补全）、§4.3（同步回调与反压实测）、§4.4–§4.4.1（输出折行、状态栏两行自适应、i18n）及 §5 顶部实现校正框（`ConsoleApprover` / `screen.promptBox`）。模式与权限显示规则现行以 [`24-modes-reference.md`](24-modes-reference.md) 为准。

> 表现层只做两件事：**把输入变成 Command，把 Event 渲染成界面。**
> 任何业务判断、任何 LLM 请求、任何文件操作都不允许出现在这一层。

## 1. 技术选型

```
charm.land/bubbletea/v2     Elm 架构的终端应用框架
  + charm.land/lipgloss/v2  样式与布局
  + charm.land/bubbles/v2   现成组件（textinput、viewport、spinner、key）
  + charm.land/glamour       Markdown 渲染（模型输出是 markdown）
```

**注意**：v2 的模块路径是 `charm.land/bubbletea/v2`，不是老的 `github.com/charmbracelet/bubbletea`。老路径是 v1，仍在维护但 v2 有单元格渲染器、更好的键盘/鼠标处理、原生剪贴板，值得直接用 v2。

**为什么选 Bubble Tea**：Elm 架构的 `Model / Update / View` 天然适合"事件驱动的 agent"——core 发事件，UI 收事件改状态，`View` 纯函数渲染，无需手动管理重绘。而且它是进程内库，不像某些 TUI 工具需要独立的事件循环。

**不用其他方案的理由**：
- `tview`：命令式，状态同步要手写，复杂交互下容易不一致
- 纯 `fmt.Print` + 逐行输出：无法支持多行输入、diff 预览、权限弹窗
- Web UI：违反 `00-vision.md` §7 非目标

## 2. 线程模型（必须严格遵守）

```
┌─────────────────────────────────────────────────────────┐
│  主 goroutine                                            │
│  tea.Program.Run() ── 唯一允许修改 Model 的地方           │
│       ▲                                                  │
│       │ tea.Msg（含 coreEventMsg 包装）                   │
│       │                                                  │
│  ┌────┴────────────────────────────────────────────┐     │
│  │ 桥接 goroutine                                  │     │
│  │ for ev := range core.Events() {                 │     │
│  │     p.Send(coreEventMsg{ev})   // 非阻塞，会缓冲  │     │
│  │ }                                               │     │
│  └────▲───────────────────────────────────────────┘     │
└───────┼─────────────────────────────────────────────────┘
        │ chan Event (buffered 64)
┌───────┴─────────────────────────────────────────────────┐
│  core.Session goroutine（只此一个）                       │
│  推进状态机、调 provider、跑工具                          │
└─────────────────────────────────────────────────────────┘
```

**三条铁律**：
1. `Model` 只能在 `Update` 里被修改。core 的 goroutine **绝不**碰 Model。
2. 所有跨 goroutine 通信走 `chan`。不用 mutex 保护 Model（Bubble Tea 的模式就是单线程状态）。
3. 事件通道必须 buffered 且有溢出策略（§4.3），否则 UI 卡顿会反压 agent 循环。

## 3. Command / Event 定义

放在 `internal/core/`，**与 UI 框架无关**（`core` 不 import bubbletea）。

### 3.1 Command（UI → core）

```go
type Command struct {
    Kind CommandKind
    Text string        // UserMessage / SlashCommand 的参数
    Name string        // SlashCommand 的名字
}

type CommandKind int
const (
    CmdUserMessage CommandKind = iota  // 用户发了一条消息
    CmdCancel                          // 取消当前 turn
    CmdClear                           // 清空会话历史（保留 system）
    CmdCompact                         // 手动触发压缩
    CmdSetProfile                      // 切 profile（Name = "coding"）
    CmdSetModel                        // 切模型（Name = provider 名）
    CmdTogglePojia                     // 破甲开关（见 11）
    CmdApprove                         // 权限确认结果（见 §5.2）
    CmdQuit
)
```

> **实现校正**（里程碑 221）：`/clear` 没有走 core 的 `CmdClear`，而是在 REPL 本地执行
> （与其它斜杠命令一致）。语义是"原地清空当前会话"：清内存历史、截断当前会话记录、
> 会话统计归零，保留 system/设置/会话 id；`/new` 另开新文件。详见 `08-session.md` §1.9。

### 3.2 Event（core → UI）

```go
type Event struct {
    Kind EventKind
    Turn int
    // 按 Kind 填充，其余为 nil
    Text       *TextDelta
    ToolStart  *ToolStart
    ToolEnd    *ToolEnd
    Approval   *ApprovalRequest   // 请求 UI 弹确认
    Usage      *UsageUpdate
    Compact    *CompactInfo
    Pojia      *PojiaState        // 破甲状态变化（见 11）
    Err        error
}
```

| EventKind | 载荷 | UI 行为 |
|---|---|---|
| `EvTurnStarted` | turn 号 | 状态栏进入 running |
| `EvTextDelta` | 文本增量 | 打字机追加到当前 assistant 气泡 |
| `EvTextDone` | 完整文本 | 追加到 transcript（REPL 用 `streaming` 标志收尾） |
| `EvToolStart` | CallID + 工具名 + 参数 | 插入工具卡片（spinner） |
| `EvToolEnd` | CallID + 摘要 + 完整内容 + IsError | 卡片转成结果态 |
| `EvUsage` | InputTokens / OutputTokens | **回合结束时打印一行** `N in / M out tokens` |
| `EvCompacted` | 摘要文本 | 插入一条提示行，含摘要字数 |
| `EvGoalProgress` | `🎯 goal 进度 [turn N/max] …` | 插入进度行（goal 模式） |
| `EvPojiaInjected` | 注入文本 | 插入 `↻ 破甲注入: …`（截前 40 字） |
| `EvTurnFinished` | `*TurnResult`（原因 + token 汇总） | 打印终态原因 + token |
| `EvError` | error | 插入红色错误块 |

> **里程碑 140 校正**：这张表曾列出 `EvApprovalRequested` 和 `EvPojiaState`，
> 但两者**从未实现**——审批走 `ConsoleApprover` 同步阻塞（不经事件流），
> 破甲开关状态走 `Session.Pojia()` 查询。同时 `EvGoalProgress` / `EvPojiaInjected`
> 是后来加的实现，原表遗漏。现已按实际代码校正。

**设计要点**：Event 携带的是**已结构化的数据**，不是渲染好的字符串。UI 决定怎么画。这样同一套 core 可以接 TUI、将来的 Web UI、以及测试用的 transcript recorder。

## 4. 关键交互

### 4.1 流式渲染

```
● Reading src/parser.go
  ✓ Read src/parser.go (412 lines)
● Editing src/parser.go
  ✓ Edit src/parser.go (+3 -3)

解析函数里的 panic 需要改成返回 error，我已经改好了：
⋮
```

- `EvToolStart` / `EvToolEnd` 用**原地更新**同一行，不是不断追加（否则滚动条疯狂跳）
- 文本流式时，`View` 只重渲染最后 N 行（Bubble Tea 的单元格渲染器会做 diff，但要避免 `View` 里做 O(n) 的字符串拼接——用 `strings.Builder` 预拼好的缓存）
- Markdown 渲染**只在 `EvTextDone` 时做一次**。流式过程中渲染 markdown 会导致每帧全量重排，卡顿明显。

> **实现校正（里程碑 206）**：上面是早期 Bubble Tea 设想，实际是字符流 + 行缓冲，
> 且工具卡片**不做原地更新**（逐行追加）。本轮补齐了两件用户实测出来的事：
> 1. **工具行带目标**：`EvToolStart` 的 `Args` 是模型给的原始 JSON，现在
>    `EventSink` 用 `tui.ToolArgsSummary` 从中提取一行——Bash 显示 `$ 命令`、
>    Read/Edit/Write 显示路径、Grep/Glob 显示模式。之前终端上只有 `● Bash`，
>    用户根本看不到执行了什么。
> 2. **有限输出预览**：`EvToolEnd` 的 `Content` 之前被完全丢弃，现在
>    `tui.ToolOutputPreview` 对 Bash 结果与所有失败结果展示最多 3 行
>    （含"…（共 N 行输出）"），成功工具（如 Read）的正文仍不打印。
>
> 单次任务路径（`cmd/happy` 的 `renderEvent`）调用同一组函数，避免两条渲染路径不一致。

### 4.2 多行输入

| 键 | 行为 |
|---|---|
| `Enter` | 发送 |
| `Alt+Enter` / `Shift+Enter` | 换行（终端不一定支持，需配置） |
| `Ctrl+J` | 换行（最可靠） |
| `Ctrl+C`（运行中） | 第一次取消当前 turn；若 turn 卡在权限确认/工具收尾，第二次强制退出（先恢复终端） |
| `Ctrl+C`（空闲） | 退出 |
| `Ctrl+D` | 退出 |
| `↑` / `↓` | 空闲时翻历史输入；运行中滚动 transcript |

### 4.2.1 命令联想与 Tab 补全（里程碑 214）

**进入条件**：整行以 `/` 开头、且**还没有空格**（还在敲命令名）。一旦敲了空格（开始
敲参数）就停止联想——否则 `/mode p` 里再冒出命令列表，会把参数挤成候选。

**候选来源**：`commandRegistry`（命令的唯一事实源）里的**规范命令名**前缀匹配。
**别名不参与前缀匹配**，只在两种情况下有作用：

- 精确敲出来可直接执行（`/q`、`/exit`、`/h`，见 `isExactCommand`）；
- 精确等于某个别名时解析成规范名（`/exit` → `/quit`），供回车时的自动补全使用。

**Tab 的判定顺序**（`tabComplete`）：

| 情况 | Tab 的行为 |
|---|---|
| 该前缀唯一命中一个命令 | 补成完整命令（`/ex` → `/export`） |
| 多候选且公共前缀比输入更长 | 补到公共前缀（`/mo` → `/mode`，因为 `/mode` 是 `/model` 的前缀） |
| 公共前缀等于输入本身 | **不动**（单独 `/` 列出全部命令，输入保持 `/`） |

**回车**：输入已精确等于命令/别名 → 直接执行（`/mode` 不会被迫在 `/mode`、`/model`
之间选）；唯一前缀 → 自动补全并执行；多候选 → 第一次回车进入 `↑↓` 选择，第二次确认。

**为什么别名不参与联想**（用户实测的坑）：`/quit` 有别名 `/exit`，旧实现让别名也参与
前缀匹配，于是敲 `/ex` 时候选是 `[/export, /quit]`，两者公共前缀塌到 `/`——Tab 算了
半天得出"公共前缀 = 输入"，**等于什么都没做**。用户看到的现象就是"按 Tab 补不出来"，
而且候选里还多出一个毫不相关的 `/quit`。

代价是别名不能靠前缀补（敲 `/exi` 不会补成 `/quit`）。补偿：`/help` 把每条命令的别名
挂在后面（`/quit … （别名 /exit /q）`），保证"能用"的命令在帮助里看得见。

### 4.3 反压（v1 实际实现：同步回调）

**v1 没有事件通道。** `core` 的 `emit()` 是**同步函数回调**：

```go
func (s *Session) emit(e Event) {
	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(e)
	}
}
```

这比通道更简单，且实测够快：

| 指标 | 实测 |
|---|---|
| REPL sink 单事件耗时 | **12.8 µs**（1000 个文本增量共 12.8ms） |
| 是否死锁 | 否（同步调用天然无锁） |
| 反压表现 | 慢 UI 线性拖慢循环（103 事件 × 2ms 延迟 = 238ms） |

**为什么可以接受**：当前 sink 只做 `fmt.Fprint` 到 `bufio.Writer`，不渲染 markdown、不重排。
12.8µs × 每轮几千事件 ≈ 几十毫秒，相比模型响应（数秒）可忽略。

**如果 sink 变慢（例如改成 Bubble Tea + markdown 渲染），必须引入通道**，否则会明显反压。届时的策略：

1. 通道 buffer 64
2. `EvTextDelta` 在 UI 侧合并后再渲染
3. 通道满超过 500ms：**有损合并** `EvTextDelta`（保留累计文本而非逐个增量），记警告
4. `EvError` **永不丢弃**

> 这一节曾经写的是「通道 buffer 64 / 有损合并 / 无界队列」，但**代码里并不存在**——
> 是设计文档与实现的偏差，本轮已按实际实现改写。
> 教训：文档描述"应当如何"，容易写成"已经如何"。

### 4.4 布局

```
┌───────────────────────────────────────────────────────────┐
│  transcript（可滚动 viewport）                             │
│   用户消息 / assistant 回答 / 工具卡片 / 错误块             │
│                                                           │
├───────────────────────────────────────────────────────────┤
│ > 多行输入区                                              │
├───────────────────────────────────────────────────────────┤
│ ⚠yolo │ ·global │ deepseek-chat │ ctx 24.1K/64K │ $0.003   │
└───────────────────────────────────────────────────────────┘
```

**输出区必须按宽度折行，不能截断**（里程碑 206）：
`screen.write` / `appendLine` 入库时调用 `wrapDisplay`，把逻辑行折成不超过终端
宽度的可视行——ANSI 序列按 0 宽处理、CJK 按 2 列、不在字符中间切；`raw` 保留
逻辑行，resize（`setSize`）时按新宽度重新折行。改动前是渲染时
`truncateANSI(line, width)` 直接截断：用户第一句较长的任务描述只显示到屏幕
右边缘就没了，下一行直接是 assistant 回答，看起来像"输入被吞了"。

输入行相反：**超宽时横向滚动**（显示尾部 + 前置 `…`），不能折行——折行会把
状态栏挤出屏幕并让光标定位算错。

状态栏常驻。三个显示段各自独立（`14-modes.md`）：

| 段 | 显示规则 |
|---|---|
| mode | `default` 省略；`plan` 显示 `📝plan`；**`⚠yolo` 红色**；`🎯goal` 显示进度 |
| perm | `workspace / read_write` 省略；偏离默认时显示 `·global` 或 `·ro` |
| goal 进度 | 仅 `goal` 模式：`🎯 12/200` |

**Tab 在输入框为空时切换模式**（有内容时仍是补全，见 `14` §2.1）。状态栏在模式变化时立即更新。

> **实现校正**：上面这句是**设计设想，实际未实现**——逐键读取下 Tab 已分配给命令补全，
> 空框 Tab 切模式**没有做**（避免同一键两种行为），切模式统一用 `/mode <name>` 命令。
> 详见 `14-modes.md` M8/M9 说明。

破甲状态（`11` §8）也必须可见：`🔓` 时追加一段。**默认态（default / workspace / read_write / 破甲关）全部省略**，日常状态栏保持干净，只有偏离默认才出现警示。

### 4.4.0 状态栏宽度自适应（一行 / 两行）

状态栏按**终端宽度**自动决定行数（`renderBarLines(d, width)`）：

- 内容能塞进一行 → 一行，段间用 ` │ ` 分隔。
- 塞不下 → 拆两行：
  - **第 1 行 = 身份/设置组**：请求中、`provider · model`、破甲、权限、模式、思考深度。
  - **第 2 行 = 用量/统计组**：`tok/s`、`上下文 已用/上限 (%)`（即已消耗 token）、`缓存 %`、
    会话统计（`轮 N 步 M`、`模型 N分N秒`、`工具 N分N秒`、`TTFT N秒`）。

会话统计（轮/步/模型用时/工具用时/TTFT）由 `liveSession` 在事件流里累计（`SessionStats()`）：
- 轮次 = 用户消息条数；步数 = 各轮 `TurnsRun` 之和；
- 工具用时 = `EvToolStart→EvToolEnd` 累加；模型用时 ≈ 单轮墙钟累加；
- TTFT = 每轮"turn 开始 → 首次 `EvTextDelta`"的平均值。

非备用屏（`drawBar`）按行数上移绘制并同步重设滚动区；备用屏（`screen.Render`）把多行
`status` 拆行绘制、`outputRows` 按实际状态栏行数扣除。未知宽度（`width<=0`）保守用一行，交给上层截断。

### 4.4.1 界面国际化（i18n）

状态栏与界面文案支持中/英切换，用 `/lang [zh|en]` 命令。

- **实现**：`internal/i18n` 零依赖字符串表，`i18n.T(key)` 按当前语言取文案，未登记 key 原样返回（便于渐进迁移）。当前已接入状态栏全部标签（思考深度/上下文/缓存/破甲/权限/请求中）。
- **切换**：`/lang en` 立即刷新底栏；`/lang` 无参显示当前语言。
- **持久化**：写 `<HAPPY_HOME>/lang`，下次启动自动恢复；环境变量 `HAPPY_LANG` 优先级最高。
- **默认**：中文。
- **待迁移**：命令帮助、菜单标题、错误信息等仍在文里硬编码，后续逐块抽入字符串表。

### 4.5 主题：绿色系

主色绿，不用蓝。**样式一律用语义名**（`style.User` 而非直接写颜色），这样将来换主题只改一张表，不用满地找色值。

```go
// tui/style/theme.go
var (
    ColorUser      = lipgloss.Color("48")   // 亮青绿：用户输入
    ColorAssistant = lipgloss.Color("252")  // 近白灰：assistant 正文
    ColorTool      = lipgloss.Color("79")   // 绿松石：工具卡片边框
    ColorToolDone  = lipgloss.Color("240")  // 暗灰：工具完成后的折叠态
    ColorError     = lipgloss.Color("203")  // 红：错误
    ColorWarn      = lipgloss.Color("214")  // 橙黄：提示 / 越界授权
    ColorDiffAdd   = lipgloss.Color("34")   // 绿底：新增行
    ColorDiffDel   = lipgloss.Color("131")  // 暗红底：删除行
    ColorPojia     = lipgloss.Color("243")  // 暗灰小字：破甲注入
    ColorYolo      = lipgloss.Color("196")  // 鲜红底 + 白字：yolo 警示
    ColorGoal      = lipgloss.Color("114")  // 浅绿：goal 进度
    ColorPlan      = lipgloss.Color("108")  // 灰绿：plan 模式
    ColorAccent    = lipgloss.Color("78")   // 主强调绿：标题、状态栏关键项
)
```

**设计原则**：
1. **绿是强调色，不是正文色。** 正文保持 `ColorAssistant`（近白灰），只有标题、状态栏关键项、goal 进度用绿。全绿正文在长时间阅读下刺眼。
2. **语义名隔离**：`ColorError` / `ColorWarn` / `ColorYolo` 是语义，不是颜色值。换主题 = 改这一张表。
3. **降级**：非真彩色终端（`TERM` 不含 `256color`/`truecolor`）→ 用 `lipgloss.AdaptiveColor` 的 16 色回退；连 ANSI 都不支持 → 纯文本 + `[!]` 前缀代替颜色。Windows Terminal 默认真彩色，走最上面的精确值。
4. **浅色/深色终端**：`ColorAssistant` 用 `AdaptiveColor{Light: "240", Dark: "252"}`，其余绿色系两种背景都能看清（绿本身中性），不需要两套。

**欢迎页**（`00` §2.1 首屏）配色：
```
  happy agent                                    ← ColorAccent 绿
  ─────────────────────────────────
  工作区  C:\work\proj                           ← 标签 ColorToolDone 灰，值 ColorAssistant
  分支    main · 2 个改动 · 1 个未跟踪
  模型    deepseek-chat
  上次    #a1b2 · 昨天 15:12 · 12 轮

  /mode 切模式 · /help 命令 · 输入任务开始        ← ColorToolDone 灰
```

## 5. 权限确认弹窗

> **里程碑 140 / 207 说明**：本节描述的 Bubbletea overlay 方案没有采用。
> 实际实现分两条路径：
>
> - **单次任务 / 非备用屏（整行主屏）**：`tui.ConsoleApprover` 同步阻塞、直接往终端
>   打印方框（`┌─ 需要确认: …`），读 `y/a/n/x`。这是 140 以来的实现。
> - **备用屏（交互 REPL）**：`REPL.Approve` 把确认框装进 `screen` 的 `promptBox`
>   ——原因/预览/选项放进 `detail` 行，由 `screen.Render` 统一绘制；`readPromptBox`
>   返回前把 `prompt` 置空并**立即重绘**，框随帧一起消失。
>   `main` 在 REPL 创建后通过 `perm.Gate.SetApprover(repl)` 把审批器换掉。
>
> **里程碑 207 的真实缺陷**：备用屏里原本也走 `ConsoleApprover` 直写——确认框盖在
> 最后一帧上、会被终端滚动带走，答完之后没有任何东西负责擦掉它。用户实测：
> 选 "x 拒绝并停止" 后框仍留在屏幕上，还和底部状态栏糊在一起。
>
> 下面保留原设计，作为"如果将来要做完整模态层"的参考。
> 参数审批**不走事件流**，这一点以 §3 的表为准。

### 5.1 模态处理（未实现的设计）

`EvApprovalRequested` 到达时：
1. 设置 `m.modal = &approvalModal{...}`
2. `Update` 在 modal 存在时**只**把按键分发给 modal，其他一概忽略
3. `View` 在 transcript 上方叠加弹窗（用 lipgloss 的 overlay 布局）

### 5.2 回传结果

UI 不直接调用 core 的函数——**通过 Command 回传**，保持单向数据流：

```go
// core 侧
func (s *Session) approve(ctx context.Context, req ApprovalRequest) perm.Decision {
    reply := make(chan perm.Decision, 1)
    s.events <- Event{Kind: EvApprovalRequested, Approval: &req, reply: reply}
    select {
    case d := <-reply:
        return d
    case <-ctx.Done():
        return perm.Deny
    }
}
```

UI 侧收到按键后构造 `CmdApprove` 并带 `reply` 通道。**注意 `reply` 通道不能让 UI 直接持有并 send**——要通过 core 的 Command 入口转发，否则就绕过了审计和"记住"逻辑。

### 5.3 diff 渲染

`ApprovalRequest.Preview` 由 core 生成（纯文本 diff），UI 只负责上色：

```
│ - panic(err)                    ← 红底
│ + return nil, fmt.Errorf(...)   ← 绿底
```

用 lipgloss 的 `Background`，注意**不要在中文字符上做背景色**（宽度计算是终端的老问题，lipgloss 有 `lipgloss.Width` 处理东亚宽字符，但背景色块仍可能错位，测试时用中文路径验证）。

## 6. 为将来 GUI 预留

`core` 与 UI 的解耦必须从现在做起，否则以后重构成本极高：

| 要求 | 检查方式 |
|---|---|
| `core` 不 import `tui` | `go list -deps` 断言（`01-architecture.md` §4.5） |
| Event 是纯数据结构 | 不含接口值、不含 `func` 字段（`reply chan` 除外，且封装在 core 内部） |
| 有 `Recorder` 实现 | 测试里用 `EventRecorder` 把事件流存成 transcript，验证行为 |
| 有 `HeadlessApprover` 实现 | 脚本模式下自动按配置回答 allow/deny，无需 TUI |

`headless` 模式很有用：可以写 `happy --headless --allow-all "fix the bug"` 做回归测试，也可以被其他程序调用。

## 7. 最小可用 TUI（第 2 周就要能跑）

不要一开始做完整布局。第一个可运行版本的验收标准：

```go
func (m model) View() tea.View {
    return tea.NewView(m.buffer.String() + "\n> " + m.input.Value())
}
```

就这样逐行追加输出即可。**先有能用的东西，再谈界面。** 完整的 viewport / 卡片 / 弹窗是第 5-6 周的事。

## 8. Windows 终端注意事项

| 问题 | 处理 |
|---|---|
| 老 conhost 不支持 ANSI/真彩色 | 启动时检测 `TERM`/`WT_SESSION`，不支持则降级到 256 色或纯文本 |
| 中文/emoji 宽度 | 一律用 `lipgloss.Width` 而非 `len()`；状态栏图标用纯 ASCII 兜底 |
| 输入法 | Windows Terminal 下 IME 组合期间不应触发快捷键（检测 `KeyPressMsg` 的组合状态） |
| 复制粘贴 | Bubble Tea v2 有原生剪贴板支持；退化路径是检测到粘贴时改用 bracketed paste |
| 窗口尺寸 | `tea.WindowSizeMsg` 到来前不要假设尺寸 |

## 9. 测试要求

| 测试 | 方法 |
|---|---|
| Update 状态机 | `tea.Model` 可直接构造，喂 Msg 断言状态。无需终端 |
| Event 渲染 | 给固定事件序列，断言 `View()` 的纯文本输出（用 `ansi.Strip` 去掉样式） |
| 弹窗键位 | 喂 `y`/`n`/`a`/`d`/`Esc`，断言回传的 Decision |
| 溢出策略 | 压入 10 万个 `EvTextDelta`，断言不丢非文本事件、内存有界 |
| 反压 | 让 View 卡住，断言 core 不因 Send 阻塞而死锁（有超时按 §4.3 丢弃） |

**UI 测试全部不需要真实终端**。这也是选 Bubble Tea 的隐形成本收益——可测性是所有 TUI 方案里最好的。
