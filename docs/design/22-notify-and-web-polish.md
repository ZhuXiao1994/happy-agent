# 22 · 跨平台消息通知与 Web 端架构/Markdown 优化规划

> **状态**：已定稿（分支 `feat/v1.6-notify-web-opt`，基于 `v1.5`）
> **目标**：按 Phase 1 → Phase 2 → Phase 3 分阶段实施，每阶段全量门禁全绿并实测验收；严守 `AGENTS.md` 硬红线（`internal/core` 零反向依赖、Go 零外部依赖、单二进制离线可用）。

---

## 0. 背景与现状盘点

`v1.5` 已将 Web 前端壳（`happy --web`）合入主干并封板。进入下一阶段前，存在两类明确的工程与体验需求：

1. **长任务 / 审批阻塞缺少主动提醒**：用户切换窗口后不知道 Agent 何时跑完或卡在权限确认，需要覆盖 **Windows / macOS / Linux** 以及 **Web 浏览器** 的跨平台消息通知机制。
2. **Web 前后端单文件膨胀 & Markdown 能力待升级**：
   - `cmd/happy/web.go` 已达 **1,852 行**（路由、SSE、轮次上下文、供应商 CRUD、项目树、审批、上传全部耦合在单文件）。
   - `cmd/happy/webui/assets/app.js` 已达 **2,344 行**（单 IIFE 承载全部状态、渲染、弹窗与事件绑定）。
   - `cmd/happy/webui/assets/style.css` 已达 **1,548 行**（3 套主题与全部模块样式混在一起）。
   - `cmd/happy/webui/assets/md.js` 仅 **258 行**手写正则解析器，存在**流式全文重渲染闪烁、数学公式下划线误伤、语法覆盖缺口、代码块交互简陋**等问题。

---

## 一、跨平台消息通知系统（`internal/notify`）

### 1.1 触发场景设计（不只在“执行完毕”）

建议将通知统一抽象为 4 类事件，由上层宿主（TUI / Web / 单次 CLI）按策略触发，`internal/core` 本身不感知通知：

| 事件类型 | 触发时机 | 防打扰策略 | 典型文案 |
|---|---|---|---|
| `done` | 一轮 Agent 任务正常完成 | 仅当本轮实际耗时 $\ge$ `min_seconds`（默认 **10s**）时触发，避免几秒的简单问答刷屏 | `happy-agent · 任务完成` / `耗时 42s · 完成修改并提交测试` |
| `approval` | `perm.Approver` 阻塞等待用户权限确认 | **立即触发**（不受耗时阈值限制），极高价值 | `happy-agent · 等待权限确认` / `请求执行 bash: git push` |
| `error` | 执行因错误、超时或预算上限中止 | 耗时 $\ge$ `min_seconds` 或显式失败时触发 | `happy-agent · 任务中断` / `API 请求超时` |
| `test` | 用户在 TUI `/notify test` 或 Web 设置页手动测试 | 立即触发，返回实际命中的通道名用于排查 | `happy-agent · 通知测试` / `当前通道：Windows Toast` |

### 1.2 三大操作系统 + Web + 终端通道方案对比

#### 方案对比：纯 stdlib 平台适配器 vs 引入第三方 Go 库（如 `beeep` / `go-toast`）

| 维度 | **方案 N1（推荐）：自研轻量 `internal/notify`（零外部 Go 依赖）** | 方案 N2：引入第三方库（`beeep` 等） |
|---|---|---|
| 依赖红线 | **完全遵守**零外部 Go 依赖红线，`go.mod` 不变 | 打破内核/CLI 零外部依赖原则 |
| 底层机制 | 直接按构建标签封装三大系统原生通道 + 终端协议 | `beeep` 底层同样是调用 PowerShell / `osascript` / `notify-send` |
| 安全与体验可控性 | 可精确控制 `HideWindow: true`（不闪黑框）、参数防注入、5s 超时、异步非阻塞、失败自动降级 | 封装黑盒，Windows 闪窗、超时、自定义降级难以干预 |
| 代码量 | 约 350~450 行（按 `_windows/_darwin/_linux.go` 分文件） | 外部依赖 + 封装代码约 150 行 |

**结论**：强烈推荐 **方案 N1（纯 stdlib 分层通知适配器）**。

#### 各平台具体实现路径（`internal/notify`）

