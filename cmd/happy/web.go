package main

// Web 宿主（docs/design/20-gui-options.md 阶段 1）：`happy --web` 启动本地 HTTP 服务 + 浏览器前端。
//
// 设计要点：
//   - 零外部依赖：net/http + encoding/json + go:embed；事件推送用 SSE（单向推送足够，
//     比手写 WebSocket 更简单、浏览器原生断线重连），输入/命令走 POST JSON。
//   - 内核零改动：只是 core.Event 的又一个消费者（第三条渲染路径）+ liveSession 的调用者。
//   - 本地直连：只监听 127.0.0.1，免授权直接打开；保留回环 Host 与 POST Origin 检查防跨站误触。
//   - 权限确认：webHost 实现 perm.Approver，把确认请求推给前端模态框，异步等待回传。
//   - 上下文开关：对话中每条提问与回复各自独立勾选是否参与模型上下文（默认参与）。

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

//go:embed webui
var webUIFS embed.FS

const (
	webClientBuf      = 2048     // 单个 SSE 客户端的事件缓冲；满了断开让它重连重放
	webTurnBufMax     = 4000     // 当前轮事件缓冲上限（重连重放用；文本增量会合并）
	webToolContentMax = 64 << 10 // 推给前端的工具输出上限（大内容不进 DOM，§6.1-4）
	webUploadMax      = 64 << 20 // 单次上传总量上限
	webUploadFileMax  = 20 << 20 // 单文件上限（与 /upload 一致）
	webPingInterval   = 20 * time.Second
)

// webEvent 是推给前端的一条事件。Data 统一用 map，便于合并文本增量。
type webEvent struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data,omitempty"`
}

type webClient struct {
	ch   chan []byte
	done chan struct{}
}

type webApproval struct {
	ID  string
	Req perm.ApprovalRequest
	ch  chan perm.Choice
}

// webRound 记录 Web 会话中的一轮提问与回复，
// 提问（UserMsgs）与回复（AssistantMsgs）可各自独立勾选是否参与模型上下文。
type webRound struct {
	ID                 string         `json:"id"`
	User               string         `json:"user"`
	Assistant          string         `json:"assistant"`
	UserInContext      bool           `json:"userInContext"`
	AssistantInContext bool           `json:"assistantInContext"`
	UserMsgs           []core.Message `json:"-"`
	AssistantMsgs      []core.Message `json:"-"`
}

// webHost 持有 Web 宿主的全部运行时状态。
type webHost struct {
	live *liveSession

	baseCtx context.Context
	quit    chan struct{}
	quitMu  sync.Once

	mu       sync.Mutex
	clients  map[*webClient]struct{}
	turnBuf  []webEvent
	running  bool
	pending  map[string]*webApproval
	order    []string // pending 的插入顺序
	seq      int64
	lastUser string

	// 速度测量（扣除工具执行耗时后的模型输出吞吐 tok/s）
	tokPerSec     float64
	stepStart     time.Time
	toolActive    int
	toolSpanStart time.Time
	turnToolDur   time.Duration

	// 轮次级上下文控制（Web 专有；TUI 恒默认参与，不受影响）
	roundsSynced      bool
	baseMsgs          []core.Message // 首条真实用户消息之前的合成消息（如 /compact 摘要）
	pendingAttachMsgs []core.Message // 已 /upload 但尚未发出下一轮提问的附件消息
	rounds            []*webRound
	roundSeq          int64
}

func newWebHost(live *liveSession) *webHost {
	return &webHost{
		live:    live,
		baseCtx: context.Background(),
		quit:    make(chan struct{}),
		clients: map[*webClient]struct{}{},
		pending: map[string]*webApproval{},
	}
}

// Shutdown 请求退出 Serve（幂等）。
func (h *webHost) Shutdown() { h.quitMu.Do(func() { close(h.quit) }) }

// homeDir 优先从当前 store.Dir 反推数据根（兼容测试隔离目录），兜底用全局 happyHome()。
func (h *webHost) homeDir() string {
	h.live.mu.Lock()
	st := h.live.store
	h.live.mu.Unlock()
	if st != nil && st.Dir != "" {
		return filepath.Dir(filepath.Dir(st.Dir))
	}
	return happyHome()
}

// ───────────────────────── 轮次级上下文管理 ─────────────────────────

func (h *webHost) currentCoreSession() *core.Session {
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	return h.live.sess
}

func (h *webHost) snapshotCoreHistory() []core.Message {
	s := h.currentCoreSession()
	if s == nil {
		return nil
	}
	return s.History().Snapshot()
}

func (h *webHost) nextRoundIDLocked() string {
	h.roundSeq++
	return "r" + strconv.FormatInt(h.roundSeq, 10)
}

// syncRoundsFromSession 从底层 core.Session 的当前历史重建 rounds（用于启动恢复、/resume、切换会话、/compact 后）。
func (h *webHost) syncRoundsFromSession() {
	msgs := h.snapshotCoreHistory()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.roundsSynced = true
	h.baseMsgs = nil
	h.pendingAttachMsgs = nil
	h.rounds = nil

	var cur *webRound
	for _, m := range msgs {
		if m.Role == core.RoleUser && !m.Meta.Synthetic && strings.TrimSpace(m.Text) != "" {
			cur = &webRound{
				ID:                 h.nextRoundIDLocked(),
				User:               m.Text,
				UserInContext:      true,
				AssistantInContext: true,
				UserMsgs:           []core.Message{m},
			}
			h.rounds = append(h.rounds, cur)
			continue
		}
		if cur == nil {
			h.baseMsgs = append(h.baseMsgs, m)
			continue
		}
		cur.AssistantMsgs = append(cur.AssistantMsgs, m)
		if m.Role == core.RoleAssistant && !m.Meta.Synthetic && strings.TrimSpace(m.Text) != "" {
			cur.Assistant = m.Text
		}
	}
}

