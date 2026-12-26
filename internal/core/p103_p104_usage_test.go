package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestReviewFixtureGoalUsage 复现并回归验证 P1-03：
// Goal 的所有终止分支（met / blocked / error / canceled / max-turns / budget-exceeded）
// 都必须返回全程累计的输入输出 token，而不是只返回最后一轮。
func TestReviewFixtureGoalUsage(t *testing.T) {
	t.Run("met_returns_cumulative_usage", func(t *testing.T) {
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				if n == 1 {
					return []ModelDelta{
						{Text: "step 1\n<goal_check>\nstatus: not_met\nevidence: half\n</goal_check>"},
						{HasUsage: true, UsageIn: 100, UsageOut: 20},
						{Stop: "stop"},
					}
				}
				return []ModelDelta{
					{Text: "step 2\n<goal_check>\nstatus: met\nevidence: all green\n</goal_check>"},
					{HasUsage: true, UsageIn: 200, UsageOut: 30},
					{Stop: "stop"},
				}
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res, met := s.RunGoal(context.Background(), "go", GoalConfig{Objective: "ok", MaxTurns: 5})
		if !met {
			t.Fatalf("期望 met=true，实得 false (reason=%s)", res.Reason)
		}
		if res.InputTokens != 300 || res.OutputTokens != 50 {
			t.Fatalf("P1-03 缺陷：met 返回用量 (%d, %d)，期望累计 (300, 50)", res.InputTokens, res.OutputTokens)
		}
	})

	t.Run("blocked_returns_cumulative_usage", func(t *testing.T) {
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				if n == 1 {
					return []ModelDelta{
						{Text: "step 1\n<goal_check>\nstatus: not_met\nevidence: trying\n</goal_check>"},
						{HasUsage: true, UsageIn: 80, UsageOut: 10},
						{Stop: "stop"},
					}
				}
				return []ModelDelta{
					{Text: "step 2\n<goal_check>\nstatus: blocked\nevidence: missing token\n</goal_check>"},
					{HasUsage: true, UsageIn: 120, UsageOut: 25},
					{Stop: "stop"},
				}
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res, met := s.RunGoal(context.Background(), "go", GoalConfig{Objective: "ok", MaxTurns: 5})
		if met || res.Reason != "blocked" {
			t.Fatalf("期望 blocked，实得 met=%v reason=%q", met, res.Reason)
		}
		if res.InputTokens != 200 || res.OutputTokens != 35 {
			t.Fatalf("P1-03 缺陷：blocked 返回用量 (%d, %d)，期望累计 (200, 35)", res.InputTokens, res.OutputTokens)
		}
	})

	t.Run("error_on_second_round_keeps_first_round_usage", func(t *testing.T) {
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				if n == 1 {
					return []ModelDelta{
						{Text: "step 1\n<goal_check>\nstatus: not_met\nevidence: trying\n</goal_check>"},
						{HasUsage: true, UsageIn: 90, UsageOut: 15},
						{Stop: "stop"},
					}
				}
				return []ModelDelta{
					{HasUsage: true, UsageIn: 40, UsageOut: 5},
					{Err: errors.New("upstream error")},
				}
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res, met := s.RunGoal(context.Background(), "go", GoalConfig{Objective: "ok", MaxTurns: 5})
		if met || res.Reason != "error" {
			t.Fatalf("期望 error，实得 met=%v reason=%q", met, res.Reason)
		}
		if res.InputTokens != 130 || res.OutputTokens != 20 {
			t.Fatalf("P1-03 缺陷：error 分支返回用量 (%d, %d)，期望累计 (130, 20)", res.InputTokens, res.OutputTokens)
		}
	})
}

