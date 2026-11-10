package core

import (
	"context"
	"testing"
)

// TurnResult 必须带 token 用量（里程碑 135）。
//
// 缺陷：CostTracker 一直在统计 token，但 TurnResult 里没有字段，
// 所以用户从来不知道自己用了多少。
// 更隐蔽的是——**正常完成路径直接构造 TurnResult，绕过了 finish()**，
// 只在 finish 里加字段的话，completed 这条路仍然拿不到数据。
func TestTurnResultCarriesTokens(t *testing.T) {
	paths := []struct {
		name  string
		model *stubModel
	}{
		{"正常完成", &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{Text: "好的"},
				{UsageIn: 100, UsageOut: 20, HasUsage: true},
				{Stop: "stop"},
			}
		}}},
		{"空响应", &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{UsageIn: 50, UsageOut: 0, HasUsage: true},
				{Stop: "stop"},
			}
		}}},
	}

	for _, p := range paths {
		s := NewSession(LoopConfig{Model: p.model, Tools: &stubRunner{}, MaxTurns: 3})
		res := s.Run(context.Background(), "hi")
		t.Logf("%s: reason=%s in=%d out=%d", p.name, res.Reason, res.InputTokens, res.OutputTokens)
		if res.InputTokens == 0 {
			t.Errorf("%s: InputTokens 不应为 0（说明这条路径没带 token）", p.name)
		}
	}
}

// goal 模式的每条出口都要带 token。
//
// 里程碑 136：goalFinish（超时/轮次上限走这条）原来不带 token，
// 而 met / blocked 两条直接返回内部的 res（带 token）——
// 于是"跑很久因为超时停下"这种情况，用户完全看不到花了多少。
func TestGoalResultCarriesTokens(t *testing.T) {
	// 每轮都返回 usage，但永远不达成判据 → 最终走 max-turns 出口
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "<goal_check>status: pending\nevidence: 还在做</goal_check>"},
			{UsageIn: 1000, UsageOut: 50, HasUsage: true},
			{Stop: "stop"},
		}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
	res, _ := s.RunGoal(context.Background(), "做个不可能完成的任务",
		GoalConfig{Objective: "永远达不成", MaxTurns: 3})

	t.Logf("reason=%s in=%d out=%d turns=%d", res.Reason, res.InputTokens, res.OutputTokens, res.TurnsRun)
	if res.InputTokens == 0 {
		t.Errorf("goal 出口（%s）没带 token", res.Reason)
	}
	if res.OutputTokens == 0 {
		t.Errorf("goal 出口（%s）没带 output token", res.Reason)
	}
}
