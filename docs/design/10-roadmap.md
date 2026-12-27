# 10 · 实施路线与风险（历史排期归档）

> **历史归档（archive/historical）**：本文件记录项目立项初期的六周开发排期，**不代表当前计划**。当前版本基准、冻结规则与已知限制请看 [`../status.md`](../status.md)。以下保留原稿供追溯。

> 六周节奏，**每周结束必须有可运行的东西**。任何一周结束时不能跑，就砍范围，不加班。

## 1. 排期总表

| 周 | 主题 | 交付物 | 可验收的行为 |
|---|---|---|---|
| 1 | 骨架通路 | CLI + config + provider(openai) + 非流式单轮 | `happy "解释这个仓库"` 能返回文本 |
| 2 | Agent 骨架 | loop + Read/Glob/Grep + 流式 + 极简 TUI | 能读懂仓库并回答，输出是流式的 |
| 3 | 会改代码 | Edit/Write/Bash + perm + diff 预览 + 快照 | 能修一个真实小 bug |
| 4 | 上下文工程 | repomap + MicroCompact + 摘要压缩 + 会话持久化 | 长任务（>30 轮）不崩 |
| 5 | 破甲 + MCP | 人格/锚点/guard/AB（`11`/`12`）+ MCP 客户端 | 破甲生效且可度量；能挂载一个外部 server |
| 6 | 打磨 | subagent + 回滚 + 错误信息 + doctor | 可日常自用 |

**第 3 周结束就应当开始自己用它**，此后的每一周都是"用着改"，不是"做完再试"。

## 2. 每周详情

### 第 1 周：骨架通路

| 任务 | 文件 | 验收 |
|---|---|---|
| 参数解析 | `cmd/happy/main.go` | `happy --help` 合理；`--version` 可用 |
| 配置加载与合并 | `internal/config/` | `--dump-config` 打印最终值 + 来源文件 |
| OpenAI 兼容 provider（非流式） | `internal/llm/openai/` | 对 DeepSeek 真实请求成功 |
| 错误提示 | — | 缺 API key 时给 Windows/Linux 各自的设置命令 |
| 单次任务模式 | — | `happy "问题"` 一条命令返回答案 |

**不做**：TUI、工具、循环。

### 第 2 周：Agent 骨架（最关键的一周）

| 任务 | 文件 | 验收 |
|---|---|---|
| 消息模型 + History | `core/message.go`, `core/context.go` | 单测覆盖 |
| Agent loop | `core/loop.go` | `02` §7 的前 4 个测试通过 |
| SSE 流式 | `llm/openai/stream.go` | 逐 token 输出到 stdout |
| 工具接口 + Registry | `tools/tool.go` | schema 生成正确 |
| Read / Glob / Grep | `tools/` | 含 Windows 编码测试（`03` §8） |
| 极简 TUI | `tui/` | 逐行追加 + 输入框，无卡片无弹窗 |

**本周验收**：`happy "这个项目的入口在哪"` → 它会 Grep + Read 后回答，全程流式。

> 这周决定项目成败。如果 loop 和消息序列跑不通，后面全部白做。宁可第 3 周的任务往后推，也要把这周做扎实。

### 第 3 周：会改代码

| 任务 | 文件 | 验收 |
|---|---|---|
| Edit（str_replace + 唯一性检查） | `tools/edit.go` | 错误信息含"最接近匹配"（`03` §5.1） |
| Write | `tools/write.go` | 必须先 Read（强制） |
| Bash（平台分派 + 进程树 + 编码） | `tools/bash.go` | 中文输出不乱码；超时杀干净 |
| 权限（guard + 命令分析） | `perm/` | `05` §8 的 S1/S2/S4/S6 测试全红 |
| 快照 + `/undo` | `session/snapshot.go` | 改坏能一键回滚且历史同步 |
| diff 预览弹窗 | `tui/comp/approve.go` | 中文路径不错位（`07` §5.3） |

**本周验收**：在一个真实仓库里让它修一个已知的小 bug，全程只按两次 `y`。

### 第 4 周：上下文工程

| 任务 | 文件 | 验收 |
|---|---|---|
| tree-sitter + repomap | `repomap/` | 5000 文件仓库冷启动 < 3s |
| PageRank 排序 | `repomap/rank.go` | 相关符号排在前面 |
| MicroCompact | `core/context.go` | 长会话 token 显著下降且不丢关键信息 |
| 摘要压缩 + sanitize | `core/context.go` | `02` §7 压缩测试 + `sanitize` 独立测试 |
| 会话持久化 + 索引 | `session/store.go` | 崩溃后 `--last` 恢复；`/sessions` 列表读 `index.json` |
| 状态栏 | `tui/comp/status.go` | 显示 ctx% / turn / 成本 / 缓存命中 |

