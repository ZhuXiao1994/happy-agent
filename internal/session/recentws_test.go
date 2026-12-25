package session

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// mkRecentProject 在 happyHome/projects/<hash> 下造一个项目记录。
// sessions 用假文件代替，只关心条数与 mtime（RecentWorkspaces 不解析内容）。
func mkRecentProject(t *testing.T, happyHome, hash, workspace string, sessions int, mtime time.Time) {
	t.Helper()
	dir := filepath.Join(happyHome, "projects", hash)
	sdir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"workspace":` + strconv.Quote(workspace) + `}`
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < sessions; i++ {
		p := filepath.Join(sdir, "s"+string(rune('a'+i))+".jsonl")
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecentWorkspacesSortsByActivityDesc(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	wsOld := filepath.Join(home, "projOld")
	wsNew := filepath.Join(home, "projNew")
	for _, p := range []string{wsOld, wsNew} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mkRecentProject(t, home, "aaaa1111", wsOld, 2, now.Add(-48*time.Hour))
	mkRecentProject(t, home, "bbbb2222", wsNew, 1, now.Add(-1*time.Hour))

	list, err := RecentWorkspaces(home, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应有 2 个项目，实得 %d：%+v", len(list), list)
	}
	if list[0].Path != wsNew {
		t.Fatalf("应按最后活动倒序（最新在前），实得 %+v", list)
	}
	if list[0].Name != "projNew" || list[0].Sessions != 1 {
		t.Fatalf("名称/会话数不对：%+v", list[0])
	}
}

// 目录已被删掉的项目不该出现在列表里（临时目录清理、项目改名都会造成这种记录）。
func TestRecentWorkspacesSkipsMissingDirs(t *testing.T) {
	home := t.TempDir()
	gone := filepath.Join(home, "already-deleted")
	mkRecentProject(t, home, "cccc3333", gone, 1, time.Now())

	list, err := RecentWorkspaces(home, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("工作区目录不存在的记录应被跳过，实得 %+v", list)
	}
}

// 同一路径被记成两个项目目录（大小写/重复启动）时只保留一条。
func TestRecentWorkspacesDedupesSamePath(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "projX")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	mkRecentProject(t, home, "dddd4444", ws, 1, time.Now().Add(-2*time.Hour))
	mkRecentProject(t, home, "eeee5555", ws, 1, time.Now())

	list, err := RecentWorkspaces(home, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("同一路径应去重为 1 条，实得 %d：%+v", len(list), list)
	}
}

func TestRecentWorkspacesLimitAndEmptyHome(t *testing.T) {
	home := t.TempDir()
	// 还没有 projects 目录：返回空而不是错误。
	list, err := RecentWorkspaces(home, 5)
	if err != nil || len(list) != 0 {
		t.Fatalf("空 HAPPY_HOME 应返回空列表，实得 %v / %v", list, err)
	}

	for i := 0; i < 5; i++ {
		ws := filepath.Join(home, "p", string(rune('a'+i)))
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		mkRecentProject(t, home, "hash"+string(rune('a'+i)), ws, 1, time.Now().Add(-time.Duration(i)*time.Hour))
	}
	list, err = RecentWorkspaces(home, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("limit=2 应只返回 2 条，实得 %d", len(list))
	}
}