```
internal/notify/
  notify.go          # Notifier 接口、Event 模型、节流/耗时过滤、异步派发队列、配置结构
  notify_windows.go  # Windows：WinRT Toast（隐藏无窗 PowerShell）+ Win32 兜底（FlashWindowEx / MessageBeep）
  notify_darwin.go   # macOS：osascript display notification（argv 传参防注入，可选 terminal-notifier）
  notify_linux.go    # Linux：notify-send（检测 DISPLAY/WAYLAND_DISPLAY）→ 降级 kdialog/zenity → 无桌面跳过
  terminal.go        # 终端协议：OSC 9 / OSC 777（穿透 SSH、支持 Windows Terminal / iTerm2 / Kitty / WezTerm）+ 可选 BEL
  notify_test.go     # 阈值过滤、并发安全、命令参数转义/防注入单测（Mock Runner，不弹真窗）
```

各平台细节与关键防坑设计：

1. **Windows（`notify_windows.go`，主力平台）**
   - **主通道（现代系统通知中心 Toast）**：
     - 通过 `exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)`，且在 `SysProcAttr` 设置 `HideWindow: true`（**彻底杜绝黑框闪烁**）。
     - **零注入设计**：标题与正文**绝不拼进脚本字符串**，而是通过子进程 `Env`（`HAPPY_NOTIFY_TITLE` / `HAPPY_NOTIFY_BODY`）读取，再用 `[System.Security.SecurityElement]::Escape()` 转义后装入 WinRT Toast XML。
     - 调用 `Windows.UI.Notifications.ToastNotificationManager` 推送进 Windows 10/11 系统通知中心（支持静默模式/声音开关、系统专注助手遵守规则）。
     - 独立 goroutine + `5s` 超时上下文，发送失败静默降级，**绝不阻塞主对话循环**。
   - **轻量零子进程模式 / 兜底通道**：
     - 使用纯 Go `syscall` 调用 `user32.dll` 的 `MessageBeep` +（TUI 下）`FlashWindowEx` 让控制台任务栏图标橙色闪烁提示。0ms 开销、无子进程、永不失败；既可作为 Toast 不可用时的自动兜底，也可让用户在配置里选择 `channel = "flash"` 走极简提醒。
2. **macOS（`notify_darwin.go`）**
   - 默认调用系统自带 `/usr/bin/osascript`，采用 `on run argv` 接收标题与正文参数（`exec.CommandContext(ctx, "osascript", "-e", script, title, body)`），彻底避免 AppleScript 引号/换行注入；按 `sound` 开关决定是否附加 `sound name "Glass"`。
   - 若用户本机已安装 `terminal-notifier`，可优先检测使用（带更佳图标与分组）。
3. **Linux（`notify_linux.go`）**
   - 先检测图形桌面环境变量（`DISPLAY` / `WAYLAND_DISPLAY` / `DBUS_SESSION_BUS_ADDRESS`）。
   - 有桌面环境时优先 `notify-send --app-name=happy-agent --urgency=normal <title> <body>`（参数数组传递，无 shell 注入）；无 `notify-send` 时依次尝试 `kdialog` / `zenity`。
   - 纯 SSH / 容器 / 无桌面环境自动跳过桌面弹窗，仅走终端通道。
4. **终端协议（`terminal.go`，三端通用，SSH 同样生效）**
   - 支持输出 `OSC 9`（Windows Terminal 1.18+、iTerm2、ConEmu）或 `OSC 777`（rxvt / VTE / WezTerm / Ghostty）+ 可选 `\a`（BEL 响铃）。
   - TUI 场景下仅当输出目标是真实 TTY 时发送，避免污染管道/重定向输出。
5. **Web 端浏览器通知（`webui/assets/js/notify.js`）与去重机制**
   - **为什么 Web 端值得用浏览器原生 `Notification API`**：
     - 本服务监听 `http://127.0.0.1`，属于浏览器 **Secure Context**，无需 HTTPS 即可直接调用系统级通知中心（Windows/macOS/Linux 自动走各自原生通知中心），且**点击通知可直接调用 `window.focus()` 跳回当前对话标签页**（OS CLI 弹窗做不到精准切回浏览器 Tab）。
   - **前后台检测 + 防重弹策略（关键设计）**：
     - 前端仅在 `document.visibilityState === 'hidden'`（切走标签页或最小化浏览器）时触发浏览器通知，同时在标签页标题显示 `(✓)` 或 `(⚠)` 状态徽标，切回页面自动清除；可选用 Web Audio API 合成极轻柔和双音提示（零音频文件依赖）。
     - **前后端去重**：SSE 连接时前端上报 `webNotifyReady`（是否已存在活跃且已授权浏览器通知的客户端）；若已有浏览器客户端接管通知，**后端跳过 OS 弹窗**，避免弹两条重复通知；若用户关掉了浏览器页或未授权浏览器通知，则由后端 `internal/notify` 的 OS 通道兜底推送。

