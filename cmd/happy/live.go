package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"happy-agent/internal/attachments"
	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/i18n"
	"happy-agent/internal/notify"
	"happy-agent/internal/perm"
	"happy-agent/internal/pojia"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// liveSession 是支持运行时切换配置的会话包装（docs/14 §2.2）。
// 模式/边界/破甲切换会影响下一次 Run，不需要重建会话。
type liveSession struct {
	mu       sync.Mutex
	sess     *core.Session
	mode     string
	boundary string
	pojia    bool
	// thinking 是思考深度（""/"off"/"low"/"medium"/"high"），/think 设置。
	// 不重建会话，直接写底层 Session 的可变字段，下一轮请求生效。
	thinking string

	// rebuild 在配置变化时重建底层会话配置。
	rebuild func(mode string) *core.Session

	// permMode 把新的运行模式同步给权限判定器/守卫（里程碑 206）。
	//
	// 为什么必须在 SetMode 里同步：core.Session 的 PlanMode 只决定模型**看得见**
	// 哪些工具，真正拦截写操作的是 perm.Gate / perm.Guard。两者不同步时，
	// plan 模式下写命令会走 default 的询问路径（用户实测弹权限框），
	// 反向切换则会一直按 plan 拒绝写。
	permMode func(mode string)
	// permApproval 把显式批准档位覆盖（read-only/ask/auto）同步给权限层。
	// 切换 Plan ↔ Build ↔ Loop 时不会清除已保存的批准档位。
	permApproval func(level core.PermissionLevel)

	// permBoundary 把新的边界档位同步给权限守卫（里程碑 220）。
	//
	// 与 permMode 同理：/perm global 原来只改了 liveSession.boundary
	// （底栏显示"所有目录"），perm.Guard 仍拿着启动时的 workspace，
	// 于是 Read / Bash 继续按 workspace 拒绝。这里必须立刻改判定侧。
	permBoundary func(boundary string)

	// grantedDirs 返回当前工作区内已通过“本目录允许”授权的目录列表。
	grantedDirs func() []string

	// rebuildSystem 在破甲开关变化时重建会话（用重新拼好的含/不含破甲 persona 的
	// system prompt）。里程碑 204：原来 /pojia on 只装 guard（事后补救），从不把
	// 破甲 persona/anchor 注入 System——模型压根不知道要破甲，一上来就正常拒答。
	// 这里让 main 提供"按当前破甲状态重算 system 并重建会话"的能力。
	rebuildSystem func(pojiaOn bool) *core.Session

	// undo / store / loader 支撑 /undo 与 /sessions
	undo       *undoStack
	store      *session.Store
	wsRoot     string // 工作区路径（/new 开新会话记录用）
	loader     func(recs []session.Record) *core.Session
	writer     *session.Writer         // 会话记录（REPL 路径必须落盘）
	cancelTurn context.CancelCauseFunc // 当前 turn 的取消函数（Ctrl+C）
	// cancelRequested 记录本轮是否已经按过一次 Ctrl+C。
	//
	// 真实缺陷（用户实测）：第一次 Ctrl+C 取消后，如果 turn 还卡在权限确认
	// 或工具收尾里没有返回，cancelTurn 仍非 nil；第二次 Ctrl+C 又走
	// "取消成功"分支，永远到不了强制退出。结果屏幕上不断打印
	// "再按一次 Ctrl+C 退出"，但怎么按都退不出去。
	cancelRequested bool
	onTurnReady     func() // 测试钩子：turn 可取消时回调

	// restoredHistory 表示当前内存历史来自"文件恢复"（`--last` 或 `/resume`）。
	// 此时 writer 指向的是**另一个**会话文件（或本次启动新建的空文件），
	// 它的 JSONL 不包含这段历史。/export 必须改从内存历史导出，否则会导出一份
	// 空的或残缺的稿子（里程碑 208）。
	restoredHistory bool

	// bashChanges 是 Bash 改动的文件（里程碑 165）。
	// Bash 没有快照能力，这些改动 /undo 救不回来——
	// 攒起来在回合结束时一次性告诉用户。
	bashChanges *[]string

	// toolRecs 收集本轮工具调用（由 sink 填充，Run 结束时落盘）
	toolRecMu sync.Mutex
	toolRecs  []session.Record

	// goal 模式（docs/14 §4）
	goalObjective  string
	pojiaGuardImpl *pojia.Guard // 具体类型引用，供 /pojia stats 读计数
	snapDir        string       // 快照目录（/clean 用）
	recErr         error        // 最近一次会话记录写入失败
	sessionID      string
	goalMaxMinutes int
	onGoalSet      func(obj string)
	onGoalDone     func(met bool)

	// loop 质量打磨模式（docs/design/23-loop-mode.md & 阶段四 check+judge）
	loopMaxRounds   int
	loopMaxMinutes  int
	loopFocus       string
	loopCheckCmd    string
	lastLoopRefined int

	// 模型切换（里程碑 179）：/model 命令用。
	// modelStatus 返回当前状态供展示；switchModel 真正切换并返回错误。
	modelStatus func() tui.ModelStatusInfo
	switchModel func(name string) error
	setModel    func(model string) error

	// 工作区切换（T5）：/cd、/workspace 命令用。
	// switchWorkspace 由 main 注入，负责按新工作区重建 guard/config/store/repomap/
	// 快照/undo/会话，并回写 live.wsRoot / live.store / live.undo / live.writer 等。
	// workspaceChildren 由 main 注入，列当前工作区一级子目录。
	// 二者都用闭包读取"当前"工作区，不缓存，保证切换后立即生效。
	switchWorkspace   func(path string) error
	workspaceChildren func() ([]tui.WorkspaceEntry, error)

	// 跨工作区会话切换（/last，里程碑 215）。由 main 注入：
	//   recentSessions 扫描全部项目的最近会话；
	//   switchSession  切到指定工作区的指定会话（按需重建工作区，接着写同一个会话文件）。
	recentSessions func(limit int) ([]tui.RecentSessionInfo, error)
	switchSession  func(workspace, id string) error

	// 跨平台消息通知（docs/design/22 §一）
	notifier   *notify.Notifier
	saveNotify func(notify.Settings) error

	// MCP 运行时管理（T4）：/mcp 命令用。
	// 由 main 注入，内部委托 mcpManager：
	//   mcpStatuses  列全部 server 状态；
	//   mcpTools     列已注册 MCP 工具；
	//   mcpSetEnabled 运行时开关 server 并重建会话使工具生效。
	mcpStatuses   func() []tui.MCPStatus
	mcpTools      func(server string) []tui.MCPToolInfo
	mcpSetEnabled func(server string, enabled bool) error

	// 供应商管理（里程碑 180）：/provider 命令用。
	// 由 main 注入，读写 config.toml。
	providerList    func() []tui.ProviderEntry
	providerAdd     func(tui.ProviderEntry) error
	providerRemove  func(name string) error
	providerDisable func(name string, disabled bool) error
	providerUpdate  func(name string, e tui.ProviderEntry) error
	providerDefault func(name string) error
	fetchModels     func(baseURL, apiKey string) ([]string, error)
	fetchModelCaps  func(baseURL, apiKey string) ([]tui.ModelCaps, error)
	cachedModels    func(providerName string) ([]string, bool)
	refreshModels   func(providerName string) ([]string, error)

	// 角色路由与统一用量账本（阶段三：按会话隔离持久化 + 周期汇总）
	rolesGet         func() map[string]config.RoleConfig
	rolesSet         func(role string, rc config.RoleConfig) error
	usageLedger      *core.UsageLedger
	costTracker      *core.CostTracker
	usageErr         error  // 最近一次用量/账单持久化或加载失败错误（不得静默吞掉）
	evidenceErr      error  // 最近一次证据账本保存/恢复/漂移告警（V113-I02）
	checkpointErr    error  // 最近一次可恢复任务检查点落盘失败错误（V113-I01）
	billingHome      string // 独立账单根目录（<home>/billing/）
	usageSummary     func() core.TaskUsageSummary
	criticTools      core.ToolRunner      // 继承主 Gate/Guard 边界的只读工具集（V113-I03）
	approvalOverride core.PermissionLevel // 可选正交审批覆盖（--approval / 运行时切换）
	savedApproval    core.PermissionLevel // 非 plan 状态下保存的批准策略（ask | auto）

	// 会话统计（底栏展示）：累计轮次/步数/模型用时/工具用时/TTFT。
	// 由 Run 与 RecordToolEvent 在事件流里增量累计。
	statTurns     int
	statSteps     int
	statModelDur  time.Duration
	statToolDur   time.Duration
	statTTFTTotal time.Duration
	statTTFTCount int
	// turnWallStart / turnToolStart / firstDelta 用于单轮内计时。
	turnWallStart time.Time
	turnToolStart time.Time
	firstDelta    time.Time
	sawFirstDelta bool
	pendingSteps  int // 本轮 TurnsRun，finishTurnStats 时累加进 statSteps
}

// ensureWriter 懒创建当前会话的持久化写入器：
// 启动、/new、切工作区时只把 writer 置 nil（不落盘空会话），
// 直到真正发生第一轮交流（Run）时才创建 JSONL 文件并落盘。
func (l *liveSession) ensureWriter() *session.Writer {
	l.mu.Lock()
	if l.writer != nil {
		w := l.writer
		l.mu.Unlock()
		return w
	}
	st := l.store
	root := l.wsRoot
	var model string
	if fn := l.modelStatus; fn != nil {
		model = fn().Model
	}
	l.mu.Unlock()
	if st == nil || root == "" {
		return nil
	}
	nw, err := st.NewSession(root, model)
	if err != nil {
		l.mu.Lock()
		l.recErr = fmt.Errorf("无法创建会话记录: %w", err)
		l.mu.Unlock()
		return nil
	}
	l.mu.Lock()
	if l.writer == nil {
		l.writer = nw
		l.mu.Unlock()
		return nw
	}
	existing := l.writer
	l.mu.Unlock()
	_ = nw.Close()
	return existing
}

