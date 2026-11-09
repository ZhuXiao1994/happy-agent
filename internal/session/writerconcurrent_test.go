package session

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 并发 Append 不能让 JSONL 行交错。
//
// 里程碑 92 起工具调用改为即时落盘（防强制终止丢记录），
// 于是 Append 会被 sink 的 goroutine 和主循环同时调用。
func TestWriterAppendConcurrent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	if err := s.Ensure("/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	w, err := s.NewSession("/tmp/ws", "mock")
	if err != nil {
		t.Fatal(err)
	}

	const n = 40
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = w.Append(Record{T: "tool_call", ID: "Read", Text: strings.Repeat("x", 100)})
		}()
	}
	wg.Wait()
	w.Close()

	p := filepath.Join(s.sessionsDir(), w.ID()+".jsonl")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != n+1 { // +1 是 meta 行
		t.Fatalf("应有 %d 条记录（含 meta），实得 %d", n+1, len(lines))
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, "{") || !strings.HasSuffix(l, "}") {
			t.Fatalf("第 %d 行不是完整 JSON（可能交错）: %q", i, l)
		}
	}
}

// Close 之后 Append 应报错，而不是 panic 或写入已关闭的句柄。
func TestWriterAppendAfterClose(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	s.Ensure("/tmp/ws")
	w, _ := s.NewSession("/tmp/ws", "mock")
	w.Close()

	if err := w.Append(Record{T: "user", Text: "x"}); err == nil {
		t.Error("关闭后 Append 应返回错误")
	}
}
