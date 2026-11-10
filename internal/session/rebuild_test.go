package session

import (
	"os"
	"path/filepath"
	"testing"
)

// 索引损坏时必须从磁盘重建，而不是当成空。
//
// 里程碑 170：原来是 `return nil, nil // 索引损坏：当作空`。
// 后果：
//   - /sessions 显示"本工作区没有历史会话"
//   - 用户以为所有会话都丢了（其实文件都还在）
//   - 新写入又整个重写索引 → 旧条目永久消失
//
// 实测过：磁盘 4 个文件，索引坏掉后只显示 3 条，1 个永久丢失。
func TestCorruptIndexRebuildsFromDisk(t *testing.T) {
	happyHome := t.TempDir()
	ws := filepath.Join(happyHome, "ws")
	os.MkdirAll(ws, 0o755)
	s := NewStore(happyHome, ws)
	if err := s.Ensure(ws); err != nil {
		t.Fatal(err)
	}

	// 造 3 个会话文件
	dir := s.sessionsDir()
	for i, id := range []string{"20200101-000000-aaaa", "20200101-000000-bbbb", "20200101-000000-cccc"} {
		body := `{"t":"meta","at":"2020-01-01T00:00:00Z","model":"m"}` + "\n" +
			`{"t":"user","text":"task ` + string(rune('1'+i)) + `","at":"2020-01-01T00:00:0` + string(rune('1'+i)) + `Z"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 把索引写坏
	if err := os.WriteFile(s.indexPath(), []byte("not json {{{"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := s.List()
	if err != nil {
		t.Fatalf("索引损坏时应重建而不是报错: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("应重建出 3 条，实得 %d：%+v", len(entries), entries)
	}
	// 标题和轮数也要从文件里恢复
	found := false
	for _, e := range entries {
		if e.Title != "" && e.Turns == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("重建的条目应带标题和轮数，实得 %+v", entries)
	}
}

// 索引缺失（不是损坏）时同样应重建。
func TestMissingIndexRebuilds(t *testing.T) {
	happyHome := t.TempDir()
	ws := filepath.Join(happyHome, "ws")
	os.MkdirAll(ws, 0o755)
	s := NewStore(happyHome, ws)
	if err := s.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	dir := s.sessionsDir()
	os.WriteFile(filepath.Join(dir, "20200101-000000-dddd.jsonl"),
		[]byte(`{"t":"user","text":"hi","at":"2020-01-01T00:00:00Z"}`+"\n"), 0o644)
	os.Remove(s.indexPath())

	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("索引缺失时应从磁盘重建出 1 条，实得 %d", len(entries))
	}
}