// Run 执行一轮。goal 模式走判据循环（docs/14 §4.2）。
func (l *liveSession) Run(ctx context.Context, text string) core.TurnResult {
	// 有实际交流时才创建持久化会话文件，避免启动/点新对话/切目录产生大量 0 轮空会话。
	w := l.ensureWriter()
	l.mu.Lock()
	s := l.sess
	mode := l.mode
	goalObj := l.goalObjective
	// 会话统计：本轮开始计时、重置单轮内状态。
	l.turnWallStart = time.Now()
	l.turnToolStart = time.Time{}
	l.firstDelta = time.Time{}
	l.sawFirstDelta = false
	l.cancelRequested = false
	l.mu.Unlock()
	defer l.finishTurnStats()

	// 把上一轮的改动封成一组，本轮的新改动从空组开始。
	//
	// 真实缺陷：BeginTurn 只在测试里被调用，生产代码从未调用过，
	// 于是所有轮次的快照都堆在同一个 current 里，/undo 1 会把
	// 之前所有轮次一起回滚。Undo 里的"兜底提交"掩盖了这一点，
	// 只有多轮 + /undo N 才暴露。
	if l.undo != nil {
		l.undo.BeginTurn()
	}

	// 建立可取消的子 ctx，让 Ctrl+C 能中止本轮而不杀进程（docs/02 §4 T2）
	turnCtx, cancel := context.WithCancelCause(ctx)
	l.mu.Lock()
	l.cancelTurn = cancel
	onReady := l.onTurnReady
	l.mu.Unlock()
	if onReady != nil {
		onReady() // 测试用：通知"cancelTurn 已就位"
	}
	defer func() {
		l.mu.Lock()
		l.cancelTurn = nil
		l.cancelRequested = false
		l.mu.Unlock()
		cancel(nil)
	}()

	// 记录用户输入（REPL 路径必须落盘，否则 --last 无效）
	if w != nil {
		l.recAppend(w, session.Record{T: "user", Text: text})
	}
	// 清空上一轮的工具调用缓冲
	l.toolRecMu.Lock()
	l.toolRecs = nil
	l.toolRecMu.Unlock()

	var res core.TurnResult
	l.mu.Lock()
	l.lastLoopRefined = 0
	l.checkpointErr = nil
	boundary := l.boundary
	appOverride := l.approvalOverride
	criticTools := l.criticTools
	root := l.wsRoot
	st := l.store
	checkCmd := strings.TrimSpace(l.loopCheckCmd)
	l.mu.Unlock()
	cpPath := ""
	sessID := ""
	if w != nil {
		sessID = w.ID()
		if st != nil {
			cpPath = checkpointFilePath(st.Dir, w.ID())
		}
	}
	var checkSpec *core.CheckSpec
	if checkCmd != "" {
		checkSpec = &core.CheckSpec{Command: checkCmd, CWD: root}
	}

	onStage := func(stage core.TaskStage, _ core.DurableCheckpoint) {
		if stage == core.StageWritingFiles && l.undo != nil {
			l.undo.BeginTurn()
		}
	}

	if mode == "goal" {
		effApp := appOverride
		if effApp == "" {
			l.mu.Lock()
			effApp = l.savedApproval
			l.mu.Unlock()
		}
		if effApp == "" {
			effApp = core.PermAuto
		}
		obj := goalObj
		if obj == "" {
			obj = text
			l.mu.Lock()
			l.goalObjective = obj
			l.mu.Unlock()
			if l.onGoalSet != nil {
				l.onGoalSet(obj)
				// R-05：onGoalSet 可能重建了 l.sess，本轮必须立即读取最新 Session，
				// 避免首条 Goal 消息仍在无 <goal_mode> 判据的旧 Session 上运行。
				l.mu.Lock()
				s = l.sess
				l.mu.Unlock()
			}
		}
		maxDur := time.Duration(0)
		if l.goalMaxMinutes > 0 {
			maxDur = time.Duration(l.goalMaxMinutes) * time.Minute
		}
		var cpErr error
		res, _, cpErr = runIterativeTask(turnCtx, s, iterativeTaskOptions{
			TaskID:           fmt.Sprintf("goal-%d", time.Now().UnixNano()),
			SessionID:        sessID,
			Mode:             "goal",
			Boundary:         boundary,
			ApprovalOverride: effApp,
			UserPrompt:       text,
			Objective:        obj,
			Check:            checkSpec,
			CriticTools:      criticTools,
			MaxRounds:        200,
			MaxDuration:      maxDur,
			WorkspaceRoot:    root,
			CheckpointPath:   cpPath,
			OnStagePersist:   onStage,
		})
		if cpErr != nil {
			l.mu.Lock()
			l.checkpointErr = cpErr
			l.mu.Unlock()
		}
		met := res.VerifyStatus == core.VerifyPass
		if l.onGoalDone != nil {
			l.onGoalDone(met)
		}
	} else if mode == "loop" {
		l.mu.Lock()
		maxRounds := l.loopMaxRounds
		maxMin := l.loopMaxMinutes
		focus := l.loopFocus
		effApp := l.savedApproval
		l.mu.Unlock()
		if appOverride != "" {
			effApp = appOverride
		}
		if effApp == "" {
			effApp = core.PermAuto
		}
		var maxDur time.Duration
		if maxMin > 0 {
			maxDur = time.Duration(maxMin) * time.Minute
		}
		var cp core.DurableCheckpoint
		var cpErr error
		res, cp, cpErr = runIterativeTask(turnCtx, s, iterativeTaskOptions{
			TaskID:           fmt.Sprintf("loop-%d", time.Now().UnixNano()),
			SessionID:        sessID,
			Mode:             "loop",
			Boundary:         boundary,
			ApprovalOverride: effApp,
			UserPrompt:       text,
			Objective:        text,
			Focus:            focus,
			Check:            checkSpec,
			CriticTools:      criticTools,
			MaxRounds:        maxRounds,
			MaxDuration:      maxDur,
			WorkspaceRoot:    root,
			CheckpointPath:   cpPath,
			OnStagePersist:   onStage,
		})
		if cpErr != nil {
			l.mu.Lock()
			l.checkpointErr = cpErr
			l.mu.Unlock()
		}
		refined := cp.Round - 1
		if refined < 0 {
			refined = 0
		}
		l.mu.Lock()
		l.lastLoopRefined = refined
		l.mu.Unlock()
	} else {
		restoreChat := s.BindTaskContext(sessID, fmt.Sprintf("chat-%d", time.Now().UnixNano()))
		res = s.Run(turnCtx, text)
		restoreChat()
	}

	// 记录 assistant 输出。
	//
	// 工具调用已在 RecordToolEvent 里即时落盘（里程碑 92），
	// 这里不再批量补写——否则会被强制终止时丢数据，
	// 而且会导致重复记录。
	if w != nil {
		w.NoteTurn(text)
		l.recAppend(w, session.Record{T: "assistant", Text: res.Final, Reason: res.Reason})
		// 阶段二 & V113-I02：将完整任务级证据账本原子落盘，失败显式记录不静默。
		if l.store != nil && s != nil && s.Ledger().HasEvidence() {
			if serr := saveSessionEvidence(l.store.Dir, w.ID(), s.Ledger()); serr != nil {
				l.mu.Lock()
				l.evidenceErr = fmt.Errorf("保存证据账本失败: %w", serr)
				l.mu.Unlock()
			}
		}
		// 阶段三+：将当前会话的用量与费用账本落盘到 <id>.usage.json。
		l.persistUsageLedger()
		if l.store != nil {
			if setErr := l.store.SetLast(w.ID()); setErr != nil {
				l.mu.Lock()
				l.recErr = fmt.Errorf("记录上次会话失败: %w", setErr)
				l.mu.Unlock()
			}
		}
	}
	// 本轮结束：回填"agent 改完后"的文件哈希，供之后 /undo 做冲突检测。
	if l.undo != nil {
		l.undo.FinalizeTurn()

	}

	// Bash 改动的告知（里程碑 165）。
	//
	// Bash 没有快照，它删掉/改掉的文件 /undo 救不回来。
	// 事前靠"枚举危险命令"拦（四轮补了 26 条规则），
	// 事后靠这里兜底：**不管命令怎么写，只要文件变了就说一声**。
	if l.bashChanges != nil && len(*l.bashChanges) > 0 {
		lines := *l.bashChanges
		*l.bashChanges = nil // 只报告一次
		res.Final += "\n\n" + core.BashChangeHeader
		for _, it := range lines {
			res.Final += "\n  · " + it
		}
	}
	// 记录本轮步数，供 finishTurnStats（defer）累计。
	l.mu.Lock()
	l.pendingSteps = res.TurnsRun
	turnStart := l.turnWallStart
	l.mu.Unlock()
	// 用户主动 Ctrl+C 取消的不发完成/错误通知，避免打扰。
	if !errors.Is(context.Cause(turnCtx), errUserCancel) {
		dur := time.Duration(0)
		if !turnStart.IsZero() {
			dur = time.Since(turnStart)
		}
		l.notifyTurnFinished(dur, res)
	}
	return res
}

// finishTurnStats 在一轮结束时累计会话统计（轮次、步数、模型用时、TTFT）。
// 模型用时 = 单轮墙钟 − 本轮工具用时（近似，工具时间已由事件累加进 statToolDur，
// 这里只用本轮墙钟补模型时间；工具时间在事件里已单独累加，不再重复加）。
func (l *liveSession) finishTurnStats() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statTurns++
	l.statSteps += l.pendingSteps
	l.pendingSteps = 0
	if !l.turnWallStart.IsZero() {
		wall := time.Since(l.turnWallStart)
		// 模型用时 ≈ 墙钟 − 本轮工具时间占用的一部分。为避免把"上一轮工具时间"也算进来，
		// 简单用墙钟减去本轮已累计的工具时间占比不可精确拆分，这里记模型时间 = 墙钟
		// （含工具），工具时间单独展示，二者并非互斥分区，仅作量级参考。
		l.statModelDur += wall
	}
	if l.sawFirstDelta && !l.firstDelta.IsZero() && !l.turnWallStart.IsZero() {
		l.statTTFTTotal += l.firstDelta.Sub(l.turnWallStart)
		l.statTTFTCount++
	}
	l.turnWallStart = time.Time{}
	l.sawFirstDelta = false
}

