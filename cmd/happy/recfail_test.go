package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/session"
)

// 会话记录写入失败必须能被上层感知——否则用户不知道对话没保存。
func TestRecAppendRecordsFailure(t *testing.T) {
	dir := t.TempDir()
	store := session.NewStore(dir, "/tmp/ws")
	if err := store.Ensure("/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	w, err := store.NewSession("/tmp/ws", "mock")
	if err != nil {
		t.Fatal(err)
	}

	l := &liveSession{}
	// 正常写一条：不应记错误
	l.recAppend(w, session.Record{T: "user", Text: "hi"})
	if err := l.RecordError(); err != nil {
		t.Fatalf("正常写入不应报错: %v", err)
	}

	// 关闭后写：应记录错误
	w.Close()
	l.recAppend(w, session.Record{T: "user", Text: "second"})
	if err := l.RecordError(); err == nil {
		t.Fatal("写入失败应被记录，实际 RecordError() 返回 nil")
	} else {
		t.Logf("记录到的错误: %v", err)
	}

	// 只保留第一条，避免刷屏
	l.recAppend(w, session.Record{T: "user", Text: "third"})
	first := l.RecordError()
	if first == nil {
		t.Fatal("应仍有错误")
	}
	_ = filepath.Base(dir)
	_ = os.Getpid()
}