### 1.3 配置与交互入口

沿用 `~/.happy/config.toml` 的极简键值格式（向后兼容，未配置时采用合理默认）：

```toml
notify_enabled = true       # 总开关（true / false）
notify_min_seconds = 10     # 完成/错误触发的最短耗时阈值（秒）；审批提醒恒为立即触发
notify_on_done = true       # 任务完成时提醒
notify_on_approval = true   # 等待权限审批时提醒
notify_on_error = true      # 执行错误/中断时提醒
notify_sound = true         # 提示音开关
notify_channel = "auto"     # auto | os | terminal | flash | web | off
```

- **TUI 入口**：新增 `/notify` 命令（查看状态、`/notify on|off`、`/notify min <秒>`、`/notify test`）。
- **Web 入口**：收口在现有 **设置弹窗 → 外观（升级为「外观与通知」）** Tab 内（不新增第 4 个 Tab，保持设置页简洁），提供总开关、耗时阈值、触发事件勾选、浏览器通知授权按钮、以及「发送测试通知」按钮；对应新增 `POST /api/notify` 与 `POST /api/notify/test` 端点。

---

## 二、Web 端代码拆分架构规划

### 2.1 Go 后端拆分（`cmd/happy/web*.go`）

保持 `package main` 与现有公共/私有测试兼容，将 1,852 行的 `cmd/happy/web.go` 按单一职责拆为 **6 个内聚文件**（每文件控制在 120~350 行）：

| 目标文件 | 预估行数 | 职责边界 |
|---|---|---|
| `cmd/happy/web_host.go` | ~300 行 | `webHost` 结构体、`go:embed webui`、`Serve()` / `Shutdown()`、`handler()` 路由总表、安全中间件（`guardHost` / `auth` / `idle`）、`state()` / `pushState()` / `toast()` |
| `cmd/happy/web_sse.go` | ~260 行 | SSE 客户端管理（`handleEvents`）、`publish()`、`turnBuf` 增量合并、`eventSink()`、`webEventFromCore()`、`tok/s` 吞吐率测量、`clipWebContent()` |
| `cmd/happy/web_rounds.go` | ~260 行 | 轮次级上下文管理（`webRound`、`syncRoundsFromSession`、`applyRoundsToSession`）、`startTurn()`、`handleSend` / `handleHistory` / `handleRoundContext` / `handleCancel` / `/compact` / `/undo` / `/export` |
| `cmd/happy/web_providers.go` | ~280 行 | 供应商 CRUD、模型缓存读取/刷新与跨供应商切换、MCP 列表、对话配置（`mode` / `think` / `lang` / `pojia` / `boundary`）、通知设置与测试端点 |
| `cmd/happy/web_projects.go` | ~260 行 | 左侧「项目 → 对话」树（`handleProjects`）、跨项目会话切换与新建、工作区目录浏览、文件上传、Git 变更对比 |
| `cmd/happy/web_approval.go` | ~120 行 | `Approve()`（`perm.Approver` 实现）、待审批队列、`handleApprove()`、与 `internal/notify` 的审批阻塞提醒联动 |

> **收益**：后续改一个功能（比如改模型缓存 API 或改项目树）只需读 250 行左右的单个文件，AI 与人类维护心智负担下降 ~80%，且 `cmd/happy/web_test.go` 全量测试无缝沿用。

### 2.2 前端 JS 拆分（原生 ES Modules，零 Node/构建链）

保持 **零前端构建工具（无 npm / Vite / Webpack）** 的极简研发体验，利用现代浏览器原生 `<script type="module">`（本地 `127.0.0.1` 加载毫秒级），将 2,344 行的 `app.js` 拆为清晰的模块化结构：

