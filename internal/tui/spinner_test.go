package tui

import (
	"bufio"
	"os"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
)

// newSpinnerTestREPL 构造一个非交互 REPL（spinner 走静态提示分支），
// 输出落到临时文件，便于断言。
func newSpinnerTestREPL(t *testing.T) (*REPL, *os.File) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "spinner-*.txt")
	if err != nil {
		t.Fatalf("无法创建临时文件: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return &REPL{out: bufio.NewWriter(f)}, f
}

// 非交互模式：startSpinner 打一行静态提示，stop 幂等不 panic。
func TestSpinner_NonInteractiveStaticLine(t *testing.T) {
	r, f := newSpinnerTestREPL(t)
	stop := r.startSpinner()
	stop()
	stop() // 幂等：第二次调用不应 panic
	r.out.Flush()

	b, _ := os.ReadFile(f.Name())
	got := string(b)
	if !strings.Contains(got, "正在请求模型") {
		t.Fatalf("应包含 loading 提示，实际输出: %q", got)
	}
}

// startSpinner 重复调用应复用同一条停止函数（不叠加两个 loading）。
func TestSpinner_IdempotentStart(t *testing.T) {
	r, _ := newSpinnerTestREPL(t)
	stop1 := r.startSpinner()
	stop2 := r.startSpinner()
	if r.loadingStop == nil {
		t.Fatal("loadingStop 应已设置")
	}
	stop1()
	if r.loadingStop != nil {
		t.Fatal("stop 后 loadingStop 应清空")
	}
	_ = stop2
}

// sink 收到首个事件应调用 loadingStop 擦掉 loading 行。
func TestSpinner_SinkStopsOnFirstEvent(t *testing.T) {
	r, f := newSpinnerTestREPL(t)
	r.startSpinner()

	sink := r.EventSink()
	sink(core.Event{Kind: core.EvTextDelta, Text: &core.TextDelta{Delta: "hi"}})
	r.out.Flush()

	if r.loadingStop != nil {
		t.Fatal("首个事件后 loadingStop 应已被 sink 清空")
	}
	b, _ := os.ReadFile(f.Name())
	got := string(b)
	// 非交互分支：先有一行 loading 提示，随后是实际文本。
	if !strings.Contains(got, "正在请求模型") {
		t.Fatalf("应包含 loading 提示，实际: %q", got)
	}
	if !strings.Contains(got, "hi") {
		t.Fatalf("应包含文本增量，实际: %q", got)
	}
}

// 交互模式：真跑动画 goroutine，stop 后必须干净退出、无残留协程写文件。
func TestSpinner_InteractiveStopsClean(t *testing.T) {
	r, f := newSpinnerTestREPL(t)
	r.interactive = true
	stop := r.startSpinner()
	time.Sleep(30 * time.Millisecond) // 让动画走一两帧
	stop()
	r.out.Flush()

	// stop 后再睡一会儿，确认没有后台帧继续写（否则会读到动画字符）。
	sizeAfterStop := fileSize(t, f.Name())
	time.Sleep(60 * time.Millisecond)
	if fileSize(t, f.Name()) != sizeAfterStop {
		t.Fatal("stop 后仍有后台写入，spinner goroutine 未退出")
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat 失败: %v", err)
	}
	return fi.Size()
}

// 秒回场景：start 后立刻 stop，必须补足 spinnerMinVisible 才返回，
// 否则用户根本看不到 loading（这是 1+1 场景暴露的问题）。
func TestSpinner_MinVisibleDuration(t *testing.T) {
	r, _ := newSpinnerTestREPL(t)
	r.interactive = true
	start := time.Now()
	stop := r.startSpinner()
	stop()
	elapsed := time.Since(start)
	// 允许一点调度误差，但必须接近 spinnerMinVisible。
	if elapsed < spinnerMinVisible-20*time.Millisecond {
		t.Fatalf("stop 过快返回（%v），未补足最短可见时长 %v", elapsed, spinnerMinVisible)
	}
}

// 无可见内容的空事件（EvTurnStarted 等）不得让 spinner 停下——
// 否则 spinner 早早消失、用户盯空白等首字，体验比没 loading 还差。
func TestSpinner_EmptyEventDoesNotStop(t *testing.T) {
	r, _ := newSpinnerTestREPL(t)
	r.startSpinner()
	sink := r.EventSink()

	// 空事件：不应停止 loading。
	sink(core.Event{Kind: core.EvTurnStarted})
	sink(core.Event{Kind: core.EvTextDone})
	if r.loadingStop == nil {
		t.Fatal("空事件不应停止 spinner，但 loadingStop 已被清空")
	}

	// 真文本事件：这次必须停止。
	sink(core.Event{Kind: core.EvTextDelta, Text: &core.TextDelta{Delta: "x"}})
	if r.loadingStop != nil {
		t.Fatal("可见文本事件应停止 spinner，但 loadingStop 仍在")
	}
}
