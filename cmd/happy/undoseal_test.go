package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
)

// 真实的缺陷场景：不调 BeginTurn（历史行为），只有 Note + FinalizeTurn。
// 若 FinalizeTurn 不封存，两轮的 current 会累积在一组里。
func TestFinalizeTurnSealsGroup(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(dir, "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "index.json"))

	// 第一轮
	p1 := filepath.Join(dir, "a.txt")
	os.WriteFile(p1, []byte("orig"), 0o644)
	u.Note(p1)
	os.WriteFile(p1, []byte("changed"), 0o644)
	u.FinalizeTurn()

	if u.Depth() != 1 {
		t.Fatalf("FinalizeTurn 后应封存为 1 组，实得 %d（说明没封存，改动的分组全靠 Undo 兜底）", u.Depth())
	}

	// 第二轮
	p2 := filepath.Join(dir, "b.txt")
	os.WriteFile(p2, []byte("orig"), 0o644)
	u.Note(p2)
	os.WriteFile(p2, []byte("changed"), 0o644)
	u.FinalizeTurn()

	if u.Depth() != 2 {
		t.Fatalf("两轮后应有 2 组，实得 %d", u.Depth())
	}
}
