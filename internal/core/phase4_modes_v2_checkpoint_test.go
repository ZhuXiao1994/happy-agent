package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPhase4_ModeV2PresetExpansionAndOrthogonalOverrides 验证：
// 1. 五个旧预设严格按 plan §5.2 展开为底层正交维度，Boundary 绝不自动扩大；
// 2. 支持高级组合（如 read-only + iterate(judge)、ask + iterate(check)）。
func TestPhase4_ModeV2PresetExpansionAndOrthogonalOverrides(t *testing.T) {
	cases := []struct {
		preset   string
		boundary string
		hasCheck bool
		wantPerm PermissionLevel
		wantWF   WorkflowKind
		wantVer  VerifierKind
	}{
		{"plan", "workspace", false, PermReadOnly, WorkflowPlan, VerifierNone},
		{"default", "workspace", false, PermAsk, WorkflowOnce, VerifierNone},
		{"yolo", "workspace", false, PermAuto, WorkflowOnce, VerifierNone},
		{"goal", "workspace", false, PermAuto, WorkflowIterate, VerifierSelf},
		{"goal", "workspace", true, PermAuto, WorkflowIterate, VerifierCheck},
		{"loop", "workspace", false, PermAuto, WorkflowIterate, VerifierJudge},
		{"loop", "global", true, PermAuto, WorkflowIterate, VerifierCheckJudge},
	}
	for _, tc := range cases {
		p, err := ExpandModePreset(tc.preset, tc.boundary, tc.hasCheck)
		if err != nil {
			t.Fatalf("ExpandModePreset(%q) 失败: %v", tc.preset, err)
		}
		if p.Permission != tc.wantPerm || p.Workflow != tc.wantWF || p.Verifier != tc.wantVer || p.Boundary != tc.boundary {
			t.Fatalf("预设 %q 展开不符: got=%+v", tc.preset, p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("Validate 失败: %v", err)
		}
	}

	// 高级组合：read-only + iterate(judge)
	p, err := ExpandModePreset("loop", "workspace", false)
	if err != nil {
		t.Fatal(err)
	}
	roLoop, err := p.WithPermissionOverride(PermReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if roLoop.Permission != PermReadOnly || roLoop.Workflow != WorkflowIterate || roLoop.Verifier != VerifierJudge || roLoop.Boundary != "workspace" {
		t.Fatalf("高级组合 read-only+loop 异常: %+v", roLoop)
	}
}

// TestPhase4_CheckPlusJudgeRerunsCheckAfterCodeChangeAndReplaysHistory 验证：
// 1. check+judge 下首次 check 失败直接反馈给打磨阶段；
// 2. Judge 提出修改且改了代码后，下一轮重新运行 check，确保最终代码版本与验证通过版本一致；
// 3. Judge 可使用受限只读工具查验文件（禁止写工具）、看到上一版对比段落，并完整保留审稿历史供回放。
func TestPhase4_CheckPlusJudgeRerunsCheckAfterCodeChangeAndReplaysHistory(t *testing.T) {
	checkCalls := 0
	codeFixed := false

	mainModel := &scriptedModel{replies: []scriptedReply{
		// 初稿：写出有 bug 的代码
		{
			text:      "写入初稿",
			toolCalls: []ToolCall{{ID: "e1", Name: "Edit", Args: json.RawMessage(`{"path":"calc.go","old_string":"v0","new_string":"v1_buggy"}`)}},
			inTok:     50, outTok: 20,
		},
		{text: "初稿完成 v1", inTok: 30, outTok: 15},
		// 第 1 轮 check 失败后：打磨修复 bug
		{
			text:      "修复 bug",
			toolCalls: []ToolCall{{ID: "e2", Name: "Edit", Args: json.RawMessage(`{"path":"calc.go","old_string":"v1_buggy","new_string":"v2_fixed"}`)}},
			inTok:     50, outTok: 20,
		},
		{text: "已修复 bug v2", inTok: 30, outTok: 15},
	}}

	var judgeReqs []ModelRequest
	judgeModel := &roleMockModel{
		provider: "judge-prov", model: "judge-v1",
		handler: func(call int, req ModelRequest) []ModelDelta {
			judgeReqs = append(judgeReqs, req)
			if call == 1 {
				// Judge 先调用只读 Read 核查 calc.go（也尝试调用 Write 验证被拒）
				return []ModelDelta{
					{ToolIndex: 0, ToolID: "jr1", ToolName: "Read", ToolArgs: `{"path":"calc.go"}`},
					{ToolIndex: 1, ToolID: "jw1", ToolName: "Write", ToolArgs: `{"path":"calc.go","content":"hack"}`},
					{HasUsage: true, UsageIn: 40, UsageOut: 15},
					{Stop: "tool_calls"},
				}
			}
			return []ModelDelta{
				{Text: "<loop_review>\nverdict: PASS\nsummary: 核查代码且程序验证通过\n</loop_review>"},
				{HasUsage: true, UsageIn: 40, UsageOut: 15},
				{Stop: "stop"},
			}
		},
	}

	readCalledByJudge := false
	writeCalledByJudge := false
	criticTools := noopTools{
		specs: []ToolSpec{{Name: "Read"}, {Name: "Write"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			if name == "Read" {
				readCalledByJudge = true
				return ToolOutcome{Content: "package main // v2_fixed", Summary: "Read calc.go"}, true
			}
			if name == "Write" {
				writeCalledByJudge = true
			}
			return ToolOutcome{Content: "ok"}, true
		},
	}

	mainTools := noopTools{
		specs: []ToolSpec{{Name: "Edit"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			if strings.Contains(string(args), "v2_fixed") {
				codeFixed = true
			}
			return ToolOutcome{Content: "edited calc.go", Summary: "Edit 完成"}, true
		},
	}

	sess := NewSession(LoopConfig{
		Model:                mainModel,
		Tools:                mainTools,
		JudgeModel:           judgeModel,
		JudgeReasoningEffort: "high",
		MaxTurns:             5,
	})

	res, refined := sess.RunLoopRefine(context.Background(), "修复 calc.go", LoopRefineConfig{
		MaxRounds: 3,
		Check:     &CheckSpec{Command: "go test ./..."},
		CheckRunner: func(ctx context.Context, spec CheckSpec) CheckResult {
			checkCalls++
			if !codeFixed {
				return CheckResult{Command: spec.Command, ExitCode: 1, Passed: false, Output: "FAIL: TestCalc"}
			}
			return CheckResult{Command: spec.Command, ExitCode: 0, Passed: true, Output: "ok calc 0.01s PASS"}
		},
		CriticTools: criticTools,
	})

	if res.VerifyStatus != VerifyPass || refined != 1 {
		t.Fatalf("期望 VerifyPass 且优化 1 轮，实得 verify=%q refined=%d", res.VerifyStatus, refined)
	}
	if checkCalls != 2 {
		t.Fatalf("代码修改后必须重跑 check（共 2 次），实得 %d 次", checkCalls)
	}
	if !readCalledByJudge {
		t.Fatal("Judge 应能调用受限只读工具 Read 核查真实代码")
	}
	if writeCalledByJudge {
		t.Fatal("Judge 绝不能执行写工具 Write")
	}
	// 对比审稿：第 2 轮送给 Judge 的请求应包含上一版候选对比段落
	if len(judgeReqs) == 0 || !strings.Contains(judgeReqs[0].Messages[0].Text, "上一版候选") {
		t.Fatalf("第 2 轮应包含对比审稿段落，实得: %+v", judgeReqs)
	}
	// 审稿历史回放：第 1 轮 check 失败(FAIL) + 第 2 轮 PASS，且终版绑定同一代码版本
	hist := sess.ReviewHistory()
	if len(hist) != 2 || hist[0].VerifyStatus != VerifyFail || hist[1].VerifyStatus != VerifyPass {
		t.Fatalf("审稿历史回放异常: %+v", hist)
	}
	if hist[1].CheckCodeVersion != hist[1].CandidateVersion {
		t.Fatalf("最终验证代码版本(%s) 与候选版本(%s) 必须一致", hist[1].CheckCodeVersion, hist[1].CandidateVersion)
	}
}

// TestPhase4_InterruptAndResumeAcrossFourStages 覆盖阶段四终极验收标准：
// 模拟任务在【等待模型 / 写文件 / 运行验证 / 审稿】四个阶段中断后恢复：
//   - 不把未完成工作记作完成；
//   - 不重复已完成的不可逆写操作；
//   - 不因重启丢失预算消耗或判据；
//   - 恢复时校验工作区磁盘真实字节（外部篡改立刻报错，未漂移时最终磁盘字节与验证版本完全一致）。
func TestPhase4_InterruptAndResumeAcrossFourStages(t *testing.T) {
	ws := t.TempDir()
	targetFile := filepath.Join(ws, "app.go")
	if err := os.WriteFile(targetFile, []byte("package app\n// v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cpPath := filepath.Join(t.TempDir(), "task.checkpoint.json")

	prof, err := ExpandModePreset("loop", "workspace", true)
	if err != nil {
		t.Fatal(err)
	}

	// 统计不可逆写操作次数（验证中断在 running_check / judging 后恢复时绝不重复写入！）
	writeCount := 0
	diskTools := noopTools{
		specs: []ToolSpec{{Name: "Write"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			writeCount++
			var a struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(args, &a)
			_ = os.WriteFile(filepath.Join(ws, a.Path), []byte(a.Content), 0o644)
			return ToolOutcome{Content: "wrote " + a.Path, Summary: "Write 完成"}, true
		},
	}

	// --- 场景 A：等待模型阶段中断 → 不得标为 completed/PASS ---
	ctx1, cancel1 := context.WithCancel(context.Background())
	modelA := &scriptedModel{replies: []scriptedReply{{waitCtx: true, onCall: func() { cancel1() }}}}
	sA := NewSession(LoopConfig{Model: modelA, Tools: diskTools, SessionID: "t-resume"})
	resA, cpA, err := sA.RunResumableTask(ctx1, ResumableTaskConfig{
		TaskID: "t-resume", Profile: prof, UserPrompt: "更新 app.go 到 v1",
		Objective: "app.go 为 v1 且测试通过", Check: &CheckSpec{Command: "go test ./..."},
		MaxRounds: 2, WorkspaceRoot: ws, TrackedFiles: []string{"app.go"}, CheckpointPath: cpPath,
	})
	if err != nil {
		t.Fatalf("等待模型阶段中断不应返回系统错误: %v", err)
	}
	if resA.Reason != "canceled" || resA.VerifyStatus == VerifyPass || cpA.Stage == StageCompleted {
		t.Fatalf("等待模型中断不得标为完成或 PASS: res=%+v cp.Stage=%q", resA, cpA.Stage)
	}

	// --- 场景 B：写文件完成后、进入 running_check 时中断 ---
	ctx2, cancel2 := context.WithCancel(context.Background())
	modelB := &scriptedModel{replies: []scriptedReply{
		{
			text:      "写入 v1",
			toolCalls: []ToolCall{{ID: "w1", Name: "Write", Args: json.RawMessage(`{"path":"app.go","content":"package app\n// v1\n"}`)}},
			inTok:     50000, outTok: 10000,
		},
		{text: "已写入 app.go v1", inTok: 50000, outTok: 10000},
	}}
	ctB := &CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.0} // 花掉 $0.2 + $0.1 = $0.30
	sB := NewSession(LoopConfig{Model: modelB, Tools: diskTools, Cost: ctB, SessionID: "t-resume"})
	loadedA, err := LoadCheckpoint(cpPath)
	if err != nil {
		t.Fatalf("LoadCheckpoint 失败: %v", err)
	}
	resB, cpB, err := sB.RunResumableTask(ctx2, ResumableTaskConfig{
		TaskID: "t-resume", Profile: prof, WorkspaceRoot: ws, TrackedFiles: []string{"app.go"},
		CheckpointPath: cpPath, ResumeFrom: &loadedA,
		OnStagePersist: func(stage TaskStage, cp DurableCheckpoint) {
			if stage == StageRunningCheck {
				cancel2() // 在运行验证阶段前模拟中断
			}
		},
	})
	if err != nil {
		t.Fatalf("running_check 中断出错: %v", err)
	}
	if resB.Reason != "canceled" || cpB.VerifyStatus == VerifyPass || writeCount != 1 {
		t.Fatalf("期望在 running_check 中断且写 1 次: res=%+v writeCount=%d", resB, writeCount)
	}

	// --- 场景 C：验证重启期间若工作区被外部篡改，恢复必须拒绝静默继续 ---
	if err := os.WriteFile(targetFile, []byte("package app\n// TAMPERED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loadedB, err := LoadCheckpoint(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	sDrift := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: diskTools, SessionID: "t-resume"})
	_, _, driftErr := sDrift.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "t-resume", Profile: prof, WorkspaceRoot: ws, TrackedFiles: []string{"app.go"},
		ResumeFrom: &loadedB,
	})
	var wde *WorkspaceDriftError
	if !errors.As(driftErr, &wde) {
		t.Fatalf("工作区被外部修改后恢复必须返回 WorkspaceDriftError，实得: %v", driftErr)
	}
	// 还原为真实磁盘内容 v1，继续正常恢复
	if err := os.WriteFile(targetFile, []byte("package app\n// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// --- 场景 D：从 running_check 恢复 → 进入 judging 时再次中断（验证不重复写文件且预算继承） ---
	ctx3, cancel3 := context.WithCancel(context.Background())
	ctC := &CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.0}
	sC := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: diskTools, Cost: ctC, SessionID: "t-resume"})
	resC, cpC, err := sC.RunResumableTask(ctx3, ResumableTaskConfig{
		TaskID: "t-resume", Profile: prof, WorkspaceRoot: ws, TrackedFiles: []string{"app.go"},
		CheckpointPath: cpPath, ResumeFrom: &loadedB,
		CheckRunner: func(ctx context.Context, spec CheckSpec) CheckResult {
			return CheckResult{Command: spec.Command, ExitCode: 0, Passed: true, Output: "PASS"}
		},
		OnStagePersist: func(stage TaskStage, cp DurableCheckpoint) {
			if stage == StageJudging {
				cancel3() // 审稿阶段中断
			}
		},
	})
	if err != nil {
		t.Fatalf("judging 中断出错: %v", err)
	}
	if resC.Reason != "canceled" || writeCount != 1 {
		t.Fatalf("从 running_check 恢复不应重复写文件(writeCount=%d)，实得 res=%+v", writeCount, resC)
	}
	if ctC.Cost() < 0.29 {
		t.Fatalf("重启恢复丢失了之前已消费预算($0.30)，实得 $%.4f", ctC.Cost())
	}
	if cpC.Objective != "app.go 为 v1 且测试通过" {
		t.Fatalf("重启恢复丢失了目标判据: %q", cpC.Objective)
	}

	// --- 场景 E：从 judging 恢复并最终完成 PASS，校验磁盘字节与验证哈希完全一致 ---
	loadedC, err := LoadCheckpoint(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	judgeFinal := &roleMockModel{
		provider: "judge", model: "judge-pro",
		handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{Text: "<loop_review>\nverdict: PASS\nsummary: 恢复后验证通过\ncriteria:\n- R1: PASS\n</loop_review>"},
				{HasUsage: true, UsageIn: 1000, UsageOut: 200},
				{Stop: "stop"},
			}
		},
	}
	sFinal := NewSession(LoopConfig{
		Model: &scriptedModel{}, JudgeModel: judgeFinal, Tools: diskTools,
		Cost: &CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.0}, SessionID: "t-resume",
	})
	resFinal, cpFinal, err := sFinal.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "t-resume", Profile: prof, WorkspaceRoot: ws, TrackedFiles: []string{"app.go"},
		CheckpointPath: cpPath, ResumeFrom: &loadedC,
		CheckRunner: func(ctx context.Context, spec CheckSpec) CheckResult {
			return CheckResult{Command: spec.Command, ExitCode: 0, Passed: true, Output: "PASS"}
		},
	})
	if err != nil {
		t.Fatalf("最终恢复失败: %v", err)
	}
	if resFinal.Reason != "completed" || resFinal.VerifyStatus != VerifyPass {
		t.Fatalf("期望最终 completed/PASS，实得 %+v", resFinal)
	}
	if writeCount != 1 {
		t.Fatalf("全流程恢复后写文件次数应严格为 1（不重复不可逆操作），实得 %d", writeCount)
	}
	if err := VerifyWorkspaceHashes(ws, cpFinal.WorkspaceHashes); err != nil {
		t.Fatalf("最终工作区磁盘字节应与验证通过检查点完全一致，实得: %v", err)
	}
}