```
cmd/happy/webui/
  index.html
  vendor/                      # （按选型）离线静态依赖，直接被 go:embed 打进二进制
  assets/
    i18n.js                    # 中英词典（改为 ESM 导出，保持零改动词条复用）
    css/
      tokens.css               # 3 套主题变量（light / dark / slate）+ 排版/间距变量
      layout.css               # 全局重置、侧栏、#stage 内嵌主画布、顶栏、响应式
      chat.css                 # 消息流、气泡、轮次上下文勾选、Thinking 块、Tool Call 卡片
      markdown.css             # Markdown 排版、代码块顶栏/行号/折叠、表格、Alerts、公式/图表
      composer.css             # 底部工作台输入框、单行工具栏、斜杠命令浮层、附件胶囊
      modals.css               # 通用弹窗骨架、模型选择器、设置弹窗、权限审批、Diff、Toast
    js/
      main.js                  # 启动入口、快捷键绑定、主题与 i18n 引导、各模块装配
      state.js                 # 单一状态 Store + DOM 引用表 + 通用工具（formatNum / copyText / toast）
      bridge.js                # 宿主通信抽象层（HTTP JSON + SSE 断线重连 + 未来 WebView2 适配点）
      notify.js                # 浏览器 Notification API + 标签页标题徽标 + Web Audio 轻提示音
      stream.js                # 消息流引擎（16ms rAF 批量刷新、120 节点封顶、Tool Call、上下文开关）
      sidebar.js               # 左侧「项目 → 对话」树、新建/切换对话、侧栏折叠、MCP 状态灯
      composer.js              # 输入框自动增高、附件拖拽/粘贴/上传、3 个斜杠命令、底部栏控件
      modals.js                # 弹窗管理器、审批模态框、工作区目录选择、Git Diff、帮助弹窗
      modal-model.js           # 模型与供应商切换弹窗（纯读缓存、点供应商原地预览、跨供应商切换）
      modal-settings.js        # 设置弹窗（供应商 CRUD + 缓存刷新、MCP 服务、外观与通知）
      markdown/
        renderer.js            # Markdown 核心渲染与流式「块级增量冻结」调度
        highlight.js           # 语法高亮器（含 Diff、JSON/YAML/HTML/CSS/Go/JS/Py/Rust/Shell/PS/SQL）
        enhancers.js           # 代码块工具栏（换行/折叠/复制）、表格复制、GitHub Alerts、图片灯箱、公式/图表钩子
```

> **加载方式**：`index.html` 通过多个 `<link rel="stylesheet" href="/assets/css/...">` 并行加载样式，通过 `<script type="module" src="/assets/js/main.js">` 加载入口；`web_host.go` 对 `/assets/` 和 `/vendor/` 保持统一 `embed.FS` 静态托管与正确 MIME 类型。

---

## 三、Markdown 渲染能力全面升级规划

### 3.1 当前 `md.js` 逐项诊断

通读当前 258 行 `md.js` 后，定位出 6 个核心短板：

1. **流式输出性能与交互闪烁**：当前每次 16ms 刷新都对整条回复全文 `MD.render()` 并整体覆盖 `innerHTML`，长回答中会出现滚动微抖、用户划词选区被清空、点击复制按钮被重建打断。
2. **公式与强调语法冲突（现有真实 Bug）**：模型输出 LaTeX 公式（如 `$x_1 + x_2$` 或 `a_b_c`）时，下划线会被行内强调正则误拆成 `<em>`，破坏公式原文。
3. **GFM / CommonMark 覆盖不足**：不支持列表内缩进代码块、GitHub Callout Alerts（`> [!NOTE]` / `[!TIP]` / `[!WARNING]` / `[!CAUTION]` / `[!IMPORTANT]`）、图片语法 `![alt](url)`、脚注 `[^1]`、转义字符 `\*` `\_`、带括号 URL（如 Wikipedia 链接）、粗斜体 `***text***`。
4. **代码高亮语言与交互不足**：缺少 HTML/XML、CSS、JSON（键值区分）、YAML/TOML 独立高亮；代码块缺少**自动换行切换**、**超长代码折叠（>30 行）**、**行号切换**、以及围栏文件名识别（如 `` ```go:cmd/happy/web.go ``）。
5. **数学公式（LaTeX）与流程图（Mermaid）空白**：技术问答与架构设计高频出现 `$$...$$` 与 ` ```mermaid `，当前只能看纯源码。
6. **缺少前端自动化回归测试**：修改解析逻辑时只能肉眼巡检，容易引入 XSS 或边界回归。

