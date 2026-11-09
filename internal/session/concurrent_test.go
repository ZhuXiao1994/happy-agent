package session

import (
	"path/filepath"
	"sync"
	"testing"
)

// 并发 upsertIndex 不应丢条目。
// 这是"读-改-写"的经典竞态：两个进程同时读到 N 条，各加自己那条写回，
// 后写的覆盖先写的，丢一条。
func TestConcurrentUpsertIndex(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	if err := s.Ensure("/tmp/ws"); err != nil {
		t.Fatal(err)
	}

	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e := IndexEntry{
				ID:    "id-" + itoa10(i),
				File:  "f-" + itoa10(i) + ".jsonl",
				Turns: 1,
			}
			_ = s.upsertIndex(e)
		}(i)
	}
	wg.Wait()

	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("写入 %d 条，实际保留 %d 条", n, len(entries))
	if len(entries) != n {
		t.Errorf("并发写入丢条目：期望 %d，实得 %d（读-改-写竞态）", n, len(entries))
	}
	_ = filepath.Base(dir)
}

func itoa10(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
