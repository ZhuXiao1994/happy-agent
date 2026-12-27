# 20 · Web 前端与 GUI 架构手册（阶段 1 已实现 · 以代码为准）

> **状态（2026-12-25）**：
> - **阶段 1 · Web 宿主（`happy --web` / `happy web`）**：✅ **已实现**（零外部依赖，纯 stdlib + `go:embed`）。
> - **阶段 3 · Wails 独立窗口**：⏳ 预留（前端已通过 `bridge` 对象与宿主解耦，切换只需替换宿主桥）。
> - **TUI**：保留不变，与 Web 共用同一份 `internal/core`、`liveSession`、语言配置（`~/.happy/lang`）与模型缓存（`~/.happy/models-cache.json`）。

---

## 1. AI 速查卡片（改 Web 先看这里）

| 维度 | 事实（以当前源码为准） |
|---|---|
| 启动入口 | `happy --web`、`happy web`、`happy --web=<port>`、`happy web <port>`、`happy --gui=web`，可选 `--no-browser` |
| 监听与安全 | 强制 `127.0.0.1`、**免授权直连** `http://127.0.0.1:<port>/`；保留回环 `Host`、非 GET `Origin` 校验与严格 `Content-Security-Policy`（`script-src 'self'`）；Windows 下经 `explorer.exe` 脱离进程组打开新标签页，绝不关闭或影响用户现有浏览器 |
| 内核边界 | `internal/core` **零改动**；Web 只是 `core.Event` 的第三条渲染路径（`webHost.eventSink`）+ `liveSession` 的 HTTP 调用者 |
| 外部依赖 | **Go 零外部依赖**（`net/http` + SSE + `encoding/json` + `go:embed`）；前端零构建链（原生 ES Modules），仅在 `webui/vendor/` 离线内置 3 个锁定版本单文件（`marked` / `DOMPurify` / `KaTeX`，附 `VERSIONS.md` SHA-256 单测校验） |
| 构建产物 | `pwsh -File tools/install-local.ps1`（双产物 + `Medium` 完整性）或 `go build -o build/happy.exe ./cmd/happy`（前端自动打进单二进制，详查 [`docs/build-artifacts.md`](../build-artifacts.md)） |
| 定向测试 | `$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"; go test -v ./cmd/happy -run "TestWeb\|TestClipWeb\|TestParseWeb\|TestLazySession"` |

### 文件地图

