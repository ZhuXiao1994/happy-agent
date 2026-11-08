package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
)

func TestUndoRestoresFile(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "undo-index.json"))

	target := filepath.Join(dir, "a.go")
	os.WriteFile(target, []byte("original"), 0o644)

	u.BeginTurn()
	u.Note(target)
	os.WriteFile(target, []byte("modified"), 0o644)

	n, err := u.Undo(1)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("回滚文件数=%d want 1", n)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "original" {
		t.Fatalf("应恢复为 original，实得 %q", data)
	}
}

func TestUndoMultipleTurns(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "undo-index.json"))

	target := filepath.Join(dir, "a.go")
	os.WriteFile(target, []byte("v1"), 0o644)

	// turn1
	u.BeginTurn()
	u.Note(target)
	os.WriteFile(target, []byte("v2"), 0o644)
	u.BeginTurn()

	// turn2
	u.Note(target)
	os.WriteFile(target, []byte("v3"), 0o644)

	if u.Depth() != 2 {
		t.Fatalf("depth=%d want 2", u.Depth())
	}
	if _, err := u.Undo(2); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "v1" {
		t.Fatalf("回滚两轮应回到 v1，实得 %q", data)
	}
}

func TestUndoNothing(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "undo-index.json"))
	if _, err := u.Undo(1); err == nil {
		t.Fatal("无改动时应报错")
	}
}

func TestUndoDeletedNewFile(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "undo-index.json"))

	target := filepath.Join(dir, "new.go")
	u.BeginTurn()
	u.Note(target) // 记录"原本不存在"
	os.WriteFile(target, []byte("created"), 0o644)

	if _, err := u.Undo(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("回滚应删除新建文件")
	}
}

func TestShortTime(t *testing.T) {
	got := shortTime("2026-11-09T01:23:45+08:00")
	if got != "11-09 01:23" {
		t.Fatalf("shortTime=%q", got)
	}
	if shortTime("bogus") != "bogus" {
		t.Fatal("解析失败应原样返回")
	}
}

func TestUndoPersistsAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	snapDir := filepath.Join(dir, ".snaps")
	idx := filepath.Join(dir, "undo-index.json")
	target := filepath.Join(dir, "a.go")
	os.WriteFile(target, []byte("original"), 0o644)

	// 进程 1：记录快照并改文件
	u1 := NewUndoStack(session.NewSnapshot(snapDir, "s1"), idx)
	u1.BeginTurn()
	u1.Note(target)
	os.WriteFile(target, []byte("modified"), 0o644)

	// 进程 2：新建实例，应能从磁盘恢复并回滚
	u2 := NewUndoStack(session.NewSnapshot(snapDir, "s1"), idx)
	if u2.Depth() == 0 {
		t.Fatal("新实例应从磁盘加载 undo 记录")
	}
	n, err := u2.Undo(1)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("回滚文件数=%d", n)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "original" {
		t.Fatalf("跨进程回滚失败，实得 %q", data)
	}
}
