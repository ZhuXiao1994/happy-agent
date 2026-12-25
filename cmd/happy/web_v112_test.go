package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/tui"
)

func doWebJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7788"+path, &buf)
	req.Host = "127.0.0.1:7788"
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://127.0.0.1:7788")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebRolesEndpoints(t *testing.T) {
	wh := newWebTestHost(t)
	roles := map[string]config.RoleConfig{}
	wh.live.rolesGet = func() map[string]config.RoleConfig {
		out := map[string]config.RoleConfig{}
		for k, v := range roles {
			out[k] = v
		}
		return out
	}
	wh.live.rolesSet = func(role string, rc config.RoleConfig) error {
		switch role {
		case "explore", "summarizer", "judge":
		default:
			return fmt.Errorf("未知角色 %q", role)
		}
		if rc.Thinking != "" && core.NormalizeThinkingLevel(rc.Thinking) == "" {
			return fmt.Errorf("无效思考深度 %q", rc.Thinking)
		}
		if rc.Provider == "" && rc.Model == "" && rc.Thinking == "" {
			delete(roles, role)
			return nil
		}
		roles[role] = rc
		return nil
	}
	handler := wh.handler()

	// POST 合法角色
	rec := doWebJSON(t, handler, http.MethodPost, "/api/roles", map[string]any{
		"role": "judge", "provider": "demo", "model": "gpt-judge", "thinking": "high",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/roles status=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET 回读
	rec = doWebJSON(t, handler, http.MethodGet, "/api/roles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/roles status=%d", rec.Code)
	}
	var got struct {
		Roles map[string]struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
			Thinking string `json:"thinking"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if j := got.Roles["judge"]; j.Provider != "demo" || j.Model != "gpt-judge" || j.Thinking != "high" {
		t.Fatalf("judge role mismatch: %+v", j)
	}

	// 非法思考档应 400
	rec = doWebJSON(t, handler, http.MethodPost, "/api/roles", map[string]any{
		"role": "judge", "thinking": "turbo-ultra",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 thinking 应返回 400，实际 %d", rec.Code)
	}

	// 重置 judge
	rec = doWebJSON(t, handler, http.MethodPost, "/api/roles", map[string]any{
		"role": "judge", "provider": "", "model": "", "thinking": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reset judge status=%d", rec.Code)
	}
	if _, exists := roles["judge"]; exists {
		t.Fatalf("reset 后 judge 应被清除")
	}
}

func TestWebProviderPricingEndpoints(t *testing.T) {
	wh := newWebTestHost(t)
	provs := map[string]tui.ProviderEntry{
		"demo": {
			Name: "demo", Model: "gpt-test", BaseURL: "https://api.example.com",
			HasKey: true, Current: true, PriceInPerM: 0.28, PriceOutPerM: 0.42, PriceCacheReadPerM: 0.028,
		},
	}
	wh.live.providerList = func() []tui.ProviderEntry {
		out := make([]tui.ProviderEntry, 0, len(provs))
		for _, v := range provs {
			out = append(out, v)
		}
		return out
	}
	wh.live.providerAdd = func(e tui.ProviderEntry) error {
		provs[e.Name] = e
		return nil
	}
	wh.live.providerUpdate = func(name string, e tui.ProviderEntry) error {
		cur := provs[name]
		if e.Model != "" {
			cur.Model = e.Model
		}
		if e.PricesExplicit {
			cur.PriceInPerM = e.PriceInPerM
			cur.PriceOutPerM = e.PriceOutPerM
			cur.PriceCacheReadPerM = e.PriceCacheReadPerM
		}
		provs[name] = cur
		return nil
	}
	handler := wh.handler()

	// 负数单价应被拒绝
	rec := doWebJSON(t, handler, http.MethodPost, "/api/providers/add", map[string]any{
		"name": "bad", "baseURL": "https://x/v1", "model": "m", "priceInPerM": -1.5,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("负数单价应返回 400，实际 %d", rec.Code)
	}

	// 新增带费率的供应商
	rec = doWebJSON(t, handler, http.MethodPost, "/api/providers/add", map[string]any{
		"name": "pro", "baseURL": "https://pro/v1", "model": "pro-1",
		"priceInPerM": 2.5, "priceOutPerM": 10.0, "priceCacheReadPerM": 0.25,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("add status=%d body=%s", rec.Code, rec.Body.String())
	}
	if p := provs["pro"]; p.PriceInPerM != 2.5 || p.PriceOutPerM != 10.0 || p.PriceCacheReadPerM != 0.25 {
		t.Fatalf("added pricing mismatch: %+v", p)
	}

	// 更新其它字段时不传 price 字段 → 不清零既有费率
	rec = doWebJSON(t, handler, http.MethodPost, "/api/providers/update", map[string]any{
		"name": "pro", "model": "pro-2",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update model status=%d", rec.Code)
	}
	if p := provs["pro"]; p.PriceInPerM != 2.5 || p.Model != "pro-2" {
		t.Fatalf("未传费率时不应清空旧费率: %+v", p)
	}

	// 显式传 0 → 清零费率
	rec = doWebJSON(t, handler, http.MethodPost, "/api/providers/update", map[string]any{
		"name": "pro", "priceInPerM": 0, "priceOutPerM": 0, "priceCacheReadPerM": 0,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear price status=%d", rec.Code)
	}
	if p := provs["pro"]; p.PriceInPerM != 0 || p.PriceOutPerM != 0 {
		t.Fatalf("显式传 0 应清零费率: %+v", p)
	}
}

func TestWebUsageEndpointAndLoopCheck(t *testing.T) {
	wh := newWebTestHost(t)
	ledger := core.NewUsageLedger()
	_ = ledger.Record(core.UsageRecord{
		Stage:           core.RoleMain,
		Provider:        "flash",
		Model:           "deepseek-flash",
		InputTokens:     1_000_000,
		OutputTokens:    500_000,
		CacheReadTokens: 400_000,
		UsageStatus:     core.UsageKnown,
	}, core.ModelPricing{InputPerMillion: 0.28, OutputPerMillion: 0.42, CacheReadPerMillion: 0.028, Known: true})
	_ = ledger.Record(core.UsageRecord{
		Stage:        core.RoleJudge,
		Provider:     "unpriced",
		Model:        "judge-1",
		InputTokens:  10_000,
		OutputTokens: 2_000,
		UsageStatus:  core.UsageKnown,
		ErrorClass:   core.ErrInfra,
	}, core.ModelPricing{Known: false})
	wh.live.usageSummary = func() core.TaskUsageSummary { return ledger.TaskSummary("") }
	handler := wh.handler()

	// 设置 loop 校验命令
	rec := doWebJSON(t, handler, http.MethodPost, "/api/mode", map[string]any{
		"mode": "loop", "loopRounds": 5, "loopCheck": "go test ./...",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mode status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 检查 /api/state 包含 loopCheck 与 usage
	rec = doWebJSON(t, handler, http.MethodGet, "/api/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state status=%d", rec.Code)
	}
	var st webState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != "loop" || st.LoopRounds != 5 || st.LoopCheck != "go test ./..." {
		t.Fatalf("state loop config mismatch: mode=%s rounds=%d check=%q", st.Mode, st.LoopRounds, st.LoopCheck)
	}
	if st.Usage.Calls != 2 || st.Usage.UnknownCostCalls != 1 || st.Usage.InfraErrors != 1 {
		t.Fatalf("state usage mismatch: %+v", st.Usage)
	}

	// 检查 /api/usage
	rec = doWebJSON(t, handler, http.MethodGet, "/api/usage", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/usage status=%d", rec.Code)
	}
	var sum core.TaskUsageSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.ByStage[core.RoleMain].Calls != 1 || sum.ByStage[core.RoleJudge].Calls != 1 {
		t.Fatalf("usage by_stage mismatch: %+v", sum.ByStage)
	}
	if sum.ActualCostUSD <= 0 {
		t.Fatalf("expected positive confirmed cost, got %v", sum.ActualCostUSD)
	}

	// 清空 loopCheck
	rec = doWebJSON(t, handler, http.MethodPost, "/api/mode", map[string]any{
		"loopCheck": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear loopCheck status=%d", rec.Code)
	}
	if got := wh.live.LoopCheckCmd(); got != "" {
		t.Fatalf("expected empty loopCheck, got %q", got)
	}
	// 清空后 /api/state 必须显式下发 "loopCheck":""（不得因 omitempty 漏发导致前端残留旧值）
	rec = doWebJSON(t, handler, http.MethodGet, "/api/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state after clear status=%d", rec.Code)
	}
	var rawState map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawState); err != nil {
		t.Fatal(err)
	}
	v, exists := rawState["loopCheck"]
	if !exists || v != "" {
		t.Fatalf("清空后 /api/state 必须显式包含 loopCheck=\"\"，实际 exists=%v val=%v", exists, v)
	}
}