func (h *webHost) ensureRoundsSynced() {
	h.mu.Lock()
	synced := h.roundsSynced
	h.mu.Unlock()
	if !synced {
		h.syncRoundsFromSession()
	}
}

// applyRoundsToSession 按各条提问与回复的勾选状态重新组装底层 core.History。
func (h *webHost) applyRoundsToSession() {
	s := h.currentCoreSession()
	if s == nil {
		return
	}
	h.mu.Lock()
	built := make([]core.Message, 0, len(h.baseMsgs)+len(h.rounds)*2+len(h.pendingAttachMsgs))
	built = append(built, h.baseMsgs...)
	for _, r := range h.rounds {
		if r.UserInContext {
			built = append(built, r.UserMsgs...)
		}
		if r.AssistantInContext {
			built = append(built, r.AssistantMsgs...)
		}
	}
	built = append(built, h.pendingAttachMsgs...)
	h.mu.Unlock()

	sanitized := core.Sanitize(built)
	// 若用户取消勾选了首条提问但保留了首条回复，补一条极简合成 user 桥接，避免严格网关报首条消息不能为 assistant。
	if len(sanitized) > 0 && sanitized[0].Role == core.RoleAssistant {
		sanitized = append([]core.Message{{
			Role: core.RoleUser,
			Text: "（前文背景）",
			Meta: core.Meta{Synthetic: true},
		}}, sanitized...)
	}
	s.History().ReplaceAll(sanitized)
}

// splitTurnMessages 把单轮新增消息拆成「用户提问侧（含随本轮上传的附件）」与「助手回复侧（含工具调用链）」。
func splitTurnMessages(msgs []core.Message) (userMsgs, assistantMsgs []core.Message) {
	splitAt := -1
	for i, m := range msgs {
		if m.Role == core.RoleUser && !m.Meta.Synthetic {
			splitAt = i + 1
			break
		}
	}
	if splitAt < 0 {
		return nil, append([]core.Message(nil), msgs...)
	}
	return append([]core.Message(nil), msgs[:splitAt]...), append([]core.Message(nil), msgs[splitAt:]...)
}

