package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreWriteAndList(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "C:\\work\\proj")
	w, err := st.NewSession("C:\\work\\proj", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Append(Record{T: "user", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	w.NoteTurn("把 panic 改成 error")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries=%d want 1", len(entries))
	}
	if entries[0].Title != "把 panic 改成 error" {
		t.Fatalf("title=%q", entries[0].Title)
	}
	if entries[0].Turns != 1 {
		t.Fatalf("turns=%d", entries[0].Turns)
	}
}

func TestStoreLastAndLoad(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/proj")
	w, _ := st.NewSession("/proj", "m")
	w.Append(Record{T: "user", Text: "a"})
	w.Append(Record{T: "assistant", Text: "b"})
	w.Close()

	if err := st.SetLast(w.ID()); err != nil {
		t.Fatal(err)
	}
	e, err := st.LastEntry()
	if err != nil {
		t.Fatal(err)
	}
	recs, err := st.LoadRecords(*e)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) < 3 {
		t.Fatalf("records=%d want >=3", len(recs))
	}
}

func TestStoreNoLast(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/empty")
	if _, err := st.LastEntry(); err == nil {
		t.Fatal("无会话时应报错")
	}
}

func TestStoreFindByPrefix(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/p")
	w, _ := st.NewSession("/p", "m")
	w.Close()
	prefix := w.ID()
	if len(prefix) > 6 {
		prefix = prefix[:6]
	}
	e, err := st.FindByPrefix(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != w.ID() {
		t.Fatalf("id mismatch: %s vs %s", e.ID, w.ID())
	}
}

func TestStoreCorruptLineSkipped(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/p")
	w, _ := st.NewSession("/p", "m")
	w.Append(Record{T: "user", Text: "ok"})
	w.Close()

	entries, _ := st.List()
	if len(entries) != 1 {
		t.Fatal("应有 1 个会话")
	}
	path := st.sessionsDir() + "/" + entries[0].File
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{ broken json\n")
	f.Close()

	recs, err := st.LoadRecords(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.T == "user" && r.Text == "ok" {
			return
		}
	}
	t.Fatal("损坏行应被跳过，正常行应保留")
}

// DeleteSessions 按前缀删除：命中多条、未命中的保留、文件被删、LastSession 被清。
func TestDeleteSessionsByPrefix(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/proj")
	var ids []string
	for i := 0; i < 3; i++ {
		w, err := st.NewSession("/proj", "m")
		if err != nil {
			t.Fatal(err)
		}
		w.Append(Record{T: "user", Text: "hi"})
		w.Close()
		ids = append(ids, w.ID())
	}
	// 把最后一个设为 last。
	_ = st.SetLast(ids[2])

	// 删除前两个（各用完整 id 作前缀）。
	deleted, err := st.DeleteSessions([]string{ids[0], ids[1]})
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 {
		t.Fatalf("应删 2 个，实际 %d: %v", len(deleted), deleted)
	}
	entries, _ := st.List()
	if len(entries) != 1 {
		t.Fatalf("索引应剩 1 条，实际 %d", len(entries))
	}
	if entries[0].ID != ids[2] {
		t.Fatalf("剩下的应是末条 %s，实际 %s", ids[2], entries[0].ID)
	}
	// 文件应已删除。
	if _, err := os.Stat(filepath.Join(st.sessionsDir(), entries[0].File)); err != nil {
		t.Fatalf("保留的会话文件应存在: %v", err)
	}
}

// 删除 LastSession 后 meta.LastSession 应清空。
func TestDeleteSessionsClearsLast(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/p")
	w, _ := st.NewSession("/p", "m")
	w.Close()
	_ = st.SetLast(w.ID())
	if _, err := st.DeleteSessions([]string{w.ID()}); err != nil {
		t.Fatal(err)
	}
	if m := st.ReadMeta(); m.LastSession != "" {
		t.Fatalf("LastSession 应清空，实际 %q", m.LastSession)
	}
}

// 无匹配前缀返回空、不报错。
func TestDeleteSessionsNoMatch(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/p")
	w, _ := st.NewSession("/p", "m")
	w.Close()
	deleted, err := st.DeleteSessions([]string{"nonexistent"})
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 0 {
		t.Fatalf("不应删任何，实际 %v", deleted)
	}
	if e, _ := st.List(); len(e) != 1 {
		t.Fatalf("原会话应保留，实际 %d", len(e))
	}
}

// 删除会话时，其附件目录也应被连带删除（T7/T8 上传落盘），避免遗留孤儿文件。
func TestDeleteSessionsRemovesAttachments(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, "/p")
	w, err := st.NewSession("/p", "m")
	if err != nil {
		t.Fatal(err)
	}
	id := w.ID()
	w.Close()

	// 造该会话的附件目录 + 一个文件（模拟 /upload 落盘）。
	adir := st.attachmentsDir(id)
	if err := os.MkdirAll(adir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adir, "pic.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(adir); err != nil {
		t.Fatalf("附件目录应已创建: %v", err)
	}

	if _, err := st.DeleteSessions([]string{id}); err != nil {
		t.Fatal(err)
	}
	// 附件目录应被删除。
	if _, err := os.Stat(adir); !os.IsNotExist(err) {
		t.Fatalf("删会话后附件目录应被删除，实际 err=%v", err)
	}
}
