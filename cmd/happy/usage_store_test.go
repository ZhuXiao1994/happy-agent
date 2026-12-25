package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

func TestSessionUsageIsolationAndPersistence(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}

	ledger := core.NewUsageLedger()
	pricing := core.ModelPricing{InputPerMillion: 1.0, OutputPerMillion: 2.0, Known: true}

	wA, err := st.NewSession(ws, "m-a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wA.Close() }()

	live := &liveSession{
		store:       st,
		wsRoot:      ws,
		writer:      wA,
		usageLedger: ledger,
	}

	// 会话 A 产生 2 次调用并落盘
	_ = ledger.Record(core.UsageRecord{Stage: core.RoleMain, Model: "m-a", InputTokens: 1000, OutputTokens: 500, UsageStatus: core.UsageKnown}, pricing)
	_ = ledger.Record(core.UsageRecord{Stage: core.RoleJudge, Model: "m-j", InputTokens: 2000, OutputTokens: 300, UsageStatus: core.UsageKnown}, pricing)
	live.persistUsageLedger()

	if got := live.UsageSummary(); got.Calls != 2 || got.InputTokens != 3000 {
		t.Fatalf("session A summary mismatch: %+v", got)
	}

	// 新开会话 B：内存账本归零，不影响磁盘上的会话 A
	if err := live.NewSession(); err != nil {
		t.Fatal(err)
	}
	if got := live.UsageSummary(); got.Calls != 0 {
		t.Fatalf("after NewSession expected 0 calls, got %d", got.Calls)
	}

	wB, err := st.NewSession(ws, "m-b")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wB.Close() }()
	live.SetWriter(wB)
	_ = ledger.Record(core.UsageRecord{Stage: core.RoleMain, Model: "m-b", InputTokens: 500, OutputTokens: 100, UsageStatus: core.UsageKnown}, pricing)
	live.persistUsageLedger()

	if got := live.UsageSummary(); got.Calls != 1 || got.InputTokens != 500 {
		t.Fatalf("session B summary mismatch: %+v", got)
	}

	// 切回会话 A：准确恢复会话 A 的 2 次调用，不混入会活 B
	live.loadUsageLedgerFor(st.Dir, wA.ID())
	if got := live.UsageSummary(); got.Calls != 2 || got.InputTokens != 3000 || got.ByStage[core.RoleJudge].Calls != 1 {
		t.Fatalf("reloaded session A mismatch: %+v", got)
	}

	// 切换到没有 .usage.json 的历史会话：归零而不是残留 A 的数据
	live.loadUsageLedgerFor(st.Dir, "nonexistent-old-session")
	if got := live.UsageSummary(); got.Calls != 0 {
		t.Fatalf("missing usage file should reset ledger, got %+v", got)
	}
}

