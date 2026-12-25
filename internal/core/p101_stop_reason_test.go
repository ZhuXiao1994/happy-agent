package core

import (
	"context"
	"testing"
)

type scriptedStopModel struct {
	turns [][]ModelDelta
	idx   int
}

func (m *scriptedStopModel) Name() string { return "scripted-stop" }

func (m *scriptedStopModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	ch := make(chan ModelDelta, 8)
	var batch []ModelDelta
	if m.idx < len(m.turns) {
		batch = m.turns[m.idx]
	}
	m.idx++
	for _, d := range batch {
		ch <- d
	}
	close(ch)
	return ch, nil
}

// TestP101_CorePreservesLengthAndFlagsUncertainStops 验证：
// 1. length 即使后面再收到 stop，也不会被覆盖，仍走 T8 截断续写；
// 2. unknown / content_filter 不会伪装为 completed，同时保留已收到的文本。
func TestP101_CorePreservesLengthAndFlagsUncertainStops(t *testing.T) {
	t.Run("length_not_overwritten_by_trailing_stop", func(t *testing.T) {
		m := &scriptedStopModel{
			turns: [][]ModelDelta{
				{{Text: "part1"}, {Stop: "length"}, {Stop: "stop"}},
				{{Text: "part2"}, {Stop: "stop"}},
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res := s.Run(context.Background(), "go")
		if res.Reason != "completed" {
			t.Fatalf("续写完成后应为 completed，实得 %q", res.Reason)
		}
		if res.TurnsRun != 2 {
			t.Fatalf("length 应触发第 2 轮续写，实得 TurnsRun=%d", res.TurnsRun)
		}
		if res.Final != "part2" {
			t.Fatalf("final=%q want part2", res.Final)
		}
	})

	t.Run("unknown_stop_is_incomplete_stop", func(t *testing.T) {
		m := &scriptedStopModel{
			turns: [][]ModelDelta{
				{{Text: "partial answer"}, {Stop: "unknown"}},
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res := s.Run(context.Background(), "go")
		if res.Reason != "incomplete-stop" {
			t.Fatalf("缺失/未知结束原因不应报 completed，期望 incomplete-stop，实得 %q", res.Reason)
		}
		if res.Final != "partial answer" {
			t.Fatalf("应保留已有文本，实得 %q", res.Final)
		}
	})

	t.Run("content_filter_is_not_completed", func(t *testing.T) {
		m := &scriptedStopModel{
			turns: [][]ModelDelta{
				{{Text: "filtered answer"}, {Stop: "content_filter"}},
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
		res := s.Run(context.Background(), "go")
		if res.Reason != "content-filter" {
			t.Fatalf("content_filter 不应报 completed，期望 content-filter，实得 %q", res.Reason)
		}
		if res.Final != "filtered answer" {
			t.Fatalf("应保留已有文本，实得 %q", res.Final)
		}
	})
}
