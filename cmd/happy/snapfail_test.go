package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
)

// 快照失败必须能被检测到——否则用户以为能 /undo，实际回不去。
func TestSnapshotFailureRecorded(t *testing.T) {
	dir := t.TempDir()
	// 让快照根目录指向一个文件，必然创建失败
	blocker := filepath.Join(dir, "blocked")
	os.WriteFile(blocker, []byte("x"), 0o644)

	snap := session.NewSnapshot(blocker, "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "idx.json"))

	target := filepath.Join(dir, "a.txt")
	os.WriteFile(target, []byte("orig"), 0o644)

	u.Note(target) // 应失败并记录

	if err := u.LastError(); err == nil {
		t.Fatal("快照失败应被记录，实际 LastError() 返回 nil")
	} else {
		t.Logf("记录到的错误: %v", err)
	}
}

// 正常情况不应报告错误。
func TestSnapshotSuccessNoError(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, "snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "idx.json"))

	target := filepath.Join(dir, "a.txt")
	os.WriteFile(target, []byte("orig"), 0o644)
	u.Note(target)

	if err := u.LastError(); err != nil {
		t.Fatalf("正常快照不应报错: %v", err)
	}
}
