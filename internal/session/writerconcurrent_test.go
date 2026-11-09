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

// Append（sink 的 goroutine）与 NoteTurn（主循环）会并发。
//
// 局限：**这个测试无法证明竞态存在**。没有 -race（本机无 cgo）时，
// entry 的读写太快，几乎不会真正交错；我做过变异验证（去掉 NoteTurn 的锁）
// 它仍然通过。它只能保证"加锁后文件不会损坏"，
// 竞态的证明需要 -race，那需要 CGO_ENABLED=1 + gcc。
//
// 真实场景：里程碑 92 把工具调用改成即时落盘后，sink 在别的 goroutine 里
// 调 Append，而主循环这边同时在记轮次。原来 NoteTurn 没加锁，
// 而 Close 又在锁内读 entry —— 三方共享同一个 entry 字段。
func TestWriterConcurrentAppendAndNoteTurn(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	s.Ensure("/tmp/ws")
	w, err := s.NewSession("/tmp/ws", "mock")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = w.Append(Record{T: "tool_call", ID: "Read", Text: "{}"})
		}()
		go func() {
			defer wg.Done()
			w.NoteTurn("某个标题")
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
	if len(lines) != 21 { // meta + 20 条 tool_call
		t.Fatalf("应有 21 行，实得 %d", len(lines))
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, "{") || !strings.HasSuffix(l, "}") {
			t.Fatalf("第 %d 行损坏: %q", i, l)
		}
	}
}
