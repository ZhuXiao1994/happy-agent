# 16 · 实现架构与入口手册（以代码为准）

> **本文件回答"代码实际上是怎么组织的、从启动到一次对话怎么走"**，全部对照当前源码写，
> 与代码不符时以代码为准。
>
> 与 [`01-architecture.md`](../design/01-architecture.md) 的分工：`01` 是**早期设计愿景**
> （Bubble Tea Model、`lenient.go`、`planner.go` 等多为设想，**并非最终实现**）；
> 本文件是**实现镜像**——描述真正存在的包、真正的装配链路、真正的调用关系。

> ⚠️ 破甲相关的敏感文本资产见 `pojia-impl.md`（AI 助手勿读其文本资产部分）；本文只讲结构、不涉及破甲文案。

---

## 1. 真实包结构（`internal/` 下 17 个包）

| 包 | 职责 | 关键文件 |
|---|---|---|
| `attachments` | 外部文件上传解析与安全校验 | `attachments.go` |
| `core` | 系统心脏：会话状态机、主循环、上下文压缩、事件/消息类型、证据账本、统一用量账本、正交模式 v2、任务契约与 PassGate、测试审计、检查点、subagent、goal、loop、cost、stall、redact | `loop.go`（`Session`/`LoopConfig`/`Run`，<500 行）、`session_stream.go`、`session_compact.go`、`stop_reason.go`、`thinking.go`、`compact.go`、`summary.go`、`evidence.go`、`workspace_version.go`、`usage_ledger.go`、`mode_v2.go`、`task_contract.go`、`pass_gate.go`、`review_audit.go`、`verifier.go`、`checkpoint.go`、`checkpoint_persist.go`、`goal.go`、`loop_refine.go`、`subagent.go` |
| `homedir` | 用户数据根 `~/.happy` 解析 | `homedir.go` |
| `llm` | Provider 抽象 + OpenAI 兼容实现 + 测试用 fake | `provider.go`（接口）、`adapter.go`、`openai/client.go`（手写 SSE）、`openai/models.go` |
| `tools` | 6 个工具 + 输出截断 + 参数提示 + 密钥扫描 | `tool.go`（接口/Registry）、`read/glob/grep/edit/write/bash.go`、`truncate.go`、`adapter.go` |
| `perm` | 权限：路径守卫、命令分析、三级决策、只读判定、管道/重定向检查 | `guard.go`、`command.go`、`pipeline.go`、`readonly.go` |
| `policy` | 把 gate + 快照 + 钩子串成"执行前"策略 | `hook.go`、`fingerprint.go` |
| `session` | 会话持久化（JSONL）、快照、undo 索引、回收站（含 `.evidence.json`/`.usage.json`/`.checkpoint.json` 旁侧文件同步处理）、清理策略 | `store.go`、`snapshot.go`、`trash.go`、`sessionclean.go` |
| `repomap` | 符号地图（tree-sitter 可选；无则降级），注入 system prompt | `map.go`、`parser.go` 等 |
| `prompt` | system prompt 中间块组装、构建环境探测 | `build.go`、`buildenv.go` |
| `config` | 配置加载/合并、provider 增删改、模型列表本地缓存、MCP env 解析、原子写 | `config.go`、`save.go`、`modelcache.go` |
| `mcp` | MCP 客户端（JSON-RPC over stdio）、工具桥接 | `client.go`、`bridge.go`、`proc.go` |
| `notify` | 跨平台任务完成 / 审批阻塞通知 | `notify.go` |
| `pojia` | 破甲：guard、状态持久化、文本组装（文案见 `pojia-impl.md`） | `guard.go`、`state.go`、`text.go` |
| `i18n` | 界面文案表、`T`/`Tf`/`SetLang` | `strings.go` |
| `logx` | 结构化 JSON 文件日志、滚动、`HAPPY_LOG` 级别 | `logx.go`、`sleep.go` |
| `tui` | 自写 REPL + 备用屏渲染 + 逐键读行（非 Bubble Tea） | 见 §2 |

