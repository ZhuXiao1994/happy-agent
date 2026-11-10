package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 索引写回失败必须上报，不能静默。
//
// 里程碑 169：原来写 `_ = writeJSONAtomic(...)`。
// 文件已经删了，索引却还是旧的，返回值仍然说"清理成功"——
// 下次启动 /sessions 会列出已经不存在的会话。
func TestCleanSessionsReportsIndexWriteFailure(t *testing.T) {
	happyHome := t.TempDir()
	ws := filepath.Join(happyHome, "ws")
	os.MkdirAll(ws, 0o755)

	s := NewStore(happyHome, ws)
	if err := s.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	sessDir := s.sessionsDir()

	// 造两个"很旧"的会话文件
	past := time.Now().Add(-100 * 24 * time.Hour)
	for _, name := range []string{"20200101-000000-aaaa.jsonl", "20200101-000000-bbbb.jsonl"} {
		p := filepath.Join(sessDir, name)
		os.WriteFile(p, []byte(`{"t":"user","text":"hi"}`+"\n"), 0o644)
		os.Chtimes(p, past, past)
	}

	// 先写一份**可读**的索引（包含那两个会话），这样 CleanSessions 能读到。
	idx := s.indexPath()
	ts := past.Format(time.RFC3339)
	entries := []IndexEntry{
		{ID: "20200101-000000-aaaa", File: "20200101-000000-aaaa.jsonl", CreatedAt: ts, UpdatedAt: ts},
		{ID: "20200101-000000-bbbb", File: "20200101-000000-bbbb.jsonl", CreatedAt: ts, UpdatedAt: ts},
	}
	if err := writeJSONAtomic(idx, entries); err != nil {
		t.Fatal(err)
	}
	// 把索引文件设成只读 → 后续原子替换失败
	if err := os.Chmod(idx, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(idx, 0o644)

	removed, _, err := s.CleanSessions(SessionRetention{MaxAge: 24 * time.Hour, MinKeep: 0})
	t.Logf("removed=%d err=%v", removed, err)

	if removed == 0 {
		t.Skip("没有可清理的会话，无法触发写回")
	}
	if err == nil {
		t.Fatal("索引写回失败时必须返回错误（否则用户以为清理干净了）")
	}
	if !strings.Contains(err.Error(), "索引") {
		t.Errorf("错误信息应点明索引问题，实得: %v", err)
	}
}
