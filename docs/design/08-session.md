# 08 · 会话持久化、快照与配置

## 1. 会话存储

### 1.1 格式选择：JSONL

每行一个事件/消息，追加写。**不用 SQLite**，理由：

| 维度 | JSONL | SQLite |
|---|---|---|
| 崩溃安全 | 追加写，最多丢最后一行 | WAL 模式也安全，但复杂度高 |
| 可调试性 | 直接 `cat`/`tail` 就能看 | 需要工具 |
| 可导入 | 任何语言都能读 | 需要驱动 |
| 查询能力 | 弱 | 强（但我们不需要复杂查询） |
| 依赖 | 零 | CGO 或纯 Go 实现二选一 |

agent 会话不需要 SQL 查询。列表、按时间排序这些用文件名就能做。**JSONL 是正确选择。**

### 1.2 文件布局

**关键区分：程序状态留在 `~/.happy`，项目产物写进仓库内。**
计划（plan）和 goal 属于**项目产物**（要 review、要进 git、换机器要带走），因此写在 `<workspace>/.happy/`；
会话记录、快照、缓存、日志属于**程序状态**，留在 `~/.happy`。

```
~/.happy/                          # 数据根（固定；三平台统一，见下注）
├── config.toml                    全局配置
├── projects/
│   └── <hash-of-abs-path>/         # 每个工作目录一个项目
│       ├── meta.json              { workspace, lastSession }（lastSession 见 §1.5）
│       ├── sessions/
│       │   ├── index.json         会话索引（§1.4，列表只读这个）
│       │   ├── 20261108-224812-a1b2.jsonl
│       │   └── 20261107-183000-c3d4.jsonl
│       └── repomap.cache          repo map 缓存（见 04 §2.7）
├── snapshots/
│   └── <session-id>/
│       └── <snap-id>/             被改文件的原始内容备份
└── logs/
    └── happy.log                  诊断日志

<workspace>/.happy/                # ★ 项目产物，随仓库走
├── settings.toml                  项目级配置（见 §4.1）
└── rules.md                       项目约定（见 04 §5.4）
```

> **数据根固定（2026-11-18）**：`~/.happy` 是**固定**的数据根，由 `internal/homedir` 统一提供
> （Windows: `C:\Users\<u>\.happy`，Linux/macOS: `~/.`）。**不再读取 `HAPPY_HOME` 环境变量**，
> 也不回退到 AppData/Temp 或当前目录——数据目录与"在哪个目录启动 happy"彻底解耦。
> 需要用其它目录（测试隔离等）时通过 `homedir.Set()` 覆盖，不经过环境变量。

> **关于 plan / goal 的落盘**：`14-modes.md` 定稿后，`plan` 是「只读产出计划文本」，**不强制落盘**——> 计划作为一条 assistant 消息留在会话 JSONL 里即可。若用户要留档，模型可用 `Write` 自己写文件（走正常权限）。
> 同理 `goal` 的判据保存在会话 JSONL 中，不需要 `<workspace>/.happy/goals/`。
> 因此**不存在** `<workspace>/.happy/plans/` 和 `goals/` 目录——这是相对早期设计的简化（见 `14` §6「设计演进」）。

**为什么按项目分目录**：用户在不同仓库间切换时，各自的会话、repo map 缓存互不干扰。项目路径用 hash（`sha256(absPath)[:16]`）避免路径里的特殊字符问题，同时 `meta.json` 保留可读原路径。

**为什么 `.happy/` 要单独写清**：它可能被提交进 git。因此：
**为什么 `.happy/` 要单独写清**：它可能被提交进 git。
- `settings.toml` 建议提交（团队共享权限策略），但其中的 `mode = "yolo"` 不应提交（那是本机临时状态）
- `rules.md` 建议提交（项目约定）
- **不提供忽略整个 `.happy/` 的 gitignore 规则**，否则项目配置和约定会丢

> 这与 `pojia` 的做法一致：`~/.dsh/pojia/state.json` 单文件 + 原子写。同样的稳定性要求适用于我们的 config，但会话要按项目隔离。

### 1.3 记录格式