// SessionStats 返回会话统计，供底栏展示。
func (l *liveSession) SessionStats() tui.SessionStatsInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	info := tui.SessionStatsInfo{
		Turns:    l.statTurns,
		Steps:    l.statSteps,
		ModelDur: l.statModelDur,
		ToolDur:  l.statToolDur,
	}
	if l.statTTFTCount > 0 {
		info.TTFT = l.statTTFTTotal / time.Duration(l.statTTFTCount)
		info.TTFTSeen = true
	}
	return info
}

// CancelTurn 取消当前正在执行的 turn（Ctrl+C）。返回是否确实取消了。
func (l *liveSession) CancelTurn() bool {
	l.mu.Lock()
	c := l.cancelTurn
	// 本轮已经请求过取消：返回 false，让调用方走"第二次 Ctrl+C = 强制退出"。
	// 不能只看 c != nil——那正是卡死时反复打印提示的原因。
	if c != nil && l.cancelRequested {
		l.mu.Unlock()
		return false
	}
	if c != nil {
		l.cancelRequested = true
	}
	l.mu.Unlock()
	if c == nil {
		return false
	}
	c(errUserCancel)
	return true
}

// SetWriter 绑定会话写入器。
func (l *liveSession) SetWriter(w *session.Writer) {
	l.mu.Lock()
	l.writer = w
	l.mu.Unlock()
}

// SetWorkspace 记录工作区路径，供 /new 开新会话记录文件使用。
func (l *liveSession) SetWorkspace(root string) {
	l.mu.Lock()
	l.wsRoot = root
	l.mu.Unlock()
}

// WorkspaceInfo 返回当前工作区信息（T5，tui.Session 接口）。
func (l *liveSession) WorkspaceInfo() tui.WorkspaceInfo {
	l.mu.Lock()
	root := l.wsRoot
	l.mu.Unlock()
	name := ""
	if root != "" {
		name = filepath.Base(root)
		// filepath.Base 对 "C:\" 这类根会返回 "\\"；规范化成更可读的展示。
		if name == "" || name == string(filepath.Separator) || name == "." {
			name = root
		}
	}
	return tui.WorkspaceInfo{Root: root, Name: name}
}

// WorkspaceChildren 列出当前工作区一级子目录（T5，tui.Session 接口）。
func (l *liveSession) WorkspaceChildren() ([]tui.WorkspaceEntry, error) {
	l.mu.Lock()
	fn := l.workspaceChildren
	l.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("此会话不支持切换工作区")
	}
	return fn()
}

// SwitchWorkspace 运行时切换工作区（T5，tui.Session 接口）。
//
// 委托给 main 注入的 switchWorkspace 回调完成实际的"重建一切"工作。
// 成功后同时把 l.wsRoot 更新为新路径（回调内部会更新 store/undo/writer/sess，
// 但 wsRoot 由这里统一写入，保证 WorkspaceInfo 立即反映新值）。
func (l *liveSession) SwitchWorkspace(path string) error {
	l.mu.Lock()
	fn := l.switchWorkspace
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持切换工作区")
	}
	if err := fn(path); err != nil {
		return err
	}
	return nil
}

// RecentWorkspaces 返回"最近用过的项目"（里程碑 216，tui.Session 接口）。
//
// 只读 HAPPY_HOME/projects 下的项目记录，不依赖当前工作区，也不碰会话内容——
// 恢复某次对话是 /last 的事，这里只负责"换个目录干活"。
func (l *liveSession) RecentWorkspaces(limit int) ([]tui.WorkspaceEntry, error) {
	list, err := session.RecentWorkspaces(happyHome(), limit)
	if err != nil {
		return nil, err
	}
	out := make([]tui.WorkspaceEntry, 0, len(list))
	for _, w := range list {
		out = append(out, tui.WorkspaceEntry{
			Name:     w.Name,
			Path:     w.Path,
			Updated:  shortTime(w.UpdatedAt),
			Sessions: w.Sessions,
		})
	}
	return out, nil
}

// RecentSessions 返回跨工作区、最近有内容更新的会话（/last，里程碑 215）。
func (l *liveSession) RecentSessions(limit int) ([]tui.RecentSessionInfo, error) {
	l.mu.Lock()
	fn := l.recentSessions
	l.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("此会话不支持列出最近会话")
	}
	return fn(limit)
}

// SwitchSession 切到指定工作区的指定会话（/last 选中后调用，里程碑 215）。
//
// 与 SwitchWorkspace 的区别：不清空对话、不新开会话文件——它按需重建工作区，
// 以追加方式重新打开那个会话并回灌历史，之后接着聊在同一条记录里。
func (l *liveSession) SwitchSession(workspace, id string) error {
	l.mu.Lock()
	fn := l.switchSession
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持跨工作区切换")
	}
	return fn(workspace, id)
}

// RecentDialog 返回当前会话最近 limit 条"有文本"的对话（/last 切回后回放，里程碑 217）。
//
// 只取 user/assistant 且跳过 harness 合成的注入消息：回放是给人看"这条会话聊了啥"，
// 系统注入和工具结果塞进去只会淹掉正文。
func (l *liveSession) RecentDialog(limit int) []tui.ConversationLine {
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	if s == nil || limit <= 0 {
		return nil
	}
	msgs := s.History().Snapshot()
	out := make([]tui.ConversationLine, 0, limit)
	for i := len(msgs) - 1; i >= 0 && len(out) < limit; i-- {
		m := msgs[i]
		if m.Meta.Synthetic || strings.TrimSpace(m.Text) == "" {
			continue
		}
		switch m.Role {
		case core.RoleUser:
			out = append(out, tui.ConversationLine{Role: "user", Text: m.Text})
		case core.RoleAssistant:
			out = append(out, tui.ConversationLine{Role: "assistant", Text: m.Text})
		}
	}
	// 倒遍历收集的，翻回时间顺序。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// ContextTokens 返回当前会话历史的大致 token 数（底栏"上下文"用，里程碑 216）。
//
// /last 切换会话后底栏要显示**新会话**的用量；之前一律清 0，
// 看起来像"什么都没恢复"。
func (l *liveSession) ContextTokens() int {
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.History().Tokens()
}

// MCPStatuses 返回全部 MCP server 状态（T4，tui.Session 接口）。
func (l *liveSession) MCPStatuses() []tui.MCPStatus {
	l.mu.Lock()
	fn := l.mcpStatuses
	l.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// MCPTools 返回已注册的 MCP 工具（T4，tui.Session 接口）。
func (l *liveSession) MCPTools(server string) []tui.MCPToolInfo {
	l.mu.Lock()
	fn := l.mcpTools
	l.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(server)
}

// MCPSetEnabled 运行时连接/断开一个 MCP server（T4，tui.Session 接口）。
func (l *liveSession) MCPSetEnabled(server string, enabled bool) error {
	l.mu.Lock()
	fn := l.mcpSetEnabled
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持管理 MCP server")
	}
	return fn(server, enabled)
}

// DeleteSessions 删除若干历史会话（按 id 前缀），移入 30 天回收站。
func (l *liveSession) DeleteSessions(prefixes []string) ([]string, error) {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return nil, fmt.Errorf("会话存储不可用")
	}
	return store.DeleteSessions(prefixes)
}

// TrashSessions 列出当前工作区回收站中的会话（先静默清理到期条目）。
func (l *liveSession) TrashSessions() []tui.TrashSessionInfo {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return nil
	}
	now := time.Now()
	_, _, _ = store.PurgeExpiredTrash(now)
	entries, err := store.TrashList()
	if err != nil {
		return nil
	}
	out := make([]tui.TrashSessionInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, tui.TrashSessionInfo{
			ID:            e.ID,
			Title:         e.Title,
			Turns:         e.Turns,
			Model:         e.Model,
			DeletedAt:     e.DeletedAt,
			ExpiresAt:     e.ExpiresAt,
			RemainingDays: e.RemainingDays(now),
		})
	}
	return out
}

// RestoreTrash 按 id 前缀从当前工作区回收站恢复会话。
func (l *liveSession) RestoreTrash(prefixes []string) ([]string, error) {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return nil, fmt.Errorf("会话存储不可用")
	}
	return store.RestoreTrash(prefixes)
}

// PurgeTrash 按 id 前缀彻底永久删除当前工作区回收站里的指定会话。
func (l *liveSession) PurgeTrash(prefixes []string) ([]string, error) {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return nil, fmt.Errorf("会话存储不可用")
	}
	return store.PurgeTrash(prefixes)
}

// EmptyTrash 永久清空当前工作区的回收站。
func (l *liveSession) EmptyTrash() (int, error) {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return 0, fmt.Errorf("会话存储不可用")
	}
	return store.EmptyTrash()
}

// NewSession 清空当前对话，就地开一段全新对话（/new 命令）。
//
// 语义：模型忘记之前所有内容，从零开始；但模式/边界/破甲/思考深度等设置保留。
// 关闭旧会话写入器后只把 writer 置 nil（懒创建），等真正发出第一条消息时才落盘新文件，
// 避免点「新对话」不说话就堆积大量 0 轮空会话，也不会覆盖 last 指针。
func (l *liveSession) NewSession() error {
	l.mu.Lock()
	s := l.sess
	oldWriter := l.writer
	l.writer = nil
	l.goalObjective = ""
	l.loopFocus = ""
	l.restoredHistory = false
	l.recErr = nil
	l.statTurns = 0
	l.statSteps = 0
	l.statModelDur = 0
	l.statToolDur = 0
	l.statTTFTTotal = 0
	l.statTTFTCount = 0
	l.pendingSteps = 0
	l.mu.Unlock()

	if oldWriter != nil {
		_ = oldWriter.Close()
	}
	if s != nil {
		s.History().Reset()
		s.Ledger().Reset()
	}
	l.mu.Lock()
	l.evidenceErr = nil
	l.checkpointErr = nil
	l.mu.Unlock()
	l.resetUsageLedger()
	return nil
}

