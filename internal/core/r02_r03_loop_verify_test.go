package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestR02_LoopRefineRollbackReportsUnrevertedWorkspaceChanges 复现并验证 R-02：
// 打磨阶段若已调用写/执行类工具修改了工作区，随后中途取消回退到上一轮文字答案时，
// 必须明确告知用户"当前无自动代码检查点可回滚工作区文件"，绝不把旧文字伪装成代码已回滚。
func TestR02_LoopRefineRollbackReportsUnrevertedWorkspaceChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := &scriptedModel{replies: []scriptedReply{
		// 初稿
		{text: "第 1 版文字方案", inTok: 30, outTok: 20},
		// 第 1 轮 Critic 要求改代码
		{text: "<loop_review>\nverdict: REVISE\nsummary: 需要修改实现\nissues:\n- 更新 main.go\n</loop_review>", inTok: 20, outTok: 10},
		// 打磨阶段先调用了 Write 修改磁盘文件
		{
			text:      "开始修改文件",
			toolCalls: []ToolCall{{ID: "w1", Name: "Write", Args: []byte(`{"path":"main.go","content":"broken"}`)}},
			inTok:     20, outTok: 10,
		},
		// 写完文件后下一步模型请求被取消
		{waitCtx: true, onCall: func() { cancel() }},
	}}

	tools := noopTools{
		specs: []ToolSpec{{Name: "Write", Description: "write file"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			return ToolOutcome{Content: "wrote main.go", Summary: "Write 完成"}, true
		},
	}

	sess := NewSession(LoopConfig{Model: m, Tools: tools, MaxTurns: 5})
	res, _ := sess.RunLoopRefine(ctx, "修改 main.go", LoopRefineConfig{MaxRounds: 3})

	if res.Reason != "canceled" {
		t.Fatalf("期望 Reason=canceled，实得 %q", res.Reason)
	}
	if !strings.Contains(res.Final, "第 1 版文字方案") {
		t.Fatalf("应保留上一轮文字答案，实得: %q", res.Final)
	}
	if !strings.Contains(res.Final, "回滚") {
		t.Fatalf("R-02 缺陷复现：打磨阶段已改写工作区文件，但取消回退旧文字时未明确告知无法自动回滚代码: %q", res.Final)
	}
}

