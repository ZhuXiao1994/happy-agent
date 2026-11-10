package policy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
	"happy-agent/internal/tools"
)

// After 必须记录"agent 写完之后"的文件哈希。
//
// 里程碑 152：这条函数覆盖率是 0%。
// 它的输出是 /undo 判断"这文件在我们之后有没有被外部改过"的唯一依据——
// 不记录的话，undo 会静默覆盖别人的修改（docs/08 §3.4 明确警告过）。
func TestAfterRecordsHash(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	h := NewHook(nil, snap, dir)

	target := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(target, []byte("written by agent"), 0o644); err != nil {
		t.Fatal(err)
	}

	args, _ := json.Marshal(map[string]string{"path": "a.txt"})
	h.After(context.Background(), "Write", args, tools.Result{Content: "ok"})

	got := snap.AfterHash(target)
	if got == "" {
		t.Fatal("Write 之后应记录 AfterHash——否则 undo 无法发现外部修改")
	}
	t.Logf("AfterHash = %s", got[:12])

	// 哈希应与文件实际内容一致
	want, err := session.HashFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("记录的哈希 (%s) 与文件实际 (%s) 不一致", got[:12], want[:12])
	}
}

// 出错的结果不该记录哈希。
func TestAfterSkipsOnError(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	h := NewHook(nil, snap, dir)

	target := filepath.Join(dir, "b.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	args, _ := json.Marshal(map[string]string{"path": "b.txt"})

	h.After(context.Background(), "Write", args, tools.Result{IsError: true})
	if snap.AfterHash(target) != "" {
		t.Error("写失败时不该记录哈希（文件内容并不是我们写的）")
	}
}

// 只读工具不记录。
func TestAfterSkipsNonWriteTools(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	h := NewHook(nil, snap, dir)

	target := filepath.Join(dir, "c.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	args, _ := json.Marshal(map[string]string{"path": "c.txt"})

	for _, name := range []string{"Read", "Glob", "Grep", "Bash"} {
		h.After(context.Background(), name, args, tools.Result{Content: "ok"})
	}
	if snap.AfterHash(target) != "" {
		t.Error("非写工具不该记录哈希")
	}
}

// SetObserver 的通知路径也要覆盖。
func TestSnapshotOnceNotifiesObserver(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	h := NewHook(nil, snap, dir)

	var seen []string
	h.SetObserver(func(p string) { seen = append(seen, p) })

	target := filepath.Join(dir, "d.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	h.snapshotOnce(target)
	h.snapshotOnce(target) // 同一 turn 只通知一次

	if len(seen) != 1 {
		t.Errorf("同一文件应只通知一次，实得 %d 次: %v", len(seen), seen)
	}
}
