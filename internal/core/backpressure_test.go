package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 07 §4.3 的实际形态：emit 是同步回调，慢 UI 会反压循环。
// 测试：慢回调下循环实际被拖慢多少（量化反压影响）。
func TestSlowEventSinkBackpressures(t *testing.T) {
	const delay = 2 * time.Millisecond
	var events int

	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		// 产生 100 个文本增量
		out := make([]ModelDelta, 0, 101)
		for i := 0; i < 100; i++ {
			out = append(out, ModelDelta{Text: "x"})
		}
		return append(out, ModelDelta{Stop: "stop"})
	}}

	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
		OnEvent: func(e Event) {
			events++
			time.Sleep(delay) // 模拟慢 UI
		},
	})

	start := time.Now()
	s.Run(context.Background(), "hi")
	elapsed := time.Since(start)

	t.Logf("事件数=%d 耗时=%v（每次回调 %v）", events, elapsed, delay)
	// 同步回调下，耗时必然 ≥ 事件数 × 延迟
	expect := time.Duration(events) * delay
	if elapsed < expect {
		t.Fatalf("同步回调应产生反压：耗时应 ≥ %v，实得 %v", expect, elapsed)
	}
	t.Logf("反压确认：UI 慢 → 循环慢（设计如此，无缓冲）")
}

// 但循环不应因此死锁或超时。
func TestSlowSinkDoesNotDeadlock(t *testing.T) {
	done := make(chan struct{})
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: strings.Repeat("y", 50)}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
		OnEvent: func(e Event) { time.Sleep(time.Millisecond) },
	})
	go func() {
		s.Run(context.Background(), "x")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("慢回调导致死锁")
	}
}
