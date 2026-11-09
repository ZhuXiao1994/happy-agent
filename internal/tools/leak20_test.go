package tools

import (
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestBashNoLeakUnderRepeatedTimeout(t *testing.T) {
	dir, _ := os.MkdirTemp(".", "leak2-")
	defer os.RemoveAll(dir)

	b := &Bash{Root: dir, Timeout: 300 * time.Millisecond}
	b.Exec(t.Context(), json.RawMessage(`{"command":"echo warm"}`))
	time.Sleep(300 * time.Millisecond)
	runtime.GC()
	base := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		b.Exec(t.Context(), json.RawMessage(`{"command":"ping -n 300 127.0.0.1"}`))
	}
	// 给后台清理留时间
	time.Sleep(4 * time.Second)
	runtime.GC()
	after := runtime.NumGoroutine()

	t.Logf("20 次超时：goroutine %d → %d（差 %d）", base, after, after-base)
	if after-base > 5 {
		t.Errorf("goroutine 增长 %d，仍有泄漏", after-base)
	}
}