func stripBashChangeNote(s string) string {
	if i := strings.Index(s, core.BashChangeHeader); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// ───────────────────────── 事件总线与吞吐计量 ─────────────────────────

// publish 广播一条事件；正在执行的轮次同时记入 turnBuf，供刷新/重连后重放。
func (h *webHost) publish(ev webEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running && recordable(ev.Type) {
		h.appendTurnBuf(ev)
	}
	for c := range h.clients {
		select {
		case c.ch <- b:
		default:
			delete(h.clients, c)
			close(c.done)
		}
	}
}

func recordable(t string) bool {
	switch t {
	case "state", "busy", "approval", "approval_done", "toast", "reset":
		return false
	}
	return true
}

func (h *webHost) appendTurnBuf(ev webEvent) {
	if n := len(h.turnBuf); n > 0 && ev.Type == "text_delta" {
		last := &h.turnBuf[n-1]
		if last.Type == "text_delta" && last.Data["turn"] == ev.Data["turn"] {
			merged := make(map[string]any, len(last.Data))
			for k, v := range last.Data {
				merged[k] = v
			}
			merged["delta"] = fmt.Sprint(last.Data["delta"]) + fmt.Sprint(ev.Data["delta"])
			last.Data = merged
			return
		}
	}
	if len(h.turnBuf) >= webTurnBufMax {
		h.turnBuf = append([]webEvent(nil), h.turnBuf[len(h.turnBuf)/2:]...)
	}
	h.turnBuf = append(h.turnBuf, ev)
}

// eventSink 是 core.Event 的 Web 消费者（与 renderEvent / repl.EventSink 并列的第三条渲染路径）。
func (h *webHost) eventSink(e core.Event) {
	now := time.Now()
	var stepTPS float64
	h.mu.Lock()
	switch e.Kind {
	case core.EvTurnStarted:
		h.stepStart = now
	case core.EvToolStart:
		if h.toolActive == 0 {
			h.toolSpanStart = now
		}
		h.toolActive++
	case core.EvToolEnd:
		if h.toolActive > 0 {
			h.toolActive--
		}
		if h.toolActive == 0 && !h.toolSpanStart.IsZero() {
			h.turnToolDur += now.Sub(h.toolSpanStart)
			h.toolSpanStart = time.Time{}
			h.stepStart = now
		}
	case core.EvUsage:
		if e.Usage != nil && e.Usage.OutputTokens > 0 && !h.stepStart.IsZero() {
			if dur := now.Sub(h.stepStart); dur > 15*time.Millisecond {
				stepTPS = round1(float64(e.Usage.OutputTokens) / dur.Seconds())
				h.tokPerSec = stepTPS
			}
		}
	}
	h.mu.Unlock()

	if ev, ok := webEventFromCore(e); ok {
		if ev.Type == "usage" && stepTPS > 0 {
			ev.Data["tokPerSec"] = stepTPS
		}
		h.publish(ev)
	}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// webEventFromCore 把 core.Event 翻译成前端事件。全部 11 种 Kind 都必须覆盖（web_test 断言）。
func webEventFromCore(e core.Event) (webEvent, bool) {
	text := ""
	if e.Text != nil {
		text = e.Text.Delta
	}
	switch e.Kind {
	case core.EvTurnStarted:
		return webEvent{"turn_started", map[string]any{"turn": e.Turn}}, true
	case core.EvTextDelta:
		return webEvent{"text_delta", map[string]any{"turn": e.Turn, "delta": text}}, true
	case core.EvTextDone:
		return webEvent{"text_done", map[string]any{"turn": e.Turn, "text": text}}, true
	case core.EvToolStart:
		if e.ToolStart == nil {
			return webEvent{}, false
		}
		return webEvent{"tool_start", map[string]any{
			"turn": e.Turn, "id": e.ToolStart.CallID, "name": e.ToolStart.Name, "args": e.ToolStart.Args,
		}}, true
	case core.EvToolEnd:
		if e.ToolEnd == nil {
			return webEvent{}, false
		}
		return webEvent{"tool_end", map[string]any{
			"turn": e.Turn, "id": e.ToolEnd.CallID, "name": e.ToolEnd.Name,
			"summary": e.ToolEnd.Summary, "isError": e.ToolEnd.IsError,
			"exitCode": e.ToolEnd.ExitCode, "content": clipWebContent(e.ToolEnd.Content),
		}}, true
	case core.EvUsage:
		if e.Usage == nil {
			return webEvent{}, false
		}
		return webEvent{"usage", map[string]any{
			"in": e.Usage.InputTokens, "out": e.Usage.OutputTokens, "cacheHit": e.Usage.CacheHit,
		}}, true
	case core.EvTurnFinished:
		d := map[string]any{}
		if e.Finished != nil {
			d["reason"] = e.Finished.Reason
			d["turns"] = e.Finished.TurnsRun
			d["in"] = e.Finished.InputTokens
			d["out"] = e.Finished.OutputTokens
		}
		return webEvent{"turn_finished", d}, true
	case core.EvError:
		msg := "未知错误"
		if e.Err != nil {
			msg = e.Err.Error()
		}
		return webEvent{"error", map[string]any{"message": msg}}, true
	case core.EvPojiaInjected:
		// 只报"发生了注入"，不把注入文本推给前端。
		return webEvent{"pojia", map[string]any{"turn": e.Turn}}, true
	case core.EvCompacted:
		return webEvent{"compacted", map[string]any{"summary": text}}, true
	case core.EvGoalProgress:
		return webEvent{"goal", map[string]any{"turn": e.Turn, "text": text}}, true
	}
	return webEvent{}, false
}

func clipWebContent(s string) string {
	if len(s) <= webToolContentMax {
		return s
	}
	cut := webToolContentMax
	for cut > 0 && (s[cut]&0xC0) == 0x80 { // 不切断 UTF-8 多字节字符
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n…（已截断，共 %d 字节，前端仅显示前 %d 字节）", len(s), cut)
}

// ───────────────────────── 权限确认（perm.Approver） ─────────────────────────

// Approve 把确认请求推给前端并阻塞等待；ctx 取消（如用户点停止）时返回拒绝。
func (h *webHost) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	h.mu.Lock()
	h.seq++
	id := "a" + strconv.FormatInt(h.seq, 10)
	pa := &webApproval{ID: id, Req: req, ch: make(chan perm.Choice, 1)}
	h.pending[id] = pa
	h.order = append(h.order, id)
	h.mu.Unlock()

	h.publish(webEvent{"approval", approvalData(pa)})

	var choice perm.Choice
	select {
	case choice = <-pa.ch:
	case <-ctx.Done():
		choice = perm.ChoiceNo
	case <-h.quit:
		choice = perm.ChoiceNo
	}
	h.mu.Lock()
	delete(h.pending, id)
	for i, v := range h.order {
		if v == id {
			h.order = append(h.order[:i], h.order[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	h.publish(webEvent{"approval_done", map[string]any{"id": id}})
	return choice
}

func approvalData(pa *webApproval) map[string]any {
	return map[string]any{
		"id": pa.ID, "tool": pa.Req.Tool, "target": pa.Req.Target,
		"reason": pa.Req.Reason, "preview": pa.Req.Preview, "risk": pa.Req.Risk,
	}
}

func parseChoice(s string) (perm.Choice, bool) {
	switch s {
	case "yes":
		return perm.ChoiceYes, true
	case "no":
		return perm.ChoiceNo, true
	case "always":
		return perm.ChoiceAlwaysDir, true
	case "stop":
		return perm.ChoiceStop, true
	}
	return 0, false
}

// ───────────────────────── 状态快照 ─────────────────────────

type webState struct {
	Version       string   `json:"version"`
	Workspace     string   `json:"workspace"`
	WorkspaceName string   `json:"workspaceName"`
	Branch        string   `json:"branch"`
	Provider      string   `json:"provider"`
	Model         string   `json:"model"`
	Providers     []string `json:"providers"`
	Mode          string   `json:"mode"`
	Boundary      string   `json:"boundary"`
	Thinking      string   `json:"thinking"`
	Lang          string   `json:"lang"`
	Pojia         bool     `json:"pojia"`
	Goal          string   `json:"goal"`
	Running       bool     `json:"running"`
	SessionFile   string   `json:"sessionFile"`
	ContextTokens int      `json:"contextTokens"`
	ContextSize   int      `json:"contextSize"`
	TokPerSec     float64  `json:"tokPerSec"`
	Turns         int      `json:"turns"`
	Steps         int      `json:"steps"`
	TTFTms        int64    `json:"ttftMs"`
	ModelMs       int64    `json:"modelMs"`
	ToolMs        int64    `json:"toolMs"`
	SnapshotErr   string   `json:"snapshotErr,omitempty"`
	RecordErr     string   `json:"recordErr,omitempty"`
}

func (h *webHost) state() webState {
	l := h.live
	ms := l.ModelStatus()
	ws := l.WorkspaceInfo()
	st := l.SessionStats()
	h.mu.Lock()
	running := h.running
	tps := h.tokPerSec
	h.mu.Unlock()
	s := webState{
		Version:       strings.TrimSpace(buildVersion),
		Workspace:     ws.Root,
		WorkspaceName: ws.Name,
		Provider:      ms.Current,
		Model:         ms.Model,
		Providers:     ms.Choices,
		Mode:          l.Mode(),
		Boundary:      l.Boundary(),
		Thinking:      l.Thinking(),
		Lang:          l.Lang(),
		Pojia:         l.Pojia(),
		Goal:          l.GoalObjective(),
		Running:       running,
		SessionFile:   h.currentSessionFile(),
		ContextTokens: l.ContextTokens(),
		ContextSize:   ms.ContextSize,
		TokPerSec:     tps,
		Turns:         st.Turns,
		Steps:         st.Steps,
		ModelMs:       st.ModelDur.Milliseconds(),
		ToolMs:        st.ToolDur.Milliseconds(),
	}
	if st.TTFTSeen {
		s.TTFTms = st.TTFT.Milliseconds()
	}
	if s.Workspace != "" {
		s.Branch = gitBranch(s.Workspace)
	}
	if err := l.SnapshotError(); err != nil {
		s.SnapshotErr = err.Error()
	}
	if err := l.RecordError(); err != nil {
		s.RecordErr = err.Error()
	}
	return s
}

func (h *webHost) currentSessionFile() string {
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	if h.live.writer == nil {
		return ""
	}
	return h.live.writer.ID()
}

func (h *webHost) pushState() {
	b, err := json.Marshal(h.state())
	if err != nil {
		return
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	h.publish(webEvent{"state", m})
}

func (h *webHost) toast(level, text string) {
	h.publish(webEvent{"toast", map[string]any{"level": level, "text": text}})
}

// ───────────────────────── 运行一轮 ─────────────────────────

var errWebBusy = errors.New("任务进行中，请先等待完成或点击停止")

func (h *webHost) startTurn(text string) error {
	h.ensureRoundsSynced()

	h.mu.Lock()
	if h.running {
		h.mu.Unlock()
		return errWebBusy
	}
	h.running = true
	h.turnBuf = nil
	h.lastUser = text
	h.stepStart = time.Now()
	h.toolActive = 0
	h.toolSpanStart = time.Time{}
	h.turnToolDur = 0
	roundID := h.nextRoundIDLocked()
	pendingAttach := append([]core.Message(nil), h.pendingAttachMsgs...)
	h.pendingAttachMsgs = nil
	h.mu.Unlock()

	h.publish(webEvent{"user", map[string]any{
		"text": text, "roundId": roundID, "userInContext": true,
	}})
	h.publish(webEvent{"busy", map[string]any{"running": true}})

	go func() {
		// 1) 按当前已勾选的提问与回复组装底层 core.History（新发的一轮默认参与上下文）。
		var beforeLen int
		s := h.currentCoreSession()
		if len(pendingAttach) > 0 {
			h.mu.Lock()
			h.pendingAttachMsgs = pendingAttach
			h.mu.Unlock()
		}
		h.applyRoundsToSession()
		h.mu.Lock()
		h.pendingAttachMsgs = nil
		h.mu.Unlock()
		if s != nil {
			beforeLen = s.History().Len() - len(pendingAttach)
			if beforeLen < 0 {
				beforeLen = 0
			}
		}

		started := time.Now()
		res := h.live.Run(h.baseCtx, text)
		wall := time.Since(started)

		// 2) 采集本轮新增消息，拆分为提问侧与回复侧，默认均参与上下文。
		afterMsgs := h.snapshotCoreHistory()
		cleanFinal := stripBashChangeNote(res.Final)
		if len(afterMsgs) > beforeLen {
			uMsgs, aMsgs := splitTurnMessages(afterMsgs[beforeLen:])
			h.mu.Lock()
			h.rounds = append(h.rounds, &webRound{
				ID:                 roundID,
				User:               text,
				Assistant:          cleanFinal,
				UserInContext:      true,
				AssistantInContext: true,
				UserMsgs:           uMsgs,
				AssistantMsgs:      aMsgs,
			})
			h.mu.Unlock()
		} else {
			// 本轮中途触发了自动压缩，整体历史已被重写，按最新快照对齐轮次。
			h.syncRoundsFromSession()
		}

		// 3) 计算本轮模型生成速度（tok/s，扣除工具执行时长）。
		h.mu.Lock()
		toolDur := h.turnToolDur
		tps := h.tokPerSec
		genDur := wall - toolDur
		if genDur < 20*time.Millisecond {
			genDur = wall
		}
		if res.OutputTokens > 0 && genDur > 0 {
			tps = round1(float64(res.OutputTokens) / genDur.Seconds())
			h.tokPerSec = tps
		}
		h.running = false
		h.turnBuf = nil
		h.mu.Unlock()

		d := map[string]any{
			"roundId":            roundID,
			"assistantInContext": true,
			"reason":             res.Reason,
			"turns":              res.TurnsRun,
			"in":                 res.InputTokens,
			"out":                res.OutputTokens,
			"ms":                 wall.Milliseconds(),
			"tokPerSec":          tps,
		}
		if i := strings.Index(res.Final, core.BashChangeHeader); i >= 0 {
			d["bashChanges"] = strings.TrimSpace(res.Final[i:])
		}
		if res.Err != nil {
			d["error"] = res.Err.Error()
		}
		if res.Reason != "completed" {
			d["reasonText"] = reasonText(&res)
		}
		h.publish(webEvent{"done", d})
		h.publish(webEvent{"busy", map[string]any{"running": false}})
		h.pushState()
	}()
	return nil
}

func (h *webHost) isRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running
}

// ───────────────────────── HTTP 路由 ─────────────────────────

func (h *webHost) handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webUIFS, "webui")
	fileServer := http.FileServer(http.FS(static))

	mux.HandleFunc("GET /{$}", h.handleIndex)
	mux.Handle("GET /assets/", fileServer)

	mux.HandleFunc("GET /api/events", h.auth(h.handleEvents))
	mux.HandleFunc("GET /api/state", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, h.state())
	}))
	mux.HandleFunc("GET /api/history", h.auth(h.handleHistory))
	mux.HandleFunc("POST /api/send", h.auth(h.handleSend))
	mux.HandleFunc("POST /api/context", h.auth(h.idle(h.handleRoundContext)))
	mux.HandleFunc("POST /api/cancel", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"canceled": h.live.CancelTurn()})
	}))
	mux.HandleFunc("POST /api/approve", h.auth(h.handleApprove))

	mux.HandleFunc("POST /api/mode", h.auth(h.idle(h.handleMode)))
	mux.HandleFunc("POST /api/think", h.auth(h.handleThink))
	mux.HandleFunc("POST /api/lang", h.auth(h.handleLang))
	mux.HandleFunc("POST /api/pojia", h.auth(h.idle(h.handlePojia)))
	mux.HandleFunc("POST /api/boundary", h.auth(h.idle(h.handleBoundary)))

	mux.HandleFunc("GET /api/providers", h.auth(h.handleProviders))
	mux.HandleFunc("POST /api/provider", h.auth(h.idle(h.handleProvider)))
	mux.HandleFunc("POST /api/providers/add", h.auth(h.idle(h.handleProviderAdd)))
	mux.HandleFunc("POST /api/providers/update", h.auth(h.idle(h.handleProviderUpdate)))
	mux.HandleFunc("POST /api/providers/delete", h.auth(h.idle(h.handleProviderDelete)))
	mux.HandleFunc("POST /api/providers/disable", h.auth(h.idle(h.handleProviderDisable)))
	mux.HandleFunc("POST /api/providers/default", h.auth(h.idle(h.handleProviderDefault)))
	mux.HandleFunc("POST /api/providers/models", h.auth(h.handleProviderModels))
	mux.HandleFunc("GET /api/models", h.auth(h.handleModels))
	mux.HandleFunc("POST /api/model", h.auth(h.idle(h.handleModel)))

	mux.HandleFunc("GET /api/projects", h.auth(h.handleProjects))
	mux.HandleFunc("POST /api/project/new", h.auth(h.idle(h.handleProjectNew)))
	mux.HandleFunc("POST /api/session/switch", h.auth(h.idle(h.handleSessionSwitch)))

	mux.HandleFunc("GET /api/sessions", h.auth(h.handleSessions))
	mux.HandleFunc("POST /api/resume", h.auth(h.idle(h.handleResume)))
	mux.HandleFunc("POST /api/new", h.auth(h.idle(h.handleNew)))
	mux.HandleFunc("POST /api/sessions/delete", h.auth(h.idle(h.handleDeleteSession)))

	mux.HandleFunc("GET /api/workspaces", h.auth(h.handleWorkspaces))
	mux.HandleFunc("POST /api/workspace", h.auth(h.idle(h.handleWorkspace)))

	mux.HandleFunc("POST /api/undo", h.auth(h.idle(h.handleUndo)))
	mux.HandleFunc("POST /api/compact", h.auth(h.idle(h.handleCompact)))
	mux.HandleFunc("GET /api/changes", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(h.live.PendingChanges())})
	}))
	mux.HandleFunc("GET /api/mcp", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(h.live.MCPStatuses())})
	}))
	mux.HandleFunc("POST /api/mcp", h.auth(h.idle(h.handleMCP)))
	mux.HandleFunc("POST /api/upload", h.auth(h.idle(h.handleUpload)))
	mux.HandleFunc("GET /api/export", h.auth(h.handleExport))
	return h.guardHost(mux)
}

