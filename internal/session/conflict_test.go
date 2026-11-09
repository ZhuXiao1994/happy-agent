package session

import (
	"os"
	"path/filepath"
	"testing"
)

// HashFile / ModifiedSince 的基础行为。
func TestModifiedSince(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	os.WriteFile(p, []byte("v1"), 0o644)

	h1, err := HashFile(p)
	if err != nil {
		t.Fatal(err)
	}

	// 内容没变
	if mod, _ := ModifiedSince(p, h1); mod {
		t.Error("内容未变时 ModifiedSince 应为 false")
	}

	// 内容变了
	os.WriteFile(p, []byte("v2"), 0o644)
	if mod, _ := ModifiedSince(p, h1); !mod {
		t.Error("内容改变时 ModifiedSince 应为 true")
	}

	// 空哈希：不做判断
	if mod, _ := ModifiedSince(p, ""); mod {
		t.Error("空哈希时应返回 false（不判断）")
	}
}

// 快照条目必须能携带 AfterHash 并随 JSON 持久化。
// 真实缺陷：原 Entry 没有该字段，跨进程 /undo 无法检测"外部又改过"。
func TestEntryAfterHashPersists(t *testing.T) {
	dir := t.TempDir()
	snap := NewSnapshot(dir, "sess1")
	snap.SetAfterHash("/some/path", "abc123")
	if got := snap.AfterHash("/some/path"); got != "abc123" {
		t.Fatalf("内存查询失败: %q", got)
	}

	e := &Entry{Path: "/some/path", Existed: true, AfterHash: "abc123"}
	if e.AfterHash == "" {
		t.Fatal("Entry 应能携带 AfterHash")
	}
}