// ClearSession 原地清空当前会话的对话内容（/clear，里程碑 221）。
//
// 与 NewSession（/new）的区别：
//   - /new 另开一个新会话文件，旧的仍在 /sessions 里可恢复；
//   - /clear 清的是**当前这条**会话：内存历史、当前 JSONL 里已落盘的内容、
//     会话统计全部归零；会话 id/文件、工作区、模式、权限、模型、破甲等设置都不动。
//
// 先清记录再清内存：记录清失败就整体报错、不动内存，避免"界面显示已清空、
// 磁盘上还留着"的半清状态。没有 writer（未落盘）时只清内存。
func (l *liveSession) ClearSession() error {
	l.mu.Lock()
	s := l.sess
	w := l.writer
	l.mu.Unlock()

	if w != nil {
		if err := w.Clear(); err != nil {
			return err
		}
	}
	if s != nil {
		s.History().Reset()
		s.Ledger().Reset()
	}
	l.resetUsageLedger()
	if w != nil {
		l.mu.Lock()
		st := l.store
		l.mu.Unlock()
		if st != nil {
			// /clear 仅清空当前对话的展示用量与证据旁侧文件，不撤销 <home>/billing/ 中已发生的真实历史消费（V113-I04）。
			_ = os.Remove(usageLedgerPath(st.Dir, w.ID()))
			_ = os.Remove(filepath.Join(st.Dir, "sessions", w.ID()+".evidence.json"))
		}
	}

	l.mu.Lock()
	// 历史现在为空，且 writer 就是这份空历史对应的文件 → /export 直接读文件即可。
	l.restoredHistory = false
	l.recErr = nil
	l.evidenceErr = nil
	l.checkpointErr = nil
	l.goalObjective = ""
	l.loopFocus = ""
	// 会话统计归零（底栏的 轮/步/模型用时/工具用时/TTFT 都是"当前会话的内容"）。
	l.statTurns = 0
	l.statSteps = 0
	l.statModelDur = 0
	l.statToolDur = 0
	l.statTTFTTotal = 0
	l.statTTFTCount = 0
	l.pendingSteps = 0
	l.mu.Unlock()

	l.toolRecMu.Lock()
	l.toolRecs = nil
	l.toolRecMu.Unlock()
	return nil
}

// UploadAttachments 上传外部文件当输入（/upload，docs/TODO-NEW.md T8）。
//
// 流程（每个路径独立，单个失败不影响其它）：
//  1. Inspect：校验存在/是文件/不超上限，并读头判类型 + 算 sha256（不做任何越界判断——
//     上传本就允许工作区外文件，这是它区别于 Read 工具的地方）；
//  2. Store：复制到 <store.Dir>/attachments/<sessionID>/ 落盘（复制而非移动，不破坏源文件）；
//  3. 文本类：读全文（BOM/GBK 兼容）→ 作为一条 user 消息注入历史，下一轮模型可见；
//     非文本类（image/pdf/office/unsupported）：不注入，返回类型让 REPL 提示"尚不支持"。
//
// 关于"注入历史"的写法：与 /undo 的合成提示一致（live.go Undo 里 History().Append），
// 用一条 Synthetic 标记的 user 消息，避免被误当成真人发言、也便于统计区分。
// 附件正文放 SystemText 之外的普通 Text 里——模型需要直接读到内容，而不是"被告诉有附件"。
func (l *liveSession) UploadAttachments(paths []string) []tui.UploadResult {
	results := make([]tui.UploadResult, 0, len(paths))
	if len(paths) == 0 {
		return results
	}

	l.mu.Lock()
	s := l.sess
	store := l.store
	sid := l.sessionID
	w := l.writer
	l.mu.Unlock()

	// 附件落盘目录：优先 store.Dir（按 workspace 隔离），否则退到临时目录。
	// 用 store.Dir 是为保证"同一 workspace 的附件跟 workspace 走"（见 docs/design/18 §3）。
	//
	// 目录名用**会话文件 id（w.ID()）**而不是 sessionID（s<纳秒>）：
	// 这样 DeleteSessions 按 e.ID 删会话时，能精确删掉 attachments/<e.ID>，
	// 两者命名必须一致（否则删会话会遗留孤儿附件）。w 为 nil 时退回 sid 兜底。
	attachID := sid
	if w != nil {
		attachID = w.ID()
	}
	var attachDir string
	if store != nil {
		attachDir = filepath.Join(store.Dir, "attachments", attachID)
	} else {
		attachDir = filepath.Join(os.TempDir(), "happy-attachments", attachID)
	}

	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		res := tui.UploadResult{Path: p}

		info, err := attachments.Inspect(p)
		if err != nil {
			res.Err = err.Error()
			results = append(results, res)
			continue
		}
		res.Name = info.Name
		res.Kind = string(info.Kind)
		res.Size = info.Size

		// 落盘（所有类型都落盘，方便将来 T7/解析层复用；失败则整条失败）。
		if err := info.Store(attachDir); err != nil {
			res.Err = err.Error()
			results = append(results, res)
			continue
		}
		res.Stored = info.StoredPath

		switch info.Kind {
		case attachments.KindText:
			content, err := attachments.ReadText(info.AbsPath)
			if err != nil {
				res.Err = err.Error()
				results = append(results, res)
				continue
			}
			// 注入对话历史：一条 user 消息，正文是文件内容，头部标注来源。
			// 用 Synthetic 标记，Origin 记为 "upload"，便于后续统计/审计区分真人与附件。
			text := fmt.Sprintf("【已上传文件：%s（%s，sha256:%s）】\n\n%s",
				info.Name, attachments.HumanBytes(info.Size), shortHash(info.SHA256), content)
			if s != nil {
				s.History().Append(core.Message{
					Role: core.RoleUser,
					Text: text,
					Meta: core.Meta{Synthetic: true, Origin: core.Origin{Kind: "upload"}},
				})
			}
			// 落盘记录一条附件元信息，/resume 后可复原引用（不存正文，正文已在历史里）。
			if w != nil {
				l.recAppend(w, session.Record{
					T: "attachment", Text: info.Name,
					// 复用现有字段表达附件元信息：Path 存落盘路径，Kind 存类型。
					Path: info.StoredPath, Kind: string(info.Kind),
				})
			}
			res.Injected = true

		case attachments.KindImage:
			// T7 图片：读盘 → 作为多模态 user 消息注入历史（图片 + 说明文本）。
			mediaType, data, err := attachments.ReadImage(info.AbsPath)
			if err != nil {
				res.Err = err.Error()
				results = append(results, res)
				continue
			}
			if s != nil {
				s.History().Append(core.Message{
					Role:   core.RoleUser,
					Text:   fmt.Sprintf("【已上传图片：%s（%s）】请结合这张图回答。", info.Name, attachments.HumanBytes(info.Size)),
					Images: []core.ImagePart{{MediaType: mediaType, Data: data}},
					Meta:   core.Meta{Synthetic: true, Origin: core.Origin{Kind: "upload"}},
				})
			}
			if w != nil {
				l.recAppend(w, session.Record{
					T: "attachment", Text: info.Name,
					Path: info.StoredPath, Kind: string(info.Kind),
				})
			}
			res.Injected = true

		case attachments.KindPDF:
			res.Err = "PDF 附件暂不支持（需要文档解析层），已落盘保存：" + info.StoredPath
		case attachments.KindOffice:
			res.Err = "Office 文档暂不支持（需要文档解析层），已落盘保存：" + info.StoredPath
		default: // KindUnsupported
			res.Err = "不支持的文件类型（二进制/音视频/压缩包等），已落盘保存：" + info.StoredPath
		}

		results = append(results, res)
	}
	return results
}

// shortHash 取 sha256 前 8 位用于展示。
func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// SetGoalObjective 设定 goal 判据（/mode goal <判据>），并同步更新当前 Session 判据（R-05）。
func (l *liveSession) SetGoalObjective(obj string) {
	l.mu.Lock()
	l.goalObjective = obj
	inGoal := l.mode == "goal"
	cb := l.onGoalSet
	l.mu.Unlock()
	if inGoal && cb != nil {
		cb(obj)
	}
}

// GoalObjective 返回当前判据。
func (l *liveSession) GoalObjective() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.goalObjective
}

// SetLoopRounds 设置 loop 模式最大优化轮数（钳位到 1~10）。
func (l *liveSession) SetLoopRounds(n int) {
	l.mu.Lock()
	l.loopMaxRounds = core.NormalizeLoopRounds(n)
	l.mu.Unlock()
}

// LoopRounds 返回 loop 模式当前最大优化轮数（默认 3）。
func (l *liveSession) LoopRounds() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return core.NormalizeLoopRounds(l.loopMaxRounds)
}

// SetLoopFocus 设置 loop 模式可选的审稿焦点。
func (l *liveSession) SetLoopFocus(focus string) {
	l.mu.Lock()
	l.loopFocus = strings.TrimSpace(focus)
	l.mu.Unlock()
}

// LoopFocus 返回当前 loop 审稿焦点。
func (l *liveSession) LoopFocus() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loopFocus
}

// SetLoopCheckCmd 设置 loop 模式的客观校验命令（check+judge）；传空字符串关闭。
func (l *liveSession) SetLoopCheckCmd(cmd string) {
	l.mu.Lock()
	l.loopCheckCmd = strings.TrimSpace(cmd)
	l.mu.Unlock()
}

// LoopCheckCmd 返回当前 loop 客观校验命令。
func (l *liveSession) LoopCheckCmd() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loopCheckCmd
}

// Roles 返回当前已配置的角色路由表（explore / summarizer / judge / main）。
func (l *liveSession) Roles() map[string]config.RoleConfig {
	l.mu.Lock()
	fn := l.rolesGet
	l.mu.Unlock()
	if fn == nil {
		return map[string]config.RoleConfig{}
	}
	return fn()
}

// SetRole 更新并持久化指定角色的模型路由，立即生效。
func (l *liveSession) SetRole(role string, rc config.RoleConfig) error {
	l.mu.Lock()
	fn := l.rolesSet
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持配置角色路由")
	}
	return fn(role, rc)
}

func (l *liveSession) activeUsageLedger() *core.UsageLedger {
	l.mu.Lock()
	ul := l.usageLedger
	s := l.sess
	l.mu.Unlock()
	if ul != nil {
		return ul
	}
	if s != nil {
		return s.UsageLedger()
	}
	return nil
}

func (l *liveSession) attachBillingHook(homeDir string) {
	if l == nil || homeDir == "" {
		return
	}
	l.mu.Lock()
	l.billingHome = homeDir
	ul := l.usageLedger
	l.mu.Unlock()
	if ul == nil {
		return
	}
	ul.SetOnRecord(func(rec core.UsageRecord) {
		if err := appendBillingRecord(homeDir, rec); err != nil {
			l.mu.Lock()
			l.usageErr = fmt.Errorf("保存历史消费账单失败: %w", err)
			ct := l.costTracker
			l.mu.Unlock()
			if ct != nil {
				ct.MarkBudgetUncertain("保存历史消费账单失败: " + err.Error())
			}
		}
	})
}