| 文件 | 职责 | 关键符号 / 区域 |
|---|---|---|
| `cmd/happy/main.go` | CLI 参数解析 + 模型缓存接线 + 阶段 6 分流（单次 / TUI / Web） | `--web`/`web`/`--no-browser`、`modelCache`、`newWebHost(live)`、`web.Serve` |
| `cmd/happy/web_host.go` | Web 宿主骨架：`webHost`、路由总表、回环 Host / Origin / CSP 中间件、`.mjs`/`.woff2` MIME 注册、状态快照与 HTTP 工具 | `webHost`、`handler`、`guardHost`、`state`、`Serve` |
| `cmd/happy/web_sse.go` | SSE 事件总线、增量合并、吞吐率（`tok/s`）计量与 `core.Event` 翻译 | `handleEvents`、`publish`、`eventSink`、`webEventFromCore` |
| `cmd/happy/web_rounds.go` | 提问/回复级上下文管理、发送/停止/历史/压缩/撤销/导出 | `webRound`、`syncRoundsFromSession`、`applyRoundsToSession`、`startTurn` |
| `cmd/happy/web_providers.go` | 供应商 CRUD、模型缓存读取/刷新、对话控制（`mode`/`think`/`lang`/`pojia`/`boundary`）、通知设置与 MCP 开关 | `handleProviders`、`handleModels`、`handleNotify*`、`handleMCP` |
| `cmd/happy/web_projects.go` | 项目树、跨项目会话切换/新建/删除、**30 天回收站（对话与项目）**、工作区浏览与附件上传 | `handleProjects`、`handleProjectDelete`、`handleTrash*`、`handleUpload` |
| `cmd/happy/web_approval.go` | `perm.Approver` 实现与待审批队列处理 | `Approve`、`handleApprove` |
| `cmd/happy/openbrowser_*.go` | 跨平台打开浏览器（Windows 用 `explorer.exe` + 脱离进程组，避免关闭/影响现有浏览器） | `openBrowser` |
| `internal/config/modelcache.go` | Web + TUI 共用模型列表本地缓存（`~/.happy/models-cache.json`，按供应商 + `base_url` 校验与原子写盘） | `LoadModelCache`、`SaveModelCache`、`Get`/`Set`/`Delete` |
| `cmd/happy/web_test.go` | 14 项单元/集成测试（11 种事件覆盖、直连/CSRF/Host、审批、SSE、项目树、`tok/s`、独立上下文、供应商、模型缓存、语言、通知去重、会话/项目回收站、vendor SHA-256 与 CSP） | `TestWeb*`、`TestLazySession*` |
| `cmd/happy/webui/index.html` | 单页骨架：左侧项目树 + 回收站入口 + 右侧内嵌圆角画布（顶栏、欢迎页/消息流、双层工作台输入框） | `#sidebar`、`#stage`、`#topbar`、`#project-tree`、`#btn-trash`、`#composer` |
| `cmd/happy/webui/assets/css/*.css` | 6 个分模块样式：`tokens.css`（暖白/曜石/星夜三主题）、`layout.css`、`chat.css`、`markdown.css`、`composer.css`、`modals.css` | `[data-theme="light\|dark\|slate"]` |
| `cmd/happy/webui/assets/js/*.js` | 11 个原生 ES Modules（零构建链）：`main.js`、`state.js`、`bridge.js`、`notify.js`、`stream.js`、`sidebar.js`、`composer.js`、`modals.js`、`modal-model.js`、`modal-settings.js`、`modal-trash.js` | `bridge`、`handleEvent`、`openTrashModal`、`openSettingsModal` |
| `cmd/happy/webui/assets/js/markdown/*.js` | 模块化离线 Markdown 引擎：`renderer.js`（`marked` + `DOMPurify` + `KaTeX` + 块级流式增量冻结）、`highlight.js`（含 JSON/YAML/HTML/CSS/Diff）、`enhancers.js`（代码块复制/换行/折叠、表格复制、安全灯箱） | `render`、`renderStreaming`、`sealStreaming`、`bindMarkdownEnhancers` |
| `cmd/happy/webui/assets/i18n.js` | ESM 版中/英双语词典（与 TUI 共用 `~/.happy/lang` 持久化） | `export { getLang, setLang, t, applyDOM }` |
| `cmd/happy/webui/vendor/` | 离线锁定单文件：`marked.esm.js`、`purify.es.mjs`、`katex/{katex.min.js,katex.min.css,fonts/*.woff2}` + `VERSIONS.md`（SHA-256 清单） | `TestWebVendorIntegrityAndCSP` 校验 |

---

## 2. 架构与数据流

```mermaid
flowchart TB
    CORE["internal/core (零改动)\nSession / History / Event"] --> SINK
    LIVE["cmd/happy/live.go\nliveSession (~50 导出方法)"] --> WEB
    SINK["webHost.eventSink\n11 种 core.Event → webEvent"] --> SSE["GET /api/events (SSE)\n断线重连 + 当轮 turnBuf 重放"]
    WEB["cmd/happy/web_*.go\nwebHost (HTTP + perm.Approver)"] --> REST["REST JSON APIs\n/api/*"]
    SSE --> BRIDGE["webui/assets/js/bridge.js\nbridge 宿主桥"]
    REST --> BRIDGE
    BRIDGE --> UI["webui/ (HTML + css/ + js/ + vendor/)\n暖白 / 曜石 / 星夜"]
```

> **三条独立渲染路径（改事件展示时须同步检查）**：
> ① 单次任务 `cmd/happy/main.go:renderEvent`；
> ② TUI REPL `internal/tui/repl.go:EventSink`；
> ③ Web 宿主 `cmd/happy/web_sse.go:webEventFromCore`（由 `TestWebEventFromCoreCoversAll12Kinds` 锁定覆盖全部 12 种 `core.EventKind`）。

---

## 3. HTTP API 与 SSE 契约