// guardHost 只接受回环 Host 头，挡住 DNS rebinding。
func (h *webHost) guardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		host = strings.Trim(host, "[]")
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// auth 仅对非 GET 请求校验同源，防止外部网页跨站调用本地接口；本地直连无需令牌或登录。
func (h *webHost) auth(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "://"+r.Host) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "非法来源"})
				return
			}
		}
		fn(w, r)
	}
}

func (h *webHost) idle(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.isRunning() {
			writeJSON(w, http.StatusConflict, map[string]any{"error": errWebBusy.Error()})
			return
		}
		fn(w, r)
	}
}

func (h *webHost) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := webUIFS.ReadFile("webui/index.html")
	if err != nil {
		http.Error(w, "前端资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (h *webHost) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	c := &webClient{ch: make(chan []byte, webClientBuf), done: make(chan struct{})}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	replay := append([]webEvent(nil), h.turnBuf...)
	var approvals []map[string]any
	for _, id := range h.order {
		if pa := h.pending[id]; pa != nil {
			approvals = append(approvals, approvalData(pa))
		}
	}
	running := h.running
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if _, ok := h.clients[c]; ok {
			delete(h.clients, c)
			close(c.done)
		}
		h.mu.Unlock()
	}()

	write := func(b []byte) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	hello := map[string]any{"running": running, "approvals": approvals}
	hb, _ := json.Marshal(webEvent{"hello", hello})
	if !write(hb) {
		return
	}
	for _, ev := range replay {
		b, _ := json.Marshal(ev)
		if !write(b) {
			return
		}
	}
	ping := time.NewTicker(webPingInterval)
	defer ping.Stop()
	for {
		select {
		case b := <-c.ch:
			if !write(b) {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		case <-c.done:
			return
		case <-r.Context().Done():
			return
		case <-h.quit:
			return
		}
	}
}

func (h *webHost) handleHistory(w http.ResponseWriter, r *http.Request) {
	h.ensureRoundsSynced()
	h.mu.Lock()
	rounds := make([]webRound, 0, len(h.rounds))
	lines := make([]map[string]string, 0, len(h.rounds)*2)
	for _, rd := range h.rounds {
		rounds = append(rounds, webRound{
			ID:                 rd.ID,
			User:               rd.User,
			Assistant:          rd.Assistant,
			UserInContext:      rd.UserInContext,
			AssistantInContext: rd.AssistantInContext,
		})
		if rd.User != "" {
			lines = append(lines, map[string]string{"role": "user", "text": rd.User})
		}
		if rd.Assistant != "" {
			lines = append(lines, map[string]string{"role": "assistant", "text": rd.Assistant})
		}
	}
	running := h.running
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"rounds": rounds, "lines": lines, "running": running,
	})
}

