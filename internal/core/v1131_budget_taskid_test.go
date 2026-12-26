package core

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestV1131C_ResumeBudgetIntersectionFourRolesAndNoDoubleCount(t *testing.T) {
	t.Run("all_four_roles_blocked_when_resumed_budget_exceeded_without_tracker", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("loop", "workspace", false)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		// 检查点已超预算，且当前新 Session 未配置 CostTracker
		cp := DurableCheckpoint{
			TaskID: "task-b", SessionID: "sess-b", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 2,
			BudgetUSD: 0.01, SpentUSD: 0.02,
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		mainM := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		judgeM := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			t.Fatal("judge must not be called when resumed budget exceeded")
			return nil
		}}
		sumM := &roleMockModel{provider: "s", model: "sm", handler: func(call int, req ModelRequest) []ModelDelta {
			t.Fatal("summarizer must not be called when resumed budget exceeded")
			return nil
		}}
		exploreM := &roleMockModel{provider: "e", model: "em", handler: func(call int, req ModelRequest) []ModelDelta {
			t.Fatal("explore must not be called when resumed budget exceeded")
			return nil
		}}
		subTool := &SubagentTool{Cfg: SubagentConfig{Model: exploreM, Tools: noopTools{}}}
		s := NewSession(LoopConfig{
			Model: mainM, JudgeModel: judgeM, Summarizer: &Summarizer{Model: sumM},
			Tools: noopTools{specs: []ToolSpec{{Name: "Task"}}, exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				r := subTool.Exec(ctx, args)
				return ToolOutcome{Content: r.Content, IsError: r.IsError}, true
			}},
			WorkspaceRoot: root,
		})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		if err != nil || r.Reason != "budget-exceeded" || len(mainM.reqs) != 0 {
			t.Fatalf("expected budget-exceeded with 0 calls, got r=%+v calls=%d err=%v", r, len(mainM.reqs), err)
		}
	})

	t.Run("explore_inherits_resumed_budget_and_taskid_when_subagent_cost_nil", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", false)
		ul := NewUsageLedger()
		pricingFn := func(p, m string) ModelPricing {
			return ModelPricing{Known: true, InputPerMillion: 10.0, OutputPerMillion: 20.0}
		}
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		// 剩余预算 0.005（budget=0.010, spent=0.005）
		cp := DurableCheckpoint{
			TaskID: "task-exp-res", SessionID: "sess-exp", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 2,
			BudgetUSD: 0.010, SpentUSD: 0.005,
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		exploreM := &roleMockModel{provider: "mid", model: "exp", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{Text: "## Answer\nfound"},
				{HasUsage: true, UsageIn: 1000, UsageOut: 0}, // $0.010 > remaining $0.005
				{Stop: "stop"},
			}
		}}
		subTool := &SubagentTool{Cfg: SubagentConfig{Model: exploreM, Tools: noopTools{}}} // Cost 故意为 nil
		mainM := &roleMockModel{provider: "cheap", model: "main", handler: func(call int, req ModelRequest) []ModelDelta {
			if call == 1 {
				return []ModelDelta{
					{ToolIndex: 0, ToolID: "t1", ToolName: "Task", ToolArgs: `{"description":"find"}`},
					{HasUsage: true, UsageIn: 100, UsageOut: 0}, // $0.001
					{Stop: "tool_calls"},
				}
			}
			return []ModelDelta{{Text: "should never call main again"}, {Stop: "stop"}}
		}}
		tools := noopTools{
			specs: []ToolSpec{{Name: "Task"}},
			exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				r := subTool.Exec(ctx, args)
				return ToolOutcome{Content: r.Content, IsError: r.IsError}, true
			},
		}
		s := NewSession(LoopConfig{
			Model: mainM, Tools: tools, WorkspaceRoot: root, UsageLedger: ul, PricingFor: pricingFn,
		})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		if err != nil || r.Reason != "budget-exceeded" {
			t.Fatalf("expected budget-exceeded after Explore exceeded resumed budget, got r=%+v err=%v", r, err)
		}
		if len(mainM.reqs) != 1 || len(exploreM.reqs) != 1 {
			t.Fatalf("expected main=1 explore=1, got main=%d explore=%d", len(mainM.reqs), len(exploreM.reqs))
		}
		sum := ul.TaskSummary("task-exp-res")
		if sum.ByStage[RoleMain].Calls != 1 || sum.ByStage[RoleExplore].Calls != 1 {
			t.Fatalf("explore must inherit actual taskID task-exp-res: %+v", sum.ByStage)
		}
	})

	t.Run("strict_unknown_and_estimated_cost_persist_across_resume", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", false)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)

		cpStrict := DurableCheckpoint{
			TaskID: "task-strict", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 2,
			BudgetUSD: 1.0, UnknownCostCalls: 1, UnknownBudgetPolicy: UnknownBudgetStrict,
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		m1 := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		s1 := NewSession(LoopConfig{Model: m1, Tools: noopTools{}, WorkspaceRoot: root})
		r1, _, err := s1.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cpStrict,
		})
		if err != nil || r1.Reason != "budget-exceeded" || len(m1.reqs) != 0 {
			t.Fatalf("strict unknown policy lost on resume: r=%+v calls=%d err=%v", r1, len(m1.reqs), err)
		}

		cpEst := DurableCheckpoint{
			TaskID: "task-est", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 2,
			BudgetUSD: 0.01, SpentUSD: 0.002, EstimatedSpentUSD: 0.009,
			UnknownUsageCalls:    1,
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		m2 := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		s2 := NewSession(LoopConfig{Model: m2, Tools: noopTools{}, WorkspaceRoot: root})
		r2, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cpEst,
		})
		if err != nil || r2.Reason != "budget-exceeded" || len(m2.reqs) != 0 {
			t.Fatalf("estimated spend lost on resume: r=%+v calls=%d err=%v", r2, len(m2.reqs), err)
		}
	})

	t.Run("budget_safe_intersection_and_confirm_override", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", false)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		cp := DurableCheckpoint{
			TaskID: "task-int", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 1,
			BudgetUSD: 0.01, SpentUSD: 0.02,
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		// 1) 当前预算较高（10.0）但未 confirmOverride → 取安全交集 0.01，立刻停止
		mHigh := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		sHigh := NewSession(LoopConfig{
			Model: mHigh, Tools: noopTools{}, WorkspaceRoot: root,
			Cost: &CostTracker{Budget: 10.0},
		})
		rHigh, _, _ := sHigh.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		if rHigh.Reason != "budget-exceeded" || len(mHigh.reqs) != 0 {
			t.Fatalf("safe intersection must not raise budget without confirmation: r=%+v calls=%d", rHigh, len(mHigh.reqs))
		}

		// 2) 显式 confirmOverride=true → 允许上调到 10.0 并继续
		mOverride := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: ok\n</goal_check>"}}}
		sOverride := NewSession(LoopConfig{
			Model: mOverride, Tools: noopTools{}, WorkspaceRoot: root,
			Cost: &CostTracker{Budget: 10.0},
		})
		rOverride, _, err := sOverride.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, ConfirmBudgetOverride: true,
		})
		if err != nil || rOverride.VerifyStatus != VerifyPass || len(mOverride.reqs) != 1 {
			t.Fatalf("confirmed budget override should proceed: r=%+v calls=%d err=%v", rOverride, len(mOverride.reqs), err)
		}

		// 3) 当前预算更低（0.005 < 0.01）→ 取更严格上限 0.005
		cpLow := cp
		cpLow.SpentUSD = 0.006
		mLow := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		sLow := NewSession(LoopConfig{
			Model: mLow, Tools: noopTools{}, WorkspaceRoot: root,
			Cost: &CostTracker{Budget: 0.005},
		})
		rLow, _, _ := sLow.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cpLow,
		})
		if rLow.Reason != "budget-exceeded" || len(mLow.reqs) != 0 {
			t.Fatalf("lower current budget must clamp resumed budget: r=%+v calls=%d", rLow, len(mLow.reqs))
		}
	})

	t.Run("same_session_repeated_resume_does_not_double_count", func(t *testing.T) {
		ct := &CostTracker{Budget: 1.0}
		rec := UsageRecord{
			CallID: "c-1", SessionID: "s1", TaskID: "t1", Stage: RoleMain,
			InputTokens: 1000, ActualCostUSD: 0.05, CostKnown: true, UsageStatus: UsageKnown,
		}
		ct.RecordUsage(rec)
		snap := ct.Snapshot()
		// 重复恢复同一 CallID 集合，花费必须保持 $0.05 而不是变成 $0.10
		ct.RestoreBudgetState(snap)
		ct.RestoreBudgetState(snap)
		if math.Abs(ct.Cost()-0.05) > 1e-9 {
			t.Fatalf("expected $0.05 without double-counting, got $%.6f", ct.Cost())
		}
	})

	t.Run("elapsed_wall_clock_deadline_not_reset_on_resume", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", false)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		cp := DurableCheckpoint{
			TaskID: "task-dur", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 2,
			MaxDurationMs:        int64((10 * time.Second).Milliseconds()),
			ElapsedMs:            int64((12 * time.Second).Milliseconds()),
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
		}
		m := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, MaxDuration: 60 * time.Second,
		})
		if err != nil || r.Reason != "goal-timeout" || len(m.reqs) != 0 {
			t.Fatalf("elapsed timeout must not reset on resume: r=%+v calls=%d err=%v", r, len(m.reqs), err)
		}
	})
}