// TestR03_CriticFailuresAndMaxRoundsNeverMasqueradeAsPass 复现并验证 R-03：
// Critic 出错、无法解析、REVISE 无改进清单、以及达到 max_rounds 未复审时，
// 均不得冒充 PASS。
func TestR03_CriticFailuresAndMaxRoundsNeverMasqueradeAsPass(t *testing.T) {
	t.Run("critic_error_is_unknown_not_pass", func(t *testing.T) {
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				if n == 1 {
					return []ModelDelta{{Text: "初稿"}, {HasUsage: true, UsageIn: 10, UsageOut: 5}, {Stop: "stop"}}
				}
				return []ModelDelta{{Err: errors.New("critic gateway 503")}}
			},
		}
		var last *LoopProgressInfo
		sess := NewSession(LoopConfig{
			Model: m,
			Tools: noopTools{},
			OnEvent: func(e Event) {
				if e.Kind == EvLoopProgress && e.Loop != nil {
					cp := *e.Loop
					last = &cp
				}
			},
		})
		res, _ := sess.RunLoopRefine(context.Background(), "写报告", LoopRefineConfig{MaxRounds: 3})
		if last == nil || last.Verdict == "PASS" || last.Phase == "pass" {
			t.Fatalf("R-03 缺陷复现：Critic 调用失败被冒充成 PASS: %+v", last)
		}
		if last.Verdict != "UNKNOWN" {
			t.Fatalf("期望 Verdict=UNKNOWN，实得 %+v", last)
		}
		if res.Final != "初稿" {
			t.Fatalf("应保留已有初稿，实得 %q", res.Final)
		}
	})

	t.Run("unparseable_and_empty_issues_are_unknown_not_pass", func(t *testing.T) {
		for name, criticText := range map[string]string{
			"no-tag":       "我觉得还行。",
			"empty-issues": "<loop_review>\nverdict: REVISE\nsummary: 需要改\nissues:\n- 无\n</loop_review>",
		} {
			t.Run(name, func(t *testing.T) {
				m := &scriptedModel{replies: []scriptedReply{
					{text: "初稿", inTok: 10, outTok: 5},
					{text: criticText, inTok: 10, outTok: 5},
				}}
				var last *LoopProgressInfo
				sess := NewSession(LoopConfig{
					Model: m,
					Tools: noopTools{},
					OnEvent: func(e Event) {
						if e.Kind == EvLoopProgress && e.Loop != nil {
							cp := *e.Loop
							last = &cp
						}
					},
				})
				sess.RunLoopRefine(context.Background(), "写报告", LoopRefineConfig{MaxRounds: 3})
				if last == nil || last.Verdict == "PASS" || last.Phase == "pass" {
					t.Fatalf("R-03 缺陷复现（%s）：无法解析/无清单被冒充成 PASS: %+v", name, last)
				}
				if last.Verdict != "UNKNOWN" {
					t.Fatalf("期望 Verdict=UNKNOWN，实得 %+v", last)
				}
			})
		}
	})

	t.Run("max_rounds_marks_final_revision_unverified", func(t *testing.T) {
		revise := "<loop_review>\nverdict: REVISE\nsummary: 需补充\nissues:\n- 补例子\n</loop_review>"
		m := &scriptedModel{replies: []scriptedReply{
			{text: "v1", inTok: 10, outTok: 5},
			{text: revise, inTok: 10, outTok: 5},
			{text: "v2", inTok: 10, outTok: 5},
		}}
		var last *LoopProgressInfo
		sess := NewSession(LoopConfig{
			Model: m,
			Tools: noopTools{},
			OnEvent: func(e Event) {
				if e.Kind == EvLoopProgress && e.Loop != nil {
					cp := *e.Loop
					last = &cp
				}
			},
		})
		res, _ := sess.RunLoopRefine(context.Background(), "写文档", LoopRefineConfig{MaxRounds: 1})
		if last == nil || last.Phase != "max_rounds" {
			t.Fatalf("期望 max_rounds 事件，实得 %+v", last)
		}
		if last.Verdict != "UNKNOWN" || last.Verified {
			t.Fatalf("R-03 缺陷复现：达到轮次上限后最后一次修改未复审，Verdict 应为 UNKNOWN 且 Verified=false，实得 %+v", last)
		}
		if res.VerifyStatus != VerifyUnknown {
			t.Fatalf("TurnResult.VerifyStatus 应为 UNKNOWN，实得 %q", res.VerifyStatus)
		}
	})

	t.Run("blocked_and_explicit_pass_distinct", func(t *testing.T) {
		mBlocked := &scriptedModel{replies: []scriptedReply{
			{text: "初稿", inTok: 10, outTok: 5},
			{text: "<loop_review>\nverdict: BLOCKED\nsummary: 缺少外部凭据\n</loop_review>", inTok: 10, outTok: 5},
		}}
		s1 := NewSession(LoopConfig{Model: mBlocked, Tools: noopTools{}})
		res1, _ := s1.RunLoopRefine(context.Background(), "部署", LoopRefineConfig{MaxRounds: 2})
		if res1.Reason != "blocked" || res1.VerifyStatus != VerifyBlocked {
			t.Fatalf("BLOCKED 期望 reason=blocked / VerifyStatus=BLOCKED，实得 %q / %q", res1.Reason, res1.VerifyStatus)
		}

		mPass := &scriptedModel{replies: []scriptedReply{
			{text: "初稿", inTok: 10, outTok: 5},
			{text: "<loop_review>\nverdict: PASS\nsummary: 准确完整\n</loop_review>", inTok: 10, outTok: 5},
		}}
		var passEv *LoopProgressInfo
		s2 := NewSession(LoopConfig{
			Model: mPass,
			Tools: noopTools{},
			OnEvent: func(e Event) {
				if e.Kind == EvLoopProgress && e.Loop != nil {
					cp := *e.Loop
					passEv = &cp
				}
			},
		})
		res2, _ := s2.RunLoopRefine(context.Background(), "说明", LoopRefineConfig{MaxRounds: 2})
		if res2.Reason != "completed" || res2.VerifyStatus != VerifyPass || passEv == nil || !passEv.Verified {
			t.Fatalf("明确 PASS 期望 VerifyStatus=PASS 且 Verified=true，实得 res=%+v ev=%+v", res2, passEv)
		}
	})
}
