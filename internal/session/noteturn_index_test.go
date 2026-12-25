package session

import "testing"

// NoteTurn 必须立即把轮次/标题写进索引。
//
// 真实缺陷：索引原来只在 Writer.Close 时更新；进程没正常退出（长任务、
// 强杀、终端关闭）时，/last 和 /sessions 看到的是旧轮次/旧标题。
func TestNoteTurnPersistsIndexImmediately(t *testing.T) {
	home := t.TempDir()
	st := NewStore(home, `C:\ws`)
	if err := st.Ensure(`C:\ws`); err != nil {
		t.Fatal(err)
	}
	w, err := st.NewSession(`C:\ws`, "m")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if err := w.Append(Record{T: "user", Text: "第一轮"}); err != nil {
		t.Fatal(err)
	}
	w.NoteTurn("第一轮")

	entries, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("索引应有 1 条，实得 %d", len(entries))
	}
	if entries[0].Turns != 1 {
		t.Errorf("NoteTurn 后索引轮次应为 1，实得 %d", entries[0].Turns)
	}
	if entries[0].Title != "第一轮" {
		t.Errorf("NoteTurn 后索引标题应为「第一轮」，实得 %q", entries[0].Title)
	}
}