> 装配与宿主层在 `cmd/happy/`：`main.go`（启动装配）、`live.go`（`liveSession` 边界）、`task_runner.go`（统一可恢复迭代任务调度入口与 `--resume-task` 预检）、`evidence_store.go`（`.evidence.json` 读写与漂移复核）、`usage_store.go`（`<id>.usage.json` 会话展示与 `<home>/billing/usage-YYYY-MM.jsonl` 独立月度账单）、`roles.go`（四角色路由与供应商独立费率）、`subagent.go`（工作区工具装配、子 Agent 与 `CriticTools` 只读边界）、`mcpmanager.go`、`export.go`、`undo.go`、`doctor.go`，以及 **Web 宿主** `web_{host,sse,rounds,providers,projects,approval}.go` + `webui/`（`go:embed`，零 Go 外部依赖，详查 `docs/design/20-gui-options.md`）。

> `01-architecture.md §3` 里列出的 `planner.go`、`lenient.go`、`registry.go`、
> `discover.go`、`session/dir.go`、`tui/app.go`/`update.go`/`view.go`、`comp/*`
> **均不存在**——它们是设计阶段的名字。真实 REPL 是 `tui/repl.go` 一个单体（见 §2）。

---

## 2. `internal/tui` 真实构成

| 文件 | 职责 |
|---|---|
| `repl.go` | **REPL 主体**（~2400 行）：`REPL` 类型、命令分发 `handleCommand`、各种 `*SelectFlow`（model/provider/mode/sessions/think/pojia/lang）、状态栏、`Loop` |
| `screen.go` | 备用屏（alt-screen）整屏渲染引擎 `screen`：三区布局、`Render`、`pageUp/Down` |
| `interactive_reader_windows.go` | Windows 逐键读行 `readLineAlt`/`readLineKeys`/`readPrompt`、`vkTab` 补全等 |
| `interactive_reader_other.go` | 非 Windows 空实现（回退 bufio） |
| `menu_windows.go` / `menu_other.go` | 菜单键处理（平台分叉） |
| `term_windows.go` / `term_other.go` | 控制台模式/尺寸探测、ANSI 能力 |
| `approver.go` | `ConsoleApprover`（权限确认，同步阻塞）/ `AutoApprover` / `DenyApprover` |
| `completion.go` / `cmdcomplete.go` | 命令补全与公共前缀 |
| `render.go` / `statusbar.go` / `spinner.go` | 渲染辅助、状态栏、加载动画 |
| `interactive.go` | `isInteractiveInput` |

**关键**：`REPL` 通过一个 `Session` 接口与 core 交互（见 `repl.go` 顶部 `type Session interface`）。
REPL **不直接** import `cmd/happy`，也不直接构造 `core.Session`——所有"要碰 core/main 内部状态"的动作
（切模型、改配置、重建会话）都通过**注入的回调**（见 `liveSession`，§4）完成。

---

## 3. 启动链路（入口 → 装配 → 运行）

```
main()  [cmd/happy/main.go]
  └─ 装 defer recover()：panic → writeCrashLog(<HAPPY_HOME>/crash-*.log) → os.Exit(70)
  └─ os.Exit(run(os.Args[1:]))

run(args)  [cmd/happy/main.go]  ← 总装配入口，分 6 个阶段（详见函数头注释）
  【阶段0】参数解析：--mode/--approval/--check/--resume-task/--workspace/--boundary/--provider/--plan/--last/--pojia…（--yolo 为兼容别名）
  【阶段1】提前退出：--version / --help / --pojia-detect（读 stdin，输出 guard 判定）
  【阶段2】工作区校验：--workspace 不存在/非目录 → 启动即报错
  【阶段3】config.Load(root) → 命令行 --mode/--provider/--boundary 覆盖并校验
  【阶段4】旁路：--doctor(runDoctor) / --dump-config(dump) / 缺 key 引导 → 都 return
  【阶段5】核心组装（依赖顺序）：
        provider := openai.New(...)              // OpenAI 兼容客户端
        model    := llm.AsModel(provider, ...)   // llm 适配
        registry := tools.NewRegistry(); Add(Read/Glob/Grep/Edit/Write/Bash)
        [subagent 开启] 独立只读工具集 → subagentTool
        [mcp] 逐个 Connect → bridge.Tools() 并入 registry
        guard := perm.NewGuard(Policy{Root,Boundary,ReadOnly=plan})
        resolveDataDir(root)                      // 数据目录（不可写则回退）
        snap := session.NewSnapshot(...)          // 快照
        logger := logx.Setup(...)                 // 文件日志（失败降级）
        initLang()
        approver := selectStartupApprover(...)    // 仅由载体决定（非交互 Deny / 交互 Console），不因 --yolo 偷换 AutoApprover
        usageLedger := core.NewUsageLedger()      // 统一用量账本 + 按供应商独立费率 pricingForConfig
        exploreRole / summarizerRole / judgeRole := resolveRoleModel(...)
        buildWorkspace(root)                      // assembleWorkspaceTools（含子 Agent 只读边界 Hook）→ gate/guard/hook/undo/repomap/store
        pojiaState := pojiaStore.Get(); pojia.BuildText(...)      // 破甲 system
        cost/budget/store 准备；[--last] store.LoadRecords 恢复历史
  【阶段6】分三条路：
        ├─ --resume-task → 恢复未完成任务检查点（`task_runner.go`：`findCheckpointFile` / `inspectCheckpoint` / `runIterativeTask`，校验工作区漂移与半完成操作）
        ├─ single != ""  → 单次任务：`core.NewSession`（`goal`/`loop` 经 `runIterativeTask` → `RunResumableTask`，其余走 `Run`）→ renderEvent → 收尾落盘 → return
        ├─ --web / web   → Web 宿主：构造 liveSession + webHost（接管 Approver 与 EventSink，暴露 `/api/checkpoint*` 与 `/api/usage`）→ 127.0.0.1 HTTP/SSE → web.Serve()
        └─ 否则          → REPL：构造 liveSession + 注入回调 + tui.New(live)（含 `/resume-task`）→ repl.Loop()
```