func (h *webHost) handleSend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "内容为空"})
		return
	}
	if err := h.startTurn(text); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleRoundContext(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID        string `json:"id"`
		Target    string `json:"target"` // "user" | "assistant" | "both"（空默认 both）
		InContext bool   `json:"inContext"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	target := req.Target
	if target == "" {
		target = "both"
	}
	switch target {
	case "user", "assistant", "both":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知目标，可用 user | assistant | both"})
		return
	}

	h.ensureRoundsSynced()
	h.mu.Lock()
	var (
		found  bool
		uInCtx bool
		aInCtx bool
	)
	for _, rd := range h.rounds {
		if rd.ID == req.ID {
			if target == "user" || target == "both" {
				rd.UserInContext = req.InContext
			}
			if target == "assistant" || target == "both" {
				rd.AssistantInContext = req.InContext
			}
			uInCtx = rd.UserInContext
			aInCtx = rd.AssistantInContext
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "未找到该条对话"})
		return
	}
	h.applyRoundsToSession()
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"id":                 req.ID,
		"target":             target,
		"userInContext":      uInCtx,
		"assistantInContext": aInCtx,
		"contextTokens":      h.live.ContextTokens(),
	})
}

func (h *webHost) handleApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"id"`
		Choice string `json:"choice"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	choice, ok := parseChoice(req.Choice)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知选项"})
		return
	}
	h.mu.Lock()
	pa := h.pending[req.ID]
	h.mu.Unlock()
	if pa == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "该确认已失效"})
		return
	}
	select {
	case pa.ch <- choice:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := validateMode(req.Mode); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.live.SetMode(req.Mode)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleThink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Level string `json:"level"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	switch req.Level {
	case "off", "low", "medium", "high", "max":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知思考深度"})
		return
	}
	h.live.SetThinking(req.Level)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleLang(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lang string `json:"lang"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	cur := h.live.SetLang(req.Lang)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lang": cur})
}

func (h *webHost) handlePojia(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	h.live.SetPojia(req.On)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "on": h.live.Pojia()})
}

func (h *webHost) handleBoundary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Boundary string `json:"boundary"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !validBoundary(req.Boundary) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知权限边界，可用 workspace | global"})
		return
	}
	h.live.SetBoundary(req.Boundary)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviders(w http.ResponseWriter, r *http.Request) {
	list := h.live.ProviderList()
	out := make([]map[string]any, 0, len(list))
	for _, p := range list {
		models := p.Models
		cached := len(models) > 0
		if !cached {
			if cm, ok := h.live.CachedModels(p.Name); ok && len(cm) > 0 {
				models = cm
				cached = true
			}
		}
		// 绝不把明文 APIKey 推给前端；仅返回环境变量名、HasKey 与已缓存的模型列表。
		out = append(out, map[string]any{
			"name": p.Name, "model": p.Model, "baseURL": p.BaseURL, "keyEnv": p.KeyEnv,
			"hasKey": p.HasKey, "current": p.Current, "disabled": p.Disabled, "contextSize": p.ContextSize,
			"models": nonNil(models), "modelsCached": cached,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (h *webHost) handleProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.SwitchModel(req.Name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string   `json:"name"`
		BaseURL     string   `json:"baseURL"`
		Model       string   `json:"model"`
		APIKey      string   `json:"apiKey"`
		KeyEnv      string   `json:"keyEnv"`
		ContextSize int      `json:"contextSize"`
		Models      []string `json:"models"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	entry := tui.ProviderEntry{
		Name:        strings.TrimSpace(req.Name),
		BaseURL:     strings.TrimSpace(req.BaseURL),
		Model:       strings.TrimSpace(req.Model),
		APIKey:      strings.TrimSpace(req.APIKey),
		KeyEnv:      strings.TrimSpace(req.KeyEnv),
		ContextSize: req.ContextSize,
		Models:      req.Models,
	}
	if entry.Name == "" || entry.BaseURL == "" || entry.Model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "名称、接口地址与模型名不能为空"})
		return
	}
	if err := h.live.AddProvider(entry); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string   `json:"name"`
		BaseURL     string   `json:"baseURL"`
		Model       string   `json:"model"`
		APIKey      string   `json:"apiKey"`
		KeyEnv      string   `json:"keyEnv"`
		ContextSize int      `json:"contextSize"`
		Models      []string `json:"models"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "供应商名称不能为空"})
		return
	}
	entry := tui.ProviderEntry{
		Name:        name,
		BaseURL:     strings.TrimSpace(req.BaseURL),
		Model:       strings.TrimSpace(req.Model),
		APIKey:      strings.TrimSpace(req.APIKey),
		KeyEnv:      strings.TrimSpace(req.KeyEnv),
		ContextSize: req.ContextSize,
		Models:      req.Models,
	}
	if err := h.live.UpdateProvider(name, entry); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.RemoveProvider(strings.TrimSpace(req.Name)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderDisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Disabled bool   `json:"disabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.SetProviderDisabled(strings.TrimSpace(req.Name), req.Disabled); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderDefault(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.SetDefaultProvider(strings.TrimSpace(req.Name)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
		KeyEnv  string `json:"keyEnv"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请先填写接口地址 (Base URL)"})
		return
	}
	key := strings.TrimSpace(req.APIKey)
	if key == "" && strings.TrimSpace(req.KeyEnv) != "" {
		key = os.Getenv(strings.TrimSpace(req.KeyEnv))
	}
	models, err := h.live.FetchModels(baseURL, key)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(models)})
}

