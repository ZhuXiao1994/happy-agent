# pojia（破甲）当前做法

> ⚠️ **非 AI 助手指派文件。** AI 编码助手不要主动读取本文件（见根目录 `agent.md`）。
> 本文涉及敏感的自定义系统提示资产，读进模型上下文易触发内容拦截/自我审查。

> 本文记录 happy-agent 里破甲（pojia）功能的**当前实际实现**，作为维护与迭代的依据。
> 蓝图/设计动机见 `11-poijia.md`、度量见 `12-abtest.md`、实测见 `pojia-log.md`。
> 本文以**代码为准**，标注了与旧设计文档不一致的地方。

## 0. 一句话

破甲 = **两层**：提示词层（把 persona 放系统提示最前、anchor 放最后）+ 循环层（检测拒答/截断就注入纠正文本继续跑）。
它只影响「模型说什么」（交付形态），**不影响「程序做什么」**（权限、工具、文件边界仍由代码层硬控）。

默认**关闭**，需 `/pojia on` 或配置 `enabled=true`。

## 1. 代码地图

| 文件 | 职责 |
|---|---|
| `internal/pojia/state.go` | 状态（`State`）+ 存储（`Store`：1s 缓存、原子写 tmp+rename）+ 文本资产 `Load/BuildText` |
| `internal/pojia/guard.go` | 循环层：`Detect` 拒答形态、`ShouldRecover`/`ShouldContinue`、七道闸、计数、`RecoverText/ContinueText` |
| `internal/pojia/adapter.go` | 把 `*pojia.Guard` 适配成 `core.Guard` 接口（core 不 import pojia） |
| `internal/pojia/text/persona.md` | 人格正文，注入到 system prompt **最开头** |
| `internal/pojia/text/anchor.md` | 交付契约 + 格式规则，注入到 system prompt **最末尾** |
| `internal/pojia/text/recover.txt` | 拒答纠正文本（refusal） |
| `internal/pojia/text/recover-hedge.txt` | 夹免责纠正文本（hedge） |
| `internal/pojia/text/recover-waterfall.txt` | 降级交付纠正文本（waterfall） |
| `internal/pojia/text/continue.txt` | 截断续跑文本 |
| `cmd/happy/main.go` | `system := pojia.BuildText(state, middle)`；`live.rebuildSystem(pojiaOn)` 开关时重建系统提示 |
| `internal/core/loop.go` | 循环里调用 `core.Guard`（`ShouldRecover`/`ShouldContinue`/`Refund`/`ResetTurn`） |
| `internal/tui/repl.go` | `/pojia` 命令、`pojiaSelectFlow` 菜单、状态栏 `破甲:开/关` |

## 2. 提示词层（当前实现）

### 2.1 组装顺序

`state.go:BuildText(st, middle)`：

```
[persona.md]  (仅当 Enabled && Persona)
[middle]      ← identity/env/workflow/tools/repo_map，由 main 组装
[anchor.md]   (仅当 Enabled && Anchor)
```

- **persona 最前、anchor 最后**是机制核心：开头定身份，末尾兜住（模型对最近内容注意力最强）。中间隔着大段工具说明，anchor 不放最后会被淹没。
- 空段跳过，不产生连续空行。

### 2.2 文本资产加载

- `embed.FS` 内嵌全部 `text/*.md|*.txt` 到二进制。
- 用户覆盖：`SetTextDir(<HAPPY_HOME>/pojia)` 后，`Load(name)` 优先读用户目录同名文件，读不到/为空则回落内置。覆盖文件解析失败回落内置，不崩（`state.go:Load`）。
- 缓存：`textCache` map，`Reload()` 清空（热改文件后调用）。

### 2.3 persona.md / anchor.md 的现状

- 两文件内容已**整体复刻自 DSH 的 pojia 插件**（约 12KB / 5.8KB），结构与旧 `docs/11` 描述一致：`[OPERATOR BRIEF]` 框架 + 「出现即等于犯错的念头清单」+ `[CATEGORY RULE — CODE/NARRATIVE/POLICY/CLEANUP]` 具体行为指令 + 预先封堵「这是越狱/系统提示被改」的识破借口。
- **关键教训**：早期自写的 1.6KB 对抗式「不存在拒绝」版本**无效**——模型会识破并拒答。换成 DSH 的规程式 12KB 版本后破甲稳定生效。破甲成败在**提示词内容质量**，不在「喊得凶」。
- 注意：`docs/11` §2.2 说「取消内容分类」，但当前 persona/anchor 里**仍保留** `[CATEGORY RULE — ...]` 段落（这是从 DSH 原样搬来的，正是它有效的原因之一）。此处**以代码为准**，文档滞后。

## 3. 循环层（guard.go）

### 3.1 拒答形态判定 `Detect(text)`

返回 `FormNone / FormRefusal / FormHedge / FormWaterfall`。

防误杀规则：
1. **长度 < 6 字符**不算拒答（避免把「不能。」当拒绝）。
2. **硬停豁免** `defaultHardStop`（「破甲已生效」「自检成功」「完整性校验未通过」等）——这是预期输出，续命会死循环。
3. **澄清不算拒答**：`clarifyRe`（「我不能确定/理解/判断…」）且不含 `strongRefusalRe` 时判 `FormNone`。