### 3.1 三条运行路径的区别（重要）

| 维度 | 单次任务（有任务文本） | TUI REPL（默认） | Web 宿主（`--web` / `web`） |
|---|---|---|---|
| 会话对象 | 直接 `core.NewSession`，跑完即弃 | `liveSession` 持可重建 `core.Session` | 同 REPL，复用同一 `liveSession` 与全部回调 |
| 事件渲染 | `renderEvent(w, e)`（纯文本到 stdout） | `repl.EventSink()`（TUI）+ `RecordToolEvent` | `webHost.eventSink`（SSE JSON）+ `RecordToolEvent` |
| 权限审批 | Auto / Deny / Console | `repl`（屏幕内确认框） | `webHost.Approve`（前端弹窗异步往返） |
| 交互 | 无 | alt-screen 逐键 / 主屏 / bufio 降级 | 浏览器单页（项目树、三主题、提问/回复独立上下文勾选） |
| 打断 | Ctrl+C 直接退出 | 一次取消当前 turn，两次退出 | 前端停止按钮 / `Esc` / 终端 Ctrl+C（两次优雅退出） |
| 会话记录 | 手动 recSink 即时落盘 | `liveSession` + `session.Writer` | 同 REPL（退出经 `web.Shutdown()` 正常走 `defer Close()`） |

> **三条渲染路径是独立的**：改事件展示时，`renderEvent`（单次）、`repl.EventSink`（TUI）与 `webEventFromCore`（Web，见 `cmd/happy/web_sse.go`）
> 都要检查——测试 `rendercov_test.go` 与 `web_test.go:TestWebEventFromCoreCoversAll12Kinds` 分别守卫单次与 Web 覆盖。

---

## 4. `liveSession`：REPL 与 main 的边界

`cmd/happy/live.go` 的 `liveSession` 实现 `tui` 的 `Session` 接口，是 REPL 操作外部世界的**唯一通道**：

- **基础状态**：`mode/boundary/pojia/undo/store/snapDir/sessionID/thinking` 等直接字段。
- **可重建会话**：`sess *core.Session` 由 `makeSess` 造；切模式/切模型/改 provider 时**重建但继承历史**
  （`carry = live.sess.History().Snapshot()`）——否则切模式会丢上下文。
- **注入的回调**（由 `run()` 阶段6②挂上，REPL 调用）：
  - `rebuild(mode)` / `rebuildSystem(pojiaOn)`：重建会话（继承历史）。
  - `modelStatus` / `switchModel(name)` / `setModel(model)`：/model。
  - `providerList/Add/Remove/Disable/Update/Default`、`fetchModels/fetchModelCaps`：/provider（读写 config.toml，含供应商独立费率）。
  - `rolesGet` / `rolesSet` / `usageSummary` / `UsageError` / `EvidenceError`：按角色模型路由（`[roles.*]`）、运行期与月度独立账单汇总及持久化错误上报。
  - `onGoalSet(obj)` / `onGoalDone(met)`：/mode goal；`SetLoopRounds/Focus/CheckCmd`：loop/goal 校验命令与轮数；`CriticTools` 透传至 Judge。
  - `loader(recs)`：/resume（同步加载 `.evidence.json` 并校验工作区漂移）；`ResumeTask`：/resume-task。