```jsonl
{"t":"meta","v":1,"session":"a1b2","cwd":"C:\\proj","startedAt":"2026-11-08T14:48:12Z","model":"deepseek-chat"}
{"t":"user","id":"u1","text":"把 panic 改成返回 error","at":"..."}
{"t":"assistant","id":"a1","text":"","toolCalls":[{"id":"c1","name":"Read","args":{"path":"src/parser.go"}}],"usage":{"in":1200,"out":80},"at":"..."}
{"t":"tool","callId":"c1","content":"   1→package parser\n...","isError":false,"at":"..."}
{"t":"assistant","id":"a2","text":"改好了，...","at":"..."}
{"t":"compact","before":24000,"after":3500,"summary":"...","at":"..."}
{"t":"end","reason":"completed","at":"..."}
```

**追加写 + fsync 策略**：每条 `t:"tool"` 和每轮 `t:"end"` 之后 fsync。中间的流式文本增量不落盘（`EvTextDone` 时才写一条完整 assistant 消息）。

### 1.4 会话索引（`index.json`）

`/sessions` 列表页**只读 `index.json`，不逐个打开 JSONL**。这是必要的优化——否则会话一多，列表面就慢。

```
~/.happy/projects/<hash>/
├── meta.json                 # 工作区路径、lastSession
├── sessions/
│   ├── index.json            # 会话索引（列表读这个）
│   ├── 20261108-144812-a1b2.jsonl
│   └── 20261107-183000-c3d4.jsonl
```

`index.json` 每条记录：

```json
{
  "id": "a1b2",
  "file": "20261108-144812-a1b2.jsonl",
  "createdAt": "2026-11-08T14:48:12Z",
  "updatedAt": "2026-11-08T15:12:00Z",
  "turns": 12,
  "title": "把 parse_config 的 panic 改成返回 error",
  "model": "deepseek-chat"
}
```

`meta.json` 增加一个字段，记录**上次实际活跃的会话**（退出时写入）：

```json
{ "workspace": "C:\\proj", "lastSession": "a1b2" }
```

> `title` 取该会话第一条 user 消息的前 40 字，不需要模型生成。

**一致性保证**：写会话时**先 append JSONL，再更新 index**。若崩在两者之间，下次启动检查
"JSONL 的 mtime > index.updatedAt" → 该条索引陈旧，从 JSONL 重建该一条。

### 1.5 恢复

**默认不自动恢复**（新会话可能完全不相关）。两个入口：

| 入口 | 作用 |
|---|---|
| `happy --last` | 启动时恢复 `meta.json` 里的 `lastSession`（上次实际活跃的那个） |
| `/sessions` | 运行中列表选择、切换、删除 |
| `/sessions new` | 新建空会话（当前会话不删，见下） |
| `/sessions #a1b2` | 按 id 前缀恢复 |
| `/sessions resume` | 恢复本工作区最近一个（按 `updatedAt`） |

**`--last` 而非 `-last`**：单横线在 Go 的 `flag` 包里会被拆成 `-l -a -s -t`，必须双横线。
也**不提供 `-l` 别名**（参数表保持单一入口），不保留 `--continue`。

**覆盖语义（已定）**：`/sessions #x` 恢复会话时**覆盖**当前会话——当前会话的 JSONL **不删除**，
只是不再是界面上的活跃会话。历史永远留在磁盘，随时可再切回。因此不需要"会话栈/标签"这套概念。

**恢复时校验**：
- `cwd` 与原会话不一致 → 警告，但仍允许恢复（用户可能移动了仓库）
- 模型与原会话不同 → 在 transcript 顶部提示一句
- 会话文件损坏（JSONL 最后一行不完整）→ 丢弃最后一行，恢复其余部分

### 1.6 会话清理

默认保留最近 50 个会话或 30 天（可配）。`/clean` 手动清理。**删除必须二次确认并显示将删除的文件总大小。**
删除时同步更新 `index.json`；若 `lastSession` 指向被删会话，清空该字段。

## 2. 消息历史的内存模型