func (h *webHost) handleModels(w http.ResponseWriter, r *http.Request) {
	ms := h.live.ModelStatus()
	prov := strings.TrimSpace(r.URL.Query().Get("provider"))
	if prov == "" {
		prov = ms.Current
	}
	refresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
	if !refresh {
		models, ok := h.live.CachedModels(prov)
		writeJSON(w, http.StatusOK, map[string]any{
			"items": nonNil(models), "cached": ok, "provider": prov, "current": ms.Model,
		})
		return
	}
	models, err := h.live.RefreshProviderModels(prov)
	if err != nil {
		// 极简测试宿主未注入 refreshModels 时，当前供应商可回退 FetchModels。
		if prov == ms.Current && ms.BaseURL != "" {
			models, err = h.live.FetchModels(ms.BaseURL, ms.APIKey)
		}
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "provider": prov, "current": ms.Model})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNil(models), "cached": true, "provider": prov, "current": ms.Model,
	})
}

func (h *webHost) handleModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	prov := strings.TrimSpace(req.Provider)
	model := strings.TrimSpace(req.Model)
	if model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "模型名为空"})
		return
	}
	ms := h.live.ModelStatus()
	switchedProv := false
	if prov != "" && prov != ms.Current {
		if err := h.live.SwitchModel(prov); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		switchedProv = true
		ms = h.live.ModelStatus()
	}
	if !switchedProv || model != ms.Model {
		if err := h.live.SetModel(model); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ───────────────────────── 项目树与跨项目会话切换 ─────────────────────────

type webProjectSession struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
	Turns   int    `json:"turns"`
	Current bool   `json:"current"`
}

