package tools

import (
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"
)

// 反复执行会超时的 Bash 命令，确认 goroutine 数不持续增长。
func TestBashNoGoroutineLeak(t *testing.T) {
	// 不用 t.TempDir()：超时的子进程可能在测试结束时仍短暂持有工作目录，
	// 导致 TempDir 的自动清理失败并让测试变红（与泄漏本身无关）。
	dir, err := os.MkdirTemp(".", "bashleak-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	b := &Bash{Root: dir, Timeout: 500 * time.Millisecond}
	// 先跑一次热身，把各种一次性 goroutine 起起来
	b.Exec(t.Context(), json.RawMessage(`{"command":"echo warm"}`))
	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	base := runtime.NumGoroutine()

	for i := 0; i < 8; i++ {
		// ping/n -n 200 在 64 位 Windows 上会跑很久，强制超时
		b.Exec(t.Context(), json.RawMessage(`{"command":"ping -n 200 127.0.0.1"}`))
	}
	time.Sleep(3 * time.Second)
	runtime.GC()
	after := runtime.NumGoroutine()

	t.Logf("goroutine: %d → %d（差 %d，8 次超时命令）", base, after, after-base)
	if after-base > 8 {
		t.Errorf("goroutine 增长 %d，可能存在泄漏", after-base)
	}
}