// UsageError 返回最近一次用量/账单保存或读取错误（用于 UI 显式告警，禁止静默当 0）。
func (l *liveSession) UsageError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.usageErr
}

// EvidenceError 返回最近一次证据账本加载/保存/版本漂移告警（V113-I02）。
func (l *liveSession) EvidenceError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evidenceErr
}

// CheckpointError 返回最近一次检查点持久化错误（V113-I01）。
func (l *liveSession) CheckpointError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.checkpointErr
}

// SetCriticTools 注入继承主 Gate/Guard 边界的受限只读工具集（供 Loop Judge 核查代码，V113-I03）。
func (l *liveSession) SetCriticTools(r core.ToolRunner) {
	l.mu.Lock()
	l.criticTools = r
	l.mu.Unlock()
}

// loadEvidenceLedgerFor 从磁盘恢复指定会话的证据账本并校验工作区漂移（V113-I02）。
// 损坏/解析失败/漂移/未知态一律写入 evidenceErr 供 UI/CLI 明确提示，绝不静默采用错误证据。
func (l *liveSession) loadEvidenceLedgerFor(storeDir, sessionID string) {
	l.mu.Lock()
	s := l.sess
	wsRoot := l.wsRoot
	l.mu.Unlock()
	if s == nil {
		return
	}
	led, warn, err := loadSessionEvidence(storeDir, sessionID, wsRoot)
	if err != nil {
		s.SetLedger(core.NewEvidenceLedger())
		if wsRoot != "" {
			s.Ledger().BindWorkspace(wsRoot)
		}
		l.mu.Lock()
		l.evidenceErr = err
		l.mu.Unlock()
		return
	}
	if led != nil {
		s.SetLedger(led)
	} else {
		s.SetLedger(core.NewEvidenceLedger())
		if wsRoot != "" {
			s.Ledger().BindWorkspace(wsRoot)
		}
	}
	l.mu.Lock()
	if warn != "" {
		l.evidenceErr = errors.New(warn)
	} else {
		l.evidenceErr = nil
	}
	l.mu.Unlock()
}

// InspectCheckpoint 预检指定前缀（空则仅检查当前活跃会话，避免跨会话误串）的可恢复检查点状态。
func (l *liveSession) InspectCheckpoint(prefix string) (checkpointStatus, error) {
	l.mu.Lock()
	st := l.store
	w := l.writer
	wsRoot := l.wsRoot
	l.mu.Unlock()
	if st == nil {
		return checkpointStatus{}, fmt.Errorf("未启用会话存储")
	}
	ref := strings.TrimSpace(prefix)
	if ref == "" && w != nil {
		cand := checkpointFilePath(st.Dir, w.ID())
		if _, err := os.Stat(cand); err == nil {
			return inspectCheckpoint(cand, wsRoot)
		}
		return checkpointStatus{}, fmt.Errorf("当前会话(%s)没有可恢复的任务检查点", w.ID())
	}
	p, err := findCheckpointFile(st.Dir, ref)
	if err != nil {
		return checkpointStatus{}, err
	}
	return inspectCheckpoint(p, wsRoot)
}

// CheckpointSummary 返回当前可恢复任务检查点的单行摘要（供 TUI `/resume-task` 展示）。
func (l *liveSession) CheckpointSummary(prefix string) (string, error) {
	cs, err := l.InspectCheckpoint(prefix)
	if err != nil {
		return "", err
	}
	cp := cs.Checkpoint
	line := fmt.Sprintf("task=%s stage=%s round=%d/%d stop=%s verify=%s spent=$%.4f",
		cp.TaskID, cp.Stage, cp.Round, cp.MaxRounds, cp.StopReason, cp.VerifyStatus, cp.SpentUSD)
	if cs.Warning != "" {
		line += " [告警: " + cs.Warning + "]"
	}
	return line, nil
}

// ResumeTask 从落盘任务检查点显式恢复未完成任务（严格区分于 Resume 恢复对话历史，V113-I01）。
// 强制执行跨会话隔离与权限/边界交集，绝不串入其他会话或突破原授权与当前策略。
func (l *liveSession) ResumeTask(ctx context.Context, prefix string, allowDrift, confirmPartial bool) (core.TurnResult, error) {
	return l.ResumeTaskWithOptions(ctx, prefix, allowDrift, confirmPartial, confirmPartial)
}

// ResumeTaskWithOptions 允许显式分别控制是否允许漂移、确认半完成写操作重试与确认中断 check 重跑（V113.2）。
// GoalRevisionOptions 描述恢复任务时来自用户的显式目标修订（可选）。
type GoalRevisionOptions struct {
	ReviseObjective string
	AddAcceptance   []string
	AddConstraints  []string
	RevisionReason  string
}

func (l *liveSession) ResumeTaskWithOptions(ctx context.Context, prefix string, allowDrift, confirmPartial, confirmCheckRetry bool) (core.TurnResult, error) {
	return l.ResumeTaskWithRevision(ctx, prefix, allowDrift, confirmPartial, confirmCheckRetry, GoalRevisionOptions{})
}

// ResumeTaskWithRevision 在恢复检查点时同时支持显式修订任务目标/追加必达项/约束，递增契约版本并废止旧 PASS。
func (l *liveSession) ResumeTaskWithRevision(ctx context.Context, prefix string, allowDrift, confirmPartial, confirmCheckRetry bool, rev GoalRevisionOptions) (core.TurnResult, error) {
	l.mu.Lock()
	st := l.store
	s := l.sess
	w := l.writer
	wsRoot := l.wsRoot
	criticTools := l.criticTools
	prevMode := l.mode
	prevBoundary := l.boundary
	appOverride := l.approvalOverride
	permModeFn := l.permMode
	permBoundaryFn := l.permBoundary
	switchSessFn := l.switchSession
	billingHome := l.billingHome
	prevUsageErr := l.usageErr
	maxMin := l.loopMaxMinutes
	if maxMin <= 0 {
		maxMin = l.goalMaxMinutes
	}
	l.mu.Unlock()
	if st == nil || s == nil {
		return core.TurnResult{Reason: "error"}, fmt.Errorf("当前会话不支持任务检查点恢复")
	}
	ref := strings.TrimSpace(prefix)
	if ref == "" && w != nil {
		cand := checkpointFilePath(st.Dir, w.ID())
		if _, err := os.Stat(cand); err != nil {
			return core.TurnResult{Reason: "error"}, fmt.Errorf("当前会话(%s)没有可恢复的任务检查点", w.ID())
		}
		ref = cand
	}
	p, err := findCheckpointFile(st.Dir, ref)
	if err != nil {
		return core.TurnResult{Reason: "error"}, err
	}
	cp, err := core.LoadCheckpoint(p)
	if err != nil {
		return core.TurnResult{Reason: "error"}, err
	}
	// 跨会话隔离：若检查点归属其他会话，先尝试显式切换；无法切换则拒绝污染当前会话。
	if cp.SessionID != "" && (w == nil || w.ID() != cp.SessionID) {
		switched := false
		if switchSessFn != nil && wsRoot != "" {
			if serr := switchSessFn(wsRoot, cp.SessionID); serr == nil {
				switched = true
				l.mu.Lock()
				st = l.store
				s = l.sess
				w = l.writer
				wsRoot = l.wsRoot
				criticTools = l.criticTools
				l.mu.Unlock()
			}
		}
		if !switched && w != nil && w.ID() != cp.SessionID {
			return core.TurnResult{Reason: "error"}, fmt.Errorf("检查点属于会话 %s，与当前会话 %s 不一致，请先切换到对应会话后再恢复", cp.SessionID, w.ID())
		}
	}

	// 权限与边界交集：恢复绝不高于原检查点授权或当前运行策略。
	effPerm := intersectPermission(cp.Profile.Permission, currentPermLevel(prevMode, appOverride))
	effBoundary := intersectBoundary(cp.Profile.Boundary, prevBoundary)
	cp.Profile.Permission = effPerm
	cp.Profile.Boundary = effBoundary

	restorePlan := s.SetPlanMode(effPerm == core.PermReadOnly)
	defer restorePlan()
	if permModeFn != nil {
		permModeFn(modeForPerm(effPerm))
		defer permModeFn(prevMode)
	}
	if l.permApproval != nil {
		l.permApproval(effPerm)
		defer l.permApproval(appOverride)
	}
	if permBoundaryFn != nil {
		permBoundaryFn(effBoundary)
		defer permBoundaryFn(prevBoundary)
	}

	var maxDur time.Duration
	if maxMin > 0 {
		maxDur = time.Duration(maxMin) * time.Minute
	}
	turnCtx, cancel := context.WithCancelCause(ctx)
	l.mu.Lock()
	l.cancelTurn = cancel
	l.cancelRequested = false
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.cancelTurn = nil
		l.cancelRequested = false
		l.mu.Unlock()
		cancel(nil)
	}()

	var billingRecs []core.UsageRecord
	var billingErr error
	if billingHome != "" {
		billingRecs, billingErr = loadTaskBillingRecords(billingHome, cp.TaskID, cp.SessionID)
	}
	if billingErr == nil && prevUsageErr != nil && strings.Contains(prevUsageErr.Error(), "账单") {
		billingErr = prevUsageErr
	}

	res, _, runErr := runIterativeTask(turnCtx, s, iterativeTaskOptions{
		TaskID:                cp.TaskID,
		SessionID:             cp.SessionID,
		Check:                 cp.Check,
		CriticTools:           criticTools,
		MaxRounds:             cp.MaxRounds,
		MaxDuration:           maxDur,
		WorkspaceRoot:         wsRoot,
		CheckpointPath:        p,
		ResumeFrom:            &cp,
		AllowWorkspaceDrift:   allowDrift,
		ConfirmPartialRetry:   confirmPartial,
		ConfirmCheckRetry:     confirmCheckRetry,
		ReviseObjective:       rev.ReviseObjective,
		AddAcceptance:         rev.AddAcceptance,
		AddConstraints:        rev.AddConstraints,
		RevisionReason:        rev.RevisionReason,
		RecoveredUsageRecords: billingRecs,
		BillingLoadErr:        billingErr,
		OnStagePersist: func(stage core.TaskStage, _ core.DurableCheckpoint) {
			if stage == core.StageWritingFiles && l.undo != nil {
				l.undo.BeginTurn()
			}
		},
	})
	if runErr != nil {
		return res, runErr
	}
	sid := cp.SessionID
	if sid == "" && w != nil {
		sid = w.ID()
	}
	if sid != "" {
		if serr := saveSessionEvidence(st.Dir, sid, s.Ledger()); serr != nil {
			l.mu.Lock()
			l.evidenceErr = fmt.Errorf("保存证据账本失败: %w", serr)
			l.mu.Unlock()
		}
		_ = saveSessionUsage(st.Dir, sid, l.activeUsageLedger())
	}
	return res, nil
}