所有 `/api/*` 均经 `guardHost`（仅放行 `127.0.0.1`/`localhost`/`::1`）与同源 `Origin` 检查（非 GET 请求），**免 token / 免登录直接访问**。标注 `idle` 的接口在 `running == true` 时返回 `409 Conflict`，防止与执行中的回合竞争。

### 3.1 核心对话与事件流

| 方法与路径 | 约束 | 请求体 / 参数 | 响应 / 作用 |
|---|---|---|---|
| `GET /` | 回环 Host | — | 直接返回 `webui/index.html`（无需授权参数） |
| `GET /assets/*` & `GET /vendor/*` | 回环 Host | — | 嵌入式静态文件（`css/`、`js/`、`js/markdown/`、`vendor/`，附严格 CSP 与 `.mjs`/`.woff2` MIME） |
| `GET /api/events` | `auth` | — | SSE 流：首帧 `hello{running, approvals}` → 重放本轮 `turnBuf` → 实时推送事件 + 20s 心跳 |
| `GET /api/state` | `auth` | — | 返回 `webState`（工作区、分支、模型、模式、边界、思考深度、破甲、`loopRounds`/`loopCheck`、`usage` 账本汇总、`evidenceErr`/`checkpointErr`/`usageErr` 异常提示、token、`tokPerSec`、统计等） |
| `GET /api/history` | `auth` | — | 返回 `rounds: [{id, user, assistant, userInContext, assistantInContext}]` + 兼容 `lines` |
| `POST /api/send` | `auth` | `{"text": "..."}` | 启动一轮 `liveSession.Run`（默认提问与回复均参与上下文） |
| `POST /api/context` | `auth` + `idle` | `{"id":"r1","target":"user\|assistant\|both","inContext":false}` | 独立开关某条提问或回复的上下文参与状态，立即重建 `core.History` 并返回最新 `contextTokens` |
| `POST /api/cancel` | `auth` | — | 调用 `live.CancelTurn()` 中止当前回合 |
| `POST /api/approve` | `auth` | `{"id":"a1","choice":"yes\|no\|always\|stop"}` | 回复 `webHost.Approve` 阻塞中的权限确认请求 |

### 3.2 设置与控制

