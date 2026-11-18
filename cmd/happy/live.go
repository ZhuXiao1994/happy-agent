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
	"happy-agent/internal/core"
	"happy-agent/internal/i18n"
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

	// rebuildSystem 在破甲开关变化时重建会话（用重新拼好的含/不含破甲 persona 的
	// system prompt）。里程碑 204：原来 /pojia on 只装 guard（事后补救），从不把
	// 破甲 persona/anchor 注入 System——模型压根不知道要破甲，一上来就正常拒答。
	// 这里让 main 提供"按当前破甲状态重算 system 并重建会话"的能力。
	rebuildSystem func(pojiaOn bool) *core.Session

	// undo / store / loader 支撑 /undo 与 /sessions
	undo        *undoStack
	store       *session.Store
	wsRoot      string // 工作区路径（/new 开新会话记录用）
	loader      func(recs []session.Record) *core.Session
	writer      *session.Writer         // 会话记录（REPL 路径必须落盘）
	cancelTurn  context.CancelCauseFunc // 当前 turn 的取消函数（Ctrl+C）
	onTurnReady func()                  // 测试钩子：turn 可取消时回调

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

// Run 执行一轮。goal 模式走判据循环（docs/14 §4.2）。
func (l *liveSession) Run(ctx context.Context, text string) core.TurnResult {
	l.mu.Lock()
	s := l.sess
	mode := l.mode
	goalObj := l.goalObjective
	w := l.writer
	// 会话统计：本轮开始计时、重置单轮内状态。
	l.turnWallStart = time.Now()
	l.turnToolStart = time.Time{}
	l.firstDelta = time.Time{}
	l.sawFirstDelta = false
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
	if mode == "goal" {
		obj := goalObj
		if obj == "" {
			obj = text
			l.mu.Lock()
			l.goalObjective = obj
			l.mu.Unlock()
			if l.onGoalSet != nil {
				l.onGoalSet(obj)
			}
		}
		var met bool
		maxDur := time.Duration(0)
		if l.goalMaxMinutes > 0 {
			maxDur = time.Duration(l.goalMaxMinutes) * time.Minute
		}
		res, met = s.RunGoal(turnCtx, text, core.GoalConfig{
			Objective: obj, MaxTurns: 200, MaxDuration: maxDur,
		})
		if l.onGoalDone != nil {
			l.onGoalDone(met)
		}
	} else {
		res = s.Run(turnCtx, text)
	}

	// 记录 assistant 输出。
	//
	// 工具调用已在 RecordToolEvent 里即时落盘（里程碑 92），
	// 这里不再批量补写——否则会被强制终止时丢数据，
	// 而且会导致重复记录。
	if w != nil {
		w.NoteTurn(text)
		l.recAppend(w, session.Record{T: "assistant", Text: res.Final, Reason: res.Reason})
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
	l.mu.Unlock()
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

// DeleteSessions 删除若干历史会话（按 id 前缀），转发到 store。
func (l *liveSession) DeleteSessions(prefixes []string) ([]string, error) {
	l.mu.Lock()
	store := l.store
	l.mu.Unlock()
	if store == nil {
		return nil, fmt.Errorf("会话存储不可用")
	}
	return store.DeleteSessions(prefixes)
}

// NewSession 清空当前对话，就地开一段全新对话（/new 命令）。
//
// 语义：模型忘记之前所有内容，从零开始；但模式/边界/破甲/思考深度等设置保留。
// 同时另开一个会话记录文件，旧对话仍留在 /sessions 历史里可 /resume 回来。
func (l *liveSession) NewSession() error {
	l.mu.Lock()
	s := l.sess
	store := l.store
	root := l.wsRoot
	oldWriter := l.writer
	var model string
	if fn := l.modelStatus; fn != nil {
		model = fn().Model
	}
	l.mu.Unlock()

	// 1) 清空底层会话历史（不重建，凭据/工具/guard 都保留）。
	if s != nil {
		s.History().Reset()
	}

	// 2) 关旧记录，开新记录，并把 last 指向新会话。
	if store != nil && root != "" {
		if oldWriter != nil {
			_ = oldWriter.Close()
		}
		if nw, err := store.NewSession(root, model); err == nil {
			l.mu.Lock()
			l.writer = nw
			l.mu.Unlock()
			_ = store.SetLast(nw.ID())
		}
	}

	// 3) 重置 goal 相关状态。
	l.mu.Lock()
	l.goalObjective = ""
	l.mu.Unlock()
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

// SetGoalObjective 设定 goal 判据（/mode goal <判据>）。
func (l *liveSession) SetGoalObjective(obj string) {
	l.mu.Lock()
	l.goalObjective = obj
	l.mu.Unlock()
}

// GoalObjective 返回当前判据。
func (l *liveSession) GoalObjective() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.goalObjective
}

// SetMode 切换模式并重建。
func (l *liveSession) SetMode(mode string) {
	l.mu.Lock()
	l.mode = mode
	if l.rebuild != nil {
		l.sess = l.rebuild(mode)
	}
	l.mu.Unlock()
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

// SetBoundary 设置边界（由权限守卫在下次判定时读取）。
func (l *liveSession) SetBoundary(b string) {
	l.mu.Lock()
	l.boundary = b
	l.mu.Unlock()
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
	l.mu.Unlock()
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