**本周验收**：连续跑 50 轮以上的任务不崩上下文，`/context` 显示的分配合理。

### 第 5 周：破甲 + MCP

| 任务 | 文件 | 验收 |
|---|---|---|
| 分层 prompt 渲染器 | `prompt/` | 与 `pojia` 的 `assemble()` 顺序等价（`11` §2.3） |
| persona / anchor 装载（单一常驻版，无分类） | `prompt/` + `text/` | 关闭时无空段残留；token 预算 < 1500（`11` §2.8，P13） |
| guard（计数 + 七道闸 + 无进展探测） | `internal/pojia/` + `core/loop.go` | `12` §5 的 G1–G14 + G15（空转）全绿 |
| 拒绝形态分档（refusal / hedge / waterfall） | `internal/pojia/` | `11` §4.2，正负例各 5 个（P12） |
| 破甲 AB 统计 | `session/` + `12` | `/pojia stats` 输出可信的触发表 |
| MCP stdio 客户端 | `mcp/` | 挂载 filesystem server 可用 |

**本周验收**：`/pojia status` 显示当前生效层（默认 OFF）；`/pojia stats` 有数据；外部 MCP 工具可调用且需确认；手动 AB-1 完成并记入 `pojia-log.md`。

### 第 6 周：打磨

| 任务 | 验收 |
|---|---|
| 运行模式（`14-modes.md`） | phase/approval/scope 三维度可组合；M1–M14 全绿 |
| subagent（explore） | 探索类问题不污染主上下文 |
| 错误信息全面复审 | 每条错误都回答"发生了什么 + 下一步" |
| `happy doctor` | 检查 Go/ripgrep/key/终端能力 |
| 性能 | 启动 < 100ms，首个 token < 1s |
| 文档 | README 能让人装起来用起来 |

> **运行模式为什么放在第 6 周**：`plan` 依赖工具注册层过滤（第 2 周有）、`approval` 依赖权限系统（第 3 周有）、
> `goal` 依赖无进展探测（第 5 周有）。三者都是**在已有能力上加一层薄封装**，提前做会返工。
> 唯一需要提前的决策是：第 3 周写权限系统时就把 `approval` 插进规则链第 5 位（`05` §2.3），不要事后插入。

## 3. 范围守门

每周开始前问三个问题，任何一个答不上来就砍范围：

1. **这周结束时能跑吗？** 不能 → 砍任务
2. **这个任务是否服务于 `00-vision.md` §5 的某个验收项？** 否 → 推迟
3. **这个任务是否让某个已有功能变复杂？** 是 → 先不做

**允许砍的**（按优先级从低到高）：MCP、subagent、`happy doctor`、repomap 的增量更新、Anthropic 适配层、**`goal` 跨轮推进**（保留 plan/approval）。
**绝不允许砍的**：loop 正确性、权限守卫、Edit 可靠性、Windows 编码处理、破甲 guard 的七道闸、**yolo 不跳硬 Deny**。

## 4. 质量度量方法（从第 3 周开始）

### 4.1 20 个基准任务

> **落地实况（2026-11-16）**：实际建了 **25** 个用例（`testdata/bench/01..25`），
> 跑法用 Go 工具 `go run ./tools/benchrun -all`（非本文设计稿里的 `bench.ps1`），
> 校验逻辑内联在 `tools/benchrun/main.go` 的 `verifyWithOutput`（不用 `verify.sh`）。
> 当前首次成功率基线见 `15-acceptance.md` §2.1（21/25 = 84%）。

在 `testdata/bench/` 下准备 20 个真实任务（覆盖 `00-vision.md` §3 的 6 类场景）：

```
testdata/bench/
├── 01-fix-panic/          含 bug 的最小仓库 + task.md + verify.sh
├── 02-rename-symbol/      跨文件重命名
├── 03-add-flag/           给 CLI 加参数
├── 04-understand/         问"鉴权流程是什么"，人工评答案
├── ...
└── 20-bulk-edit/          批量机械修改
```

每个用例包含：
- 一个可 `git clone` 的最小仓库快照
- `task.md`：就是要发给 agent 的那句话
- `verify.sh`：机器可判的通过条件（`go test ./...` 全绿、特定文件包含某字符串等）

### 4.2 跑法