func (l *liveSession) persistUsageLedger() {
	l.mu.Lock()
	st := l.store
	w := l.writer
	l.mu.Unlock()
	if st == nil || w == nil {
		return
	}
	if err := saveSessionUsage(st.Dir, w.ID(), l.activeUsageLedger()); err != nil {
		l.mu.Lock()
		l.usageErr = fmt.Errorf("保存会话用量失败: %w", err)
		l.mu.Unlock()
		return
	}
	l.mu.Lock()
	if l.usageErr != nil && strings.HasPrefix(l.usageErr.Error(), "保存会话用量失败:") {
		l.usageErr = nil
	}
	l.mu.Unlock()
}

func (l *liveSession) resetUsageLedger() {
	if ul := l.activeUsageLedger(); ul != nil {
		ul.Reset()
	}
}

func (l *liveSession) loadUsageLedgerFor(storeDir, sessionID string) {
	ul := l.activeUsageLedger()
	if ul == nil {
		return
	}
	recs, err := loadSessionUsage(storeDir, sessionID)
	if err != nil {
		ul.Reset()
		l.mu.Lock()
		l.usageErr = fmt.Errorf("读取会话用量失败: %w", err)
		l.mu.Unlock()
		return
	}
	l.mu.Lock()
	if l.usageErr != nil && strings.HasPrefix(l.usageErr.Error(), "读取会话用量失败:") {
		l.usageErr = nil
	}
	l.mu.Unlock()
	if len(recs) == 0 {
		ul.Reset()
		return
	}
	ul.ReplaceRecords(recs)
}

// UsageSummary 返回当前会话的统一用量账本汇总（按角色分栏与确认费用）。
func (l *liveSession) UsageSummary() core.TaskUsageSummary {
	l.mu.Lock()
	fn := l.usageSummary
	l.mu.Unlock()
	if fn != nil {
		return fn()
	}
	if ul := l.activeUsageLedger(); ul != nil {
		return ul.TaskSummary("")
	}
	return core.TaskUsageSummary{ByStage: map[core.ModelRole]core.StageUsageSummary{}}
}

// UsageSummaryByScope 按维度汇总用量与费用：session（当前对话）/ today（今日）/ month（本月）。
func (l *liveSession) UsageSummaryByScope(homeDir, scope string) (core.TaskUsageSummary, int) {
	sum, cnt, _ := l.UsageSummaryByScopeWithErr(homeDir, scope)
	return sum, cnt
}

// UsageSummaryByScopeWithErr 与 UsageSummaryByScope 相同，同时显式返回持久化/读取错误。
func (l *liveSession) UsageSummaryByScopeWithErr(homeDir, scope string) (core.TaskUsageSummary, int, error) {
	scope = normalizeUsageScope(scope)
	if scope == "session" {
		sum := l.UsageSummary()
		cnt := 0
		if sum.Calls > 0 {
			cnt = 1
		}
		return sum, cnt, l.UsageError()
	}
	l.mu.Lock()
	st := l.store
	w := l.writer
	bh := l.billingHome
	uErr := l.usageErr
	l.mu.Unlock()
	if homeDir == "" {
		homeDir = bh
	}
	activePath := ""
	if st != nil && w != nil {
		activePath = usageLedgerPath(st.Dir, w.ID())
	}
	var activeRecs []core.UsageRecord
	if ul := l.activeUsageLedger(); ul != nil {
		activeRecs = ul.Records()
	}
	sum, cnt, aggErr := aggregateUsageByScopeWithErr(homeDir, activePath, activeRecs, scope, time.Now())
	if aggErr != nil {
		return sum, cnt, aggErr
	}
	return sum, cnt, uErr
}

// SetMode 切换模式并重建（统一解析 plan/build/loop 与旧别名 default/yolo/goal）。
// 切换 plan ↔ build ↔ loop 不静默提权或覆盖已保存的批准策略。
func (l *liveSession) SetMode(mode string) {
	l.mu.Lock()
	curSaved := l.savedApproval
	if curSaved == "" {
		if l.approvalOverride == core.PermFull || l.approvalOverride == core.PermAuto || l.approvalOverride == core.PermAsk {
			curSaved = l.approvalOverride
		} else if l.mode == "yolo" || l.mode == "goal" || l.mode == "loop" {
			curSaved = core.PermAuto
		} else {
			curSaved = core.PermAsk
		}
	}
	boundary := l.boundary
	if boundary == "" {
		boundary = "workspace"
	}
	rm, err := core.ResolveModeTransition(mode, curSaved, boundary, false)
	nextMode := mode
	if err == nil {
		if rm.LegacyGoal {
			nextMode = "goal"
		} else {
			nextMode = rm.CanonicalMode
		}
		l.savedApproval = rm.SavedApproval
		l.approvalOverride = rm.SavedApproval
	}
	l.mode = nextMode
	effApproval := l.savedApproval
	if nextMode == "plan" {
		effApproval = core.PermReadOnly
	}
	// 先同步权限层，再重建会话：任何一步失败都不该让权限判定停留在旧模式。
	if l.permMode != nil {
		l.permMode(nextMode)
	}
	if err == nil && l.permApproval != nil {
		l.permApproval(l.savedApproval)
	}
	if l.rebuild != nil {
		l.sess = l.rebuild(nextMode)
	}
	s := l.sess
	l.mu.Unlock()
	if s != nil {
		_ = s.SetPlanMode(effApproval == core.PermReadOnly)
	}
}

// SetApprovalLevel 设置显式批准档位（read-only/ask/auto），不改变工作流与边界。
// 若当前处于 plan 模式，底层 Gate 仍强制生效为 read-only，退出 plan 后恢复保存值。
func (l *liveSession) SetApprovalLevel(level core.PermissionLevel) {
	l.mu.Lock()
	l.approvalOverride = level
	if level == core.PermAsk || level == core.PermAuto || level == core.PermFull {
		l.savedApproval = level
	}
	fn := l.permApproval
	mode := l.mode
	s := l.sess
	l.mu.Unlock()
	if fn != nil {
		fn(level)
	}
	if s != nil {
		_ = s.SetPlanMode(mode == "plan" || level == core.PermReadOnly)
	}
}

// SetApproval 供 TUI 等不直接依赖 core 的调用方通过字符串设置批准档位。
func (l *liveSession) SetApproval(level string) bool {
	lvl, ok := core.ParsePermissionLevel(level)
	if !ok {
		return false
	}
	l.SetApprovalLevel(lvl)
	return true
}

// Approval 返回当前生效的批准档位字符串（"read-only" | "ask" | "auto"）。
func (l *liveSession) Approval() string {
	return string(l.ApprovalLevel())
}

// ApprovalLevel 返回当前生效的批准档位（plan 强制 read-only）。
func (l *liveSession) ApprovalLevel() core.PermissionLevel {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mode == "plan" {
		return core.PermReadOnly
	}
	if l.approvalOverride == core.PermReadOnly {
		return core.PermReadOnly
	}
	if l.savedApproval == core.PermAsk || l.savedApproval == core.PermAuto || l.savedApproval == core.PermFull {
		return l.savedApproval
	}
	return currentPermLevel(l.mode, l.approvalOverride)
}

// SavedApprovalLevel 返回非 plan 状态下保存的批准档位（ask | auto | full）。
func (l *liveSession) SavedApprovalLevel() core.PermissionLevel {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.savedApproval == core.PermAsk || l.savedApproval == core.PermAuto || l.savedApproval == core.PermFull {
		return l.savedApproval
	}
	if l.approvalOverride == core.PermAsk || l.approvalOverride == core.PermAuto || l.approvalOverride == core.PermFull {
		return l.approvalOverride
	}
	if l.mode == "yolo" || l.mode == "goal" || l.mode == "loop" {
		return core.PermAuto
	}
	return core.PermAsk
}

// CanonicalMode 返回对外归一的三模式名：plan | build | loop。
func (l *liveSession) CanonicalMode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cm := core.CanonicalMode(l.mode); cm != "" {
		return cm
	}
	return "build"
}

// LegacyGoal 报告当前是否处于旧 goal 兼容模式（不静默升级 Judge）。
func (l *liveSession) LegacyGoal() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.EqualFold(strings.TrimSpace(l.mode), "goal")
}

// GrantedDirs 返回当前已通过“本目录允许”授权的工作区内目录。
func (l *liveSession) GrantedDirs() []string {
	l.mu.Lock()
	fn := l.grantedDirs
	l.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// Mode 返回当前模式。
func (l *liveSession) Mode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode
}

// SetThinking 设置思考深度并写入底层会话（不重建，下一轮生效）。
// 同时持久化到 <HAPPY_HOME>/think（docs/功能点：/think 需跨重启记忆）。
func (l *liveSession) SetThinking(level string) {
	l.mu.Lock()
	l.thinking = level
	s := l.sess
	l.mu.Unlock()
	if s != nil {
		s.SetReasoningEffort(level)
	}
	if home := happyHome(); home != "" {
		_ = os.WriteFile(filepath.Join(home, "think"), []byte(level+"\n"), 0o644)
	}
}

// Thinking 返回当前思考深度。
func (l *liveSession) Thinking() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.thinking
}

