package session

import (
	"path/filepath"
	"strings"
	"testing"
)

// /last 切回历史会话必须**接着写同一个文件**（里程碑 215）。
//
// 如果 OpenSession 另开新文件，会话会被劈成两半：
// /export 只导得出最新那段，用户也搜不到之前的内容。
func TestOpenSessionAppendsToSameFile(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "proj")
	st := NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := w.Append(Record{T: "user", Text: "第一句"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	w.NoteTurn("第一句")
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	entries, err := st.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("应有 1 条索引，实得 %d（%v）", len(entries), err)
	}
	entry := entries[0]

	w2, err := st.OpenSession(entry)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if w2.ID() != entry.ID {
		t.Errorf("重开的会话 id 应为 %s，实得 %s", entry.ID, w2.ID())
	}
	if err := w2.Append(Record{T: "user", Text: "第二句"}); err != nil {
		t.Fatalf("append2: %v", err)
	}
	w2.NoteTurn("第二句")
	if err := w2.Close(); err != nil {
		t.Fatalf("Close2: %v", err)
	}

	after, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(after) != 1 {
		t.Fatalf("不应新增会话条目，实得 %d 条", len(after))
	}
	if after[0].Turns != 2 {
		t.Errorf("轮次应在原条目上累加为 2，实得 %d", after[0].Turns)
	}

	files, err := filepath.Glob(filepath.Join(st.sessionsDir(), "*.jsonl"))
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("应只有一个会话文件，实得 %v", files)
	}
	recs, err := st.LoadRecords(after[0])
	if err != nil {
		t.Fatalf("LoadRecords: %v", err)
	}
	var users int
	for _, r := range recs {
		if r.T == "user" && strings.TrimSpace(r.Text) != "" {
			users++
		}
	}
	if users != 2 {
		t.Errorf("同一条记录里应有 2 条用户消息，实得 %d", users)
	}
}

// 缺少 id/文件名时明确报错，不建出一个无主文件。
func TestOpenSessionRejectsBadEntry(t *testing.T) {
	st := NewStore(t.TempDir(), "ws")
	if _, err := st.OpenSession(IndexEntry{}); err == nil {
		t.Fatal("空条目应返回错误")
	}
}