| 方法与路径 | 约束 | 请求体 | 对应 `liveSession` 能力 |
|---|---|---|---|
| `POST /api/mode` | `auth` + `idle` | `{"mode":"plan\|build\|loop","loopRounds?":5,"loopFocus?":"...","loopCheck?":"go test ./..."}`（兼容旧别名 `default/yolo/goal`） | `SetMode`（同步 Gate/Guard 并重建会话）+ Loop 轮数/焦点/客观校验命令 |
| `POST /api/approval` | `auth` + `idle` | `{"approval":"ask\|auto\|read-only\|full"}` | 更新正交批准策略（与工作流和边界解耦） |
| `POST /api/boundary` | `auth` + `idle` | `{"boundary":"workspace\|global"}` | `SetBoundary`（权限范围：当前目录 / 所有目录） |
| `POST /api/think` | `auth` | `{"level":"off\|low\|medium\|high\|max"}` | `SetThinking`（下轮生效，持久化） |
| `POST /api/lang` | `auth` | `{"lang":"zh\|en"}` | `SetLang`（与 TUI 共用 `~/.happy/lang` 持久化，实时切换中/英文） |
| `POST /api/notify` / `/api/notify/test` / `/api/notify/client` | `auth` | `notify.Settings` / `{}` / `{"ready":bool}` | 跨平台通知配置保存、测试发送、Web Notification 去重状态上报 |
| `POST /api/pojia` | `auth` + `idle` | `{"on":true\|false}` | `SetPojia` |
| `GET /api/providers` | `auth` | — | `ProviderList`（含 `keyEnv`/`hasKey`、独立费率 `price*PerM` 及本地缓存 `models`/`modelsCached`，**严格脱敏，绝不下发 `APIKey`**） |
| `POST /api/provider` | `auth` + `idle` | `{"name":"..."}` | `SwitchModel` |
| `POST /api/providers/add` | `auth` + `idle` | `{"name","baseURL","model","apiKey?","keyEnv?","contextSize?","priceInPerM?","priceOutPerM?","priceCacheReadPerM?","models?"}` | `AddProvider`（写入 `~/.happy/config.toml` 与 `~/.happy/models-cache.json`） |
| `POST /api/providers/update` | `auth` + `idle` | `{"name","baseURL?","model?","apiKey?","keyEnv?","contextSize?","priceInPerM?","priceOutPerM?","priceCacheReadPerM?","models?"}` | `UpdateProvider`（非空字段生效；费率字段显式传入时允许清零，同步更新模型缓存） |
| `POST /api/providers/delete` | `auth` + `idle` | `{"name":"..."}` | `RemoveProvider`（拒绝删除当前活跃供应商，清理对应模型缓存） |
| `POST /api/providers/disable` | `auth` + `idle` | `{"name":"...","disabled":true\|false}` | `SetProviderDisabled` |
| `POST /api/providers/default` | `auth` + `idle` | `{"name":"..."}` | `SetDefaultProvider` |
| `POST /api/providers/models` | `auth` | `{"baseURL","apiKey?","keyEnv?"}` | `FetchModels`（设置表单内探测可用模型列表并落盘缓存） |
| `GET /api/models` | `auth` | `?provider=<name>&refresh=0\|1` | 默认只读 `~/.happy/models-cache.json`（零网络延迟）；传 `refresh=1` 才向网关刷新并更新缓存 |
| `POST /api/model` | `auth` + `idle` | `{"provider?":"...","model":"..."}` | `SwitchModel`（若跨供应商）+ `SetModel`（支持在模型弹窗内点供应商预览缓存、点模型一步切换） |
| `GET /api/roles` / `POST /api/roles` | `auth` (+ `idle`) | `{"role":"explore\|summarizer\|judge","provider","model","thinking"}` | 读取 / 保存 `[roles.*]` 按角色模型路由（留空恢复跟随主模型），立即生效 |
| `GET /api/usage` | `auth` | `?scope=session\|today\|month` | 返回 `UsageLedger` 汇总（`session` 为当前对话且按 `<id>.usage.json` 持久化隔离；`today`/`month` 读取独立月度账单 `<home>/billing/usage-YYYY-MM.jsonl` 与未落盘活跃调用，按 `CallID` 去重，清空/删会话不撤销历史消费；持久化异常经 `persist_error` 暴露） |
| `GET /api/checkpoint` | `auth` | — | 预检当前项目最近可恢复任务检查点（`exists`、`can_auto_resume`、工作区漂移/未知/半完成写入告警） |
| `POST /api/checkpoint/resume` | `auth` + `idle` | `{"path?","allowDrift?","confirmPartial?"}` | 从检查点显式恢复未完成任务（漂移或半完成写入未确认时返回 `409 Conflict`） |

### 3.3 项目树、会话与工具

| 方法与路径 | 约束 | 请求体 | 作用 |
|---|---|---|---|
| `GET /api/projects` | `auth` | — | 扫描 `~/.happy/projects` + 当前工作区，返回项目树与会话列表（过滤历史遗留的 0 轮无标题空会话；新对话均在首轮实际交流时由 `liveSession.ensureWriter` 懒落盘） |
| `POST /api/project/new` | `auth` + `idle` | `{"workspace":"..."}` | 在指定项目下新建对话（跨项目走 `SwitchWorkspace`，同项目走 `NewSession`） |
| `POST /api/project/delete` | `auth` + `idle` | `{"workspace":"..."}` | 软删除项目历史（仅移走 `~/.happy/projects/<hash>` 入 30 天回收站，绝不删本地源码目录） |
| `POST /api/session/switch` | `auth` + `idle` | `{"workspace":"...","id":"..."}` | 跨项目/同项目切换并恢复指定对话（`live.SwitchSession`，追加打开原 JSONL） |
| `GET /api/sessions` | `auth` | — | 当前工作区会话列表 |
| `POST /api/new` / `/api/resume` | `auth` + `idle` | `{}` / `{"id":"..."}` | 新建 / 恢复当前工作区会话 |
| `POST /api/sessions/delete` | `auth` + `idle` | `{"workspace":"...","id":"..."}` | 软删除指定项目下的非当前会话（移入 30 天回收站） |
| `GET /api/trash` & `POST /api/trash/{restore,purge,empty}` | `auth` (+ `idle`) | `{"kind":"session\|project","workspace?","id"}` | 统一回收站：列出 / 恢复 / 彻底删除 / 清空已删对话与项目（到期自动清理） |
| `GET /api/workspaces` / `POST /api/workspace` | `auth` (+ `idle`) | `{"path":"..."}` | 列举子目录与最近项目 / 打开新项目目录 |
| `GET /api/changes` / `POST /api/undo` | `auth` (+ `idle`) | `{"n":1}` | 查看快照栈 / 回滚最近 N 轮改动 |
| `POST /api/compact` | `auth` + `idle` | `{}` | 先按已勾选轮次同步历史，再执行上下文压缩 |
| `GET /api/mcp` / `POST /api/mcp` | `auth` (+ `idle`) | `{"server":"...","enabled":true}` | 查询 / 运行时启停 MCP server |
| `POST /api/upload` | `auth` + `idle` | `multipart/form-data` (`files`) | 落临时目录 → `live.UploadAttachments` → 暂存进 `pendingAttachMsgs` |
| `GET /api/export` | `auth` | — | `tui.RenderExportMarkdown` 下载当前会话 `.md` |

