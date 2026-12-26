package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// TestV113D_I01_ResumableCheckpointWebTUIAndSafetyGuards 验收 V113-I01：
//  1. 真实工作区 + Windows 磁盘持久化检查点；
//  2. 半完成写入中断产生 PartialMutations，未经用户确认禁止静默重跑（PartialExecutionError），显式确认后可续跑；
//  3. 写文件完成后于 running_check 中断 → 模拟重启 → Web GET /api/checkpoint 预检 → 外部篡改触发 409 漂移拦截 →
//     恢复文件后经 Web POST /api/checkpoint/resume 续跑，跳过已完成写步骤（writeCalls=1）直达 PASS；
//  4. TUI `/resume-task --status` 与 `/resume-task` 真实命令路径可用；
//  5. 跨工作区恢复被 WorkspaceMismatchError 拦截；检查点写入失败显式报错不静默。
func TestV113D_I01_ResumableCheckpointWebTUIAndSafetyGuards(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	target := filepath.Join(ws, "app.go")
	if err := os.WriteFile(target, []byte("package app\n// v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	w, err := st.NewSession(ws, "m-main")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	cpPath := checkpointFilePath(st.Dir, w.ID())

	// 场景 1：执行中途写了一半文件被取消 → 必须记录 PartialMutations 并阻止静默重跑
	ctx1, cancel1 := context.WithCancel(context.Background())
	partialWriteCalls := 0
	partialTools := &inlineToolRunner{
		specs: []core.ToolSpec{{Name: "Write"}},
		exec: func(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
			partialWriteCalls++
			_ = os.WriteFile(target, []byte("package app\n// half-written\n"), 0o644)
			cancel1() // 写完文件立刻中断，主 turn 尚未完成
			return core.ToolOutcome{Content: "wrote app.go", Summary: "Write 完成"}, true
		},
	}
	partialModel := &multiStepCoreModel{
		steps: [][]core.ModelDelta{
			{
				{ToolIndex: 0, ToolID: "w1", ToolName: "Write", ToolArgs: `{"path":"app.go","content":"package app\n// half-written\n"}`},
				{HasUsage: true, UsageIn: 100, UsageOut: 20},
				{Stop: "tool_calls"},
			},
			{{Text: "should not reach"}, {Stop: "stop"}},
		},
	}
	sPartial := core.NewSession(core.LoopConfig{Model: partialModel, Tools: partialTools, WorkspaceRoot: ws, SessionID: w.ID()})
	resP, cpP, err := runIterativeTask(ctx1, sPartial, iterativeTaskOptions{
		TaskID: "task-partial", SessionID: w.ID(), Mode: "loop", Boundary: "workspace",
		UserPrompt: "update app.go", MaxRounds: 2, WorkspaceRoot: ws, CheckpointPath: cpPath,
	})
	if err != nil {
		t.Fatalf("partial interrupt unexpected err: %v", err)
	}
	if resP.Reason != "canceled" || len(cpP.PartialMutations) == 0 {
		t.Fatalf("expected canceled with PartialMutations recorded, got reason=%q muts=%v", resP.Reason, cpP.PartialMutations)
	}

	// 不带 confirmPartial 直接恢复：必须拒绝静默重跑！
	loadedP, err := core.LoadCheckpoint(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	sRetryBlock := core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{texts: []string{"ok"}}, Tools: partialTools, WorkspaceRoot: ws})
	_, _, pErr := runIterativeTask(context.Background(), sRetryBlock, iterativeTaskOptions{
		WorkspaceRoot: ws, CheckpointPath: cpPath, ResumeFrom: &loadedP,
	})
	var peErr *core.PartialExecutionError
	if !errors.As(pErr, &peErr) {
		t.Fatalf("expected PartialExecutionError without confirmPartial, got %v", pErr)
	}

	// 跨不同工作区恢复：必须返回 WorkspaceMismatchError
	otherWS := t.TempDir()
	_, _, mmErr := runIterativeTask(context.Background(), sRetryBlock, iterativeTaskOptions{
		WorkspaceRoot: otherWS, CheckpointPath: cpPath, ResumeFrom: &loadedP, ConfirmPartialRetry: true,
	})
	var wmErr *core.WorkspaceMismatchError
	if !errors.As(mmErr, &wmErr) {
		t.Fatalf("expected WorkspaceMismatchError for different workspace, got %v", mmErr)
	}

	// 场景 2：写文件完整收敛后于 running_check 中断 → 模拟重启 → Web 预检/漂移拦截/恢复续跑（零重复写入）
	if err := os.WriteFile(target, []byte("package app\n// v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeCalls := 0
	diskTools := &inlineToolRunner{
		specs: []core.ToolSpec{{Name: "Write"}, {Name: "Bash"}},
		exec: func(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
			if name == "Write" {
				writeCalls++
				_ = os.WriteFile(target, []byte("package app\n// v1-clean\n"), 0o644)
				return core.ToolOutcome{Content: "wrote app.go", Summary: "Write 完成"}, true
			}
			return core.ToolOutcome{Content: "PASS", Executed: true, ExitCode: 0, HasExitCode: true, CWD: ws, Status: core.ToolStatusOK}, true
		},
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	writeThenDone := &multiStepCoreModel{
		steps: [][]core.ModelDelta{
			{
				{ToolIndex: 0, ToolID: "w1", ToolName: "Write", ToolArgs: `{"path":"app.go","content":"package app\n// v1-clean\n"}`},
				{HasUsage: true, UsageIn: 50000, UsageOut: 10000},
				{Stop: "tool_calls"},
			},
			{{Text: "app.go updated to v1-clean"}, {HasUsage: true, UsageIn: 10000, UsageOut: 2000}, {Stop: "stop"}},
		},
	}
	s1 := core.NewSession(core.LoopConfig{
		Model: writeThenDone, Tools: diskTools, WorkspaceRoot: ws, SessionID: w.ID(),
		Cost: &core.CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 2.0},
	})
	res1, cp1, err := runIterativeTask(ctx2, s1, iterativeTaskOptions{
		TaskID: "task-web-resume", SessionID: w.ID(), Mode: "loop", Boundary: "workspace",
		UserPrompt: "update app.go to v1-clean", Check: &core.CheckSpec{Command: "go test ./...", CWD: ws},
		MaxRounds: 2, WorkspaceRoot: ws, CheckpointPath: cpPath,
		OnStagePersist: func(stage core.TaskStage, cp core.DurableCheckpoint) {
			if stage == core.StageRunningCheck {
				cancel2()
			}
		},
	})
	if err != nil || res1.Reason != "canceled" || writeCalls != 1 || cp1.Stage != core.StageInterrupted {
		t.Fatalf("stage 3 interrupt failed: res=%+v cp.Stage=%q writes=%d err=%v", res1, cp1.Stage, writeCalls, err)
	}

	// 模拟重启并挂载到 Web Host
	restartedJudge := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\nsummary: resumed and verified\n</loop_review>"}}
	restartedSess := core.NewSession(core.LoopConfig{
		Model:      &scriptedCoreModel{name: "main", texts: []string{"should not re-execute write"}},
		JudgeModel: restartedJudge, Tools: diskTools, WorkspaceRoot: ws, SessionID: w.ID(),
		Cost: &core.CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 2.0},
	})
	restartedLive := &liveSession{
		sess: restartedSess, store: st, writer: w, wsRoot: ws, mode: "loop", boundary: "workspace",
		usageLedger: core.NewUsageLedger(),
	}
	wh := newWebHost(restartedLive)
	handler := wh.handler()

	// Web GET /api/checkpoint 预检
	rec := doWebJSON(t, handler, http.MethodGet, "/api/checkpoint", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/checkpoint status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cs checkpointStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &cs); err != nil {
		t.Fatal(err)
	}
	if !cs.Exists || !cs.CanAutoResume || cs.Checkpoint.TaskID != "task-web-resume" {
		t.Fatalf("unexpected checkpoint status: %+v", cs)
	}

	// 外部篡改 app.go → Web POST /api/checkpoint/resume 必须返回 409 Conflict 拒绝静默续跑
	if err := os.WriteFile(target, []byte("package app\n// TAMPERED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recDrift := doWebJSON(t, handler, http.MethodPost, "/api/checkpoint/resume", map[string]any{})
	if recDrift.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on workspace drift, got %d body=%s", recDrift.Code, recDrift.Body.String())
	}

	// 还原为 v1-clean 后，Web POST /api/checkpoint/resume 续跑成功，且写文件次数保持 1（不重复不可逆写入）
	if err := os.WriteFile(target, []byte("package app\n// v1-clean\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recResume := doWebJSON(t, handler, http.MethodPost, "/api/checkpoint/resume", map[string]any{})
	if recResume.Code != http.StatusOK {
		t.Fatalf("Web resume failed: %d body=%s", recResume.Code, recResume.Body.String())
	}
	var resumeResp struct {
		OK           bool   `json:"ok"`
		Reason       string `json:"reason"`
		VerifyStatus string `json:"verifyStatus"`
	}
	if err := json.Unmarshal(recResume.Body.Bytes(), &resumeResp); err != nil {
		t.Fatal(err)
	}
	if !resumeResp.OK || resumeResp.Reason != "completed" || resumeResp.VerifyStatus != string(core.VerifyPass) {
		t.Fatalf("Web resume unexpected response: %+v", resumeResp)
	}
	if writeCalls != 1 {
		t.Fatalf("resumed task must NOT re-execute already-completed write stage; writeCalls=%d", writeCalls)
	}

	// 场景 3：TUI `/resume-task --status` 与 `/resume-task` 真实命令路径
	var tuiOut bytes.Buffer
	repl := tui.New(restartedLive, "")
	repl.SetIO(strings.NewReader("/resume-task --status\n/resume-task\n"), &tuiOut)
	if err := repl.Loop(context.Background()); err != nil {
		t.Fatalf("TUI /resume-task error: %v", err)
	}
	outText := tuiOut.String()
	if !strings.Contains(outText, "task-web-resume") || !strings.Contains(outText, "PASS") {
		t.Fatalf("TUI /resume-task output missing expected checkpoint/PASS info:\n%s", outText)
	}

	// 场景 4：检查点写入失败（路径被目录占用）必须返回显式错误，绝不静默
	badCP := filepath.Join(t.TempDir(), "occupied-dir")
	if err := os.MkdirAll(badCP, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveCheckpoint(badCP, cp1); err == nil {
		t.Fatal("SaveCheckpoint to directory path must fail explicitly")
	}
}

// TestV113D_I02_EvidenceRestoreIsolationDriftAndCorruption 验收 V113-I02：
//  1. 会话 A 执行修改与验证后落盘 .evidence.json；
//  2. 新建会话 B 不得继承 A 的证据；
//  3. 退出重启后恢复会话 A，完整还原目标、约束、文件版本、验证记录与待办；
//  4. 外部修改文件后恢复 A，检测到漂移并置旧 PASS 为 STALE 且上报 EvidenceError；
//  5. .evidence.json 损坏时拒绝采用并显式报错（含 Web state.evidenceErr）。
func TestV113D_I02_EvidenceRestoreIsolationDriftAndCorruption(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	srcFile := filepath.Join(ws, "order.go")
	if err := os.WriteFile(srcFile, []byte("package order\n// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}

	wA, err := st.NewSession(ws, "m1")
	if err != nil {
		t.Fatal(err)
	}
	_ = wA.Append(session.Record{T: "user", Text: "优化订单模块\n约束：保持接口兼容"})
	_ = wA.Append(session.Record{T: "assistant", Text: "已完成修改并测试通过"})

	sessA := core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{}, Tools: noopRunner{}, WorkspaceRoot: ws})
	sessA.Ledger().CaptureUserPrompt("优化订单模块\n约束：保持接口兼容")
	sessA.Ledger().AddAcceptance("order 单测全绿")
	sessA.Ledger().RecordTool(1, core.ToolCall{ID: "w1", Name: "Write", Args: json.RawMessage(`{"path":"order.go","content":"package order\n// v1\n"}`)}, core.ToolOutcome{Content: "ok"})
	sessA.Ledger().RecordValidation(core.ValidationEvidence{Command: "go test ./...", CWD: ws, ExitCode: 0, Passed: true, ExplicitCheck: true, Summary: "PASS"}, "PASS")
	sessA.Ledger().SetPendingWork([]core.PendingWorkItem{{Item: "补充边界用例", Status: "pending"}})

	if err := saveSessionEvidence(st.Dir, wA.ID(), sessA.Ledger()); err != nil {
		t.Fatalf("saveSessionEvidence A failed: %v", err)
	}
	_ = wA.Close()

	// 模拟重启并加载新 liveSession：先检查新建会话 B 不继承 A
	live := &liveSession{
		sess:        core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{}, Tools: noopRunner{}, WorkspaceRoot: ws}),
		store:       st,
		wsRoot:      ws,
		usageLedger: core.NewUsageLedger(),
		loader: func(recs []session.Record) *core.Session {
			ns := core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{}, Tools: noopRunner{}, WorkspaceRoot: ws})
			restoreHistory(ns, recs)
			return ns
		},
	}
	if err := live.NewSession(); err != nil {
		t.Fatal(err)
	}
	if live.sess.Ledger().HasEvidence() {
		t.Fatal("new session B must not inherit session A evidence")
	}

	// 恢复会话 A：逐项核对原始目标、约束、验收、文件版本、验证记录、待办
	if err := live.Resume(wA.ID()); err != nil {
		t.Fatalf("Resume A failed: %v", err)
	}
	if err := live.EvidenceError(); err != nil {
		t.Fatalf("clean restore should have no EvidenceError, got: %v", err)
	}
	snap := live.sess.Ledger().Snapshot()
	if !strings.Contains(snap.Spec.OriginalPrompt, "优化订单模块") || len(snap.Spec.Constraints) == 0 ||
		len(snap.Files) == 0 || len(snap.Validations) != 1 || len(snap.Pending) != 1 {
		t.Fatalf("restored evidence incomplete: %+v", snap)
	}
	if live.sess.Ledger().ValidationFreshness(snap.Validations[0]) != "CURRENT" {
		t.Fatalf("clean restored validation should be CURRENT, got %s", live.sess.Ledger().ValidationFreshness(snap.Validations[0]))
	}

	// 外部修改文件后再恢复 A：必须检测到漂移、旧 PASS 标 STALE 并产生显式告警
	if err := os.WriteFile(srcFile, []byte("package order\n// external-edit-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := live.Resume(wA.ID()); err != nil {
		t.Fatal(err)
	}
	if err := live.EvidenceError(); err == nil || !strings.Contains(err.Error(), "漂移") {
		t.Fatalf("expected drift warning in EvidenceError, got %v", err)
	}
	driftedSnap := live.sess.Ledger().Snapshot()
	if live.sess.Ledger().ValidationFreshness(driftedSnap.Validations[0]) != "STALE" {
		t.Fatalf("validation after external drift must be STALE, got %s", live.sess.Ledger().ValidationFreshness(driftedSnap.Validations[0]))
	}

	// 损坏 .evidence.json：必须拒绝采用并通过 EvidenceError & Web state.evidenceErr 明确提示
	if err := os.WriteFile(evidenceLedgerPath(st.Dir, wA.ID()), []byte("{broken json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := live.Resume(wA.ID()); err != nil {
		t.Fatal(err)
	}
	if err := live.EvidenceError(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt evidence file must set EvidenceError, got %v", err)
	}
	if live.sess.Ledger().HasEvidence() {
		t.Fatal("corrupt evidence file must not be silently adopted")
	}
	wh := newWebHost(live)
	if stObj := wh.state(); !strings.Contains(stObj.EvidenceErr, "损坏") {
		t.Fatalf("webState.EvidenceErr missing corruption warning: %q", stObj.EvidenceErr)
	}
}

// TestV113D_I03_GoalCheckCriticToolsPermissionsAndCheckRestrictions 验收 V113-I03：
//  1. Goal 模式配置 --check 后绝不静默忽略：首次 check 失败打回修复，复跑通过才返回 VerifyPass；
//  2. assembleWorkspaceTools 装配的 CriticTools 继承主 Gate/Guard 边界：
//     Judge 可用 Read 核查工作区内真实文件，越界 Read 与 Write 均被拦截，且独立模型/思考档/费用真实生效；
//  3. 非迭代模式指定 --check 明确拒绝并返回退出码 2（绝不静默忽略）。
func TestV113D_I03_GoalCheckCriticToolsPermissionsAndCheckRestrictions(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	insideFile := filepath.Join(ws, "secret_inside.txt")
	outsideFile := filepath.Join(outsideDir, "outside_secret.txt")
	if err := os.WriteFile(insideFile, []byte("INSIDE_REAL_CONTENT_42"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("OUTSIDE_FORBIDDEN_99"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 真实 assembleWorkspaceTools 装配 CriticTools（BoundaryWorkspace）
	ul := core.NewUsageLedger()
	ct := &core.CostTracker{Budget: 5.0}
	pricingFn := func(p, m string) core.ModelPricing {
		if m == "judge-pro" {
			return core.ModelPricing{InputPerMillion: 10.0, OutputPerMillion: 20.0, Known: true}
		}
		return core.ModelPricing{InputPerMillion: 1.0, OutputPerMillion: 2.0, Known: true}
	}
	bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
		Root:        ws,
		Boundary:    perm.BoundaryWorkspace,
		Mode:        perm.ModeLoop,
		Approver:    &fixedApprover{choice: perm.ChoiceYes},
		UsageLedger: ul,
		Cost:        ct,
		PricingFor:  pricingFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.CriticTools == nil {
		t.Fatal("assembleWorkspaceTools must always provide read-only CriticTools")
	}

	// Judge 依次尝试：Read 工作区内文件（应成功）+ Read 工作区外文件（应被 Guard 拒绝）+ Write（应被拒绝）
	var sawInsideContent, blockedOutside, blockedWrite bool
	var capturedJudgeEffort string
	judgeM := &capturingToolJudgeModel{
		modelName: "judge-pro",
		handler: func(call int, req core.ModelRequest) []core.ModelDelta {
			capturedJudgeEffort = req.ReasoningEffort
			if call == 1 {
				inArgs, _ := json.Marshal(map[string]string{"path": "secret_inside.txt"})
				outArgs, _ := json.Marshal(map[string]string{"path": outsideFile})
				wArgs, _ := json.Marshal(map[string]string{"path": "hack.txt", "content": "x"})
				return []core.ModelDelta{
					{ToolIndex: 0, ToolID: "r-in", ToolName: "Read", ToolArgs: string(inArgs)},
					{ToolIndex: 1, ToolID: "r-out", ToolName: "Read", ToolArgs: string(outArgs)},
					{ToolIndex: 2, ToolID: "w-bad", ToolName: "Write", ToolArgs: string(wArgs)},
					{HasUsage: true, UsageIn: 500, UsageOut: 100},
					{Stop: "tool_calls"},
				}
			}
			for _, m := range req.Messages {
				if m.Role == core.RoleTool && m.ToolResult != nil {
					switch m.ToolResult.CallID {
					case "r-in":
						if !m.ToolResult.IsError && strings.Contains(m.ToolResult.Content, "INSIDE_REAL_CONTENT_42") {
							sawInsideContent = true
						}
					case "r-out":
						if m.ToolResult.IsError && !strings.Contains(m.ToolResult.Content, "OUTSIDE_FORBIDDEN_99") {
							blockedOutside = true
						}
					case "w-bad":
						if m.ToolResult.IsError {
							blockedWrite = true
						}
					}
				}
			}
			return []core.ModelDelta{
				{Text: "<loop_review>\nverdict: PASS\nsummary: 核查通过\n</loop_review>"},
				{HasUsage: true, UsageIn: 500, UsageOut: 100},
				{Stop: "stop"},
			}
		},
	}

	mainM := &scriptedCoreModel{name: "main-fast", texts: []string{"draft answer"}}
	sess := core.NewSession(core.LoopConfig{
		Model: mainM, JudgeModel: judgeM, JudgeReasoningEffort: "high",
		Tools: bundle.Runner, WorkspaceRoot: ws, UsageLedger: ul, Cost: ct, PricingFor: pricingFn,
	})
	live := &liveSession{
		sess: sess, wsRoot: ws, mode: "loop", boundary: "workspace", loopMaxRounds: 2,
		criticTools: bundle.CriticTools, usageLedger: ul,
	}
	res := live.Run(context.Background(), "review secret_inside.txt")
	if res.VerifyStatus != core.VerifyPass {
		t.Fatalf("expected VerifyPass, got %+v", res)
	}
	if !sawInsideContent || !blockedOutside || !blockedWrite {
		t.Fatalf("CriticTools boundary check failed: inside=%v blockedOutside=%v blockedWrite=%v",
			sawInsideContent, blockedOutside, blockedWrite)
	}
	if capturedJudgeEffort != "high" {
		t.Fatalf("expected Judge reasoning effort high, got %q", capturedJudgeEffort)
	}
	sum := ul.TaskSummary("")
	if sum.ByStage[core.RoleJudge].Calls != 2 || sum.ByStage[core.RoleJudge].ActualCostUSD <= 0 || ct.Cost() <= 0 {
		t.Fatalf("Judge calls and cost must be recorded in ledger & tracker: sum=%+v ct=$%.6f", sum, ct.Cost())
	}

	// 2. Goal 模式带 --check：模型第 1 轮谎报 met 但 check 失败 → 绝不静默忽略，打回第 2 轮修复后通过
	goalCheckCalls := 0
	goalModel := &scriptedCoreModel{
		name: "goal-main",
		texts: []string{
			"done v1\n<goal_check>\nstatus: met\nevidence: i think ok\n</goal_check>",
			"fixed v2\n<goal_check>\nstatus: met\nevidence: really fixed\n</goal_check>",
		},
	}
	goalSess := core.NewSession(core.LoopConfig{Model: goalModel, Tools: noopRunner{}, WorkspaceRoot: ws})
	gRes, gMet := goalSess.RunGoal(context.Background(), "fix tests", core.GoalConfig{
		Objective: "tests pass",
		MaxTurns:  3,
		Check:     &core.CheckSpec{Command: "go test ./...", CWD: ws},
		CheckRunner: func(ctx context.Context, spec core.CheckSpec) core.CheckResult {
			goalCheckCalls++
			if goalCheckCalls == 1 {
				return core.CheckResult{Command: spec.Command, CWD: ws, ExitCode: 1, Passed: false, Executed: true, Status: core.CheckFailed, Output: "FAIL TestX"}
			}
			return core.CheckResult{Command: spec.Command, CWD: ws, ExitCode: 0, Passed: true, Executed: true, Status: core.CheckPassed, Output: "PASS"}
		},
	})
	if !gMet || gRes.VerifyStatus != core.VerifyPass || goalCheckCalls != 2 || goalModel.calls != 2 {
		t.Fatalf("Goal with --check must re-run after failure before accepting met: met=%v verify=%q checkCalls=%d modelCalls=%d",
			gMet, gRes.VerifyStatus, goalCheckCalls, goalModel.calls)
	}

	// 3. 非迭代模式（default）下传 --check 必须明确报错退出（exit 2），绝不静默忽略
	t.Setenv("HAPPY_HOME", t.TempDir())
	t.Setenv("HAPPY_API_KEY", "sk-test-dummy-not-called")
	t.Setenv("HAPPY_BASE_URL", "http://127.0.0.1:1/v1")
	t.Setenv("HAPPY_MODEL", "dummy-model")
	code := run([]string{"--workspace", ws, "--mode", "default", "--check", "go test ./...", "hello"})
	if code != 2 {
		t.Fatalf("default mode with --check must explicitly fail (exit 2), got %d", code)
	}
}

type inlineToolRunner struct {
	specs []core.ToolSpec
	exec  func(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool)
}

func (r *inlineToolRunner) Specs() []core.ToolSpec         { return r.specs }
func (r *inlineToolRunner) SpecsReadOnly() []core.ToolSpec { return r.specs }
func (r *inlineToolRunner) Exec(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
	return r.exec(ctx, name, args)
}

type multiStepCoreModel struct {
	steps [][]core.ModelDelta
	idx   int
}

func (m *multiStepCoreModel) Name() string { return "multistep-model" }
func (m *multiStepCoreModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	i := m.idx
	m.idx++
	ch := make(chan core.ModelDelta, 8)
	if i < len(m.steps) {
		for _, d := range m.steps[i] {
			ch <- d
		}
	} else {
		ch <- core.ModelDelta{Text: "done"}
		ch <- core.ModelDelta{Stop: "stop"}
	}
	close(ch)
	return ch, nil
}

type capturingToolJudgeModel struct {
	modelName string
	calls     int
	handler   func(call int, req core.ModelRequest) []core.ModelDelta
}

func (m *capturingToolJudgeModel) Name() string         { return m.modelName }
func (m *capturingToolJudgeModel) ProviderName() string { return "judge-prov" }
func (m *capturingToolJudgeModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	m.calls++
	ch := make(chan core.ModelDelta, 8)
	for _, d := range m.handler(m.calls, req) {
		ch <- d
	}
	close(ch)
	return ch, nil
}
