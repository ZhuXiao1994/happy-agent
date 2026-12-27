# 21 · 项目续存评估与推进规划（2026-12-16，历史规划归档）

> **历史规划稿（archive/historical）**：本文件为 2026-12-16 形成的冻结期后候选规划，其中部分事项（如 Web 前端阶段 1 `--web`）已在后续版本落地。**当前项目状态与冻结规则请看 [`../status.md`](../status.md)**。以下保留原稿供决策溯源。

> **原状态：规划稿，待操作者拍板。** 本文回答三件事：
> ① 项目要不要继续、用什么证据决定；② 插件（扩展）能力怎么在 Go + 零依赖红线下补齐；
> ③ 接下来按什么顺序做、每一步的验收与退出条件。
>
> 以代码为准：涉及的接缝均已核对当前源码（`internal/policy/hook.go`、`internal/core/loop.go`、
> `internal/prompt/system.go`、`testdata/bench/`）。

---

## 0. 结论先行

- **继续的理由不是"Go 性能/单二进制分发"**——Codex CLI（Rust）、Crush（Go）都已是单二进制，启动快几百毫秒对 agent 无意义（瓶颈在模型）；Wails 套壳 Tauri/Electron 也能做。
- **真正的独占价值**：
  1. 对 prompt 栈的完全控制（破甲层、交付契约、guard）——在别人的 harness 里要么做不到，要么随上游变动失效；
  2. 代码级、Windows 原生的权限层（junction/混淆命令/越界写等 28+ 绕过向量全拒）；
  3. 作者可深改的技术栈（`00-vision §8`：作者不熟 JS/TS——换到 pi/dsh 意味着"灵活插件"对你打折）；
  4. 中文 + Windows 优先体验。
- **最关键的未决项**：`00-vision §5.2` "作者日常使用时间 > 其它 agent" 在 `15-acceptance §2` 中仍是 ⏳。**项目去留由这一条决定，而不是由技术决定。**
- **插件短板可解**：Skills（零代码）+ 子进程 Hooks（任意语言）+ MCP（已有）≈ pi 灵活度的八成，且不破零依赖红线。

---

## 1. 总路线与决策闸门

```mermaid
flowchart TD
    P0["阶段0 · 冻结 + 两周自用（Dogfood）"] --> G1{"闸门 G1：自用占比 ≥ 50%？"}
    P1["阶段1 · 真实难任务基准 B2"] --> G1
    G1 -- "是" --> P2["阶段2 · Skills"]
    G1 -- "否，主因是扩展/生态" --> P3
    G1 -- "否，主因是模型效果/维护意愿" --> STOP["退出：资产外迁（§7）"]
    P2 --> P3["阶段3 · Hooks（子进程插件）"]
    P3 --> G2{"闸门 G2：再自用两周，占比提升？"}
    G2 -- "是" --> P4["阶段4 · 拆 repl.go + Web GUI（零依赖）"]
    G2 -- "否" --> STOP
    P4 --> P5["阶段5 · Wails 发布态（可选）"]
```

| 阶段 | 内容 | 预估投入 | 产出 |
|---|---|---|---|
| 0 | 冻结新功能 + 两周自用 + 记录 | 0 开发，日常使用 | `docs/acceptance/dogfood-log.md` |
| 1 | 真实难任务基准（与阶段 0 并行） | 2~3 天 | `testdata/bench2/` + 基线 JSON |
| 2 | Skills | 2~3 天 | `.happy/skills/` 机制 |
| 3 | Hooks | 4~6 天 | `hooks` 配置 + 事件契约 |
| 4 | 拆 `repl.go` + Web GUI 阶段1 | 1~2 周 | 见 `20-gui-options.md` |
| 5 | Wails | 3~5 天 | 见 `20-gui-options.md §3` |

> 阶段 0、1 期间 **T12（fork）、T13（并行子 agent）、GUI 全部暂停**。真实使用里被反复卡住的点，才进 TODO。

---

## 2. 阶段 0 · 冻结 + 两周自用（Dogfood）

### 2.1 规则
- 所有真实编码任务**默认先用 happy**；切到别的 agent（Claude Code / Codex / pi / dsh）时记一条。
- 只修**阻塞日常使用**的缺陷（一次一个，`AGENTS.md` 工作方式），不加新功能。
- 交付前核对 `build/happy.exe` 时间戳 vs 最新提交（当前 exe 为 12-01，最新提交 11-19，需确认一致）。

