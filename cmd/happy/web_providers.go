package main

// 供应商与模型缓存、对话参数（mode/think/lang/pojia/boundary）、通知设置与 MCP 开关接口。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/notify"
	"happy-agent/internal/tui"
)

func (h *webHost) handleMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode       string  `json:"mode"`
		LoopRounds int     `json:"loopRounds"`
		LoopFocus  *string `json:"loopFocus"`
		LoopCheck  *string `json:"loopCheck"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Mode != "" {
		if err := validateMode(req.Mode); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h.live.SetMode(req.Mode)
	}
	if req.LoopRounds > 0 {
		h.live.SetLoopRounds(req.LoopRounds)
	}
	if req.LoopFocus != nil {
		h.live.SetLoopFocus(*req.LoopFocus)
	}
	if req.LoopCheck != nil {
		h.live.SetLoopCheckCmd(*req.LoopCheck)
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"mode":          h.live.CanonicalMode(),
		"approval":      string(h.live.ApprovalLevel()),
		"savedApproval": string(h.live.SavedApprovalLevel()),
		"legacyGoal":    h.live.LegacyGoal(),
		"loopRounds":    h.live.LoopRounds(),
		"loopCheck":     h.live.LoopCheckCmd(),
	})
}

func (h *webHost) handleThink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Level string `json:"level"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	level := core.NormalizeThinkingLevel(req.Level)
	if level == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知思考深度"})
		return
	}
	h.live.SetThinking(level)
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

func (h *webHost) isWebNotifySuppressed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients) > 0 && h.webNotifyReady
}

func (h *webHost) handleNotify(w http.ResponseWriter, r *http.Request) {
	var req notify.Settings
	if !readJSON(w, r, &req) {
		return
	}
	if req.Channel != "" && !notify.ValidChannel(req.Channel) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("无效通知通道: %q", req.Channel)})
		return
	}
	if err := h.live.SetNotifySettings(req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notify": h.live.NotifySettings()})
}

func (h *webHost) handleNotifyTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	ch, err := h.live.TestNotify(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "channel": ch, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel": ch})
}

