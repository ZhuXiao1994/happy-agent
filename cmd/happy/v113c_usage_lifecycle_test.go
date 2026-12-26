package main

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// TestV113C_UsageLifecycleClearRestartSwitchAndTrashSidecars 验收 V113-I04 全部生命周期场景：
//  1. 两个会话产生消费 → 清空其中一个（/clear）→ 会话展示归零，但今日/本月历史消费不撤销、不双计；
//  2. 模拟崩溃前已确认调用（未调用 persistUsageLedger）仍已落盘到独立账单；
//  3. 重启/切换会话后核对会话展示与今日/月度汇总一致；
//  4. 软删除/恢复/彻底清理回收站同步处理 .evidence.json / .usage.json / .checkpoint.json，无孤儿文件；
//  5. 保存或读取损坏/失败必须暴露错误（UsageError / persist_error），不得静默显示 0。
func TestV113C_UsageLifecycleClearRestartSwitchAndTrashSidecars(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}

	pricing := core.ModelPricing{InputPerMillion: 1.0, OutputPerMillion: 2.0, Known: true}
	ul := core.NewUsageLedger()

	wA, err := st.NewSession(ws, "m-a")
	if err != nil {
		t.Fatal(err)
	}
	live := &liveSession{
		store:       st,
		wsRoot:      ws,
		writer:      wA,
		usageLedger: ul,
	}
	live.attachBillingHook(home)

	// 会话 A 产生 $1.00 消费并落盘（OnRecord 立即写 billing，persistUsageLedger 写 .usage.json）
	_ = ul.Record(core.UsageRecord{
		SessionID: wA.ID(), TaskID: wA.ID(), Stage: core.RoleMain, Model: "m-a",
		InputTokens: 1_000_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	live.persistUsageLedger()
	if err := live.UsageError(); err != nil {
		t.Fatalf("unexpected usage error on session A: %v", err)
	}
	// 同时写入旁侧 evidence 与 checkpoint 文件以验证生命周期
	evPathA := filepath.Join(st.Dir, "sessions", wA.ID()+".evidence.json")
	if err := os.WriteFile(evPathA, []byte(`{"spec":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 切到新会话 B 产生 $2.00 消费（其中 $0.50 模拟崩溃前已确认但尚未调用 persistUsageLedger）
	if err := live.NewSession(); err != nil {
		t.Fatal(err)
	}
	wB, err := st.NewSession(ws, "m-b")
	if err != nil {
		t.Fatal(err)
	}
	live.SetWriter(wB)
	_ = ul.Record(core.UsageRecord{
		SessionID: wB.ID(), TaskID: wB.ID(), Stage: core.RoleMain, Model: "m-b",
		InputTokens: 1_500_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	live.persistUsageLedger()
	_ = ul.Record(core.UsageRecord{
		SessionID: wB.ID(), TaskID: wB.ID(), Stage: core.RoleJudge, Model: "m-j",
		InputTokens: 500_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	// 故意不调 persistUsageLedger，模拟刚确认一条 Judge 调用进程即崩溃！

	// 切回会话 A 并执行 /clear：A 的对话展示应归零，但今日/本月真实消费必须保留 A($1.00) + B($2.00) = $3.00！
	_ = wB.Close()
	entryA, err := st.FindByPrefix(wA.ID())
	if err != nil {
		t.Fatal(err)
	}
	wAReopen, err := st.OpenSession(*entryA)
	if err != nil {
		t.Fatal(err)
	}
	live.SetWriter(wAReopen)
	live.loadUsageLedgerFor(st.Dir, wA.ID())
	if err := live.ClearSession(); err != nil {
		t.Fatalf("ClearSession A failed: %v", err)
	}
	if got := live.UsageSummary(); got.Calls != 0 || got.ActualCostUSD != 0 {
		t.Fatalf("after /clear, session A display must be 0, got %+v", got)
	}
	if _, err := os.Stat(evPathA); !os.IsNotExist(err) {
		t.Fatalf("/clear should remove stale .evidence.json for session A")
	}

	// 核对今日 & 本月汇总：必须仍为 $3.00（3 次调用，2 个会话），绝不撤销已发生消费、绝不双计！
	todaySum, todayCnt, todayErr := live.UsageSummaryByScopeWithErr(home, "today")
	if todayErr != nil {
		t.Fatalf("unexpected today agg error: %v", todayErr)
	}
	if todaySum.Calls != 3 || todayCnt != 2 || math.Abs(todaySum.ActualCostUSD-3.0) > 1e-9 {
		t.Fatalf("after /clear A + crash-safe B, want today calls=3 sessions=2 cost=$3.00; got %+v sessions=%d", todaySum, todayCnt)
	}
	monthSum, monthCnt, monthErr := live.UsageSummaryByScopeWithErr(home, "month")
	if monthErr != nil || monthSum.Calls != 3 || monthCnt != 2 || math.Abs(monthSum.ActualCostUSD-3.0) > 1e-9 {
		t.Fatalf("month rollup mismatch: sum=%+v cnt=%d err=%v", monthSum, monthCnt, monthErr)
	}
	_ = wAReopen.Close()

	// 模拟进程重启并切回会话 B：会话展示恢复 B 已落盘记录，今日/本月仍为 $3.00
	restarted := &liveSession{store: st, wsRoot: ws, usageLedger: core.NewUsageLedger()}
	restarted.attachBillingHook(home)
	restarted.loadUsageLedgerFor(st.Dir, wB.ID())
	if got := restarted.UsageSummary(); got.Calls != 1 || math.Abs(got.ActualCostUSD-1.5) > 1e-9 {
		t.Fatalf("restarted session B display mismatch: %+v", got)
	}
	reToday, reCnt, reErr := restarted.UsageSummaryByScopeWithErr(home, "today")
	if reErr != nil || reToday.Calls != 3 || reCnt != 2 || math.Abs(reToday.ActualCostUSD-3.0) > 1e-9 {
		t.Fatalf("restarted today rollup mismatch (should include crash-confirmed call without double count): %+v cnt=%d err=%v",
			reToday, reCnt, reErr)
	}

	// 验证回收站生命周期：旁侧文件随 .jsonl 一并移入回收站、恢复、彻底清理（零孤儿文件），且不撤销 billing 消费
	evPathB := filepath.Join(st.Dir, "sessions", wB.ID()+".evidence.json")
	cpPathB := filepath.Join(st.Dir, "sessions", wB.ID()+".checkpoint.json")
	usagePathB := usageLedgerPath(st.Dir, wB.ID())
	_ = os.WriteFile(evPathB, []byte(`{"spec":{}}`), 0o600)
	_ = os.WriteFile(cpPathB, []byte(`{"task_id":"b"}`), 0o600)

	if _, err := st.DeleteSessions([]string{wB.ID()}); err != nil {
		t.Fatalf("soft delete B failed: %v", err)
	}
	for _, p := range []string{evPathB, cpPathB, usagePathB} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("soft delete left orphan sidecar file: %s", p)
		}
	}
	if _, err := st.RestoreTrash([]string{wB.ID()}); err != nil {
		t.Fatalf("restore B failed: %v", err)
	}
	for _, p := range []string{evPathB, cpPathB, usagePathB} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("restore did not restore sidecar file %s: %v", p, err)
		}
	}
	if _, err := st.DeleteSessions([]string{wB.ID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PurgeTrash([]string{wB.ID()}); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []string{wB.ID() + ".evidence.json", wB.ID() + ".checkpoint.json", wB.ID() + ".usage.json"} {
		if _, err := os.Stat(filepath.Join(st.Dir, "trash", sc)); !os.IsNotExist(err) {
			t.Fatalf("purge trash left orphan sidecar in trash: %s", sc)
		}
	}
	// 删除/彻底清理会话 B 后，历史消费账单依然保留 $3.00
	afterPurge, _, pErr := restarted.UsageSummaryByScopeWithErr(home, "today")
	if pErr != nil || math.Abs(afterPurge.ActualCostUSD-3.0) > 1e-9 {
		t.Fatalf("purging session must not revoke already-incurred today spend: sum=%+v err=%v", afterPurge, pErr)
	}

	// 验证保存失败与损坏文件必须被发现，不得静默为 0
	badID := "corrupt-sess"
	if err := os.WriteFile(usageLedgerPath(st.Dir, badID), []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted.loadUsageLedgerFor(st.Dir, badID)
	if err := restarted.UsageError(); err == nil {
		t.Fatal("loading corrupt .usage.json must set UsageError, not silently display 0")
	}

	// 通过 Web /api/usage 验证 persist_error 字段暴露
	h := newWebHost(restarted)
	rec := doWebJSON(t, h.handler(), http.MethodGet, "/api/usage?scope=session", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/usage status=%d", rec.Code)
	}
	var apiResp struct {
		PersistError string `json:"persist_error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &apiResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(apiResp.PersistError, "读取会话用量失败") {
		t.Fatalf("Web /api/usage must expose persist_error on corrupt usage file, got %q", apiResp.PersistError)
	}

	// 制造 saveSessionUsage 写入失败（将目标路径占为目录）→ 必须记录 UsageError
	wFail, err := st.NewSession(ws, "m-fail")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wFail.Close() }()
	restarted.SetWriter(wFail)
	restarted.usageLedger.Reset()
	_ = restarted.usageLedger.Record(core.UsageRecord{
		SessionID: wFail.ID(), Stage: core.RoleMain, Model: "m-fail", InputTokens: 100, UsageStatus: core.UsageKnown,
	}, pricing)
	if err := os.MkdirAll(usageLedgerPath(st.Dir, wFail.ID()), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted.persistUsageLedger()
	if err := restarted.UsageError(); err == nil || !strings.Contains(err.Error(), "保存会话用量失败") {
		t.Fatalf("saveSessionUsage failure must be surfaced in UsageError, got %v", err)
	}
}
