package session

import (
	"os"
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