### 2.2 记录模板（`docs/acceptance/dogfood-log.md`）

```markdown
| 日期 | 任务（一句话） | 用了谁 | 结果 ✅/⚠️/❌ | 切走原因分类 | 备注 |
|---|---|---|---|---|---|
| 12-17 | 给 xx 加重试 | happy | ✅ | — | |
| 12-17 | 读 PDF 规格 | Claude Code | — | 扩展缺失 | 无 PDF 能力 |
```

**切走原因分类（固定枚举，便于统计）**：
`模型效果` / `扩展缺失`（插件、skill、某类工具） / `交互体验`（IME、渲染、补全） / `稳定性`（崩溃、卡死、内存） / `权限摩擦` / `习惯`。

### 2.3 闸门 G1（第 14 天）
| 结果 | 判定 |
|---|---|
| happy 占比 ≥ 50% | 继续 → 阶段 2 |
| < 50%，主因 `扩展缺失` | 阶段 3 优先（Hooks），再测 |
| < 50%，主因 `交互体验` | 阶段 4 前置（Web GUI 解 IME） |
| < 50%，主因 `模型效果` 或自己不想维护 | 退出（§7） |

---

## 3. 阶段 1 · 真实难任务基准 B2

### 3.1 为什么要换
现有 `testdata/bench/` 25 题首次成功率 **25/25 = 100%**——这说明**基准饱和**，不再有区分度，无法指导"改了 X 是否变好"。

### 3.2 B2 设计
- 目录：`testdata/bench2/<id>/`，沿用现有格式（`src/` + `task.md` + 校验），复用 `tools/benchrun`（`-bin/-all/-verify-only`、`looksLikeInfraError` 已具备）。
- **来源优先级**：阶段 0 中真实遇到的任务（脱敏后固化） > 开源仓库的真实 issue/PR 回放 > 手造。
- **规模**：15~20 题，目标首次成功率落在 **40%~70%**（有区分度）。
- **难度维度（每题至少命中两项）**：

| 维度 | 示例 |
|---|---|
| 规模 | 仓库 ≥ 200 文件，需要先定位 |
| 跨文件 | 改动 ≥ 4 文件且有接口联动 |
| 长程 | 预期 ≥ 30 轮工具调用，会触发压缩 |
| 歧义 | 任务描述不完整，需要读代码推断约定 |
| 验证闭环 | 必须自己跑测试并修到全绿 |
| Windows 特性 | 路径/编码/进程树/PowerShell 语义 |
| 非 Go | 至少 30% 题目为 Python/TS/Rust 仓库 |

### 3.3 指标
- 主指标：首次成功率；辅指标：平均轮数、token、耗时、人工干预次数。
- **对照组**：同一批题用一个竞品（如 Claude Code / Codex）各跑一遍——这是判断"happy 的 harness 是否拖后腿"的唯一客观证据。
- 每次跑先 `-verify-only` 应为 0/N（防假阳性）。

---

## 4. 阶段 2 · Skills（零代码扩展）

### 4.1 目标
用 Markdown + 可选脚本承载"领域知识/固定流程"（写小说流程、逆向流程、某框架约定、发布 checklist），**不写 Go、不加工具**。

### 4.2 目录与格式
```
~/.happy/skills/<name>/SKILL.md      # 全局
<workspace>/.happy/skills/<name>/SKILL.md   # 工作区（同名覆盖全局）
<name>/scripts/*  <name>/refs/*      # 可选附属文件
```
`SKILL.md` 头部（极简 front-matter，手写解析，零依赖）：
```markdown
---
name: novel-chapter
description: 写小说章节时使用：大纲→分章→逐章写作→一致性检查
---
（正文：步骤、约定、可调用的脚本路径）
```

### 4.3 加载机制（不新增工具，守红线 4）
1. 启动/切换工作区时扫描两级目录，只读 front-matter。
2. 在 system prompt 中间块注入**索引**（name + description + 绝对路径），总量预算默认 1500 token，超出按 `mcp.BudgetTools` 同款策略降级为仅 name。
3. 模型判断相关时，用**现有 `Read` 工具**读取 `SKILL.md` 全文——按需加载，不常驻。
4. Skill 目录位于工作区外时，需在 `perm.Guard` 加**只读白名单**（仅 skills 根，参照 T8 `/upload` 越界读的受控放行方式）。

