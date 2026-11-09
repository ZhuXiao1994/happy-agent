package session

import (
	"os"
	"path/filepath"
	"testing"
)

// /undo 必须把只读属性也恢复回去（里程碑 64）。
// 场景：agent 为写入去掉了只读属性，回滚后文件应恢复只读。
func TestRestoreReadOnlyAttr(t *testing.T) {
	dir := t.TempDir()
	snap := NewSnapshot(filepath.Join(dir, "snaps"), "s1")

	p := filepath.Join(dir, "ro.txt")
	os.WriteFile(p, []byte("orig"), 0o644)
	os.Chmod(p, 0o444) // 设只读

	entry, err := snap.Save(p)
	if err != nil {
		t.Fatal(err)
	}
	if !entry.ReadOnly {
		t.Fatalf("应记录为只读，实得 ReadOnly=false")
	}

	// 模拟 agent 去掉只读后写入新内容
	os.Chmod(p, 0o644)
	os.WriteFile(p, []byte("changed"), 0o644)

	// 回滚
	if err := snap.Restore(entry); err != nil {
		t.Fatalf("回滚失败: %v", err)
	}

	got, _ := os.ReadFile(p)
	if string(got) != "orig" {
		t.Fatalf("内容应恢复为 orig，实得 %q", got)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm()&0o200 != 0 {
		t.Errorf("只读属性应被恢复，实得 perm=%v", info.Mode().Perm())
	}
	os.Chmod(p, 0o644) // 清理
}

// 原本可写的文件，回滚后仍可写。
func TestRestoreWritableStays(t *testing.T) {
	dir := t.TempDir()
	snap := NewSnapshot(filepath.Join(dir, "snaps"), "s1")
	p := filepath.Join(dir, "rw.txt")
	os.WriteFile(p, []byte("orig"), 0o644)

	entry, _ := snap.Save(p)
	if entry.ReadOnly {
		t.Fatal("可写文件不应被记为只读")
	}
	os.WriteFile(p, []byte("changed"), 0o644)
	if err := snap.Restore(entry); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm()&0o200 == 0 {
		t.Errorf("可写文件回滚后应仍可写，实得 perm=%v", info.Mode().Perm())
	}
}
