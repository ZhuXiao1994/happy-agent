package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// TestV114_ContractPassthroughAndWebRevision 覆盖阶段 B 的 cmd/happy 透传与 Web 修订入口：
// - runIterativeTask 完整透传 Objective / Acceptance / Constraints；
// - POST /api/checkpoint/resume 传入 addAcceptance / addConstraints / revisionReason 后废止旧 PASS 并递增契约版本。
func TestV114_ContractPassthroughAndWebRevision(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatal(err)
	}
	sid := w.ID()
	w.NoteTurn("implement api")
	_ = w.Close()

	cpPath := checkpointFilePath(st.Dir, sid)
	main1 := &scriptedCoreModel{name: "main", texts: []string{"v1 implemented"}}
	judge1 := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\nsummary: v1 ok\ncriteria:\n- R1: PASS\n- R2: PASS\n- C1: PASS\nissues:\n</loop_review>"}}
	sess1 := core.NewSession(core.LoopConfig{
		Model: main1, JudgeModel: judge1, Tools: testNoopTools{}, WorkspaceRoot: ws, SessionID: sid,
	})
	res1, cp1, err := runIterativeTask(context.Background(), sess1, iterativeTaskOptions{
		TaskID:         "task-pass-1",
		SessionID:      sid,
		Mode:           "loop",
		Boundary:       "workspace",
		UserPrompt:     "实现用户管理",
		Objective:      "实现用户管理",
		Acceptance:     []string{"支持分页查询"},
		Constraints:    []string{"不修改现有数据库字段"},
		MaxRounds:      5,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
	})
	if err != nil || res1.VerifyStatus != core.VerifyPass {
		t.Fatalf("initial run failed: err=%v res=%+v", err, res1)
	}
	if cp1.ContractVersion != 1 || cp1.VerifiedContractVersion != 1 || len(cp1.Acceptance) < 2 || len(cp1.Constraints) != 1 {
		t.Fatalf("passthrough missing contract fields: %+v", cp1)
	}

	// 通过 Web POST /api/checkpoint/resume 追加必达项与约束
	wReopen, err := st.OpenSession(session.IndexEntry{ID: sid, File: sid + ".jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	defer wReopen.Close()
	main2 := &scriptedCoreModel{name: "main", texts: []string{"v2 implemented"}}
	judge2 := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\nsummary: v2 ok\ncriteria:\n- R1: PASS\n- R2: PASS\n- R3: PASS\n- C1: PASS\n- C2: PASS\nissues:\n</loop_review>"}}
	sess2 := core.NewSession(core.LoopConfig{
		Model: main2, JudgeModel: judge2, Tools: testNoopTools{}, WorkspaceRoot: ws, SessionID: sid,
	})
	live := &liveSession{
		sess:          sess2,
		store:         st,
		writer:        wReopen,
		wsRoot:        ws,
		mode:          "loop",
		savedApproval: core.PermAuto,
		boundary:      "workspace",
		usageLedger:   core.NewUsageLedger(),
	}
	wh := newWebHost(live)
	rec := doWebJSON(t, wh.handler(), http.MethodPost, "/api/checkpoint/resume", map[string]any{
		"addAcceptance":  []string{"支持按角色过滤"},
		"addConstraints": []string{"兼容旧 URL"},
		"revisionReason": "追加过滤与兼容要求",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/checkpoint/resume status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK           bool   `json:"ok"`
		VerifyStatus string `json:"verifyStatus"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.VerifyStatus != string(core.VerifyPass) {
		t.Fatalf("unexpected web resume resp: %+v", resp)
	}
	if main2.calls != 1 || judge2.calls != 1 {
		t.Fatalf("revision via Web must re-run main and judge, got main=%d judge=%d", main2.calls, judge2.calls)
	}
	cpAfter, err := core.LoadCheckpoint(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	if cpAfter.ContractVersion != 2 || cpAfter.VerifiedContractVersion != 2 || len(cpAfter.GoalRevisions) != 1 || len(cpAfter.Constraints) != 2 {
		t.Fatalf("expected v2 contract persisted after Web revision: %+v", cpAfter)
	}
}
