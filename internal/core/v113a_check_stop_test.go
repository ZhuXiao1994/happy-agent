package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestV113A_CheckRefuseAndStopZeroSubsequentCalls(t *testing.T) {
	main := &scriptedModel{replies: []scriptedReply{
		{text: "initial draft", inTok: 10, outTok: 5},
		{text: "should never refine", inTok: 10, outTok: 5},
	}}
	judgeCalls := 0
	judge := &roleMockModel{
		provider: "judge", model: "judge-m",
		handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}, {Stop: "stop"}}
		},
	}
	toolCalls := 0
	tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
		toolCalls++
		return ToolOutcome{Content: "用户拒绝并停止", IsError: true, Stop: true, Status: ToolStatusAborted}, true
	}}

	var phases []string
	s := NewSession(LoopConfig{
		Model:      main,
		JudgeModel: judge,
		Tools:      tools,
		OnEvent: func(e Event) {
			if e.Kind == EvLoopProgress && e.Loop != nil {
				phases = append(phases, e.Loop.Phase)
			}
		},
	})
	res, refined := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
		MaxRounds: 3,
		Check:     &CheckSpec{Command: "git push origin main"},
	})

	if res.Reason != "aborted" {
		t.Fatalf("want Reason=aborted, got %q", res.Reason)
	}
	if res.VerifyStatus == VerifyPass || res.VerifyStatus != VerifyUnknown {
		t.Fatalf("want VerifyStatus=UNKNOWN (never PASS), got %q", res.VerifyStatus)
	}
	if refined != 0 || len(main.reqs) != 1 || toolCalls != 1 || judgeCalls != 0 {
		t.Fatalf("unexpected extra calls after stop: refined=%d main=%d tool=%d judge=%d",
			refined, len(main.reqs), toolCalls, judgeCalls)
	}
	if res.Final != "initial draft" {
		t.Fatalf("prior completed draft should be preserved, got %q", res.Final)
	}
	if got := len(s.Ledger().Snapshot().Validations); got != 0 {
		t.Fatalf("aborted check must not pollute EvidenceLedger.Validations, got %d", got)
	}
	hist := s.ReviewHistory()
	if len(hist) != 1 || hist[0].CheckPassed != nil || hist[0].Verdict != "ABORTED" {
		t.Fatalf("unexpected review history: %+v", hist)
	}
	if len(phases) == 0 || phases[len(phases)-1] != "aborted" {
		t.Fatalf("expected aborted loop progress phase, got %v", phases)
	}
}

func TestV113A_CheckNonExecutedStatusesMatrix(t *testing.T) {
	t.Run("user_refused_without_stop_does_not_fake_fail_or_pass", func(t *testing.T) {
		main := &scriptedModel{replies: []scriptedReply{
			{text: "draft v1"},
			{text: "must not refine on refused check"},
		}}
		judgeCalls := 0
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}, {Stop: "stop"}}
		}}
		tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			return ToolOutcome{Content: "用户拒绝：Bash git push", IsError: true, Status: ToolStatusRefused}, true
		}}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools})
		res, refined := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
			MaxRounds: 2,
			Check:     &CheckSpec{Command: "git push"},
		})
		if res.Reason != "completed" || res.VerifyStatus != VerifyUnknown {
			t.Fatalf("want completed/UNKNOWN, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if refined != 0 || len(main.reqs) != 1 || judgeCalls != 0 {
			t.Fatalf("refused check must not trigger refine or judge: refined=%d main=%d judge=%d", refined, len(main.reqs), judgeCalls)
		}
		if len(s.Ledger().Snapshot().Validations) != 0 {
			t.Fatalf("refused check must not record fake validation")
		}
	})

	t.Run("canceled_during_check_propagates_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		main := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}, {text: "should not run"}}}
		judgeCalls := 0
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}, {Stop: "stop"}}
		}}
		tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			cancel()
			return ToolOutcome{Content: "命令已取消。", IsError: true, Status: ToolStatusCanceled}, true
		}}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools})
		res, _ := s.RunLoopRefine(ctx, "task", LoopRefineConfig{
			MaxRounds: 2,
			Check:     &CheckSpec{Command: "go test ./..."},
		})
		if res.Reason != "canceled" || res.VerifyStatus != VerifyUnknown || len(main.reqs) != 1 || judgeCalls != 0 {
			t.Fatalf("want canceled/UNKNOWN with 1 main / 0 judge, got reason=%q verify=%q main=%d judge=%d",
				res.Reason, res.VerifyStatus, len(main.reqs), judgeCalls)
		}
	})

	t.Run("per_check_timeout_propagates_check_timeout", func(t *testing.T) {
		main := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}, {text: "should not run"}}}
		judgeCalls := 0
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}, {Stop: "stop"}}
		}}
		tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			return ToolOutcome{Content: "Error: 命令超时", IsError: true, Status: ToolStatusTimedOut}, true
		}}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools})
		res, _ := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
			MaxRounds: 2,
			Check:     &CheckSpec{Command: "sleep 60", Timeout: 50 * time.Millisecond},
		})
		if res.Reason != "check-timeout" || res.VerifyStatus != VerifyUnknown || len(main.reqs) != 1 || judgeCalls != 0 {
			t.Fatalf("want check-timeout/UNKNOWN with 1 main / 0 judge, got reason=%q verify=%q main=%d judge=%d",
				res.Reason, res.VerifyStatus, len(main.reqs), judgeCalls)
		}
	})

	t.Run("permission_denied_and_start_failed_return_blocked", func(t *testing.T) {
		for _, status := range []ToolExecStatus{ToolStatusDenied, ToolStatusStartFailed} {
			t.Run(string(status), func(t *testing.T) {
				main := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}, {text: "should not run"}}}
				judgeCalls := 0
				judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
					judgeCalls++
					return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}, {Stop: "stop"}}
				}}
				tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
					return ToolOutcome{Content: "权限拒绝或无法启动", IsError: true, Status: status}, true
				}}
				s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools})
				res, _ := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
					MaxRounds: 2,
					Check:     &CheckSpec{Command: "go test ./..."},
				})
				if res.Reason != "blocked" || res.VerifyStatus != VerifyBlocked || len(main.reqs) != 1 || judgeCalls != 0 {
					t.Fatalf("want blocked/BLOCKED with 1 main / 0 judge, got reason=%q verify=%q main=%d judge=%d",
						res.Reason, res.VerifyStatus, len(main.reqs), judgeCalls)
				}
			})
		}
	})

	t.Run("real_nonzero_exit_code_and_cwd_preserved", func(t *testing.T) {
		main := &scriptedModel{replies: []scriptedReply{
			{text: "draft v1"},
			{text: "fixed draft v2"},
		}}
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\nsummary: fixed\n</loop_review>"}, {Stop: "stop"}}
		}}
		execCount := 0
		tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			execCount++
			if execCount == 1 {
				return ToolOutcome{
					Content:     "Error: 命令失败，退出码 42\nFAIL TestFoo",
					IsError:     true,
					Status:      ToolStatusFailed,
					Executed:    true,
					ExitCode:    42,
					HasExitCode: true,
					CWD:         "/workspace/real-cwd",
				}, true
			}
			return ToolOutcome{
				Content:     "PASS",
				IsError:     false,
				Status:      ToolStatusOK,
				Executed:    true,
				ExitCode:    0,
				HasExitCode: true,
				CWD:         "/workspace/real-cwd",
			}, true
		}}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools})
		res, refined := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
			MaxRounds: 2,
			Check:     &CheckSpec{Command: "go test ./..."},
		})
		if res.Reason != "completed" || res.VerifyStatus != VerifyPass || refined != 1 {
			t.Fatalf("want completed/PASS after 1 refine, got reason=%q verify=%q refined=%d",
				res.Reason, res.VerifyStatus, refined)
		}
		vals := s.Ledger().Snapshot().Validations
		if len(vals) != 2 || vals[0].ExitCode != 42 || vals[1].ExitCode != 0 {
			t.Fatalf("real exit code 42 should be preserved in ledger validations, got %+v", vals)
		}
		if len(main.reqs) < 2 || !strings.Contains(main.reqs[1].Messages[len(main.reqs[1].Messages)-1].Text, "exit=42") {
			t.Fatalf("refine prompt should carry real exit=42")
		}
	})
}

