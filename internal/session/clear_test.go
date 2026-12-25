package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 里程碑 221：/clear 是**原地**清空会话——截断当前 JSONL 并写回一条 meta，
// 会话 id/文件不变，索引里轮次与标题归零，之后仍能继续追加记录。
func TestWriterClearTruncatesSessionInPlace(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "proj")
	st := NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := w.Append(Record{T: "user", Text: "旧内容"}); err != nil {
		t.Fatalf("append user: %v", err)
	}
	if err := w.Append(Record{T: "assistant", Text: "旧回答"}); err != nil {
		t.Fatalf("append assistant: %v", err)
	}
	w.NoteTurn("旧内容")
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 重新打开再接 /clear（生产里 /last 之后就是这种 append 句柄）。
	entries, err := st.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("应有 1 条索引，实得 %d（%v）", len(entries), err)
	}
	before := entries[0]
	w2, err := st.OpenSession(before)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if err := w2.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	recs, err := w2.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(recs) != 1 || recs[0].T != "meta" {
		t.Fatalf("清空后应只剩 1 条 meta 记录，实得 %+v", recs)
	}
	if recs[0].Cwd != ws {
		t.Errorf("meta 的 Cwd 应为工作区 %q，实得 %q", ws, recs[0].Cwd)
	}
	if recs[0].Model != "mock" {
		t.Errorf("meta 的 Model 应保留 %q，实得 %q", "mock", recs[0].Model)
	}

	// 索引必须**立即**反映清空（不能等进程退出 Close 才刷新）。
	after, err := st.List()
	if err != nil || len(after) != 1 {
		t.Fatalf("List: 应仍是 1 条索引，实得 %d（%v）", len(after), err)
	}
	if after[0].ID != before.ID {
		t.Errorf("会话 id 应保持不变：%s -> %s", before.ID, after[0].ID)
	}
	if after[0].Turns != 0 || after[0].Title != "" {
		t.Errorf("清空后索引应为 0 轮/无标题，实得 turns=%d title=%q", after[0].Turns, after[0].Title)
	}

	// 同一个句柄还能继续写，且旧内容已不可见。
	if err := w2.Append(Record{T: "user", Text: "新内容"}); err != nil {
		t.Fatalf("清空后继续 append 失败: %v", err)
	}
	w2.NoteTurn("新内容")
	if err := w2.Close(); err != nil {
		t.Fatalf("Close2: %v", err)
	}
	final, err := st.List()
	if err != nil || len(final) != 1 {
		t.Fatalf("List final: %d (%v)", len(final), err)
	}
	if final[0].Turns != 1 || final[0].Title != "新内容" {
		t.Errorf("清空后新会话应重新累计：turns=%d title=%q", final[0].Turns, final[0].Title)
	}
	recs, err = w2.Records()
	if err != nil {
		t.Fatalf("Records2: %v", err)
	}
	if len(recs) != 2 {
		t.Errorf("清空后重新写入应只有 meta + 1 条 user，实得 %d: %+v", len(recs), recs)
	}
	for _, r := range recs {
		if strings.Contains(r.Text, "旧") || strings.Contains(r.Content, "旧") {
			t.Errorf("旧内容不应再出现在记录里: %+v", r)
		}
	}
	var sawNew bool
	for _, r := range recs {
		if r.T == "user" && r.Text == "新内容" {
			sawNew = true
		}
	}
	if !sawNew {
		t.Errorf("清空后写入的新内容应落盘，实得 %+v", recs)
	}

	// 文件应仍是同一个（/clear 不新建文件）。
	files, _ := filepath.Glob(filepath.Join(st.sessionsDir(), "*.jsonl"))
	if len(files) != 1 {
		t.Errorf("清空不应新建会话文件，实得 %v", files)
	}
	if _, err := os.Stat(filepath.Join(st.sessionsDir(), before.File)); err != nil {
		t.Errorf("原会话文件应仍存在: %v", err)
	}
}

// Clear 之后文件里不应残留旧字节（截断真的生效，而不是只在后面追加一条）。
func TestWriterClearShrinksFile(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "proj")
	st := NewStore(home, ws)
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	for i := 0; i < 50; i++ {
		if err := w.Append(Record{T: "user", Text: strings.Repeat("x", 100)}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if err := w.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	path := filepath.Join(st.sessionsDir(), w.ID()+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read session file: %v", err)
	}
	if strings.Contains(string(data), "xxxx") {
		t.Errorf("清空后文件仍含旧内容（截断没生效）:\n%s", string(data))
	}
	if n := strings.Count(string(data), "\n"); n != 1 {
		t.Errorf("清空后应只有 1 行 meta，实得 %d 行:\n%s", n, string(data))
	}
	_ = w.Close()
}
