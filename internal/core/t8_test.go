package core

import (
	"context"
	"testing"
)

// T8：截断（max_tokens）应自动续写，且**不依赖破甲 guard**。
// 真实缺陷：原实现把续写逻辑放在 `if Guard != nil` 里，
// 破甲关闭时截断后直接结束，与文档承诺矛盾。
func TestT8_ContinuesOnTruncationWithoutGuard(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			// 第一次：被截断
			return []ModelDelta{{Text: "前半段"}, {Stop: "length"}}
		}
		return []ModelDelta{{Text: "后半段"}, {Stop: "stop"}}
	}}

	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 10,
		// 刻意不设置 Guard
	})
	res := s.Run(context.Background(), "写长文")

	if calls < 2 {
		t.Fatalf("T8：截断后应自动续写（至少 2 次调用），实际 %d 次", calls)
	}
	if res.Reason != "completed" {
		t.Fatalf("T8：续写完成后应为 completed，实得 %s", res.Reason)
	}
}

// 连续截断应有上限，避免无限续写。
func TestT8_TruncationHasLimit(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{{Text: "x"}, {Stop: "length"}}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 6,
	})
	res := s.Run(context.Background(), "无限截断")
	if res.Reason != "max-turns" {
		t.Fatalf("连续截断应被 MaxTurns 兜住，实得 %s（调用 %d 次）", res.Reason, calls)
	}
}