```go
type History struct {
    sys      string        // system prompt（每轮重建，不存）
    msgs     []Message
    tokens   int           // 估算
    estRatio float64       // 估算校准系数（见 04 §1.1）
}

func (h *History) Append(m Message)  {...}  // 追加并更新 token 估算
func (h *History) Snapshot() []Message {...} // 返回可安全传入 Request 的副本
func (h *History) MicroCompact(limit int) bool {...}
func (h *History) ReplaceWith(summary Message, tail []Message) {...}
```

**`Snapshot` 必须深拷贝**。provider 层可能对消息做修改（比如把 tool_calls 转成自己的格式），共享底层数组会导致难以追踪的 bug。

## 3. 文件快照与回滚

### 3.1 为什么需要

`05-permissions.md` 的 T5：用户点"允许"之后才发现改坏了。没有快照就只能靠 git（而用户可能没 commit，或者根本不在 git 仓库里）。

### 3.2 触发时机

**在每次 `Edit` / `Write` 执行前**，如果该文件在本会话中**尚未快照过**，就快照一次：

```go
func (s *Session) beforeWrite(path string) error {
    id := s.snapID   // 本次 turn 的快照组
    if s.snap.Has(id, path) {
        return nil
    }
    return s.snap.Save(id, path)   // 复制原始内容到 snapshots/<sess>/<id>/
}
```

- 一个 turn 用一个快照 ID
- 同一 turn 内同一文件只存第一次的原内容
- 这样 `/undo` 能精确回滚"上一个 turn 的全部改动"

### 3.3 存储策略

| 情况 | 做法 |
|---|---|
| 文件 < 1MB | 完整复制到 `snapshots/` |
| 文件 ≥ 1MB | 只存 `mtime + size + sha256`，回滚时提示"无法自动回滚大文件" |
| 新建的文件 | 记录"原本不存在"，回滚 = 删除 |
| 删除的文件 | v1 不允许通过工具删除（走 bash），见 `03-tools.md` §1 |

### 3.4 回滚

```
/undo           回滚最近一个 turn 的文件改动
/undo 3         回滚最近 3 个 turn
/diff           显示本会话所有未回滚的改动（相当于 git diff）
```

回滚时：
1. 恢复文件内容
2. **同时让模型知道那些改动已经不存在了**
3. 给用户一行提示

> 第 2 步是关键。只回滚文件不回滚历史，会让模型状态与现实脱节——这是所有 agent 的经典 bug。

**实现方式（里程碑 140）**：不是"移除历史消息"，而是**追加一条合成提示**。

```
（系统提示）用户撤销了最近 N 轮文件改动，共 M 个文件已恢复到改动前的状态。
之前对话里提到的那些编辑**已经不存在了**，不要假设文件还是你改过的样子；
需要的话请重新 Read 确认当前内容。
```

为什么不用"移除消息"：
- 移除 `assistant(tool_calls)` 会留下孤立的 `tool_result`，下一次请求直接 400
- 要移就得成对移除，而"哪几条属于哪一轮"没有可靠标记
- 追加提示**不破坏序列合法性**，且信息更明确（直接告诉模型该怎么做）

代价：历史只增不减，压缩时会被摘要吸收——可以接受。

### 3.5 与 git 的关系

**我们不自动 git commit**。但：
- 启动时若工作区不干净，提示用户（"有未提交改动，已启用快照保护"）
- 若在 git 仓库里且 `/undo` 请求超出快照范围，建议用 `git checkout`
- 不实现 `/commit` 命令（v1）。用户让模型用 `Bash("git commit -m ...")` 即可，走权限确认

## 4. 配置系统

### 4.1 三级合并（后者覆盖前者）

```
1. 内置默认值（代码里的 struct 默认值）
2. ~/.happy/config.toml        全局
3. <workspace>/.happy/settings.toml   项目级
4. 环境变量 HAPPY_*            最高（用于临时覆盖 / CI）
```

### 4.2 完整配置结构