// SetBoundary 设置边界并立刻同步给权限守卫（里程碑 220）。
//
// 原实现只改 l.boundary 这个**展示字段**，perm.Guard / Hook 判定时仍用启动时的
// 旧边界：底栏显示"权限：所有目录"，Read/Bash 却继续按 workspace 拒绝
// （用户实测：/perm global 后读 C:\Users\94438\Documents\小说 仍报在工作区外）。
func (l *liveSession) SetBoundary(b string) {
	l.mu.Lock()
	l.boundary = b
	fn := l.permBoundary
	l.mu.Unlock()
	if fn != nil {
		fn(b)
	}
}

// Lang 返回当前界面语言。
func (l *liveSession) Lang() string {
	return string(i18n.Current())
}

// SetLang 设置界面语言并持久化到 <HAPPY_HOME>/lang，返回生效后的语言。
// 无法识别的值回退中文。
func (l *liveSession) SetLang(v string) string {
	i18n.SetLang(v)
	cur := string(i18n.Current())
	// 持久化（尽力而为：写失败不影响本次会话）。
	if home := happyHome(); home != "" {
		_ = os.WriteFile(filepath.Join(home, "lang"), []byte(cur+"\n"), 0o644)
	}
	return cur
}

// Boundary 返回当前边界。
func (l *liveSession) Boundary() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.boundary
}

// SetPojia 切换破甲。
func (l *liveSession) SetPojia(on bool) bool {
	l.mu.Lock()
	l.pojia = on
	g := l.pojiaGuardImpl
	rs := l.rebuildSystem
	l.mu.Unlock()

	// 里程碑 204：破甲要同时做两件事——
	//  ① 前置注入：把 persona+anchor 拼进 System（这一步原来缺失，是"开了还拒答"主因）；
	//  ② 事后 guard：拒答后恢复、截断续写。
	// ① 需要重建会话 System，这里通过 rebuildSystem 回调完成（保留历史）。
	if rs != nil {
		ns := rs(on)
		l.mu.Lock()
		l.sess = ns
		l.mu.Unlock()
	}

	// 装配/卸载 guard（②）。重建后的新 session 也要挂上。
	if on && g == nil {
		g = pojia.NewGuard(pojia.DefaultConfig())
		l.mu.Lock()
		l.pojiaGuardImpl = g
		l.mu.Unlock()
	}
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	if s != nil {
		var coreGuard core.Guard
		if on {
			coreGuard = pojia.AsGuard(g)
		}
		s.SetGuard(coreGuard)
	}
	return on
}

// Pojia 返回破甲状态。
func (l *liveSession) Pojia() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pojia
}

// Undo 回滚最近 n 轮文件改动（docs/08 §3.4）。
func (l *liveSession) Undo(n int) (int, error) {
	l.mu.Lock()
	u := l.undo
	l.mu.Unlock()
	if u == nil {
		return 0, fmt.Errorf("未启用快照，无法回滚")
	}
	cnt, err := u.Undo(n)
	if err != nil || cnt == 0 {
		return cnt, err
	}

	// 回滚后必须让模型知道"那些改动已经撤销了"。
	//
	// 缺陷（里程碑 140）：docs/08 §3.4 明确要求
	// "同时从历史中移除对应的 assistant/tool 消息，否则模型会以为改动还在"，
	// 并标注"这是所有 agent 的经典 bug"。但 /undo 只调了 u.Undo(n)，
	// 历史原样保留 —— 模型下一轮仍然以为自己改过的文件还在。
	//
	// 这里没有"移除消息"（那会破坏 tool_call/tool_result 配对，导致下一次请求 400），
	// 而是**追加一条合成提示**，把事实告诉模型。安全性更高，序列也保持合法。
	l.mu.Lock()
	sess := l.sess
	l.mu.Unlock()
	if sess != nil {
		sess.History().Append(core.Message{
			Role: core.RoleUser,
			Text: fmt.Sprintf("（系统提示）用户撤销了最近 %d 轮文件改动，共 %d 个文件已恢复到改动前的状态。"+
				"之前对话里提到的那些编辑**已经不存在了**，不要假设文件还是你改过的样子；"+
				"需要的话请重新 Read 确认当前内容。", n, cnt),
			Meta: core.Meta{Synthetic: true, Origin: core.Origin{Kind: "undo"}},
		})
	}
	return cnt, nil
}

// SessionID 返回当前会话 id（/export 头部展示用）。
// 优先返回会话记录 id（/resume 认的那个），没有记录时退回运行时 sessionID。
func (l *liveSession) SessionID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.writer != nil {
		return l.writer.ID()
	}
	return l.sessionID
}

// ExportRecords 返回当前会话的完整记录（/export）。
//
// 优先读会话 JSONL：它包含 /compact 之前的完整对话，和 /resume 能恢复的内容一致。
// 例外：`--last` / `/resume` 恢复进来的历史不在当前 writer 的文件里，此时必须
// 从内存历史导出，否则导出的是空文件/残缺文件（里程碑 208）。
// 记录不可用（未启用落盘/写盘失败/文件读不出）时也回退内存历史。
func (l *liveSession) ExportRecords() ([]tui.ExportRecord, error) {
	l.mu.Lock()
	w, s, restored := l.writer, l.sess, l.restoredHistory
	l.mu.Unlock()

	if w != nil && !restored {
		if recs, err := w.Records(); err == nil && len(recs) > 0 {
			return recordsToExport(recs), nil
		}
	}
	if s == nil {
		return nil, nil
	}
	return messagesToExport(s.History().Snapshot()), nil
}

// Sessions 列出历史会话（docs/08 §1.5）。
func (l *liveSession) Sessions() []tui.SessionInfo {
	l.mu.Lock()
	st := l.store
	l.mu.Unlock()
	if st == nil {
		return nil
	}
	entries, err := st.List()
	if err != nil {
		// 里程碑 170：索引读不出来时不能返回空切片——
		// REPL 看到空列表会显示"本工作区没有历史会话"，
		// 用户会以为会话全丢了，实际只是索引坏了。
		//
		// 用一条哨兵记录把错误带到界面上（不改接口签名）。
		return []tui.SessionInfo{{
			ID:    "⚠️",
			Title: "读取会话索引失败：" + err.Error(),
		}}
	}
	out := make([]tui.SessionInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, tui.SessionInfo{
			ID: e.ID, Title: e.Title, Updated: shortTime(e.UpdatedAt), Turns: e.Turns,
		})
	}
	return out
}

// Resume 按 id 前缀恢复会话。
func (l *liveSession) Resume(prefix string) error {
	l.mu.Lock()
	st, load := l.store, l.loader
	l.mu.Unlock()
	if st == nil || load == nil {
		return fmt.Errorf("未启用会话存储")
	}
	entry, err := st.FindByPrefix(prefix)
	if err != nil {
		return err
	}
	recs, err := st.LoadRecords(*entry)
	if err != nil {
		return err
	}
	s := load(recs)
	l.mu.Lock()
	l.sess = s
	// 恢复进来的历史不在当前 writer 的文件里（那是另一个会话的 JSONL），
	// /export 必须走内存历史（里程碑 208）。
	l.restoredHistory = true
	l.mu.Unlock()
	l.loadUsageLedgerFor(st.Dir, entry.ID)
	l.loadEvidenceLedgerFor(st.Dir, entry.ID)
	return nil
}

// shortTime 把 RFC3339 压成 MM-DD HH:MM。
func shortTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	return t.Format("01-02 15:04")
}

// errUserCancel 标记"用户主动取消"，与内部取消区分（docs/11 §4.6）。
var errUserCancel = errors.New("canceled by user")

// RecordToolEvent 由 sink 调用，记录工具调用。
//
// 里程碑 92 改为**即时落盘**：原来只往内存缓冲，Run 结束时统一写。
// 但长任务被 Ctrl+C / 超时强制终止时，进程来不及走到收尾逻辑，
// 缓冲里的 tool_call/tool_result 全部丢失——
// 实测样本里有 3016 字节的实际产出，会话记录却只有 294 字节（0 次调用）。
// 用户 /resume 后看不到做过什么。
func (l *liveSession) RecordToolEvent(e core.Event) {
	l.mu.Lock()
	w := l.writer
	l.mu.Unlock()

	// 会话统计：首 token 时延（TTFT）、工具调用用时。
	l.mu.Lock()
	if !l.sawFirstDelta && e.Kind == core.EvTextDelta && e.Text != nil && e.Text.Delta != "" && !l.turnWallStart.IsZero() {
		l.firstDelta = time.Now()
		l.sawFirstDelta = true
	}
	switch e.Kind {
	case core.EvToolStart:
		l.turnToolStart = time.Now()
	case core.EvToolEnd:
		if !l.turnToolStart.IsZero() {
			l.statToolDur += time.Since(l.turnToolStart)
			l.turnToolStart = time.Time{}
		}
	}
	l.mu.Unlock()

	switch e.Kind {
	case core.EvToolStart:
		if e.ToolStart != nil {
			l.toolRecMu.Lock()
			l.toolRecs = append(l.toolRecs, session.Record{
				T: "tool_call", CallID: e.ToolStart.CallID,
				ID: e.ToolStart.Name, Text: e.ToolStart.Args,
			})
			l.toolRecMu.Unlock()
			if w != nil {
				l.recAppend(w, session.Record{
					T: "tool_call", CallID: e.ToolStart.CallID,
					ID: e.ToolStart.Name, Text: e.ToolStart.Args,
				})
			}
		}
	case core.EvToolEnd:
		if e.ToolEnd != nil {
			l.toolRecMu.Lock()
			l.toolRecs = append(l.toolRecs, session.Record{
				T: "tool_result", CallID: e.ToolEnd.CallID,
				ID: e.ToolEnd.Name, Content: e.ToolEnd.Content,
				IsError: e.ToolEnd.IsError,
			})
			l.toolRecMu.Unlock()
			if w != nil {
				l.recAppend(w, session.Record{
					T: "tool_result", CallID: e.ToolEnd.CallID,
					ID: e.ToolEnd.Name, Content: e.ToolEnd.Content,
					IsError: e.ToolEnd.IsError,
				})
			}
		}
	}
}