func (h *webHost) handleNotifyClient(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ready bool `json:"ready"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	h.mu.Lock()
	h.webNotifyReady = req.Ready
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ready": req.Ready})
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

func (h *webHost) handleApproval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Approval string `json:"approval"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	lvl, ok := core.ParsePermissionLevel(req.Approval)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知审批策略，可用 ask | auto | read-only"})
		return
	}
	h.live.SetApprovalLevel(lvl)
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"approval":      string(h.live.ApprovalLevel()),
		"savedApproval": string(h.live.SavedApprovalLevel()),
	})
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
		// 绝不把明文 APIKey 推给前端；仅返回环境变量名、HasKey、独立费率与已缓存的模型列表。
		out = append(out, map[string]any{
			"name": p.Name, "model": p.Model, "baseURL": p.BaseURL, "keyEnv": p.KeyEnv,
			"hasKey": p.HasKey, "current": p.Current, "disabled": p.Disabled, "contextSize": p.ContextSize,
			"priceInPerM": p.PriceInPerM, "priceOutPerM": p.PriceOutPerM, "priceCacheReadPerM": p.PriceCacheReadPerM,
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
		Name               string   `json:"name"`
		BaseURL            string   `json:"baseURL"`
		Model              string   `json:"model"`
		APIKey             string   `json:"apiKey"`
		KeyEnv             string   `json:"keyEnv"`
		ContextSize        int      `json:"contextSize"`
		PriceInPerM        float64  `json:"priceInPerM"`
		PriceOutPerM       float64  `json:"priceOutPerM"`
		PriceCacheReadPerM float64  `json:"priceCacheReadPerM"`
		Models             []string `json:"models"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.PriceInPerM < 0 || req.PriceOutPerM < 0 || req.PriceCacheReadPerM < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "模型单价不能为负数"})
		return
	}
	entry := tui.ProviderEntry{
		Name:               strings.TrimSpace(req.Name),
		BaseURL:            strings.TrimSpace(req.BaseURL),
		Model:              strings.TrimSpace(req.Model),
		APIKey:             strings.TrimSpace(req.APIKey),
		KeyEnv:             strings.TrimSpace(req.KeyEnv),
		ContextSize:        req.ContextSize,
		PriceInPerM:        req.PriceInPerM,
		PriceOutPerM:       req.PriceOutPerM,
		PriceCacheReadPerM: req.PriceCacheReadPerM,
		Models:             req.Models,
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
		Name               string   `json:"name"`
		BaseURL            string   `json:"baseURL"`
		Model              string   `json:"model"`
		APIKey             string   `json:"apiKey"`
		KeyEnv             string   `json:"keyEnv"`
		ContextSize        int      `json:"contextSize"`
		PriceInPerM        *float64 `json:"priceInPerM"`
		PriceOutPerM       *float64 `json:"priceOutPerM"`
		PriceCacheReadPerM *float64 `json:"priceCacheReadPerM"`
		Models             []string `json:"models"`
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
	if req.PriceInPerM != nil || req.PriceOutPerM != nil || req.PriceCacheReadPerM != nil {
		var pIn, pOut, pCache float64
		if req.PriceInPerM != nil {
			pIn = *req.PriceInPerM
		}
		if req.PriceOutPerM != nil {
			pOut = *req.PriceOutPerM
		}
		if req.PriceCacheReadPerM != nil {
			pCache = *req.PriceCacheReadPerM
		}
		if pIn < 0 || pOut < 0 || pCache < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "模型单价不能为负数"})
			return
		}
		entry.PriceInPerM = pIn
		entry.PriceOutPerM = pOut
		entry.PriceCacheReadPerM = pCache
		entry.PricesExplicit = true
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

func (h *webHost) handleRoles(w http.ResponseWriter, r *http.Request) {
	roles := h.live.Roles()
	out := map[string]map[string]string{}
	for _, k := range []string{"explore", "summarizer", "judge"} {
		rc := roles[k]
		out[k] = map[string]string{
			"provider": rc.Provider,
			"model":    rc.Model,
			"thinking": rc.Thinking,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": out})
}

func (h *webHost) handleRoleSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role     string `json:"role"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Thinking string `json:"thinking"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	err := h.live.SetRole(req.Role, config.RoleConfig{
		Provider: req.Provider,
		Model:    req.Model,
		Thinking: req.Thinking,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pushState()
	h.handleRoles(w, r)
}

func (h *webHost) handleUsage(w http.ResponseWriter, r *http.Request) {
	scope := normalizeUsageScope(r.URL.Query().Get("scope"))
	sum, sessionsCount, persistErr := h.live.UsageSummaryByScopeWithErr(h.homeDir(), scope)
	errStr := ""
	if persistErr != nil {
		errStr = persistErr.Error()
	}
	writeJSON(w, http.StatusOK, struct {
		core.TaskUsageSummary
		Scope         string `json:"scope"`
		SessionsCount int    `json:"sessions_count"`
		PersistError  string `json:"persist_error,omitempty"`
	}{
		TaskUsageSummary: sum,
		Scope:            scope,
		SessionsCount:    sessionsCount,
		PersistError:     errStr,
	})
}

func (h *webHost) handleCheckpointGet(w http.ResponseWriter, r *http.Request) {
	prefix := strings.TrimSpace(r.URL.Query().Get("prefix"))
	cs, err := h.live.InspectCheckpoint(prefix)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"exists": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

func (h *webHost) handleCheckpointResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Prefix            string   `json:"prefix"`
		AllowDrift        bool     `json:"allowDrift"`
		ConfirmPartial    bool     `json:"confirmPartial"`
		ConfirmCheckRetry bool     `json:"confirmCheckRetry"`
		ReviseObjective   string   `json:"reviseObjective"`
		AddAcceptance     []string `json:"addAcceptance"`
		AddConstraints    []string `json:"addConstraints"`
		RevisionReason    string   `json:"revisionReason"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	res, err := h.live.ResumeTaskWithRevision(h.baseCtx, req.Prefix, req.AllowDrift, req.ConfirmPartial, req.ConfirmCheckRetry, GoalRevisionOptions{
		ReviseObjective: req.ReviseObjective,
		AddAcceptance:   req.AddAcceptance,
		AddConstraints:  req.AddConstraints,
		RevisionReason:  req.RevisionReason,
	})
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":     false,
			"error":  err.Error(),
			"reason": res.Reason,
		})
		return
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"reason":       res.Reason,
		"verifyStatus": string(res.VerifyStatus),
		"final":        res.Final,
	})
}