```toml
# ── 模型 ─────────────────────────────────
default_provider = "deepseek"
[providers]              # 详见 06-providers.md §7
[roles]                  # main / compact / explore

# ── Profile ──────────────────────────────
profile = "coding"       # coding | writing | reverse（v1 只有 coding 完整实现）
[profiles.coding]
tools = ["Read","Edit","Write","Bash","Glob","Grep"]
compact_threshold = 0.80

# ── 权限 ─────────────────────────────────
[permissions]            # 详见 05-permissions.md §7

# ── 破甲 ─────────────────────────────────
[pojia]                  # 详见 11-poijia.md
enabled = false          # 默认关闭，需显式开启（11 §8）

# ── 运行模式 ──────────────────────────────
[modes]                  # 详见 14-modes.md
mode = "default"         # plan | default | yolo | goal

[modes.goal]
max_turns = 200
no_progress_turns = 10

# ── 上下文 ───────────────────────────────
[context]
repo_map = true
repo_map_budget_tokens = 3000
micro_compact = true
subagent = true

# ── 限制 ─────────────────────────────────
[limits]                 # 详见 02-agent-loop.md §4
max_turns = 200
max_budget_usd = 0

# ── UI ───────────────────────────────────
[ui]
theme = "dark"
show_token_count = true
```

### 4.3 配置解析的硬性要求

1. **未知字段必须报错**，不能静默忽略。用 `toml.Decode` 后对比 struct 字段集合，多出来的字段名 + 行号报错。这是防止拼写错误（`max_turn` vs `max_turns`）导致配置不生效的关键。
2. **错误信息必须含文件路径和行号**。
3. **`--dump-config` 打印合并后的最终配置**（含每个字段来自哪个文件）。排查配置问题全靠这个。
4. 配置文件支持 `#` 注释和 `${ENV_VAR}` 插值。

## 5. 日志

```go
// 结构化，写文件，不写 stdout（stdout 属于 TUI）
l := slog.New(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: level}))
```

默认 `INFO` 级别，`HAPPY_LOG=debug` 打开详细日志。关键事件必须记：

| 事件 | 级别 | 用途 |
|---|---|---|
| 每轮请求（model, tokens, 耗时, 缓存命中） | INFO | 成本分析 |
| 工具调用（name, 耗时, 是否错误） | INFO | 失败模式分析 |
| 权限决策 | INFO | 审计 |
| 压缩触发（before/after） | INFO | 上下文健康度 |
| 破甲触发（类型、作品序号、计数） | INFO | `12-abtest.md` 的数据来源 |
| provider 重试 | WARN | 不稳定端点的诊断 |
| 工具 panic | ERROR | bug |

**日志文件滚动**：按大小（默认 10MB）轮转，保留 5 个。Windows 上文件被其他进程占用时 rename 会失败，需要 retry 逻辑。

> **实现状态（A1 已完成）**：见 `internal/logx`。写入 `<HAPPY_HOME>/logs/happy.log`
> （JSON 行，标准库 `log/slog`），默认 INFO、`HAPPY_LOG=debug` 开 DEBUG；
> 10MB×5 滚动，Windows rename/remove 各 5 次短退避重试。**只写文件不写 stdout**
> （stdout 属于 TUI）。初始化失败降级为丢弃日志并提示，不让程序起不来。
> 事件接线在 `cmd/happy`（单次任务 `renderEvent`）与 `internal/tui`（REPL sink）
> 两处都调用 `logEvent`，避免历史反复出现的"只接一条渲染路径"缺陷。
> `--verbose` 与 `--doctor` 都会显示日志路径。

## 6. 数据目录的可移植性

`~/.happy` 要能被完整拷贝到另一台机器并用起来（除了 `snapshots` 和 `sessions` 可以不带）。

`tools/` 下提供（v1 可后置）：
- `happy doctor` —— 检查环境：Go 版本、ripgrep 是否在 PATH、配置是否合法、API key 是否设置、**provider 域名解析与代理接管情况**、终端能力

  > 网络那一项会在域名被 TUN 代理接管时给出 `warn`：
  > `api.example.com 解析到 198.18.0.6 —— 由 TUN 代理接管，连不上时先查代理规则`。
  > `198.18.0.0/15` 是 RFC 2544 保留段，TUN 模式代理（Clash / sing-box 等）的典型特征。
  > 排查"能连上但返回 EOF"这类问题时，先看这一行。
- `happy export` —— 导出配置（不含密钥）
