package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotSaveRestore(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a.go")
	os.WriteFile(target, []byte("original"), 0o644)

	s := NewSnapshot(filepath.Join(dir, "snaps"), "s1")
	e, err := s.Save(target)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Existed {
		t.Fatal("应记录为已存在")
	}

	// 修改文件后回滚
	os.WriteFile(target, []byte("modified"), 0o644)
	if err := s.Restore(e); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "original" {
		t.Fatalf("回滚失败: %s", data)
	}
}

func TestSnapshotRestoreNewFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "new.go")

	s := NewSnapshot(filepath.Join(dir, "snaps"), "s1")
	e, err := s.Save(target)
	if err != nil {
		t.Fatal(err)
	}
	if e.Existed {
		t.Fatal("不存在的文件应记录 Existed=false")
	}

	// 模拟工具新建了文件
	os.WriteFile(target, []byte("created"), 0o644)
	if err := s.Restore(e); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("回滚应删除新建文件")
	}
}