### 4.4 改动点
| 文件 | 改动 |
|---|---|
| `internal/prompt/skills.go`（新） | 扫描、front-matter 解析、索引渲染、预算 |
| `internal/prompt/build.go` | 中间块追加 `<skills>` 段 |
| `internal/perm/guard.go` | skills 根只读白名单 |
| `internal/tui` | `/skills` 列表命令（名字、来源、是否被截断） |
| `cmd/happy/main.go` `buildWorkspace` | 切工作区重扫 |

顺带：`projectRules` 目前**只取第一个命中文件、截 4096 字节**（`system.go`），可在此阶段改为 `.happy/rules.md` + `AGENTS.md` 叠加、预算可配。

### 4.5 验收
- 单测：解析/覆盖优先级/预算降级/越界只读白名单（写仍被拒）。
- 真机：放一个 skill，提问命中时模型主动 `Read` 了 `SKILL.md`；未命中时不读。
- 架构门禁：`internal/core` 无新 import。

---

## 5. 阶段 3 · Hooks（子进程插件，任意语言）

### 5.1 设计原则
- **插件 = 外部可执行程序**，stdin 收 JSON、stdout 回 JSON。TS/Python/PowerShell/Go 皆可——你可以直接复用 pi/dsh 生态里的脚本思路，而本体保持零依赖。
- **Hooks 只能收紧，不能放宽**：`pre_tool` 可以 `deny` / `ask` / 改写参数，但**永远不能把 perm 的 Deny 变成 Allow**（硬红线 2、5）。改写后的参数**重新走一遍** `perm` 判定。
- **每个 tool_call 仍必须有 tool_result**（硬红线 3）：hook 拒绝时生成标准的拒绝结果。
- 超时（默认 10s）、崩溃、非法输出 → 按 `fail_mode` 处理（默认 `open` 记日志放行；安全类 hook 可设 `closed`）。

### 5.2 事件契约（v1）
| 事件 | 时机 | 可返回 | 现有接缝 |
|---|---|---|---|
| `session_start` | 会话建立/恢复 | `inject`（追加上下文文本） | `makeSess` |
| `user_prompt` | 用户消息进入历史前 | `inject` / `block` | `liveSession.Run` |
| `pre_tool` | 工具执行前（权限判定之后） | `allow`(=不干预) / `deny`+reason / `ask` / `args`(改写) | `policy.Hook.Before` |
| `post_tool` | 工具执行后 | `append`（追加到 tool_result） | `policy.Hook.After` |
| `turn_end` | 一轮结束 | 无（通知） | `EvTurnFinished` |
| `pre_compact` | 压缩前 | `keep`（必须保留的要点） | `session_compact.go` |

输入示例（`pre_tool`）：
```json
{"event":"pre_tool","session_id":"…","workspace":"C:\\…","mode":"default",
 "tool":"Bash","args":{"command":"npm publish"}}
```
输出示例：
```json
{"decision":"deny","reason":"发布需走 CI，不允许本地 npm publish"}
```

### 5.3 配置（`config.toml`，沿用现有手写 TOML 解析）
```toml
[[hooks]]
event   = "pre_tool"
match   = "Bash"            # 工具名，支持 * 与 MCP 前缀 server__*
command = "pwsh -File C:/hooks/guard-publish.ps1"
timeout = "10s"
fail_mode = "closed"

[[hooks]]
event   = "post_tool"
match   = "Edit|Write"
command = "node C:/hooks/gofmt-check.js"
```
- 工作区级 hooks（`<ws>/.happy/config.toml`）**首次加载需用户确认一次**并记住指纹（复用 `policy/fingerprint.go`），防止克隆来的仓库自带恶意 hook。

### 5.4 包结构（守红线 1）
```
internal/hooks/        # 新包：配置模型、子进程执行、JSON 契约、超时/fail_mode
  runner.go            # exec + 超时 + 杀进程树（复用 tools/bash 的 taskkill /T 逻辑）
  contract.go          # 事件/决策类型
policy/hook.go         # Before/After 内调用 hooks.Runner（policy 已依赖 perm，层次合适）
cmd/happy              # 装配；session_start/user_prompt/turn_end 在 liveSession 侧挂
```
`internal/core` 不 import `hooks`；`core` 侧只通过已有的 `Guard`/`OnEvent`/`RequestHook` 接口被动接入。