### 3.2 Markdown 引擎选型方案对比（请验收拍板）

| 对比项 | **方案 M2（推荐）：离线 Vendored 成熟核心 + 块级流式增量** | 方案 M1：纯自研重构 `js/markdown/` |
|---|---|---|
| 核心依赖 | 预构建单文件放 `webui/vendor/`（无需 Node/npm，纯静态离线嵌入）：`marked.esm.js` (~40KB) + `purify.es.mjs` (~20KB) | 零第三方 JS 文件 |
| 标准兼容度 | **99.9%**（完整 CommonMark + GFM 规范，嵌套列表/代码块/转义零边角 bug） | ~90%（复杂嵌套与边界转义需持续手补） |
| 流式增量渲染 | 利用 `marked.lexer(src)` 原生拿到顶级 Block Token 数组：已闭合块缓存为独立 DOM 节点不再重绘，**仅重渲染最后一个活跃块**（$O(1)$） | 需手写块级切分状态机，维护成本高 |
| XSS 安全边界 | `DOMPurify` 白名单硬隔离（仅放行安全标签与 `http/https/mailto`） | 手写转义，扩展新语法时需逐项审计 |
| 二进制体积增量 | 仅 **+60 KB**（不含 KaTeX/Mermaid）；含 KaTeX 约 **+340 KB**（对比 13MB 二进制仅 +2.6%） | ~15 KB |

### 3.3 数学公式（KaTeX）与图表（Mermaid）的分级策略

考虑到单二进制体积与离线可用性，提供 3 个明确档位供选择：

| 档位 | 包含内容 | 体积增量 | 离线可用 | 说明 |
|---|---|---|---|---|
| **档位 A（轻装）** | `marked` + `DOMPurify` + 升级版高亮 + 公式保护（防 `_` 误伤，纯源码优雅展示） | **+60 KB** | 100% 离线 | 极简体积，修复全部现有 Markdown 痛点 |
| **档位 B（推荐 · 平衡）** | 档位 A + **离线内置 `KaTeX`**（完整支持 `$...$` / `$$...$$` 行内与块级公式）+ Mermaid 源码块带「复制 / 展开」 | **+340 KB** | 100% 离线 | 性价比最高：覆盖日常全部公式与代码场景，二进制几乎无感 |
| **档位 C（全功能）** | 档位 B + **Mermaid 流程图/时序图/架构图实时渲染**（`源码 / 预览` 一键切换，支持点击缩放与导出 SVG） | 约 **+2.5 MB**（或放到 `~/.happy/vendor/mermaid.min.js` 按需外置加载，**二进制 +0 KB**） | 完整内置则 100% 离线；外置则首次下载后离线 | 架构设计 / 流程图高频用户最爽；推荐「内置 KaTeX + Mermaid 源码/可选外置渲染」或直接全内置 |

### 3.4 本次 Markdown 交互增强清单（无论选 M1/M2 均落地）

1. **流式块级增量渲染（Block-level Incremental Streaming）**：
   - 将每条助手回复的 Markdown 容器拆分为按顶级块对应的子容器；
   - 流式增量到达时，对已闭合的前置块直接跳过 DOM 更新，**只更新最后一个活跃块**；
   - 效果：长回答零闪烁、流式期间划词选中与点击前面代码块的「复制」按钮完全不被打断。