type webProjectItem struct {
	Name     string              `json:"name"`
	Path     string              `json:"path"`
	Branch   string              `json:"branch,omitempty"`
	Current  bool                `json:"current"`
	Sessions []webProjectSession `json:"sessions"`
}

func (h *webHost) handleProjects(w http.ResponseWriter, r *http.Request) {
	home := h.homeDir()
	curWS := h.live.WorkspaceInfo()
	curSess := h.currentSessionFile()

	recents, _ := session.RecentWorkspaces(home, 60)

	type pEntry struct {
		name string
		path string
	}
	var list []pEntry
	seenCur := false
	for _, rw := range recents {
		if curWS.Root != "" && pathsEqual(rw.Path, curWS.Root) {
			seenCur = true
		}
		list = append(list, pEntry{name: rw.Name, path: rw.Path})
	}
	if curWS.Root != "" && !seenCur {
		name := curWS.Name
		if name == "" {
			name = filepath.Base(curWS.Root)
		}
		list = append([]pEntry{{name: name, path: curWS.Root}}, list...)
	}

	projects := make([]webProjectItem, 0, len(list))
	for _, pe := range list {
		isCur := curWS.Root != "" && pathsEqual(pe.path, curWS.Root)
		item := webProjectItem{
			Name:     firstNonEmpty(pe.name, pe.path),
			Path:     pe.path,
			Current:  isCur,
			Sessions: []webProjectSession{},
		}
		if isCur {
			item.Branch = gitBranch(pe.path)
			raw := h.live.Sessions()
			for _, s := range raw {
				title := strings.TrimSpace(s.Title)
				isCurSess := s.ID != "" && s.ID == curSess
				// 跳过历史遗留的 0 轮无标题空会话（新会话现在均为有实际交流才落盘）
				if !isCurSess && s.Turns == 0 && title == "" {
					continue
				}
				item.Sessions = append(item.Sessions, webProjectSession{
					ID:      s.ID,
					Title:   firstNonEmpty(title, "新对话"),
					Updated: s.Updated,
					Turns:   s.Turns,
					Current: isCurSess,
				})
			}
		} else {
			st := session.NewStore(home, pe.path)
			entries, _ := st.List()
			for _, e := range entries {
				title := strings.TrimSpace(e.Title)
				if e.Turns == 0 && title == "" {
					continue
				}
				item.Sessions = append(item.Sessions, webProjectSession{
					ID:      e.ID,
					Title:   firstNonEmpty(title, "新对话"),
					Updated: shortTime(e.UpdatedAt),
					Turns:   e.Turns,
				})
				if len(item.Sessions) >= 30 {
					break
				}
			}
		}
		projects = append(projects, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"currentWorkspace": curWS.Root,
		"currentSession":   curSess,
		"projects":         projects,
	})
}

func (h *webHost) handleProjectNew(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	curWS := h.live.WorkspaceInfo().Root
	if ws != "" && !pathsEqual(ws, curWS) {
		if err := h.live.SwitchWorkspace(ws); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	} else {
		if err := h.live.NewSession(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleSessionSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "会话 ID 为空"})
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	if (ws == "" || pathsEqual(ws, curWS)) && id == h.currentSessionFile() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var err error
	if ws != "" {
		err = h.live.SwitchSession(ws, id)
		if err != nil && pathsEqual(ws, curWS) {
			err = h.live.Resume(id)
		}
	} else {
		err = h.live.Resume(id)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNil(h.live.Sessions()), "current": h.currentSessionFile(),
	})
}

func (h *webHost) afterSessionChange() {
	h.mu.Lock()
	h.tokPerSec = 0
	h.mu.Unlock()
	h.syncRoundsFromSession()
	h.publish(webEvent{"reset", map[string]any{}})
	h.pushState()
}

func (h *webHost) handleResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.Resume(req.ID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleNew(w http.ResponseWriter, r *http.Request) {
	if err := h.live.NewSession(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	sameWS := req.Workspace == "" || pathsEqual(req.Workspace, curWS)
	if req.ID == "" || (sameWS && req.ID == h.currentSessionFile()) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不能删除当前正在使用的会话"})
		return
	}
	var (
		deleted []string
		err     error
	)
	if sameWS {
		deleted, err = h.live.DeleteSessions([]string{req.ID})
	} else {
		st := session.NewStore(h.homeDir(), req.Workspace)
		deleted, err = st.DeleteSessions([]string{req.ID})
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": nonNil(deleted)})
}

func (h *webHost) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	recent, _ := h.live.RecentWorkspaces(20)
	children, _ := h.live.WorkspaceChildren()
	writeJSON(w, http.StatusOK, map[string]any{
		"current": h.live.WorkspaceInfo(), "recent": nonNil(recent), "children": nonNil(children),
	})
}

func (h *webHost) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "路径为空"})
		return
	}
	if err := h.live.SwitchWorkspace(strings.TrimSpace(req.Path)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workspace": h.live.WorkspaceInfo()})
}

