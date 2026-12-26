package main

// perm.Approver 的 Web 实现与待审批队列处理。

import (
	"context"
	"net/http"
	"strconv"

	"happy-agent/internal/perm"
)

type webApproval struct {
	ID  string
	Req perm.ApprovalRequest
	ch  chan perm.Choice
}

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
		"mustApprove":  pa.Req.MustApprove,
		"canAlwaysDir": !pa.Req.MustApprove && pa.Req.Tool != "Bash",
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