```powershell
# 每个用例：复制到临时目录 → 跑 headless agent → 跑 verify.sh → 记录
.\tools\bench.ps1 -From 1 -To 20
```

**每周跑一次，记录通过率。** 这是判断"这周的工作是否真的改进了什么"的唯一客观依据。

### 4.3 失败归因

每个失败用例必须归到以下一类，并写进 `testdata/bench/FAILURES.md`：

| 类别 | 典型现象 | 修哪里 |
|---|---|---|
| 模型能力 | 完全理解错任务 | 换模型 / 改 prompt，不改架构 |
| Harness-上下文 | 找错文件、读了无关文件 | repo map / 压缩策略 |
| Harness-工具 | Edit 匹配失败、反复重试 | 工具错误信息（`03` §5） |
| Harness-循环 | 提前停、循环不停 | `02` §4 终止条件 |
| 破甲 | 模型拒绝或降级交付 | `11`/`12` |
| 环境 | Windows 编码、路径 | `03` §7 |

**经验预期**：前 3 个月里，Harness 类失败应占 60% 以上。如果大部分是"模型能力"，通常说明 harness 已经把能做的都做了（或者基准任务本身不合理）。

## 5. 风险登记

| # | 风险 | 可能性 | 影响 | 缓解 |
|---|---|---|---|---|
| R1 | 第 2 周 loop 跑不通，消息序列反复 400 | 高 | 致命 | 先写 `fake provider` + 单测，不接真实 API 也能验证序列合法性 |
| R2 | tree-sitter 集成耗时超预期 | 中 | 高 | repomap 是**可选的**：第 4 周做不完就只保留"文件列表 + 符号名"的简化版 |
| R3 | Windows 编码问题反复出现 | 高 | 中 | 第 2 周就把 GBK/BOM/CRLF 测试写完，后面所有 IO 都走统一的 `readTextFile` 帮助函数 |
| R4 | 破坏性操作造成真实数据损失 | 中 | **致命** | 快照必须在第 3 周完成，不能推迟；权限守卫测试必须全红 |
| R5 | 上下文压缩后消息序列非法 | 高 | 高 | `sanitize()` 独立测试 + 每次压缩后校验；不加压缩的"容错"绕过 |
| R6 | 破甲导致模型行为不可预测（乱写、幻觉） | 中 | 中 | 破甲**默认关闭**；`anchor.md` 规则 16（诚实优先于配合）；`11` §4.7 无进展探测；`12` §2.4 副作用探针发现回归 |
| R10 | 内容层无边界（`13-morality.md`）后幻觉率或过度配合上升 | 中 | 中 | 操作层防线不变（`13` §4）；`12` §2.4 的 editWithoutRead / 幻觉 API 探针为红线；本地小模型默认关闭 |
| R7 | 单人时间不足 | 高 | 高 | 严格按 §3 守门；宁可只做代码场景 |
| R8 | 模型 API 变更/涨价 | 中 | 中 | provider 抽象已就位，切换成本低 |
| R9 | 与 `pojia` 的 DSH 版本耦合问题重现 | 低 | 低 | 我们是独立进程，不依赖任何宿主插件机制（`11` §1） |

## 6. CI 与质量门

单人项目也要有自动化门禁，否则会一步步滑向"只有作者知道怎么跑"。

```yaml
# .github/workflows/ci.yml
- go vet ./...
- go test ./... -race -count=1
- go build ./...
# 自定义门禁
- go list -deps ./internal/core | grep -q 'internal/tui' && exit 1   # 架构红线
- test $(wc -l < internal/core/loop.go) -lt 500                     # 循环行数上限
```

**必须红的测试**（不允许 skip / 注释掉）：
- `05-permissions.md` §8 的 S1/S2/S4/S6
- `02-agent-loop.md` §7 的取消/压缩/序列合法性
- `12-abtest.md` §5 的 guard 测试（G1–G14），其中 G5/G6/G7 是七道闸的关键三道

## 7. 完不成时的取舍顺序

如果时间不够，按此顺序砍（从最后砍起）：

```
9. Anthropic 适配         ← 最先砍
8. subagent
7. MCP
6. happy doctor
5. repomap 增量更新
4. 摘要压缩（保留 MicroCompact 即可先用）
3. 破甲的 AB 统计（保留 guard 与开关）
────────────────────────
2. 破甲本身               ← 到这一层说明项目严重落后，需要重新排期
1. 快照回滚                ← 不可砍，改为更保守的权限默认值
```

> 破甲被放在很后面才砍，因为它在你这个项目里是定位性的功能（`00-vision.md` §3.1），不是可选装饰。
