package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 同一文件反复修改，快照是否被去重/限量。
// 里程碑 60 曾发现"30 次编辑 5KB 文件 → 287KB 快照"，当时加了保留策略。
func TestSnapshotGrowthBounded(t *testing.T) {
	base, err := os.MkdirTemp(".", "snapleak-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)

	target := filepath.Join(base, "a.txt")
	content := make([]byte, 5000)
	for i := range content {
		content[i] = 'x'
	}
	os.WriteFile(target, content, 0o644)

	snapDir := filepath.Join(base, "snaps")
	snap := NewSnapshot(snapDir, "s1")

	for i := 0; i < 100; i++ {
		if _, err := snap.Save(target); err != nil {
			t.Fatalf("第 %d 次 Save: %v", i, err)
		}
		content[i%len(content)] = byte('a' + i%26)
		os.WriteFile(target, content, 0o644)
	}

	total := int64(0)
	n := 0
	filepath.Walk(snapDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
			n++
		}
		return nil
	})
	t.Logf("100 次快照：%d 个文件，共 %d KB（源文件 5KB）", n, total/1024)

	// 无界增长的话会是 100 × 5KB = 500KB
	if total > 100*5000 {
		t.Errorf("快照总量 %d 字节，超过无去重上限", total)
	}
	runtime.GC()
}
