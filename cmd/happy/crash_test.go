package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 崩溃时能落盘，方便事后排查。
func TestCrashLogWritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HAPPY_HOME", home)

	path := writeCrashLog("测试用 panic")
	if path == "" {
		t.Fatal("应返回日志路径")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("日志没写成功: %v", err)
	}
	s := string(data)
	for _, want := range []string{"崩溃报告", "panic:", "测试用 panic", "平台:"} {
		if !strings.Contains(s, want) {
			t.Errorf("日志应含 %q", want)
		}
	}
	t.Logf("日志大小 %d 字节，路径 %s", len(data), filepath.Base(path))
}

// 崩溃日志数量有上限。
func TestCrashLogsPruned(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HAPPY_HOME", home)
	os.MkdirAll(home, 0o755)

	for i := 0; i < 15; i++ {
		writeCrashLog("x")
	}
	entries, _ := os.ReadDir(home)
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "crash-") {
			n++
		}
	}
	if n > 10 {
		t.Fatalf("崩溃日志应最多保留 10 个，实得 %d", n)
	}
}