func TestV113A_CriticToolStopAndResumableTaskCheckStop(t *testing.T) {
	t.Run("critic_tool_refuse_and_stop_aborts_immediately", func(t *testing.T) {
		main := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}, {text: "never refine"}}}
		judgeCalls := 0
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "r1", ToolName: "Read", ToolArgs: `{"path":"a.go"}`},
				{Stop: "tool_calls"},
			}
		}}
		criticToolCalls := 0
		criticTools := noopTools{
			specs: []ToolSpec{{Name: "Read"}},
			exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				criticToolCalls++
				return ToolOutcome{Content: "用户拒绝并停止", IsError: true, Stop: true, Status: ToolStatusAborted}, true
			},
		}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopTools{}})
		res, _ := s.RunLoopRefine(context.Background(), "task", LoopRefineConfig{
			MaxRounds:   2,
			CriticTools: criticTools,
		})
		if res.Reason != "aborted" || res.VerifyStatus != VerifyUnknown {
			t.Fatalf("want aborted/UNKNOWN, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if len(main.reqs) != 1 || judgeCalls != 1 || criticToolCalls != 1 {
			t.Fatalf("expected immediate stop after critic tool abort: main=%d judge=%d criticTools=%d",
				len(main.reqs), judgeCalls, criticToolCalls)
		}
	})

	t.Run("resumable_task_check_aborted_does_not_continue", func(t *testing.T) {
		prof, err := ExpandModePreset("loop", "workspace", true)
		if err != nil {
			t.Fatal(err)
		}
		main := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}, {text: "never round 2"}}}
		judgeCalls := 0
		judge := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}, {Stop: "stop"}}
		}}
		tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			return ToolOutcome{Content: "用户拒绝并停止", IsError: true, Stop: true, Status: ToolStatusAborted}, true
		}}
		s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: tools, SessionID: "t-abort"})
		res, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			TaskID: "t-abort", Profile: prof, UserPrompt: "task",
			Check: &CheckSpec{Command: "git push"}, MaxRounds: 2,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Reason != "aborted" || res.VerifyStatus != VerifyUnknown || cp.Stage != StageInterrupted || cp.StopReason != "aborted" {
			t.Fatalf("want aborted/UNKNOWN/interrupted, got res=%+v cp.Stage=%q cp.StopReason=%q", res, cp.Stage, cp.StopReason)
		}
		if len(main.reqs) != 1 || judgeCalls != 0 {
			t.Fatalf("resumable task continued after check stop: main=%d judge=%d", len(main.reqs), judgeCalls)
		}
	})
}
