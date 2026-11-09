package core

import (
	"context"
	"sync/atomic"
	"testing"
)

// 断言：Session 的事件回调串行发生，不会同时在两个 goroutine 里跑。
//
// 这条事实支撑了上层的假设——`session.Writer` 的 `Append` / `NoteTurn`
// 不需要跨 goroutine 的同步（里程碑 107 追查确认：
// `Session.emit` 是同步直接调用，`loop.go` 里 `go func` 数量为 0）。
//
// 如果将来 Core 改成并发执行工具，这个测试会失败，
// 提醒去检查 Writer 的并发安全。
func TestEventsAreSerialSingleGoroutine(t *testing.T) {
	var inFlight int32
	var maxInFlight int32

	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		if reqHasToolResult(req) {
			return []ModelDelta{{Text: "好了"}, {Stop: "stop"}}
		}
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Read", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	s := NewSession(LoopConfig{
		Model: m,
		Tools: &stubRunner{outcomes: map[string]ToolOutcome{
			"Read": {Content: "x", Summary: "ok"},
		}},
		MaxTurns: 5,
		OnEvent: func(e Event) {
			n := atomic.AddInt32(&inFlight, 1)
			for {
				cur := atomic.LoadInt32(&maxInFlight)
				if n <= cur || atomic.CompareAndSwapInt32(&maxInFlight, cur, n) {
					break
				}
			}
			// 留出交错窗口：如果真的有并发，别的 goroutine 会在这里进来
			for i := 0; i < 200; i++ {
				_ = i
			}
			atomic.AddInt32(&inFlight, -1)
		},
	})

	res := s.Run(context.Background(), "读一下")
	if got := atomic.LoadInt32(&maxInFlight); got != 1 {
		t.Errorf("事件回调出现并发：最大同时 %d 个（期望 1）。Core 已不再串行，请检查 Writer 的并发安全", got)
	}
	if res.Reason != "completed" {
		t.Fatalf("应正常完成，实得 %s", res.Reason)
	}
	t.Logf("最大并发回调数 = %d", atomic.LoadInt32(&maxInFlight))
}

// reqHasToolResult 判断这条请求里是否已经有工具结果（用于让桩模型推进到下一轮）。
func reqHasToolResult(req ModelRequest) bool {
	for _, msg := range req.Messages {
		if msg.Role == RoleTool {
			return true
		}
	}
	return false
}
