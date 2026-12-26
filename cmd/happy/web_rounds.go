package main

// 轮次级上下文管理、发起/结束一轮对话，以及历史、压缩、撤销与导出接口。

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/tui"
)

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
	h.turnInputTokens = 0
	h.turnCacheRead = 0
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
		turnIn := h.turnInputTokens
		turnCache := h.turnCacheRead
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
			"verifyStatus":       string(res.VerifyStatus),
			"turns":              res.TurnsRun,
			"in":                 res.InputTokens,
			"out":                res.OutputTokens,
			"ms":                 wall.Milliseconds(),
			"tokPerSec":          tps,
		}
		if turnIn > 0 {
			d["cacheRead"] = turnCache
			d["cacheHitPct"] = core.CacheHitPercent(turnIn, turnCache)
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

// ───────────────────────── HTTP 处理器 ─────────────────────────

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
