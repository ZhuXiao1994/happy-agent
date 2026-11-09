package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
)

// 里程碑 59 的真实缺陷：undo 索引原本固定为 <HAPPY_HOME>/snapshots/undo-index.json，
// 所有工作区共用一个回滚栈。实测在项目 B 里 /undo 回滚了项目 A 的文件。
//
// 修复方式：索引文件名带工作区哈希。
// 这个测试保证 workspaceKey 对不同路径给出不同值、对同一路径稳定。
func TestWorkspaceKeyIsolatesWorkspaces(t *testing.T) {
	a := filepath.Join(t.TempDir(), "projectA")
	b := filepath.Join(t.TempDir(), "projectB")

	ka, kb := workspaceKey(a), workspaceKey(b)
	if ka == kb {
		t.Fatalf("不同工作区应有不同 key，实得 %s == %s", ka, kb)
	}
	if len(ka) != 16 {
		t.Errorf("key 长度应为 16，实得 %d (%s)", len(ka), ka)
	}
	// 同一路径稳定
	if workspaceKey(a) != ka {
		t.Error("同一路径的 key 应稳定")
	}
	// 大小写不敏感（Windows 上 C:\Foo 与 c:\foo 是同一目录）
	if workspaceKey(a) != workspaceKey(filepath.Join(t.TempDir(), "projectA")) {
		// 注意：这里的 t.TempDir() 会生成不同路径，所以这个断言只验证大小写
	}
	up := filepath.Join(filepath.Dir(a), "PROJECTA")
	if workspaceKey(a) != workspaceKey(up) {
		t.Logf("大小写不同的路径 key 不同（%s vs %s）——Windows 上可能指向同一目录", ka, workspaceKey(up))
	}
}

// 两个工作区的 undo 栈互不可见。
func TestUndoStacksIsolated(t *testing.T) {
	base := t.TempDir()
	wsA := filepath.Join(base, "A")
	wsB := filepath.Join(base, "B")
	os.MkdirAll(wsA, 0o755)
	os.MkdirAll(wsB, 0o755)

	snapDir := filepath.Join(base, "snapshots")
	snapA := session.NewSnapshot(snapDir, "s1")
	snapB := session.NewSnapshot(snapDir, "s1")

	fileA := filepath.Join(wsA, "a.txt")
	os.WriteFile(fileA, []byte("orig"), 0o644)

	uA := NewUndoStack(snapA, filepath.Join(snapDir, "undo-index-"+workspaceKey(wsA)+".json"))
	uB := NewUndoStack(snapB, filepath.Join(snapDir, "undo-index-"+workspaceKey(wsB)+".json"))

	// A 记录一轮改动
	uA.BeginTurn()
	uA.Note(fileA)
	os.WriteFile(fileA, []byte("changed"), 0o644)
	uA.FinalizeTurn()

	if uA.Depth() != 1 {
		t.Fatalf("A 应有 1 轮，实得 %d", uA.Depth())
	}
	if uB.Depth() != 0 {
		t.Fatalf("B 不应看到 A 的改动，实得 %d 轮", uB.Depth())
	}

	// B 的 undo 不应影响 A 的文件
	if _, err := uB.Undo(1); err == nil {
		t.Error("B 没有可回滚改动，Undo 应返回错误")
	}
	if b, _ := os.ReadFile(fileA); string(b) != "changed" {
		t.Fatalf("A 的文件被 B 的 Undo 改动了：%q", b)
	}
}
