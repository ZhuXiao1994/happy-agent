package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 反复 NewSession + Close，确认句柄不泄漏。
// 用 runtime.NumGoroutine + 能否删除目录作为间接判据
// （Windows 上文件被占用时目录删不掉）。
func TestNewSessionNoHandleLeak(t *testing.T) {
	base, err := os.MkdirTemp(".", "sessleak-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)

	s := NewStore(base, "/tmp/ws")
	if err := s.Ensure("/tmp/ws"); err != nil {
		t.Fatal(err)
	}

	runtime.GC()
	base0 := runtime.NumGoroutine()

	for i := 0; i < 100; i++ {
		w, err := s.NewSession("/tmp/ws", "mock")
		if err != nil {
			t.Fatalf("第 %d 次 NewSession: %v", i, err)
		}
		if err := w.Append(Record{T: "user", Text: "hi"}); err != nil {
			t.Fatalf("第 %d 次 Append: %v", i, err)
		}
		w.NoteTurn("t")
		if err := w.Close(); err != nil {
			t.Fatalf("第 %d 次 Close: %v", i, err)
		}
	}

	runtime.GC()
	after := runtime.NumGoroutine()
	t.Logf("100 次 NewSession/Close：goroutine %d → %d", base0, after)

	// 关键判据：目录能不能删（Windows 上文件被占用就删不掉）
	dir := filepath.Join(base, "projects")
	if err := os.RemoveAll(dir); err != nil {
		t.Errorf("会话目录删不掉，可能有句柄未释放: %v", err)
	} else {
		t.Log("✓ 会话目录可正常删除，无句柄泄漏")
	}
}
