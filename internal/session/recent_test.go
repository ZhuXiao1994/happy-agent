package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// mkProject 建一个项目存储（meta.json 里记下工作区）。
func mkProject(t *testing.T, home, ws string) *Store {
	t.Helper()
	st := NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatalf("Ensure(%s): %v", ws, err)
	}
	return st
}

// mkSession 造一个会话并把它"钉"在指定时间上。
//
// 时间要同时改两处：索引里的 updatedAt 和会话文件 mtime——
// RecentSessions 取两者的较晚值，只改一处不生效。
func mkSession(t *testing.T, st *Store, ws, text string, at time.Time) IndexEntry {
	t.Helper()
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if text != "" {
		if err := w.Append(Record{T: "user", Text: text}); err != nil {
			t.Fatalf("append user: %v", err)
		}
		if err := w.Append(Record{T: "assistant", Text: "回答"}); err != nil {
			t.Fatalf("append assistant: %v", err)
		}
		w.NoteTurn(text)
	}
	id := w.ID()
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	setSessionTime(t, st, id, at)
	entries, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.ID != id {
			continue
		}
		path := filepath.Join(st.sessionsDir(), e.File)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatalf("Chtimes(%s): %v", path, err)
		}
		return e
	}
	t.Fatalf("索引里找不到会话 %s", id)
	return IndexEntry{}
}

// setSessionTime 改写索引里某条会话的时间戳。
func setSessionTime(t *testing.T, st *Store, id string, at time.Time) {
	t.Helper()
	entries, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	changed := false
	for i := range entries {
		if entries[i].ID == id {
			entries[i].CreatedAt = at.Format(time.RFC3339)
			entries[i].UpdatedAt = at.Format(time.RFC3339)
			changed = true
		}
	}
	if !changed {
		t.Fatalf("索引里没有 %s", id)
	}
	if err := writeJSONAtomic(st.indexPath(), entries); err != nil {
		t.Fatalf("写索引: %v", err)
	}
}

// 跨项目：按最近更新时间倒序，空会话被过滤，工作区来自 meta.json。
func TestRecentSessionsAcrossProjects(t *testing.T) {
	home := t.TempDir()
	wsA := filepath.Join(t.TempDir(), "projA")
	wsB := filepath.Join(t.TempDir(), "projB")
	stA, stB := mkProject(t, home, wsA), mkProject(t, home, wsB)

	old := time.Now().Add(-3 * time.Hour)
	newer := time.Now().Add(-1 * time.Minute)
	aEntry := mkSession(t, stA, wsA, "A 项目的老对话", old)
	// 空壳会话（模拟 /cd 时自动建出来的文件）：不许出现在 /last 里。
	mkSession(t, stA, wsA, "", old.Add(-time.Hour))
	bEntry := mkSession(t, stB, wsB, "B 项目的最新对话", newer)

	got, err := RecentSessions(home, 5)
	if err != nil {
		t.Fatalf("RecentSessions: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("应有 2 条有内容的会话（空会话被过滤），实得 %d: %+v", len(got), got)
	}
	if got[0].ID != bEntry.ID {
		t.Errorf("第 1 条应是最新的 B 会话 %s，实得 %s", bEntry.ID, got[0].ID)
	}
	if got[0].Workspace != wsB {
		t.Errorf("第 1 条工作区应为 %s，实得 %s", wsB, got[0].Workspace)
	}
	if got[1].ID != aEntry.ID {
		t.Errorf("第 2 条应是较早的 A 会话 %s，实得 %s", aEntry.ID, got[1].ID)
	}
	if got[1].Workspace != wsA {
		t.Errorf("第 2 条工作区应为 %s，实得 %s", wsA, got[1].Workspace)
	}
	for _, r := range got {
		if r.Turns < 1 {
			t.Errorf("会话 %s 的轮次应 >= 1，实得 %d", r.ID, r.Turns)
		}
		if r.Title == "" {
			t.Errorf("会话 %s 缺少标题", r.ID)
		}
	}
}

// limit 生效：只返回最近的 N 条。
func TestRecentSessionsLimit(t *testing.T) {
	home := t.TempDir()
	base := time.Now().Add(-10 * time.Hour)
	var lastID string
	for i := 0; i < 4; i++ {
		ws := filepath.Join(t.TempDir(), "p"+string(rune('a'+i)))
		st := mkProject(t, home, ws)
		e := mkSession(t, st, ws, "对话"+string(rune('0'+i)), base.Add(time.Duration(i)*time.Minute))
		lastID = e.ID
	}
	got, err := RecentSessions(home, 2)
	if err != nil {
		t.Fatalf("RecentSessions: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("limit=2 应返回 2 条，实得 %d", len(got))
	}
	if got[0].ID != lastID {
		t.Errorf("第 1 条应是最新的 %s，实得 %s", lastID, got[0].ID)
	}
}

// 索引落后于文件（会话还开着 / 上次异常退出）：轮次和标题要从文件里补出来。
func TestRecentSessionsStaleIndexUsesFile(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "proj")
	st := mkProject(t, home, ws)
	e := mkSession(t, st, ws, "第一句", time.Now().Add(-time.Hour))

	// 把索引打回"没聊过"的状态，再往文件里追加一句——
	// 这正是另一个 happy 进程还开着这个会话时的样子。
	entries, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for i := range entries {
		if entries[i].ID == e.ID {
			entries[i].Turns = 0
			entries[i].Title = ""
		}
	}
	if err := writeJSONAtomic(st.indexPath(), entries); err != nil {
		t.Fatalf("写索引: %v", err)
	}
	f, err := os.OpenFile(filepath.Join(st.sessionsDir(), e.File), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("追加打开会话文件: %v", err)
	}
	if _, err := f.WriteString("{\"t\":\"user\",\"text\":\"追加的一句\"}\n"); err != nil {
		t.Fatalf("追加记录: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭: %v", err)
	}

	got, err := RecentSessions(home, 5)
	if err != nil {
		t.Fatalf("RecentSessions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("应识别出 1 条有内容的会话，实得 %d", len(got))
	}
	if got[0].Turns != 2 {
		t.Errorf("轮次应从文件里数出 2，实得 %d", got[0].Turns)
	}
	if got[0].Title != "第一句" {
		t.Errorf("标题应取第一句用户输入，实得 %q", got[0].Title)
	}
}

// 没有 projects 目录：返回空，不报错（首次运行）。
func TestRecentSessionsEmptyHome(t *testing.T) {
	got, err := RecentSessions(t.TempDir(), 5)
	if err != nil {
		t.Fatalf("空数据根不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("空数据根应返回空列表，实得 %+v", got)
	}
}

// meta.json 缺失/损坏的项目目录直接跳过，不影响其它项目。
func TestRecentSessionsSkipsBrokenProject(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "proj")
	st := mkProject(t, home, ws)
	e := mkSession(t, st, ws, "正常会话", time.Now())

	// 一个没有 meta.json 的野目录。
	junk := filepath.Join(home, "projects", "0000000000000000")
	if err := os.MkdirAll(filepath.Join(junk, "sessions"), 0o755); err != nil {
		t.Fatalf("造野目录: %v", err)
	}

	got, err := RecentSessions(home, 5)
	if err != nil {
		t.Fatalf("RecentSessions: %v", err)
	}
	if len(got) != 1 || got[0].ID != e.ID {
		t.Fatalf("应只剩正常项目的 1 条会话，实得 %+v", got)
	}
}
