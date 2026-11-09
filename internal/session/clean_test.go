package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 里程碑 60：快照备份只增不减。实测改一个 5KB 文件 30 轮积累 287KB。
// 清理必须保留"仍在 undo 索引里被引用"的备份，否则 /undo 会失效。
func TestCleanRemovesOnlyExpiredUnreferenced(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "s1")
	os.MkdirAll(sessDir, 0o755)

	old := filepath.Join(sessDir, "old-unreferenced.txt")
	fresh := filepath.Join(sessDir, "fresh-unreferenced.txt")
	oldKept := filepath.Join(sessDir, "old-but-referenced.txt")

	for _, p := range []string{old, fresh, oldKept} {
		os.WriteFile(p, []byte("data"), 0o644)
	}
	// old 和 oldKept 设为 20 天前
	past := time.Now().Add(-20 * 24 * time.Hour)
	os.Chtimes(old, past, past)
	os.Chtimes(oldKept, past, past)

	keep := map[string]bool{oldKept: true}

	rep, err := Clean(dir, 14*24*time.Hour, keep)
	if err != nil {
		t.Fatal(err)
	}

	if rep.RemovedFiles != 1 {
		t.Fatalf("应只删 1 个（过期且无引用），实得 %d", rep.RemovedFiles)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("过期且无引用的备份应被删除")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("未过期的备份不应删除")
	}
	if _, err := os.Stat(oldKept); err != nil {
		t.Error("被 undo 索引引用的备份即使过期也不能删")
	}
}

// 空目录清理。
func TestPruneEmptyDirs(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "s-empty")
	nonEmpty := filepath.Join(dir, "s-full")
	os.MkdirAll(empty, 0o755)
	os.MkdirAll(nonEmpty, 0o755)
	os.WriteFile(filepath.Join(nonEmpty, "a.txt"), []byte("x"), 0o644)

	PruneEmptyDirs(dir)

	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Error("空目录应被清理")
	}
	if _, err := os.Stat(nonEmpty); err != nil {
		t.Error("非空目录不应被清理")
	}
}

// SnapshotSize 统计正确。
func TestSnapshotSize(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "s1"), 0o755)
	os.WriteFile(filepath.Join(dir, "s1", "a.txt"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(dir, "s1", "b.txt"), []byte("123"), 0o644)

	files, bytes := SnapshotSize(dir)
	if files != 2 || bytes != 8 {
		t.Fatalf("应 2 个文件 8 字节，实得 %d 个 %d 字节", files, bytes)
	}
}