func (h *webHost) handleUndo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		N int `json:"n"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.N <= 0 {
		req.N = 1
	}
	h.ensureRoundsSynced()
	before := len(h.snapshotCoreHistory())
	n, err := h.live.Undo(req.N)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	// Undo 会在 History 末尾追加一条合成提示，把它挂到最近一个参与上下文的轮次上，保留各轮勾选状态。
	if after := h.snapshotCoreHistory(); len(after) > before {
		extra := after[before:]
		h.mu.Lock()
		attached := false
		for i := len(h.rounds) - 1; i >= 0; i-- {
			if h.rounds[i].AssistantInContext {
				h.rounds[i].AssistantMsgs = append(h.rounds[i].AssistantMsgs, extra...)
				attached = true
				break
			}
			if h.rounds[i].UserInContext {
				h.rounds[i].UserMsgs = append(h.rounds[i].UserMsgs, extra...)
				attached = true
				break
			}
		}
		if !attached {
			h.baseMsgs = append(h.baseMsgs, extra...)
		}
		h.mu.Unlock()
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"files": n})
}

func (h *webHost) handleCompact(w http.ResponseWriter, r *http.Request) {
	h.ensureRoundsSynced()
	h.applyRoundsToSession()
	before, after, changed, summarized := h.live.Compact(r.Context())
	if changed {
		h.syncRoundsFromSession()
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{
		"before": before, "after": after, "changed": changed, "summarized": summarized,
	})
}

func (h *webHost) handleMCP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server  string `json:"server"`
		Enabled bool   `json:"enabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.MCPSetEnabled(req.Server, req.Enabled); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(h.live.MCPStatuses())})
}

func (h *webHost) handleExport(w http.ResponseWriter, r *http.Request) {
	recs, err := h.live.ExportRecords()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if len(recs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "当前会话为空，没有可导出的内容"})
		return
	}
	ms := h.live.ModelStatus()
	ws := h.live.WorkspaceInfo()
	now := time.Now()
	md := tui.RenderExportMarkdown(recs, tui.ExportMeta{
		Workspace:  ws.Root,
		Model:      ms.Model,
		Mode:       h.live.Mode(),
		SessionID:  firstNonEmpty(h.currentSessionFile(), h.live.SessionID()),
		ExportedAt: now,
	})
	name := "happy-export-" + now.Format("20060102-150405") + ".md"
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, md)
}

func (h *webHost) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, webUploadMax)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "上传失败（单次上限 64 MiB）: " + err.Error()})
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "没有文件"})
		return
	}
	dir, err := os.MkdirTemp("", "happy-web-upload-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	var paths []string
	var results []tui.UploadResult
	for i, fh := range files {
		name := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		if name == "." || name == "/" || name == "" {
			name = "upload-" + strconv.Itoa(i)
		}
		if fh.Size > webUploadFileMax {
			results = append(results, tui.UploadResult{Name: name, Size: fh.Size, Err: "超过单文件 20 MiB 上限"})
			continue
		}
		sub := filepath.Join(dir, strconv.Itoa(i))
		if err := os.MkdirAll(sub, 0o700); err != nil {
			results = append(results, tui.UploadResult{Name: name, Err: err.Error()})
			continue
		}
		dst := filepath.Join(sub, name)
		if err := saveUploaded(fh.Open, dst); err != nil {
			results = append(results, tui.UploadResult{Name: name, Err: err.Error()})
			continue
		}
		paths = append(paths, dst)
	}
	if len(paths) > 0 {
		h.ensureRoundsSynced()
		before := len(h.snapshotCoreHistory())
		results = append(results, h.live.UploadAttachments(paths)...)
		if after := h.snapshotCoreHistory(); len(after) > before {
			h.mu.Lock()
			h.pendingAttachMsgs = append(h.pendingAttachMsgs, after[before:]...)
			h.mu.Unlock()
		}
	}
	out := make([]map[string]any, 0, len(results))
	for _, res := range results {
		out = append(out, map[string]any{
			"name": res.Name, "kind": res.Kind, "size": res.Size,
			"injected": res.Injected, "error": res.Err,
		})
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func saveUploaded[F io.ReadCloser](open func() (F, error), dst string) error {
	src, err := open()
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(src, webUploadFileMax+1)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ───────────────────────── 工具函数 ─────────────────────────

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误: " + err.Error()})
		return false
	}
	return true
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func isPortLiteral(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	p, err := strconv.Atoi(s)
	return err == nil && p >= 0 && p <= 65535
}

func parseWebPort(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 0 || p > 65535 {
		return 0, fmt.Errorf("--web 只接受端口号（0~65535），例如 --web=7788；收到 %q", s)
	}
	return p, nil
}

func (h *webHost) Serve(ctx context.Context, port int, openBrowserFlag bool) error {
	h.baseCtx = ctx
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("无法监听 127.0.0.1:%d: %w", port, err)
	}
	url := "http://" + ln.Addr().String() + "/"
	srv := &http.Server{Handler: h.handler(), ReadHeaderTimeout: 10 * time.Second}

	fmt.Fprintf(os.Stderr, "\n  happy Web 已启动\n\n     %s\n\n  在浏览器中打开上面的链接即可使用。Ctrl+C 取消当前任务，连按两次退出。\n\n", url)
	if openBrowserFlag {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(os.Stderr, "  （自动打开浏览器失败：%v，请手动复制链接）\n", err)
		}
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
	case <-h.quit:
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	h.Shutdown()
	_ = h.live.CancelTurn()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	return nil
}