2. **代码块顶栏升级**：
   - 支持围栏元信息解析（如 `` ```go:cmd/happy/web.go `` 同时显示语言标签与文件路径）。
   - 顶栏按钮：`自动换行 (Wrap)`、`折叠/展开`（超过 35 行默认提供一键折叠提示）、`复制代码`。
   - 高亮语言扩充：补齐 `JSON`（区分 key/string/number/bool）、`YAML/TOML`（区分 key/value/comment）、`HTML/XML`（标签/属性/值）、`CSS/SCSS`、增强 `Diff`（保留新增/删除背景高亮）。
3. **GitHub Alerts 提示块**：
   - 自动识别 `> [!NOTE]` / `> [!TIP]` / `> [!IMPORTANT]` / `> [!WARNING]` / `> [!CAUTION]`，渲染为带图标与左色条的语义化卡片（适配 3 套主题）。
4. **表格与图片体验**：
   - 表格单元格支持 `<br>` 换行，宽表带横向滚动提示与右上角悬浮「复制表格 (Markdown / TSV)」按钮。
   - 图片 `![alt](url)` 仅放行安全来源，默认自适应圆角卡片，点击可弹出灯箱放大查看。
5. **单条消息复制原 Markdown**：
   - 每条用户提问与助手回复操作区（紧邻「参与上下文」开关）增加「复制原 Markdown」图标按钮，方便二次复用。
6. **Markdown 回归测试用例页 / 自动化校验**：
   - 编写覆盖 XSS 注入（`<script>` / `javascript:` / `onerror`）、流式未闭合代码块、公式下划线、嵌套列表内代码块、GFM 表格、GitHub Alerts、Diff 高亮的回归用例集，并在浏览器验证中 100% 跑通。

---

## 四、分阶段实施路线与验收标准

严格遵守“一次交付一个清晰里程碑、每步全量门禁全绿、用户实测通过再推下一步”的节奏：

| 阶段 | 目标与主要改动 | 验收标准 |
|---|---|---|
| **Phase 1：跨平台通知系统** | 新增 `internal/notify`（Win/macOS/Linux + 终端 OSC/BEL）、接入配置与 TUI `/notify`、Web `notify.js`（浏览器通知 + 标题徽标 + 去重）及设置弹窗「外观与通知」面板 | ① 三端编译检查通过（含跨平台 `GOOS=linux`/`darwin` `go build` 验证）；② Windows 实测任务完成（超阈值）与权限审批阻塞弹出系统通知且**无黑框闪烁**；③ Web 后台标签页收到浏览器通知且与 OS 通知不重复弹窗；④ `tools/gate.ps1` 9 项全绿 |
| **Phase 2：Web 前后端代码拆分** | 将 `cmd/happy/web.go` 拆为 6 个 Go 文件；将 `app.js` / `style.css` 拆为原生 ES Modules（`assets/js/`）与分模块 CSS（`assets/css/`），**零功能变化纯重构** | ① `web_test.go` 全量原样通过；② 浏览器全流程巡检（主题、双语、项目树、模型缓存弹窗、设置弹窗、权限审批、上下文勾选、单行工具栏）0 console error、0 failed request；③ `tools/gate.ps1` 全绿 |
| **Phase 3：Markdown 引擎与流式增量升级** | 落地选定的 Markdown 引擎（M2/M1 + 选定档位 A/B/C）、块级流式增量渲染、代码块顶栏/高亮扩充、GitHub Alerts、表格复制、单条复制 Markdown 与 XSS 回归用例 | ① 流式长文本输出期间划词与复制前面代码块不中断；② 公式、表格、Alerts、嵌套代码块、Diff、XSS 用例 100% 渲染正确且适配 3 套主题与双语；③ `build/happy.exe` 重建并实测通过 |

---

## 五、已确认决策与安全加固

1. **通知方案**：**N1**（零外部 Go 依赖 `internal/notify` + Windows 隐藏无窗 Toast/Win32 兜底 + macOS `osascript` + Linux `notify-send` + 终端 OSC + Web Notification API 智能去重）。
2. **默认静默阈值**：任务完成默认 **$\ge 10$ 秒** 才发通知，权限审批阻塞 **0 秒立即**发通知（均支持配置与 Web 设置页修改）。
3. **Markdown 解析内核**：**M2**（离线内置 `marked` + `DOMPurify` + 块级流式增量渲染）。
4. **公式与图表档位**：**档位 B**（离线内置 **KaTeX** 支持行内/块级数学公式；Mermaid 保持优雅源码块 + 复制/折叠，后续如高频画图再按需外置 `~/.happy/vendor/` 加载）。
5. **离线 Vendor 供应链防投毒策略**（Phase 3 落地）：
   - **极小攻击面**：只引入 `marked`、`DOMPurify`、`KaTeX` 3 个顶级成熟库（0 传递依赖、0 `postinstall` 脚本、0 在线 CDN 外链）。
   - **版本与校验和锁定**：从官方 Release 下载固定版本落盘至 `cmd/happy/webui/vendor/` 并提交入库，附 `VERSIONS.md` 记录版本号、官方来源 URL 与 **SHA-256 校验和**（单测可校验完整性）。
   - **运行时 CSP 硬隔离**：Web 宿主响应头增加严格 `Content-Security-Policy`（`default-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data: https:; style-src 'self' 'unsafe-inline'`），阻断任何外链脚本与意外外联。

