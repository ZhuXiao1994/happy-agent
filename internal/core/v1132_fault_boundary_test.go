package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestV1132P0_PreToolSaveFailureBoundaries(t *testing.T) {
	t.Run("rename_failure_preserves_existing_checkpoint_and_tmp", func(t *testing.T) {
		dir := t.TempDir()
		cpPath := filepath.Join(dir, "task.json")
		orig := DurableCheckpoint{TaskID: "orig", Stage: StageAwaitingModel, Round: 1, MaxRounds: 2, BestCandidate: "keep-me"}
		if err := SaveCheckpoint(cpPath, orig); err != nil {
			t.Fatal(err)
		}
		origHook := checkpointWriteAtomic
		checkpointWriteAtomic = func(path string, raw []byte) error {
			tmp := path + ".tmp"
			if err := os.WriteFile(tmp, raw, 0o600); err != nil {
				return err
			}
			return errors.New("simulated rename failure")
		}
		defer func() { checkpointWriteAtomic = origHook }()

		next := orig
		next.Round = 2
		next.BestCandidate = "new"
		if err := SaveCheckpoint(cpPath, next); err == nil {
			t.Fatal("expected rename error")
		}
		loaded, err := LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatalf("existing checkpoint corrupted/deleted on rename failure: %v", err)
		}
		if loaded.Round != 1 || loaded.BestCandidate != "keep-me" {
			t.Fatalf("existing checkpoint overwritten: %+v", loaded)
		}
		if _, err := os.Stat(cpPath + ".tmp"); err != nil {
			t.Fatalf("expected .tmp preserved for diagnostics: %v", err)
		}
	})

	t.Run("unwritable_checkpoint_dir_blocks_tool", func(t *testing.T) {
		root := t.TempDir()
		// 用普通文件充当父目录路径，在 Windows 和 Linux 上均确定性触发不可写错误
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		cpPath := filepath.Join(blocker, "task.json")
		prof, _ := ExpandModePreset("goal", "workspace", false)
		model := &scriptedModel{replies: []scriptedReply{
			{toolCalls: []ToolCall{{ID: "c1", Name: "Write", Args: json.RawMessage(`{"path":"m.txt","content":"1"}`)}}},
		}}
		calls := 0
		tools := noopTools{specs: []ToolSpec{{Name: "Write"}}, exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			calls++
			return ToolOutcome{Content: "ok"}, true
		}}
		s := NewSession(LoopConfig{Model: model, Tools: tools, WorkspaceRoot: root})
		res, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "write", CheckpointPath: cpPath,
		})
		if err == nil || calls != 0 {
			t.Fatalf("expected fail-closed with 0 tool calls, calls=%d reason=%s err=%v", calls, res.Reason, err)
		}
	})

	t.Run("disk_full_enospc_on_second_tool_aborts_and_fills_all_tool_results", func(t *testing.T) {
		root := t.TempDir()
		cpPath := filepath.Join(t.TempDir(), "task.json")
		prof, _ := ExpandModePreset("goal", "workspace", false)
		model := &scriptedModel{replies: []scriptedReply{
			{toolCalls: []ToolCall{
				{ID: "t1", Name: "Write", Args: json.RawMessage(`{"path":"a.txt","content":"1"}`)},
				{ID: "t2", Name: "Write", Args: json.RawMessage(`{"path":"b.txt","content":"2"}`)},
				{ID: "t3", Name: "Write", Args: json.RawMessage(`{"path":"c.txt","content":"3"}`)},
			}},
			{text: "should never be called"},
		}}
		var executed []string
		tools := noopTools{specs: []ToolSpec{{Name: "Write"}}, exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			executed = append(executed, string(args))
			return ToolOutcome{Content: "written"}, true
		}}

		origHook := checkpointWriteAtomic
		writeCount := 0
		checkpointWriteAtomic = func(path string, raw []byte) error {
			writeCount++
			if writeCount >= 3 { // 1=awaiting_model, 2=t1 pre-tool, 3=t2 pre-tool -> ENOSPC!
				return syscall.ENOSPC
			}
			return origHook(path, raw)
		}
		defer func() { checkpointWriteAtomic = origHook }()

		s := NewSession(LoopConfig{Model: model, Tools: tools, WorkspaceRoot: root})
		res, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "multi write", CheckpointPath: cpPath,
		})
		if err == nil || !errors.Is(err, syscall.ENOSPC) {
			t.Fatalf("expected ENOSPC error, got %v", err)
		}
		if res.Reason != "checkpoint-persist-failed" || res.VerifyStatus != VerifyUnknown {
			t.Fatalf("expected checkpoint-persist-failed/UNKNOWN, got %+v", res)
		}
		if len(executed) != 1 || !strings.Contains(executed[0], "a.txt") {
			t.Fatalf("expected only first tool executed before ENOSPC, got %v", executed)
		}
		if len(model.reqs) != 1 {
			t.Fatalf("must not issue subsequent model request after persist failure, got %d", len(model.reqs))
		}
		// 检查每个 tool_call 都有对应的 tool_result（硬红线 #3）
		gotResults := map[string]bool{}
		for _, m := range s.History().Snapshot() {
			if m.Role == RoleTool && m.ToolResult != nil {
				gotResults[m.ToolResult.CallID] = true
			}
		}
		for _, id := range []string{"t1", "t2", "t3"} {
			if !gotResults[id] {
				t.Fatalf("missing tool_result for call %s", id)
			}
		}
		// 磁盘上已保存的检查点仍应完整可读，记录 t1 在途
		saved, lerr := LoadCheckpoint(cpPath)
		if lerr != nil {
			t.Fatalf("saved checkpoint corrupted: %v", lerr)
		}
		if saved.InFlightOp == nil || saved.InFlightOp.CallID != "t1" {
			t.Fatalf("expected intact checkpoint with t1 in_flight_op, got %+v", saved)
		}
	})
}