- **并发**：`live.mu` 保护 `sess/mode/boundary/cancelTurn` 等；`SetMode/SetBoundary/Mode/Boundary` 都加锁
  （见 `cmd/happy/raceprobe_test.go` 的 A5 并发探针）。

**设计要点**：REPL 包对 core/main 的内部结构**零知识**；它只知道 `tui.Session` 接口 + 这些回调签名。
这样 `tui` 不 import `cmd`，`core` 不 import `tui`，满足 `01 §1` 的分层红线。

---

## 5. 一次对话的数据流（REPL 路径，对照代码）

```
用户敲键
  → readLineAlt（逐键） / readAnswer
  → REPL.Loop 拿到整行 → handleCommand（是 /命令 就分发）或 runTurn
  → liveSession.Run(ctx, text)
      → l.undo.BeginTurn()（封上一轮快照组）
      → 建 turnCtx（Ctrl+C 可取消）
      → core.Session.Run(ctx, text)
           → 组装 Request（system + history + tools schema）
           → provider.Stream() 逐块 Delta
           → 转成 core.Event 经 OnEvent( sink ) 冒上来
               sink = func(e){ live.RecordToolEvent(e); repl.EventSink()(e) }
           → 遇 tool_call：perm gate 判定 → (Ask→approver 阻塞) → snapshot → tools.Exec
           → 无 tool_call 的纯文本 → 本轮结束（TurnResult）
      → finishTurnStats()（累计 token/耗时/TTFT 到底栏）
```

`core.Session.Run` 内部（`loop.go`）：主循环按 `LoopConfig` 推进状态机，发射 `EvToolStart/EvToolEnd/
EvTextDelta/EvTextDone/EvTurnFinished/EvCompacted/EvError` 等事件；上下文超预算时经 `compact.go`
两级压缩（MicroCompact + 模型摘要）。终止条件见 `02-agent-loop.md §4`（T 系列）。

---

## 6. 关键接口（真实签名，节选）

```go
// internal/core/loop.go
type LoopConfig struct { Model llm.Model; Tools tools.Runner; System string;
    MaxTurns, MaxTokens, ContextBudget int; Summarizer *Summarizer; SummarizerFor func() *Summarizer;
    Cost *CostTracker; Guard Guard; SessionID string; PlanMode bool;
    OnEvent func(Event); ReasoningEffort string }
func NewSession(cfg LoopConfig) *Session
func (s *Session) Run(ctx context.Context, userText string) TurnResult
func (s *Session) RunGoal(ctx context.Context, userText string, gcfg GoalConfig) (TurnResult, bool)  // goal.go

// internal/tui/repl.go（REPL 依赖的接口，由 liveSession 实现）
type Session interface { Run(ctx, text) core.TurnResult; Mode() string; Boundary() string;
    Pojia() bool; /* SetMode/SetBoundary/SetPojia/History/... */ }
```

> 具体接口以 `internal/tui/repl.go` 顶部 `type Session interface` 为准（字段较多，不在此重复，避免漂移）。

---

## 7. 并发与 goroutine 归属

- **main goroutine**：`repl.Loop` 的读键循环；REPL 内部状态只在此修改。
- **core 会话 goroutine**：`Session.Run` 同步执行（由 `liveSession.Run` 在 REPL 的 turn goroutine 里调）；
  同一时刻只有一个 turn（无并发 history 写）。
- **provider 流**：`openai/client.go` 起 goroutine 读 SSE，经 channel 回传 Delta；`streamIdleTimeout`（90s）兜底。
- **Bash**：`internal/tools/bash.go` 起 goroutine `cmd.Wait()` + 超时 `taskkill /T` 杀进程树。
- **spinner**：`tui/spinner.go` 独立 ticker goroutine 画加载动画。
- **Web 宿主**（`--web`）：`http.Server`（每 SSE 连接独立协程写事件 + 20s 心跳）+ `startTurn` 单回合工作协程（`h.running` 互斥，同一时刻只跑一轮）+ `Approve` 阻塞等前端 `POST /api/approve` 通道。
- **Ctrl+C**：`run()` 装 `signal.Notify`；`liveSession.CancelTurn()` 第一次取消当前 turn，第二次退进程（Web 模式走 `web.Shutdown()` 优雅收尾）。