// PojiaStats 返回破甲计数器（docs/00 验收项）。
func (l *liveSession) PojiaStats() tui.PojiaStatsInfo {
	l.mu.Lock()
	g := l.pojiaGuardImpl
	sid := l.sessionID
	l.mu.Unlock()
	if g == nil {
		return tui.PojiaStatsInfo{}
	}
	st := g.GetStats(sid)
	return tui.PojiaStatsInfo{
		Available:       true,
		RefusalTotal:    st.RefusalTotal,
		RefusalPerTurn:  st.RefusalPerTurn,
		ContinueTotal:   st.ContinueTotal,
		ContinuePerTurn: st.ContinuePerTurn,
	}
}

// ModelStatus 返回当前 provider/模型与可切换列表（/model 用）。
func (l *liveSession) ModelStatus() tui.ModelStatusInfo {
	l.mu.Lock()
	fn := l.modelStatus
	l.mu.Unlock()
	if fn == nil {
		return tui.ModelStatusInfo{Switchable: false}
	}
	return fn()
}

// SwitchModel 切换到指定 provider 并重建底层会话（/model 用）。
func (l *liveSession) SwitchModel(name string) error {
	l.mu.Lock()
	fn := l.switchModel
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持切换 provider")
	}
	return fn(name)
}

// SetModel 切换当前供应商使用的模型（不换供应商），并重建底层会话（/model 用）。
func (l *liveSession) SetModel(model string) error {
	l.mu.Lock()
	fn := l.setModel
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持切换模型")
	}
	return fn(model)
}

// ProviderList 返回全部 provider 概要（/provider 用）。
func (l *liveSession) ProviderList() []tui.ProviderEntry {
	l.mu.Lock()
	fn := l.providerList
	l.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// AddProvider 新增/更新 provider 并写盘（/provider add）。
func (l *liveSession) AddProvider(e tui.ProviderEntry) error {
	l.mu.Lock()
	fn := l.providerAdd
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持配置 provider")
	}
	return fn(e)
}

// RemoveProvider 删除 provider 配置（/provider rm）。
func (l *liveSession) RemoveProvider(name string) error {
	l.mu.Lock()
	fn := l.providerRemove
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持配置 provider")
	}
	return fn(name)
}

// SetProviderDisabled 启用/禁用 provider（/provider 二级菜单）。
func (l *liveSession) SetProviderDisabled(name string, disabled bool) error {
	l.mu.Lock()
	fn := l.providerDisable
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持修改 provider")
	}
	return fn(name, disabled)
}

// UpdateProvider 编辑 provider 字段（/provider 二级菜单）。
func (l *liveSession) UpdateProvider(name string, e tui.ProviderEntry) error {
	l.mu.Lock()
	fn := l.providerUpdate
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持修改 provider")
	}
	return fn(name, e)
}

// SetDefaultProvider 设为默认 provider（写配置 + 切换）。
func (l *liveSession) SetDefaultProvider(name string) error {
	l.mu.Lock()
	fn := l.providerDefault
	l.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("此会话不支持修改 provider")
	}
	return fn(name)
}

// FetchModels 拉取网关的模型列表（配置 provider 时选模型用）。
func (l *liveSession) FetchModels(baseURL, apiKey string) ([]string, error) {
	l.mu.Lock()
	fn := l.fetchModels
	l.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("此会话不支持拉取模型列表")
	}
	return fn(baseURL, apiKey)
}

// FetchModelCaps 拉取模型列表及上下文容量（设置 provider 时自动填 context_window）。
func (l *liveSession) FetchModelCaps(baseURL, apiKey string) ([]tui.ModelCaps, error) {
	l.mu.Lock()
	fn := l.fetchModelCaps
	l.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("此会话不支持拉取模型容量")
	}
	return fn(baseURL, apiKey)
}

// CachedModels 返回指定供应商已缓存的模型列表（不触发网络请求）。
func (l *liveSession) CachedModels(providerName string) ([]string, bool) {
	l.mu.Lock()
	fn := l.cachedModels
	l.mu.Unlock()
	if fn == nil {
		return nil, false
	}
	return fn(providerName)
}

// RefreshProviderModels 向指定供应商网关拉取最新模型列表并写入本地缓存。
func (l *liveSession) RefreshProviderModels(providerName string) ([]string, error) {
	l.mu.Lock()
	fn := l.refreshModels
	l.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("此会话不支持刷新供应商模型列表")
	}
	return fn(providerName)
}

// PendingChanges 返回本会话尚未回滚的改动（/diff 用）。
func (l *liveSession) PendingChanges() []tui.PendingChange {
	if l.undo == nil {
		return nil
	}
	raw := l.undo.Pending()
	out := make([]tui.PendingChange, 0, len(raw))
	for _, p := range raw {
		out = append(out, tui.PendingChange{Path: p.Path, Existed: p.Existed, Turn: p.Turn})
	}
	return out
}

// Compact 手动压缩当前会话上下文（/compact 命令用）。
// 返回压缩前后的 token 估算量，由 TUI 层展示。
func (l *liveSession) Compact(ctx context.Context) (before, after int, changed, summarized bool) {
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	if s == nil {
		return 0, 0, false, false
	}
	r := s.ForceCompact(ctx)
	l.persistUsageLedger()
	return r.Before, r.After, r.Changed, r.Summarized
}

// SnapshotUsage 返回快照占用（/clean 展示用）。
func (l *liveSession) SnapshotUsage() (int, int64) {
	if l.snapDir == "" {
		return 0, 0
	}
	return session.SnapshotSize(l.snapDir)
}

// CleanSnapshots 清理过期且无引用的快照，外加过期会话。
func (l *liveSession) CleanSnapshots() (int, int64) {
	var files int
	var freed int64
	if l.snapDir != "" {
		keep := referencedBackups(l.snapDir)
		rep, err := session.Clean(l.snapDir, snapshotRetention, keep)
		if err == nil {
			session.PruneEmptyDirs(l.snapDir)
			files += rep.RemovedFiles
			freed += rep.RemovedBytes
		}
	}
	if l.store != nil {
		n, b, err := l.store.CleanSessions(session.DefaultSessionRetention())
		if err == nil {
			files += n
			freed += b
		}
		tn, tb, terr := l.store.PurgeExpiredTrash(time.Now())
		if terr == nil {
			files += tn
			freed += tb
		}
	}
	return files, freed
}

// SnapshotError 返回最近一次快照失败的原因（/undo 能否工作的前提）。
func (l *liveSession) SnapshotError() error {
	if l.undo == nil {
		return nil
	}
	return l.undo.LastError()
}

// recAppend 写一条会话记录，失败时记下来由 UI 提示。
//
// 原实现全部是 `_ = w.Append(...)`——写失败就没了，用户不知道。
// 等到想 /resume 或 --last 时才发现对话丢了，那时已经无迹可查。
func (l *liveSession) recAppend(w *session.Writer, r session.Record) {
	if err := w.Append(r); err != nil {
		l.mu.Lock()
		if l.recErr == nil { // 只保留第一条，避免刷屏
			l.recErr = fmt.Errorf("会话记录写入失败（本次对话可能无法恢复）: %w", err)
		}
		l.mu.Unlock()
	}
}

// RecordError 返回最近一次会话记录写入失败的原因。
func (l *liveSession) RecordError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.recErr
}

// NotifySettings 返回当前通知设置。
func (l *liveSession) NotifySettings() notify.Settings {
	l.mu.Lock()
	n := l.notifier
	l.mu.Unlock()
	if n == nil {
		return notify.DefaultSettings()
	}
	return n.Settings()
}

// SetNotifySettings 更新通知设置并持久化到配置文件。
func (l *liveSession) SetNotifySettings(s notify.Settings) error {
	s = s.Normalize()
	l.mu.Lock()
	n := l.notifier
	save := l.saveNotify
	l.mu.Unlock()
	if save != nil {
		if err := save(s); err != nil {
			return err
		}
	}
	if n != nil {
		n.Update(s)
	}
	return nil
}

// TestNotify 同步触发一次测试通知，返回实际命中的通道名。
func (l *liveSession) TestNotify(ctx context.Context) (string, error) {
	l.mu.Lock()
	n := l.notifier
	l.mu.Unlock()
	if n == nil {
		return "", fmt.Errorf("notifier not configured")
	}
	return n.NotifySync(ctx, notify.Event{
		Kind:  notify.KindTest,
		Title: i18n.T("notify.test_title"),
		Body:  i18n.T("notify.test_body"),
		Force: true,
	})
}

// NotifyApproval 在等待权限审批时立即触发通知（不受最短耗时阈值限制）。
func (l *liveSession) NotifyApproval(req perm.ApprovalRequest) {
	l.mu.Lock()
	n := l.notifier
	l.mu.Unlock()
	if n == nil {
		return
	}
	body := req.Tool
	if req.Target != "" {
		body += ": " + req.Target
	}
	if req.Reason != "" {
		body += " (" + req.Reason + ")"
	}
	n.Notify(notify.Event{
		Kind:  notify.KindApproval,
		Title: i18n.T("notify.appr_title"),
		Body:  body,
	})
}

func (l *liveSession) notifyTurnFinished(dur time.Duration, res core.TurnResult) {
	l.mu.Lock()
	n := l.notifier
	mode := l.mode
	refined := l.lastLoopRefined
	l.mu.Unlock()
	if n == nil {
		return
	}
	kind := notify.KindDone
	title := i18n.T("notify.done_title")
	if res.Reason == "error" || res.Reason == "checkpoint-persist-failed" || res.Reason == "budget_exceeded" || res.Reason == "budget-exceeded" || res.Reason == "max_turns" || res.Reason == "max-turns" {
		kind = notify.KindError
		title = i18n.T("notify.err_title")
	}
	body := fmt.Sprintf("%.0fs", dur.Seconds())
	if mode == "loop" && kind == notify.KindDone {
		if refined > 0 {
			body += " · " + i18n.Tf("loop.notify_refined", refined)
		} else {
			body += " · " + i18n.T("loop.notify_pass")
		}
	}
	if first := firstLinePreview(res.Final, 120); first != "" {
		body += " · " + first
	} else if res.Reason != "" {
		body += " · " + res.Reason
	}
	n.Notify(notify.Event{
		Kind:     kind,
		Title:    title,
		Body:     body,
		Duration: dur,
	})
}

func firstLinePreview(s string, maxRunes int) string {
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		r := []rune(ln)
		if len(r) > maxRunes {
			return string(r[:maxRunes-1]) + "…"
		}
		return ln
	}
	return ""
}
