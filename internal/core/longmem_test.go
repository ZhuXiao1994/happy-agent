package core

import (
	"context"
	"runtime"
	"testing"
)

// 长会话的内存增长（里程碑 118）。
//
// 压缩逻辑的单元测试很多，但从没测过"跑 100 轮之后内存涨了多少"。
// 这里用 ReadMemStats 看：如果压缩生效，内存应该稳定在一个水位附近，
// 而不是随轮次线性增长。
func TestLongSessionMemoryBounded(t *testing.T) {
	const turns = 100
	const budget = 8000 // token 预算

	// 每轮产出约 200 字符的内容 + 一次工具调用
	bigText := ""
	for i := 0; i < 2000; i++ {
		bigText += "字"
	}

	var round int
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		round++
		if round%2 == 1 {
			return []ModelDelta{
				{Text: bigText},
				{ToolIndex: 0, ToolID: "c", ToolName: "Read", ToolArgs: `{"path":"a.txt"}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: bigText}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m,
		Tools: &stubRunner{outcomes: map[string]ToolOutcome{
			"Read": {Content: bigText, Summary: "ok"},
		}},
		MaxTurns: 3, ContextBudget: budget,
	})

	// 统计历史里实际存了多少字符——这才是真正决定内存和 token 的量
	charCount := func() int {
		n := 0
		for _, msg := range s.History().Snapshot() {
			n += len(msg.Text)
		}
		return n
	}
	record := func(label string) uint64 {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		t.Logf("%-10s heap=%d KB  msgs=%d  字符=%d", label, ms.HeapAlloc/1024, len(s.History().Snapshot()), charCount())
		return ms.HeapAlloc
	}

	record("起始")
	var after10, after50, after100 uint64
	for i := 1; i <= turns; i++ {
		s.Run(context.Background(), "读取 a.txt 并说明内容")
		switch i {
		case 10:
			after10 = record("10 轮")
		case 50:
			after50 = record("50 轮")
		case 100:
			after100 = record("100 轮")
		}
	}

	// 内存不应该随轮次线性增长
	if after100 > after10*5 && after100 > 50*1024*1024 {
		t.Errorf("100 轮后堆内存 %d KB 是 10 轮时 %d KB 的 %d 倍，疑似无界增长",
			after100/1024, after10/1024, after100/after10)
	}
	t.Logf("增长率: 50轮/10轮 = %.1f，100轮/50轮 = %.1f",
		float64(after50)/float64(after10), float64(after100)/float64(after50))
}