func TestV1132P1_BudgetReconciliationAndIsolation(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", false)
	l := NewEvidenceLedger()
	l.BindWorkspace(root)
	fp := SnapshotWorkspace(root).Fingerprint

	t.Run("under_budget_with_newer_ledger_runs_and_no_double_count_on_repeat_resume", func(t *testing.T) {
		cp := DurableCheckpoint{
			TaskID: "task-r", SessionID: "sess-r", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, StopReason: "canceled", Round: 1, MaxRounds: 1,
			BudgetUSD: 0.05, SpentUSD: 0.01, BudgetCallIDs: []string{"c-old"},
			WorkspaceFingerprint: fp, Evidence: l.Snapshot(),
		}
		ul := NewUsageLedger()
		// 重复记录 c-old（不应双计）+ 新增 c-new（$0.02）+ 其他任务/其他会话（应隔离忽略）+ 跨月记录（同一任务应计入）
		recs := []UsageRecord{
			{CallID: "c-old", TaskID: "task-r", SessionID: "sess-r", Stage: RoleMain, InputTokens: 10000, UsageStatus: UsageKnown, ActualCostUSD: 0.01, CostKnown: true, RecordedAt: time.Now().AddDate(0, -1, 0)},
			{CallID: "c-new", TaskID: "task-r", SessionID: "sess-r", Stage: RoleJudge, InputTokens: 20000, UsageStatus: UsageKnown, ActualCostUSD: 0.02, CostKnown: true, RecordedAt: time.Now()},
			{CallID: "c-other-task", TaskID: "task-other", SessionID: "sess-r", Stage: RoleMain, InputTokens: 900000, UsageStatus: UsageKnown, ActualCostUSD: 0.90, CostKnown: true, RecordedAt: time.Now()},
			{CallID: "c-other-sess", TaskID: "task-r", SessionID: "sess-other", Stage: RoleExplore, InputTokens: 900000, UsageStatus: UsageKnown, ActualCostUSD: 0.90, CostKnown: true, RecordedAt: time.Now()},
			{CallID: "c-sum", TaskID: "task-r", SessionID: "sess-r", Stage: RoleSummarizer, InputTokens: 5000, UsageStatus: UsageKnown, ActualCostUSD: 0.005, CostKnown: true, RecordedAt: time.Now()},
			{CallID: "c-exp", TaskID: "task-r", SessionID: "sess-r", Stage: RoleExplore, InputTokens: 5000, UsageStatus: UsageKnown, ActualCostUSD: 0.005, CostKnown: true, RecordedAt: time.Now()},
		}
		ct := &CostTracker{Budget: 0.05}
		ct.RestoreBudgetState(cp.budgetSnapshot())
		n1 := ct.ReconcileUsageRecords("task-r", "sess-r", recs)
		if n1 != 3 {
			t.Fatalf("expected 3 newly reconciled calls, got %d", n1)
		}
		if got := ct.Cost(); got < 0.039 || got > 0.041 {
			t.Fatalf("expected reconciled cost ~$0.040 (0.01+0.02+0.005+0.005), got $%.6f", got)
		}
		// 重复恢复绝不双计
		n2 := ct.ReconcileUsageRecords("task-r", "sess-r", recs)
		if n2 != 0 || ct.Cost() != gotCost(ct) {
			t.Fatalf("repeat reconcile must be idempotent, n2=%d cost=$%.6f", n2, ct.Cost())
		}
		if got := ct.Cost(); got < 0.039 || got > 0.041 {
			t.Fatalf("expected unchanged cost after repeat reconcile, got $%.6f", got)
		}
		// 通过 RunResumableTask 验证未超预算正常完成
		model := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: ok\n</goal_check>"}}}
		s := NewSession(LoopConfig{Model: model, Tools: noopTools{}, WorkspaceRoot: root, UsageLedger: ul, Cost: &CostTracker{Budget: 0.05}})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, RecoveredUsageRecords: recs,
		})
		if err != nil || r.Reason != "completed" {
			t.Fatalf("expected under-budget resume to complete, reason=%s err=%v", r.Reason, err)
		}
	})

	t.Run("legacy_no_callid_conservative_reconciliation", func(t *testing.T) {
		ct := &CostTracker{Budget: 0.05}
		ct.RestoreBudgetState(BudgetSnapshot{BudgetUSD: 0.05, SpentUSD: 0.01})
		ts := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
		legacy := []UsageRecord{
			{TaskID: "t-leg", SessionID: "s-leg", Stage: RoleMain, Model: "m", InputTokens: 10000, UsageStatus: UsageKnown, ActualCostUSD: 0.03, CostKnown: true, RecordedAt: ts},
		}
		ct.ReconcileUsageRecords("t-leg", "s-leg", legacy)
		if ct.Cost() < 0.029 || ct.Cost() > 0.031 {
			t.Fatalf("expected conservative excess reconciliation to $0.03, got $%.6f", ct.Cost())
		}
		// 重复对账不双计
		ct.ReconcileUsageRecords("t-leg", "s-leg", legacy)
		if ct.Cost() < 0.029 || ct.Cost() > 0.031 {
			t.Fatalf("legacy record double-counted: $%.6f", ct.Cost())
		}
	})

	t.Run("corrupt_billing_and_unconfirmed_stage_block_strict_mode", func(t *testing.T) {
		cp := DurableCheckpoint{
			TaskID: "task-strict", SessionID: "s-strict", WorkspaceRoot: root, Profile: prof,
			Stage: StageAwaitingModel, Round: 1, MaxRounds: 1,
			BudgetUSD: 1.0, UnknownBudgetPolicy: UnknownBudgetStrict,
			WorkspaceFingerprint: fp, Evidence: l.Snapshot(),
		}
		model := &scriptedModel{replies: []scriptedReply{{text: "should not run"}}}
		s := NewSession(LoopConfig{Model: model, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, BillingLoadErr: errors.New("corrupt usage jsonl"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if r.Reason != "budget-exceeded" || len(model.reqs) != 0 {
			t.Fatalf("strict mode must block on corrupt billing, reason=%s calls=%d", r.Reason, len(model.reqs))
		}
		// 即使无账单读取错误，停留在未收敛 StageAwaitingModel 且无新增账单记录，strict 模式也必须阻断
		model2 := &scriptedModel{replies: []scriptedReply{{text: "should not run"}}}
		s2 := NewSession(LoopConfig{Model: model2, Tools: noopTools{}, WorkspaceRoot: root})
		r2, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		if err != nil {
			t.Fatal(err)
		}
		if r2.Reason != "budget-exceeded" || len(model2.reqs) != 0 {
			t.Fatalf("strict mode must block on unconfirmed awaiting_model crash, reason=%s calls=%d", r2.Reason, len(model2.reqs))
		}
	})
}

func gotCost(ct *CostTracker) float64 { return ct.Cost() }

func TestV1132P1_CheckRetryPolicyContract(t *testing.T) {
	cases := []struct {
		spec CheckSpec
		want CheckRetryPolicy
	}{
		{CheckSpec{Command: "go test ./..."}, CheckRetryRepeatable},
		{CheckSpec{Command: "pytest -q"}, CheckRetryRepeatable},
		{CheckSpec{Command: "cargo test --workspace"}, CheckRetryRepeatable},
		{CheckSpec{Command: "go test ./... && ./deploy.sh"}, CheckRetryManualConfirm},
		{CheckSpec{Command: "synthetic-check"}, CheckRetryManualConfirm},
		{CheckSpec{Command: "go run script.go"}, CheckRetryManualConfirm},
		{CheckSpec{Command: "synthetic-check", RetryPolicy: CheckRetryRepeatable}, CheckRetryRepeatable},
		{CheckSpec{Command: "go test ./...", RetryPolicy: CheckRetryManualConfirm}, CheckRetryManualConfirm},
	}
	for _, tc := range cases {
		if got := EffectiveCheckRetryPolicy(tc.spec); got != tc.want {
			t.Fatalf("EffectiveCheckRetryPolicy(%+v) = %q, want %q", tc.spec, got, tc.want)
		}
	}

	t.Run("manual_confirm_proceeds_when_explicitly_confirmed", func(t *testing.T) {
		root := t.TempDir()
		cpPath := filepath.Join(t.TempDir(), "cp.json")
		prof, _ := ExpandModePreset("goal", "workspace", true)
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		s1 := NewSession(LoopConfig{Model: &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}}}, Tools: noopTools{}, WorkspaceRoot: root})
		_, cp, err := s1.RunResumableTask(ctx, ResumableTaskConfig{
			WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "do",
			CheckpointPath: cpPath, Check: &CheckSpec{Command: "synthetic-check", RetryPolicy: CheckRetryManualConfirm},
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				calls++
				cancel()
				return CheckResult{Command: s.Command, Executed: true, Status: CheckCanceled, Err: "canceled"}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if cp.InFlightCheck == nil || !cp.InFlightCheck.Started || cp.InFlightCheck.RetryPolicy != CheckRetryManualConfirm {
			t.Fatalf("expected persisted InFlightCheck manual-confirm, got %+v", cp.InFlightCheck)
		}
		// 未确认必须拦截
		s2 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		_, _, err = s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckpointPath: cpPath,
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				calls++
				return CheckResult{Command: s.Command, Passed: true, Executed: true, Status: CheckPassed}
			},
		})
		var crErr *CheckRetryConfirmationError
		if !errors.As(err, &crErr) || calls != 1 {
			t.Fatalf("expected CheckRetryConfirmationError with calls=1, got calls=%d err=%v", calls, err)
		}
		// 显式确认后重跑并清除 InFlightCheck、记录 LastPassedCheck
		s3 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		r, cpAfter, err := s3.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckpointPath: cpPath, ConfirmCheckRetry: true,
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				calls++
				return CheckResult{Command: s.Command, Passed: true, Executed: true, Status: CheckPassed}
			},
		})
		if err != nil || r.Reason != "completed" || r.VerifyStatus != VerifyPass || calls != 2 {
			t.Fatalf("expected confirmed retry to PASS, calls=%d r=%+v err=%v", calls, r, err)
		}
		if cpAfter.InFlightCheck != nil || cpAfter.LastPassedCheck == nil {
			t.Fatalf("expected InFlightCheck cleared and LastPassedCheck set, got inFlight=%+v lastPassed=%+v", cpAfter.InFlightCheck, cpAfter.LastPassedCheck)
		}
	})

	t.Run("last_passed_check_reused_when_unchanged_and_invalidated_on_drift", func(t *testing.T) {
		root := t.TempDir()
		f := filepath.Join(root, "a.go")
		if err := os.WriteFile(f, []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cpPath := filepath.Join(t.TempDir(), "cp.json")
		prof, _ := ExpandModePreset("loop", "workspace", true)
		ctx, cancel := context.WithCancel(context.Background())
		checkCalls := 0
		s1 := NewSession(LoopConfig{
			Model: &scriptedModel{replies: []scriptedReply{{text: "draft"}}},
			Tools: noopTools{}, WorkspaceRoot: root,
		})
		_, cp, err := s1.RunResumableTask(ctx, ResumableTaskConfig{
			WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "do",
			CheckpointPath: cpPath, Check: &CheckSpec{Command: "go test ./..."},
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				checkCalls++
				return CheckResult{Command: s.Command, Passed: true, Executed: true, Status: CheckPassed}
			},
			OnStagePersist: func(stage TaskStage, _ DurableCheckpoint) {
				if stage == StageJudging {
					cancel()
				}
			},
		})
		if err != nil || checkCalls != 1 || cp.LastPassedCheck == nil {
			t.Fatalf("expected 1 check and LastPassedCheck before judging cancel, calls=%d lp=%+v err=%v", checkCalls, cp.LastPassedCheck, err)
		}
		// 未变化恢复：复用 LastPassedCheck，不再重跑 check
		s2 := NewSession(LoopConfig{
			Model:      &scriptedModel{},
			JudgeModel: &scriptedModel{replies: []scriptedReply{{text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}}},
			Tools:      noopTools{}, WorkspaceRoot: root,
		})
		r2, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckpointPath: cpPath,
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				checkCalls++
				return CheckResult{Command: s.Command, Passed: true, Executed: true, Status: CheckPassed}
			},
		})
		if err != nil || r2.VerifyStatus != VerifyPass || checkCalls != 1 {
			t.Fatalf("expected LastPassedCheck reused (checkCalls=1), got calls=%d r=%+v err=%v", checkCalls, r2, err)
		}
		// 磁盘漂移 + AllowWorkspaceDrift：必须强制重跑 check（checkCalls=2）
		if err := os.WriteFile(f, []byte("package a\n// drifted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s3 := NewSession(LoopConfig{
			Model:      &scriptedModel{},
			JudgeModel: &scriptedModel{replies: []scriptedReply{{text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}}},
			Tools:      noopTools{}, WorkspaceRoot: root,
		})
		r3, _, err := s3.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckpointPath: cpPath, AllowWorkspaceDrift: true,
			CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
				checkCalls++
				return CheckResult{Command: s.Command, Passed: true, Executed: true, Status: CheckPassed}
			},
		})
		if err != nil || r3.VerifyStatus != VerifyPass || checkCalls != 2 {
			t.Fatalf("expected drift to force re-verify (checkCalls=2), got calls=%d r=%+v err=%v", checkCalls, r3, err)
		}
	})
}