### 3.4 SSE 事件类型清单

| `type` | 来源 | 关键字段 | 说明 |
|---|---|---|---|
| `hello` | `handleEvents` | `running`, `approvals` | 连接建立首帧 |
| `state` | `pushState` | `webState` 全字段 | 状态变更广播 |
| `busy` | `startTurn` | `running` | 回合启停 |
| `user` | `startTurn` | `text`, `roundId`, `userInContext` | 用户提问回显 |
| `turn_started` | `EvTurnStarted` | `turn` | 步次开始 |
| `text_delta` | `EvTextDelta` | `turn`, `delta` | 流式增量（`turnBuf` 自动合并相邻增量） |
| `text_done` | `EvTextDone` | `turn`, `text` | 段落定稿 |
| `tool_start` | `EvToolStart` | `turn`, `id`, `name`, `args` | 工具卡片创建并计时 |
| `tool_end` | `EvToolEnd` | `turn`, `id`, `summary`, `isError`, `exitCode`, `content` | `content` 经 `clipWebContent` UTF-8 安全截断至 64 KiB |
| `usage` | `EvUsage` | `in`, `out`, `cacheHit`, `tokPerSec` | 单步用量与吞吐 |
| `turn_finished` | `EvTurnFinished` | `reason`, `turns`, `in`, `out` | `core` 主循环结束 |
| `done` | `startTurn` 收尾 | `roundId`, `assistantInContext`, `turns`, `in`, `out`, `ms`, `tokPerSec`, `bashChanges`, `reason`, `verifyStatus`, `reasonText` | 完整回合结束（含结构化终止原因与验证四态） |
| `pojia` | `EvPojiaInjected` | `turn` | **只报事件，绝不向前端传破甲注入文本** |
| `compacted` | `EvCompacted` | `summary` | 压缩通知 |
| `goal` | `EvGoalProgress` | `turn`, `text` | goal 进度 |
| `loop` | `EvLoopProgress` | `turn`, `phase`, `round`, `maxRounds`, `verdict`, `verified`, `summary`, `issues` | loop 独立审稿与 `check+judge` 四态进度 |
| `error` | `EvError` | `message` | 错误提示 |
| `approval` / `approval_done` | `Approve` | `id`, `tool`, `target`, `reason`, `preview`, `risk` | 异步权限审批弹窗（支持 `Y/A/N/S` 快捷键） |
| `reset` / `toast` | 会话切换 / 提示 | — / `level`, `text` | 重新加载历史与项目树 / 轻提示 |

---

## 4. 关键机制说明（供后续改动对照）

1. **提问与回复独立「参与上下文」（仅 Web，TUI 保持默认全参与）**：
   - `webHost.rounds` 按轮保存 `UserMsgs`（含随本轮上传的附件）与 `AssistantMsgs`（含完整 `tool_call`/`tool_result` 链与回复正文），各自带 `UserInContext`、`AssistantInContext`（默认均 `true`）。
   - 切换任意一条提问或回复的勾选时，`applyRoundsToSession()` 按顺序重组并经 `core.Sanitize` 校验合法性（不会破坏 `tool_call`/`tool_result` 配对）；若首条有效消息变为 `RoleAssistant`，自动前置一条合成 `RoleUser`（`（前文背景）`）防止严格网关报 400。
   - `/upload` 的附件先记入 `pendingAttachMsgs`，随下一轮提问归入该轮 `UserMsgs`；`/undo` 追加的合成回滚说明挂到最近一条参与上下文的轮次上。
