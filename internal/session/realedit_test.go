package session

import (
	"os"
	"path/filepath"
	"testing"
)

// 模拟真实编辑：改文件 → 快照 → 再改 → 再快照。
// 同时模拟"同一 turn 里多次快照同一文件"（内容没变）。
func TestSnapshotRealEditPattern(t *testing.T) {
	base, _ := os.MkdirTemp(".", "real-")
	defer os.RemoveAll(base)

	target := filepath.Join(base, "code.go")
	os.WriteFile(target, []byte("package main\nfunc a() {}\n"), 0o644)
	snap := NewSnapshot(filepath.Join(base, "snaps"), "s1")

	// 场景 A：同一文件在同一内容下被快照 10 次（多个 turn 但内容没动）
	for i := 0; i < 10; i++ {
		snap.Save(target)
	}
	nA, _ := countFiles(filepath.Join(base, "snaps"))
	t.Logf("内容不变的 10 次保存 → %d 个文件", nA)

	// 场景 B：真实编辑 5 次，每次内容不同
	contents := []string{
		"package main\nfunc a() {}\nfunc b() {}\n",
		"package main\nfunc a() {}\nfunc b() {}\nfunc c() {}\n",
		"package main\nfunc a() {}\nfunc c() {}\n",
		"package main\nfunc c() {}\n",
		"package main\n",
	}
	for _, c := range contents {
		snap.Save(target)
		os.WriteFile(target, []byte(c), 0o644)
	}
	nB, _ := countFiles(filepath.Join(base, "snaps"))
	t.Logf("再加 5 次真实编辑 → 累计 %d 个文件（期望 6：1 份初始 + 5 份历史）", nB)

	if nB > 7 {
		t.Errorf("去重没生效：%d 个文件", nB)
	}
}

func countFiles(dir string) (int, int64) {
	n := 0
	var total int64
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			n++
			total += info.Size()
		}
		return nil
	})
	return n, total
}