### 5.5 运行时命令
`/hooks`：列出已加载 hook、来源、最近一次耗时/结果/错误；`/hooks off <name>` 临时禁用（本会话）。

### 5.6 验收
- 单测：超时、崩溃、非法 JSON、`fail_mode` 两态、改写参数后重新过 perm、**hook 返回 allow 不能放行 perm Deny**（变异测试：去掉该检查 → 测试转红）。
- e2e：PowerShell hook 拒绝某命令 → 模型收到拒绝结果且不死循环（≤5 次调用，参照 `TestDeniedWriteDoesNotCrash`）。
- 性能：无 hook 时零开销；单 hook 额外延迟记录进 `17-performance-baseline.md`。
- 文档：`docs/design/22-hooks.md` 记录契约，版本号 `v1`，新增字段只加不改。

### 5.7 明确不做（v1）
- 不做进程内脚本引擎（goja/Starlark/wazero）——需要时再评估，且只能进插件层并在 `docs/` 记录依赖理由。
- 不做插件市场/远程安装；插件 = 用户自己放的可执行文件。
- 不允许 hook 修改 system prompt 的破甲槽位（`pojia` 文本资产只由 `/pojia` 控制）。

---

## 6. 阶段 4/5 · 拆 `repl.go` + GUI

前置条件：闸门 G2 通过，或 G1 判定主因为 `交互体验`。

1. **先拆 `internal/tui/repl.go`（~2400 行）**：按命令族拆文件（`cmd_model.go` / `cmd_provider.go` / `cmd_session.go` / `cmd_mcp.go` / `cmd_workspace.go`），纯移动不改逻辑，门禁加单文件行数上限（参照 `loop.go ≤ 500`）。这一步同时为 GUI 的 `dispatchCommand` 抽出"命令 → liveSession 方法"的单一映射。
2. **Web GUI 阶段 1**（零依赖）：严格按 `20-gui-options.md §2`，且 §6 内存六条开工即做。权限确认改为异步往返；Hooks 的 `ask` 决策复用同一 Approver 通道。
3. **Wails**：按 `20-gui-options.md §3`，仅在 Web 版自用稳定两周后进行。

---

## 7. 退出方案（闸门判定为否时）

退出 ≠ 浪费。资产按可迁移性外迁：

| 资产 | 去向 |
|---|---|
| 权限规则（命令分析、路径守卫、绕过向量测试集） | 打包为独立 MCP server 或 hook 脚本，挂到其它 agent 的 pre-tool 钩子 |
| 破甲层 | 作为目标 agent 的 system prompt 扩展 / persona 文件（机制见 `11-poijia.md`，文本资产按原约束处理） |
| 基准 B2 + benchrun | 继续用于评估任何 agent（对照组本来就要跑） |
| 设计文档 | 作为后续自研/选型的经验库 |

`happy` 本体打 tag `v1-final` 归档，保留可构建。

---

## 8. 风险

| 风险 | 对策 |
|---|---|
| 阶段 0 又滑向"边用边加功能" | 冻结期只修阻塞缺陷，新想法一律进 TODO 不实现 |
| B2 题目难度标定不准（又饱和或全挂） | 首轮跑完按结果增删，目标区间 40%~70% |
| Hooks 成为权限后门 | "只收紧不放宽"+改写参数重走 perm+工作区 hook 指纹确认，三重兜底且有变异测试 |
| Skills 索引膨胀吃上下文 | 独立预算 + 降级策略 + `/skills` 可视化 |
| 单人精力 | 每阶段结束都是可停点；任何闸门可直接走 §7 |

---

## 9. 待操作者拍板

- [ ] 是否接受"先冻结两周自用"作为第一步
- [ ] B2 对照组用哪个竞品（建议选你当前最常用的那个）
- [ ] Skills 与 Hooks 的顺序（默认 Skills 先：成本低、见效快；若 G1 主因是扩展缺失可并行）
- [ ] Hooks 默认 `fail_mode`（建议 `open`，安全类 hook 显式 `closed`）
