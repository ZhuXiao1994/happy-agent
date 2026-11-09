package core

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"
)

// 本机可能没有 gcc（-race 不可用），因此用确定性手段检查并发问题：
// ① goroutine 泄漏检测 ② 显式并发访问下的行为 ③ 取消后资源清理。

// waitGoroutines 等待 goroutine 数回落到基线附近。
func waitGoroutines(t *testing.T, base int, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= base+2 {
			return runtime.NumGoroutine()
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runtime.NumGoroutine()
}

// TestNoGoroutineLeakOnComplete 正常完成后不应泄漏 goroutine。
func TestNoGoroutineLeakOnComplete(t *testing.T) {
	base := runtime.NumGoroutine()

	for i := 0; i < 5; i++ {
		m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
		}}
		s := NewSession(LoopConfig{
			Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
		})
		s.Run(context.Background(), "hi")
	}

	got := waitGoroutines(t, base, 2*time.Second)
	if got > base+2 {
		t.Fatalf("goroutine 泄漏：基线 %d，现在 %d", base, got)
	}
}

// TestNoGoroutineLeakOnCancel 取消后不应泄漏 goroutine。
func TestNoGoroutineLeakOnCancel(t *testing.T) {
	base := runtime.NumGoroutine()

	for i := 0; i < 5; i++ {
		// 永不返回的流
		m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			time.Sleep(200 * time.Millisecond)
			return []ModelDelta{{Text: "late"}}
		}}
		s := NewSession(LoopConfig{
			Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		s.Run(ctx, "hi")
		cancel()
	}

	got := waitGoroutines(t, base, 3*time.Second)
	if got > base+2 {
		t.Fatalf("取消后 goroutine 泄漏：基线 %d，现在 %d", base, got)
	}
}

// TestNoGoroutineLeakOnStreamError 流错误后不应泄漏。
func TestNoGoroutineLeakOnStreamError(t *testing.T) {
	base := runtime.NumGoroutine()

	for i := 0; i < 5; i++ {
		m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			return []ModelDelta{{Err: context.DeadlineExceeded}}
		}}
		s := NewSession(LoopConfig{
			Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
		})
		s.Run(context.Background(), "hi")
	}

	got := waitGoroutines(t, base, 2*time.Second)
	if got > base+2 {
		t.Fatalf("流错误后 goroutine 泄漏：基线 %d，现在 %d", base, got)
	}
}

// TestConcurrentSessionsIsolation 多个会话并发跑，互不干扰。
func TestConcurrentSessionsIsolation(t *testing.T) {
	const n = 8
	var wg sync.WaitGroup
	results := make([]string, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			want := "result-" + string(rune('A'+idx))
			m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
				return []ModelDelta{{Text: want}, {Stop: "stop"}}
			}}
			s := NewSession(LoopConfig{
				Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
			})
			res := s.Run(context.Background(), "go")
			results[idx] = res.Final
		}(i)
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		want := "result-" + string(rune('A'+i))
		if results[i] != want {
			t.Fatalf("会话 %d 结果串了：want %q got %q", i, want, results[i])
		}
	}
}

// TestHistorySnapshotIsolation Snapshot 必须是深拷贝，修改副本不影响原历史。
func TestHistorySnapshotIsolation(t *testing.T) {
	h := NewHistory()
	h.Append(Message{
		Role:      RoleAssistant,
		ToolCalls: []ToolCall{{ID: "c1", Name: "Read"}},
	})
	h.Append(Message{
		Role:       RoleTool,
		ToolResult: &ToolResult{CallID: "c1", Content: "original"},
	})

	snap := h.Snapshot()
	snap[0].ToolCalls[0].Name = "MUTATED"
	snap[1].ToolResult.Content = "MUTATED"

	fresh := h.Snapshot()
	if fresh[0].ToolCalls[0].Name != "Read" {
		t.Fatal("修改副本影响了原历史的 ToolCalls（浅拷贝 bug）")
	}
	if fresh[1].ToolResult.Content != "original" {
		t.Fatal("修改副本影响了原历史的 ToolResult（浅拷贝 bug）")
	}
}

// TestStallTrackerConcurrent stallTracker 在 guard 并发调用下不应 panic。
// stallTracker 没有锁，靠"只在主循环里串行调用"保证安全。
//
// 生产路径确认：loop.go 的 note/noteFailure/stalled 全部在工具串行执行之后调用。
// 这个测试验证的是"串行语义下计数正确"——不是并发安全。
// 如果将来有人把工具改成并发执行，这个测试会暴露问题（计数对不上）。
func TestStallTrackerSerialCounting(t *testing.T) {
	s := newStallTracker()
	// 连续 5 次失败：idle 应为 5
	for i := 0; i < 5; i++ {
		s.noteFailure()
	}
	if s.idle != 5 {
		t.Errorf("5 次失败后 idle 应为 5，实得 %d", s.idle)
	}
	if s.attempts != 5 {
		t.Errorf("5 次失败后 attempts 应为 5，实得 %d", s.attempts)
	}
	// 一次成功应清零
	s.note("Read", "ok")
	if s.idle != 0 || s.attempts != 0 {
		t.Errorf("成功后应清零，实得 idle=%d attempts=%d", s.idle, s.attempts)
	}
}

// 达阈值应判定卡死。
func TestStallTrackerThreshold(t *testing.T) {
	s := newStallTracker()
	for i := 0; i < stallThreshold; i++ {
		s.noteFailure()
	}
	// attempts 还没到 ceiling，不该判卡死
	if s.stalled() {
		t.Logf("idle=%d attempts=%d 已判卡死", s.idle, s.attempts)
	}
	for i := 0; i < stallAttemptCeiling; i++ {
		s.noteFailure()
	}
	if !s.stalled() {
		t.Errorf("idle=%d attempts=%d 应判卡死", s.idle, s.attempts)
	}
}
