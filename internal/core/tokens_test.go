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