2. **生成速度计量（`tok/s`）**：
   - 后端在 `eventSink` 中累加工具执行区间 `turnToolDur`，计算 `genDur = wall - turnToolDur`，输出 `OutputTokens / genDur.Seconds()`；前端流式阶段按 `estimateTokens` 显示实时 `~tok/s`，回合结束锁定精确值。
3. **内存与稳定性约束（已落地部分）**：
   - 前端流式 Markdown 渲染经 `requestAnimationFrame`（~16ms）合批；
   - 工具卡片默认折叠、大输出仅展开时挂载 DOM，后端强制截断至 `64 KiB`（UTF-8 字符边界安全）；
   - 消息流 DOM 上限 `MAX_DOM_MSGS = 120`，超出自动收起早期节点为可点击展开的提示条；
   - `turnBuf` 上限 `4000` 条且相邻 `text_delta` 合并；慢 SSE 客户端缓冲满自动断开重连。
4. **中文输入法兼容与 Web 斜杠命令边界**：
   - 输入框走浏览器原生 `<textarea>`，`keydown` 首行判断 `e.isComposing || e.keyCode === 229`，彻底规避 conhost IMM 不可用问题。
   - Web 斜杠命令仅保留 3 个高频对话动作（`/compact`、`/undo`、`/export`）；供应商增删改、MCP 管理与界面外观收口到「设置」弹窗（`Ctrl+,`），文件权限、思考深度、破甲护栏、模式、新建对话与项目切换均在对话界面直接操作。

---

## 5. Web UI 开发规范、产品约定与防踩坑清单（后续 AI 优化必读）

> 下面这些都是用户已拍板的产品约定和实测踩过的坑，**后续 AI 改动 Web UI 时禁止违背或回退**。

### 5.1 已拍板的交互与信息架构约定
1. **视觉与主题**：
   - 保持中性克制的工作台风格（默认 `light` 暖白，另配 `dark` 曜石、`slate` 星夜），右侧主画布采用内嵌圆角卡片（`#stage`）。**不要**改成高饱和/荧光/深绿等花哨主题。
   - 所有颜色必须走 `[data-theme="light|dark|slate"]` 的 CSS 变量，禁止在组件里写死浅/暗单色值。
2. **斜杠命令边界**：
   - Web 端 `/` 仅保留 **3 个**对话内动作：`/compact`、`/undo`、`/export`。
   - **不要**把 CLI 命令（`/provider`、`/cd`、`/workspace`、`/model`、`/mode`、`/new`、`/help`、`/perm`、`/think`、`/pojia`、`/mcp`、`/theme`）重新塞回 Web `/` 列表。
3. **「设置」与「对话工具栏」分工**：
   - 「设置」弹窗（左下角 `设置` / `Ctrl+,`）放 **4 个标签页**：`供应商与模型`（含独立费率）、`角色与费用`（`[roles.*]` 路由 + `UsageLedger` 费用账本）、`MCP 服务`、`外观与通知`。
   - **文件权限范围、推理思考深度、破甲护栏**只在对话界面操作，**不要**再放进设置弹窗。
4. **运行模式按钮（Mode）**：
   - 底部 3 个模式按钮文案**固定使用英文**：`Plan` / `Build` / `Loop`，鼠标悬浮提示（`title`）随当前语言切换（`data-i18n-title="mode.*.tip"`）；选中 `Loop` 时旁侧显示 `#loop-menu` 配置浮层入口（最大轮数与可选 `--check` 命令），不增加底栏行高或折行。
5. **模型选择弹窗（`openModelModal`）**：
   - 点击供应商只切换下方展示的**缓存模型列表**，**不关闭弹窗、不发实时网络请求**；点击模型后经 `POST /api/model`（带 `{provider, model}`）一步切换并关闭弹窗。
   - 底部保持干净，**不要**加"去设置管理供应商"之类的大按钮。
   - 模型列表缓存存于 `~/.happy/models-cache.json`（Web 与 TUI 共用）；仅在设置探测、点「同步模型」/「刷新缓存」、或启动/切模型上下文探针时更新。