// TestReviewFixtureSummaryUsage 复现并回归验证 P1-04：
// 上下文摘要模型（含成功、摘要不够小被丢弃、失败但已产生 usage）的真实 token 用量
// 必须计入 CostTracker 与会话统计，不得静默为 0。
func TestReviewFixtureSummaryUsage(t *testing.T) {
	seedLargeHistory := func(s *Session) {
		longText := strings.Repeat("历史讨论内容需要压缩 ", 400)
		for i := 0; i < 12; i++ {
			s.History().Append(Message{Role: RoleUser, Text: longText})
			s.History().Append(Message{Role: RoleAssistant, Text: longText})
		}
	}

	t.Run("successful_summary_usage_tracked_in_cost_tracker", func(t *testing.T) {
		sumModel := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				return []ModelDelta{
					{Text: "## Goal\nshort summary"},
					{HasUsage: true, UsageIn: 123, UsageOut: 15},
					{Stop: "stop"},
				}
			},
		}
		ct := &CostTracker{InputPerMillion: 1.0, OutputPerMillion: 2.0, Budget: 10.0}
		s := NewSession(LoopConfig{
			Model:         sumModel,
			Tools:         &stubRunner{},
			ContextBudget: 8000,
			Summarizer:    &Summarizer{Model: sumModel},
			Cost:          ct,
		})
		seedLargeHistory(s)

		res := s.ForceCompact(context.Background())
		if !res.Summarized {
			t.Fatalf("期望触发模型摘要，实得 %+v", res)
		}
		inTok, outTok := ct.Totals()
		if inTok != 123 || outTok != 15 {
			t.Fatalf("P1-04 缺陷：摘要生效后 CostTracker 记录 (%d, %d)，期望 (123, 15)",
				inTok, outTok)
		}
	})

	t.Run("discarded_summary_still_tracked_in_cost_tracker", func(t *testing.T) {
		// 摘要返回比原历史更长的文本（会被 trySummarize 丢弃），但已消耗的 token 必须计入账本
		hugeSummary := strings.Repeat("超长摘要文本会被丢弃 ", 8000)
		sumModel := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				return []ModelDelta{
					{Text: hugeSummary},
					{HasUsage: true, UsageIn: 50, UsageOut: 10},
					{Stop: "stop"},
				}
			},
		}
		ct := &CostTracker{InputPerMillion: 1.0, OutputPerMillion: 2.0, Budget: 10.0}
		s := NewSession(LoopConfig{
			Model:         sumModel,
			Tools:         &stubRunner{},
			ContextBudget: 8000,
			Summarizer:    &Summarizer{Model: sumModel},
			Cost:          ct,
		})
		seedLargeHistory(s)

		_ = s.ForceCompact(context.Background())
		inTok, outTok := ct.Totals()
		if inTok == 0 || outTok == 0 {
			t.Fatalf("P1-04 缺陷：被丢弃的摘要请求用量未计入 CostTracker，实得 (%d, %d)",
				inTok, outTok)
		}
	})

	t.Run("missing_usage_marked_unknown_instead_of_known_zero", func(t *testing.T) {
		sumModel := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				return []ModelDelta{
					{Text: "## Goal\nshort summary"},
					{Stop: "stop"}, // 故意不返回 HasUsage
				}
			},
		}
		s := NewSession(LoopConfig{
			Model:         sumModel,
			Tools:         &stubRunner{},
			ContextBudget: 8000,
			Summarizer:    &Summarizer{Model: sumModel},
		})
		seedLargeHistory(s)

		res := s.ForceCompact(context.Background())
		if !res.Summarized {
			t.Fatalf("期望触发模型摘要，实得 %+v", res)
		}
		if res.SummaryUsageKnown {
			t.Fatalf("供应商未返回 usage 时 SummaryUsageKnown 应为 false，避免静默当 0")
		}
	})
}

func TestCacheHitPercentAndEvUsageCache(t *testing.T) {
	cases := []struct {
		in, cache, want int
	}{
		{0, 0, -1},
		{-10, 5, -1},
		{1000, 0, 0},
		{1000, -5, 0},
		{1000, 750, 75},
		{1000, 666, 67},
		{1000, 1200, 100},
	}
	for _, tc := range cases {
		if got := CacheHitPercent(tc.in, tc.cache); got != tc.want {
			t.Errorf("CacheHitPercent(%d, %d) = %d, want %d", tc.in, tc.cache, got, tc.want)
		}
	}

	var gotUsage *UsageInfo
	m := &countingStopModel{
		onCall: func(n int) []ModelDelta {
			return []ModelDelta{
				{Text: "done"},
				{HasUsage: true, UsageIn: 1000, UsageOut: 100, CacheRead: 820, CacheWrite: 40},
				{Stop: "stop"},
			}
		},
	}
	s := NewSession(LoopConfig{
		Model: m,
		Tools: &stubRunner{},
		OnEvent: func(e Event) {
			if e.Kind == EvUsage && e.Usage != nil {
				u := *e.Usage
				gotUsage = &u
			}
		},
	})
	_ = s.Run(context.Background(), "hi")
	if gotUsage == nil {
		t.Fatal("期望收到 EvUsage 事件")
	}
	if !gotUsage.CacheHit || gotUsage.CacheReadTokens != 820 || gotUsage.CacheWriteTokens != 40 {
		t.Fatalf("EvUsage 缓存字段异常: %+v", gotUsage)
	}
}
