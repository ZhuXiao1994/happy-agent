package session

import "testing"

// Writer.Records 必须能读到**未关闭**的会话已落盘内容（/export 依赖它）。
//
// 不能等到 Close：REPL 正在运行，导出时文件还开着；Append 是无缓冲直写，
// 已完成的记录应当立刻可见。
func TestWriterRecordsReadsOpenFile(t *testing.T) {
	home := t.TempDir()
	store := NewStore(home, `C:\ws`)
	w, err := store.NewSession(`C:\ws`, "mock-model")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Append(Record{T: "user", Text: "第一句"}); err != nil {
		t.Fatalf("Append user: %v", err)
	}
	if err := w.Append(Record{T: "assistant", Text: "回答"}); err != nil {
		t.Fatalf("Append assistant: %v", err)
	}

	recs, err := w.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	// 第一条是 NewSession 写入的 meta；之后是 user/assistant。
	if len(recs) != 3 {
		t.Fatalf("应读到 3 条记录，实得 %d: %+v", len(recs), recs)
	}
	if recs[0].T != "meta" || recs[1].T != "user" || recs[1].Text != "第一句" || recs[2].T != "assistant" {
		t.Fatalf("记录内容/顺序不对: %+v", recs)
	}
}

// 关闭后的 writer 仍可读记录（文件还在），但 Append 会明确报错。
func TestWriterRecordsAfterClose(t *testing.T) {
	home := t.TempDir()
	store := NewStore(home, `C:\ws`)
	w, err := store.NewSession(`C:\ws`, "m")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	_ = w.Append(Record{T: "user", Text: "x"})
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	recs, err := w.Records()
	if err != nil {
		t.Fatalf("Close 后 Records 应仍可读: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("应读到 meta + user 两条，实得 %d", len(recs))
	}
}

// nil writer 不应 panic，给明确错误。
func TestWriterRecordsNil(t *testing.T) {
	var w *Writer
	if _, err := w.Records(); err == nil {
		t.Fatal("nil writer 应返回错误")
	}
}