6. **上下文参与勾选**：
   - 勾选控件挂在**对话流中的每条提问与每条回复**上，默认勾选；**不要**放回输入框工具栏。
7. **会话懒落盘**：
   - 启动、点「新对话」、切项目时 `liveSession.writer` 置 `nil` 不写盘，直到发生首轮真实交流（`Run`）才由 `ensureWriter()` 创建会话文件，避免产生大量 0 轮空会话。

### 5.2 国际化（i18n）开发规范
- 所有新增静态文案在 `index.html` 上使用 `data-i18n`（正文）、`data-i18n-title`（悬浮提示）、`data-i18n-ph`（placeholder）、`data-i18n-aria`（aria-label）；JS 动态生成的文案一律走 `t('key', vars)`。
- 每次新增文案必须同时在 `cmd/happy/webui/assets/i18n.js` 补齐 `zh` 与 `en` 两条，禁止只写硬编码中文。
- 切换语言调用 `POST /api/lang`（后端写入 `~/.happy/lang`，与 TUI 共用）并走 `applyLangUI()` 无刷新更新，不 reload 页面。

### 5.3 安全、布局与 Windows 构建踩坑清单
1. **安全红线**：
   - `GET /api/providers` 严禁返回明文 `APIKey`（仅返回 `hasKey` 与 `keyEnv`）。
   - `EvPojiaInjected` 严禁把破甲文本发往前端。
   - 保持本地免授权直连（不加登录/token），但必须保留 `127.0.0.1` 绑定、`guardHost` 与非 GET `Origin` 校验。
   - Windows 打开浏览器用 `openbrowser_windows.go`（脱离进程组 `explorer.exe`），绝不影响用户已打开的浏览器窗口。
2. **已知 CSS/DOM 坑**：
   - `.composer-bar .cb-left` 在**中/英文双语**下都必须保持**单行不折行**（`#composer-wrap` 宽 `860px`，`.model-pill` 限制 `max-width` + `flex-shrink: 1`），改工具栏按钮宽度后务必中英文双测。
   - `#cmd-pop` 使用 `bottom: calc(100% + 8px)`，避免遮挡输入框上边框。
   - `autoGrowInput()` 在输入框为空时必须直接重置 `height = ''`，避免宽度未就绪时被锁成超高多行。
3. **构建与门禁坑（Windows）**：
   - 前端静态资源通过 `go:embed` 打进二进制，**改完 `cmd/happy/webui/` 必须重新构建**（推荐 `pwsh -File tools/install-local.ps1` 或 `go build -o build/happy.exe ./cmd/happy`，详见 [`docs/build-artifacts.md`](../build-artifacts.md)）才会生效。
   - Windows 下若旧的 `build/happy.exe` 正在运行，会锁定可执行文件导致 `go build` 失败；重编前先停掉旧进程。
   - 修改 Go 代码后须跑完：`go vet`、`go test ./internal/config ./internal/tui ./cmd/happy` 与 `pwsh -File tools/check-discarded.ps1`（注意丢弃返回值检查，显式 `_ =`）。

---

## 6. 阶段 3 · Wails 桌面宿主（待定路线）

仅在 Web 版充分验证后按需推进，架构约束不变：
- **依赖边界**：仅 UI 层引入 `wailsapp/wails/v2`，`internal/core` 永不 import UI/第三方包。
- **前端零重写**：替换 `assets/js/bridge.js` 中的 `bridge` 对象（`runtime.EventsOn` + Wails `Bind` 方法）即可跑进 WebView2 独立窗口。
- **桌面壳内存硬约束（防长会话拖垮系统）**：
  1. 消息流 DOM 封顶 / 虚拟滚动；
  2. WebView2 JS 堆硬上限（`--max-old-space-size=512`）；
  3. 单窗口单实例 + 关闭即退；
  4. 大输出截断 + 折叠 + 分页加载；
  5. 后端定时内存看门狗（超阈值软回收 / Reload 渲染进程）；
  6. 进程隔离（界面崩溃自动重建，Go 内核与磁盘会话不受影响）。