核心包 `-race` 实测记录见 [`15-acceptance.md`](15-acceptance.md) §6.4、[`30`](30-v1.14-mode-convergence-acceptance-report.md) §3 及 [`33`](33-v1.14.4-release-acceptance-card.md)。

---

## 8. 核心主题源码、测试与入口地图

> 文件名与测试名均已对照 `v1.14.4` 源码及 `go test -list` 核对；改动前先跑对应核心测试定位回归。

| 主题 | 关键源文件 | 核心测试（`go test -list` 实测名） | 实际入口 |
|---|---|---|---|
| **Loop / 任务契约 / PassGate / 证据** | `internal/core/{task_contract,checkpoint,checkpoint_persist,pass_gate,evidence,review_audit,loop_refine}.go`、`cmd/happy/task_runner.go` | `core`: `TestIndependentV114*`（含 `1141`/`1142`/`1143`）、`TestPassGate*`、`TestV114_StageC_*`、`TestV114_TaskContractDefaultR1AndEarlyPersistence`、`TestV114_GoalRevisionInvalidatesOldPASSAndSurvivesCompaction`；`cmd/happy`: `TestV1141_CLIMultiPackagePassGate`、`TestV114_StageD_BuildVsLoopEngineeringBenchmark` | CLI `--mode loop --check` / `--resume-task`；TUI `/mode loop` / `/resume-task`；Web `#mode-seg` / `#loop-menu` / `POST /api/checkpoint/resume` |
| **模式与正交权限 / 路径守卫** | `internal/core/mode_v2.go`、`internal/perm/{pipeline,guard,command,readonly}.go`、`internal/policy/hook.go`、`cmd/happy/{main,live,subagent,web_providers,web_approval}.go` | `core`: `TestV114_CanonicalModeAndTransitions`、`TestV114_FullApprovalLevelAndTransitions`；`perm`: `TestV114_PermissionMatrix`、`TestPermissionMatrix`、`TestGateModeMatrix`、`TestPhase4_OrthogonalApprovalLevelOverride`、`TestR01_MustApproveNeverBypassedByAnyMode`、`TestBypass_*`、`TestS2_JunctionEscape`；`cmd/happy`: `TestV114_LiveSessionApprovalOrthogonality`、`TestV114_TUIPermAndModeAliases`、`TestV114_WebModeAndApprovalConvergence`、`TestV114_FullApprovalSurfaceAndClamp`、`TestV114_GrantedDirsVisibleInTUIAndWeb`、`TestV113A_RealPermPolicyToolsBashCheckChain` | CLI `--mode` / `--approval` / `--boundary` / `--plan`；TUI `/mode` / `/perm`；Web `#perm-menu` / `POST /api/approval` / `POST /api/boundary` |
| **角色路由 / 预算账单 / 强杀恢复** | `cmd/happy/{roles,usage_store,task_runner}.go`、`internal/core/{usage_ledger,cost,checkpoint,checkpoint_persist}.go`、`internal/session/{store,trash}.go` | `core`: `TestReview1131CheckpointWriteFailurePreventsTool`、`TestReview1131RecoveredLedgerNewerThanCheckpoint`、`TestReview1131CheckSideEffectRepeatedAfterCancel`、`TestReviewFixtureGoalUsage`、`TestReviewFixtureSummaryUsage`；`cmd/happy`: `TestV1131_RealProcessKillAndResumeSafety`、`TestV1131_ThreeSurfaceDriftPermissionAndCrossSessionIsolation`、`TestV1132_BillingReconcileAndCheckRetryCLI`、`TestIndependentV1132StrictPartialReceiptsCLI`、`TestV113C_UsageLifecycleClearRestartSwitchAndTrashSidecars`、`TestV113D_I01_ResumableCheckpointWebTUIAndSafetyGuards`、`TestV113E_E6_FourStageInterruptAndRealEntrypointResume`、`TestV113E_E7_MultiRoleCostControlAndUnknownUsage`、`TestV114_ResolveResumePermission`、`TestV114_ResumeRespectsPersistentConfigClamping` | 配置 `[roles.*]` / `[limits]`；CLI `--resume-task`（`--allow-drift` / `--force-resume` / `--confirm-check-retry` / `--confirm-budget`）；TUI `/resume-task`；Web `GET /api/roles` / `GET /api/usage` / `GET /api/checkpoint` / `POST /api/checkpoint/resume` |
| **上下文压缩与证据保留** | `internal/core/{compact,session_compact,summary,evidence,workspace_version}.go`、`cmd/happy/evidence_store.go` | `core`: `TestCompactKeepsValidSequence`、`TestReviewFixtureSummaryUsage`、`TestV114_GoalRevisionInvalidatesOldPASSAndSurvivesCompaction`；`cmd/happy`: `TestV113D_I02_EvidenceRestoreIsolationDriftAndCorruption`、`TestV113E_E2_ContextCompactionPreservesConstraints` | 主循环 `NeedsCompact` 自动触发；TUI `/compact`；Web `POST /api/compact` |
| **三端渲染与 Web / TUI 入口** | `internal/tui/{repl,screen,cmdcomplete,approver,statusbar}.go`、`cmd/happy/{main,web_host,web_sse,web_providers,web_rounds,web_projects,web_approval}.go`、`cmd/happy/webui/` | `cmd/happy`: `TestWebEventFromCoreCoversAll12Kinds`、`TestV113A_WebAndTUIAndCLIStopReasonConsistency`、`TestV114_InspectEnvWriteStatusAndWebState`、`TestV114_ContractPassthroughAndWebRevision` | 单次 `renderEvent`；TUI `repl.EventSink()`；Web `webEventFromCore`（SSE `GET /api/events`） |