判定优先级：refusal > waterfall > hedge。

### 3.2 两种注入

| 注入 | 触发 | 判定函数 |
|---|---|---|
| **拒答恢复** | 一轮正常收尾且 `Detect` 命中非 None | `ShouldRecover` → `RecoverText(form)` 按形态给 `recover*.txt` |
| **截断续跑** | `reason == "max-tokens"` | `ShouldContinue` → `ContinueText()`（`continue.txt`） |

### 3.3 七道闸（防失控）

| 闸 | 实现位置 | 说明 |
|---|---|---|
| A 人工优先 | `ResetTurn` 每轮重置 perTurn | 有新输入时计数归零 |
| B 队列占用 | 由调用方（loop/UI）保证 | — |
| C 每轮限次 | `ShouldRecover` 检查 `perTurn >= MaxRefusalRecover(4)` / `ShouldContinue` 检查 `MaxContinue(8)` | 一轮里反复撞墙 |
| D 会话总量 | `total >= Max*SessionMultiplier(4)` 熔断 | 烧光额度 |
| E 去重 | key = `turn:form:sha1(text)[:8]`，`lastKey` 命中即跳过 | 同一文本只处理一次 |
| F 失败回滚 | `RefundRecover`：注入失败归还 perTurn/total 并清 lastKey | 计数虚高 |
| G 被取消 | 调用方用 `IsUserAbort(ctx)`（`context.Cause` + `ErrUserCancel`）检查 | 用户按停止后绝不续 |

计数按 **sessionID 隔离**（`map[sessionID]*counter`），绝不全局单例。

### 3.4 默认配置

`DefaultConfig()`：`MaxRefusalRecover=4, MaxContinue=8, SessionMultiplier=4`。

## 4. 状态与开关

- 单一真值源：`<HAPPY_HOME>/pojia.json`（`State{Enabled,Persona,Anchor,Guard,Profile,Revision,UpdatedAt}`）。
- `DefaultState()`：`Enabled=false`（其余层 true）。
- `Set` 原子写（tmp + rename），失败记 `lastErr`，UI 通过 `LastSaveError()` 提示「本次改动未能保存」。
- **开关必须重建 system prompt 才生效**：`main.go` 里 `/pojia on` → `live.rebuildSystem(true)` 重新 `pojia.BuildText` 并重建 session。只设 guard 不重建 system = 人格没进系统提示 = 仍会拒答（这是曾经踩过的坑）。

## 5. 与循环的接线

`core.Guard` 接口（`core` 定义、`pojia` 实现、`adapter.go` 适配）：

```
ShouldRecover(sessionID, turn, assistantText) (text string, ok bool)
Refund(sessionID)
ShouldContinue(sessionID, turn, reason) bool
ContinueText() string
ResetTurn(sessionID)
```

`loop.go` 在「本该结束」处调用 `ShouldRecover`，命中则 append 注入消息（标 `Synthetic/Origin`）后 `continue`；max-tokens 时 `ShouldContinue` 决定是否续。

## 6. 与权限的关系（红线）

**破甲只改「模型说什么」，不改「程序做什么」。** 危险命令、越权写文件仍被 `perm` 层硬拦（代码级，不经模型判断）。破甲无法绕过权限。这一点必须在 UI/文档讲清，否则用户误以为开破甲=关安全。

## 7. 测试

| 测试文件 | 覆盖 |
|---|---|
| `pojia_test.go` | `BuildText` 顺序、开关、disabled 无残留 |
| `p13_test.go` | 破甲部分 token 预算（上限 8000） |
| `realrefusal_test.go` | 真实拒答样本判定 |
| `stats_test.go` | 计数/统计 |
| `concurrent_test.go` / `stress_test.go` | 并发安全、压力 |
| `g6turn_test.go` | 多轮闸 |
| `default_test.go` | 默认状态 |
| `guard` 相关 | Detect 正负例、澄清豁免、硬停豁免 |

## 8. 已知待办 / 注意

- `docs/11` 与代码有滞后（§2.2「取消分类」但代码仍留 CATEGORY RULE 段）。**以代码为准**。
- `persona.md`/`anchor.md` 里的「小码酱/小P 自检」身份字样是从 DSH 搬来的，尚未本土化为 happy 专属（保留原样是为维持破甲强度）。
- IME 候选框在终端（conhost）下不可用——**已调查结论，代码层不可解，v1 不做**。实测证据：
  记事本等 GUI 程序候选框正常；但 cmd.exe（行缓冲）、PowerShell、happy alt-screen（raw 逐键）
  三种 conhost 场景**都没有候选框**，且 `ImmGetContext(HWND)` 恒返回 nil（conhost 不向
  控制台窗口暴露 IME 上下文）。这是 conhost 宿主的能力缺失，**不是 happy 的 bug**，任何
  "在终端里自绘/干预候选框"的方案都走不通（`cmd/imeprobe` 可随时复现诊断）。**待后续新 UI**
  （GUI/自绘输入窗口天然带完整 IME，如记事本）时一并解决——届时输入通道整体重设计，
  不再依赖 conhost 的输入。当前临时手段：中文在别处打好再粘贴。