func TestAggregateUsageByScopeAndNoDoubleCount(t *testing.T) {
	home := t.TempDir()
	ws1 := filepath.Join(home, "ws1")
	ws2 := filepath.Join(home, "ws2")
	st1 := session.NewStore(home, ws1)
	st2 := session.NewStore(home, ws2)
	if err := st1.Ensure(ws1); err != nil {
		t.Fatal(err)
	}
	if err := st2.Ensure(ws2); err != nil {
		t.Fatal(err)
	}

	loc := time.Local
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, loc)
	todayTime := time.Date(2026, 12, 26, 9, 30, 0, 0, loc)
	monthTime := time.Date(2026, 12, 10, 11, 0, 0, 0, loc)
	prevMonthTime := time.Date(2026, 11, 20, 11, 0, 0, 0, loc)
	pricing := core.ModelPricing{InputPerMillion: 1.0, OutputPerMillion: 2.0, Known: true}

	// 会话 1（当前活跃，同时已落盘）：今日 1 次调用 -> 内存+磁盘不得重复计数
	lActive := core.NewUsageLedger()
	_ = lActive.Record(core.UsageRecord{
		Stage: core.RoleMain, Model: "m1", InputTokens: 1_000_000, OutputTokens: 0,
		UsageStatus: core.UsageKnown, RecordedAt: todayTime,
	}, pricing)
	if err := saveSessionUsage(st1.Dir, "s-active", lActive); err != nil {
		t.Fatal(err)
	}
	activePath := usageLedgerPath(st1.Dir, "s-active")

	// 会话 2（项目 1 另一条对话）：今日 1 次调用
	lOtherToday := core.NewUsageLedger()
	_ = lOtherToday.Record(core.UsageRecord{
		Stage: core.RoleExplore, Model: "m2", InputTokens: 1_000_000, OutputTokens: 0,
		UsageStatus: core.UsageKnown, RecordedAt: todayTime.Add(time.Hour),
	}, pricing)
	if err := saveSessionUsage(st1.Dir, "s-today-2", lOtherToday); err != nil {
		t.Fatal(err)
	}

	// 会话 3（项目 2 历史对话）：本月较早 1 次 + 上月 1 次
	lMonth := core.NewUsageLedger()
	_ = lMonth.Record(core.UsageRecord{
		Stage: core.RoleJudge, Model: "m3", InputTokens: 1_000_000, OutputTokens: 0,
		UsageStatus: core.UsageKnown, RecordedAt: monthTime,
	}, pricing)
	_ = lMonth.Record(core.UsageRecord{
		Stage: core.RoleMain, Model: "m3", InputTokens: 1_000_000, OutputTokens: 0,
		UsageStatus: core.UsageKnown, RecordedAt: prevMonthTime,
	}, pricing)
	if err := saveSessionUsage(st2.Dir, "s-month-3", lMonth); err != nil {
		t.Fatal(err)
	}

	// 1) session 维度：只算活跃会话（1 次，$1.0）
	sSum, sCnt := aggregateUsageByScope(home, activePath, lActive.Records(), "session", now)
	if sSum.Calls != 1 || sCnt != 1 || sSum.ActualCostUSD != 1.0 {
		t.Fatalf("session scope mismatch: sum=%+v cnt=%d", sSum, sCnt)
	}

	// 2) today 维度：活跃会话(1) + 另一条今日会话(1) = 2 次，$2.0，且不重复计活跃会话
	tSum, tCnt := aggregateUsageByScope(home, activePath, lActive.Records(), "today", now)
	if tSum.Calls != 2 || tCnt != 2 || tSum.ActualCostUSD != 2.0 {
		t.Fatalf("today scope mismatch: sum=%+v cnt=%d", tSum, tCnt)
	}

	// 3) month 维度：今日 2 条 + 本月较早 1 条 = 3 次，$3.0（排除上月记录）
	mSum, mCnt := aggregateUsageByScope(home, activePath, lActive.Records(), "month", now)
	if mSum.Calls != 3 || mCnt != 3 || mSum.ActualCostUSD != 3.0 {
		t.Fatalf("month scope mismatch: sum=%+v cnt=%d", mSum, mCnt)
	}
}

func TestWebUsageScopeQueryParam(t *testing.T) {
	wh := newWebTestHost(t)
	pricing := core.ModelPricing{InputPerMillion: 1.0, OutputPerMillion: 1.0, Known: true}
	ledger := core.NewUsageLedger()
	_ = ledger.Record(core.UsageRecord{
		Stage: core.RoleMain, Model: "m1", InputTokens: 1_000_000,
		UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	wh.live.usageLedger = ledger

	// 同项目再落一条今日历史会话的 .usage.json
	other := core.NewUsageLedger()
	_ = other.Record(core.UsageRecord{
		Stage: core.RoleJudge, Model: "m2", InputTokens: 1_000_000,
		UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	if err := saveSessionUsage(wh.live.store.Dir, "s-other-today", other); err != nil {
		t.Fatal(err)
	}

	handler := wh.handler()

	// scope=session 只看当前对话（1 次）
	rec := doWebJSON(t, handler, http.MethodGet, "/api/usage?scope=session", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/usage?scope=session status=%d", rec.Code)
	}
	var resp struct {
		core.TaskUsageSummary
		Scope         string `json:"scope"`
		SessionsCount int    `json:"sessions_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Scope != "session" || resp.Calls != 1 || resp.SessionsCount != 1 {
		t.Fatalf("session scope resp mismatch: %+v", resp)
	}

	// scope=today 跨会话汇总（2 次，2 个对话）
	rec = doWebJSON(t, handler, http.MethodGet, "/api/usage?scope=today", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/usage?scope=today status=%d", rec.Code)
	}
	resp = struct {
		core.TaskUsageSummary
		Scope         string `json:"scope"`
		SessionsCount int    `json:"sessions_count"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Scope != "today" || resp.Calls != 2 || resp.SessionsCount != 2 {
		t.Fatalf("today scope resp mismatch: %+v", resp)
	}
}