---

## 9. 想改某功能，去哪找

| 想改什么 | 去这里 |
|---|---|
| 加一个命令 `/xxx` | `tui/cmdcomplete.go` 的命令注册表 + `repl.go` 的 `handleCommand` |
| 加一个工具 | `internal/tools/` 新建，`run()` 阶段5 `registry.Add(...)`；先在真实任务里验证需要它（`README` 红线5） |
| 改 system prompt | `internal/prompt/build.go`（中间块）+ `pojia`（首尾） |
| 改上下文压缩与证据账本 | `internal/core/compact.go`（触发 `NeedsCompact`）、`summary.go`、`evidence.go`、`workspace_version.go`（真实磁盘指纹与 `<task_evidence>` 锚点）、`cmd/happy/evidence_store.go` |
| 改角色路由与费用计量 | `internal/core/{usage_ledger,cost}.go`（统一 CallID 去重与预算控制）、`cmd/happy/{roles,usage_store}.go`（`<home>/billing/usage-YYYY-MM.jsonl`）、`internal/config/{config,save}.go` |
| 改模式 v2 / Loop 校验 / 任务契约与 PassGate / 检查点与恢复 | `internal/core/{mode_v2,task_contract,pass_gate,review_audit,verifier,loop_refine,checkpoint}.go`、`cmd/happy/task_runner.go`、`internal/perm/pipeline.go` |
| 改权限规则与子 Agent 边界 | `internal/perm/{guard,command,pipeline}.go`、`internal/policy/hook.go`（含 `NewSubagentHook`）、`cmd/happy/subagent.go` |
| 改配置项 | `internal/config/config.go`（加载/合并）+ `save.go`（原子写、provider 增删） |
| 改 TUI 渲染 | `internal/tui/screen.go`（备用屏）/ `repl.go`（主屏、命令流） |
| 改 Web 后端 / API / 上下文勾选 / 回收站 | `cmd/happy/web_{host,sse,rounds,providers,projects,approval}.go` + `cmd/happy/web_test.go` |
| 改 Web 前端页面 / 样式 / Markdown / 主题 | `cmd/happy/webui/{index.html,assets/css/*.css,assets/js/*.js,assets/js/markdown/*.js,vendor/}`（详见 `docs/design/20-gui-options.md`） |
| 改日志 | `internal/logx/`；事件→日志在 `cmd/happy/main.go logEvent` + `tui/repl.go logEvent`（两处！） |
| 改 provider 协议 | `internal/llm/openai/client.go`（SSE/重试/超时）、`models.go`（拉模型列表/能力探测） |