func TestV1131E_SameSessionConsecutiveTasksAndChatAttribution(t *testing.T) {
	root := t.TempDir()
	ul := NewUsageLedger()
	pricingFn := func(p, m string) ModelPricing {
		return ModelPricing{Known: true, InputPerMillion: 100.0, OutputPerMillion: 0} // 100 tok = $0.01
	}
	ct := &CostTracker{Budget: 0.015} // 单个任务上限 $0.015：task-A(100 tok=$0.01) 与 task-B(200 tok=$0.02) 各自独立计费！
	prof, _ := ExpandModePreset("goal", "workspace", false)

	m := &roleMockModel{provider: "p", model: "m", handler: func(call int, req ModelRequest) []ModelDelta {
		switch call {
		case 1:
			return []ModelDelta{
				{Text: "<goal_check>\nstatus: met\nevidence: task A done\n</goal_check>"},
				{HasUsage: true, UsageIn: 100, UsageOut: 10},
				{Stop: "stop"},
			}
		case 2:
			return []ModelDelta{
				{Text: "<goal_check>\nstatus: met\nevidence: task B done\n</goal_check>"},
				{HasUsage: true, UsageIn: 200, UsageOut: 20},
				{Stop: "stop"},
			}
		default:
			return []ModelDelta{
				{Text: "normal chat reply"},
				{HasUsage: true, UsageIn: 50, UsageOut: 5},
				{Stop: "stop"},
			}
		}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: noopTools{}, WorkspaceRoot: root,
		SessionID: "session-x", UsageLedger: ul, Cost: ct, PricingFor: pricingFn,
	})

	// Task A: 100 input tok
	rA, cpA, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
		WorkspaceRoot: root, SessionID: "session-x", TaskID: "task-A",
		Profile: prof, MaxRounds: 1, UserPrompt: "do A",
	})
	if err != nil || rA.VerifyStatus != VerifyPass || cpA.TaskID != "task-A" {
		t.Fatalf("task-A failed: r=%+v err=%v", rA, err)
	}

	// Task B: 200 input tok（不得把 task-A 的 $0.01 误当作 task-B 已消费导致预算不足！）
	rB, cpB, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
		WorkspaceRoot: root, SessionID: "session-x", TaskID: "task-B",
		Profile: prof, MaxRounds: 1, UserPrompt: "do B",
	})
	if err != nil || rB.VerifyStatus != VerifyPass || cpB.TaskID != "task-B" {
		t.Fatalf("task-B failed: r=%+v err=%v", rB, err)
	}

	// 普通聊天轮：绑定独立 chat 任务 ID，不借用 sessionID 作为 taskID
	restoreChat := s.BindTaskContext("session-x", "chat-1")
	_ = s.Run(context.Background(), "hello")
	restoreChat()

	sumA := ul.TaskSummary("task-A")
	sumB := ul.TaskSummary("task-B")
	sumChat := ul.TaskSummary("chat-1")
	sumSess := ul.SessionSummary("session-x")
	sumAlias := ul.TaskSummary("session-x")

	if sumA.InputTokens != 100 || sumA.VerifyStatus != VerifyPass {
		t.Fatalf("task-A summary mismatch: %+v", sumA)
	}
	if sumB.InputTokens != 200 || sumB.VerifyStatus != VerifyPass {
		t.Fatalf("task-B summary mismatch: %+v", sumB)
	}
	if sumChat.InputTokens != 50 {
		t.Fatalf("chat-1 summary mismatch: %+v", sumChat)
	}
	if sumA.InputTokens+sumB.InputTokens+sumChat.InputTokens != sumSess.InputTokens || sumSess.InputTokens != 350 {
		t.Fatalf("sum of tasks (%d+%d+%d) != session (%d)", sumA.InputTokens, sumB.InputTokens, sumChat.InputTokens, sumSess.InputTokens)
	}
	if sumAlias.Calls != 0 {
		t.Fatalf("session ID must not act as task ID: %+v", sumAlias)
	}

	// 无显式 TaskID 时也必须自动生成独立 task ID，不得回落到 SessionID
	mAuto := &roleMockModel{provider: "p", model: "m", handler: func(call int, req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "<goal_check>\nstatus: met\nevidence: ok\n</goal_check>"},
			{HasUsage: true, UsageIn: 30, UsageOut: 5},
			{Stop: "stop"},
		}
	}}
	sAuto := NewSession(LoopConfig{Model: mAuto, Tools: noopTools{}, WorkspaceRoot: root, SessionID: "session-auto", UsageLedger: ul})
	_, cpAuto, err := sAuto.RunResumableTask(context.Background(), ResumableTaskConfig{
		WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "auto id",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cpAuto.TaskID == "" || cpAuto.TaskID == "session-auto" {
		t.Fatalf("auto TaskID must not equal SessionID, got %q", cpAuto.TaskID)
	}
	if got := ul.TaskSummary(cpAuto.TaskID); got.InputTokens != 30 {
		t.Fatalf("auto task summary mismatch: %+v", got)
	}
	if got := ul.TaskSummary("session-auto"); got.Calls != 0 {
		t.Fatalf("session-auto must not receive task records: %+v", got)
	}
}
