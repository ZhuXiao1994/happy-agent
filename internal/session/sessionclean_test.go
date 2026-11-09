package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeSession(t *testing.T, s *Store, id string, updated time.Time) {
	t.Helper()
	file := id + ".jsonl"
	os.WriteFile(filepath.Join(s.sessionsDir(), file), []byte("{\"t\":\"user\"}\n"), 0o644)
	_ = s.upsertIndex(IndexEntry{
		ID: id, File: file,
		CreatedAt: updated.Format(time.RFC3339),
		UpdatedAt: updated.Format(time.RFC3339),
	})
}

// 保留最近 N 个会话，即使它们很旧。
func TestCleanSessionsKeepsRecentCount(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	s.Ensure("/tmp/ws")

	old := time.Now().Add(-100 * 24 * time.Hour)
	for i := 0; i < 5; i++ {
		writeSession(t, s, "old-"+string(rune('a'+i)), old)
	}
	removed, _, err := s.CleanSessions(SessionRetention{MaxAge: 30 * 24 * time.Hour, MinKeep: 10})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Fatalf("最近 10 个应全部保留（现有 5 个），实际删了 %d", removed)
	}
}

// 超过 MinKeep 且过期的会话应被删除。
func TestCleanSessionsRemovesOldBeyondKeep(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	s.Ensure("/tmp/ws")

	old := time.Now().Add(-100 * 24 * time.Hour)
	for i := 0; i < 5; i++ {
		writeSession(t, s, "old-"+string(rune('a'+i)), old)
	}
	// 最近 2 个是新的
	for i := 0; i < 2; i++ {
		writeSession(t, s, "new-"+string(rune('a'+i)), time.Now())
	}

	removed, _, err := s.CleanSessions(SessionRetention{MaxAge: 30 * 24 * time.Hour, MinKeep: 2})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 5 {
		t.Fatalf("5 个旧的应被删除（MinKeep=2 保护了最新的 2 个新的），实得 %d", removed)
	}

	left, _ := s.List()
	if len(left) != 2 {
		t.Fatalf("索引应剩 2 条，实得 %d", len(left))
	}
	for _, e := range left {
		if e.ID[:3] != "new" {
			t.Errorf("留下的应该是新会话，实得 %s", e.ID)
		}
	}
}

// 未过期的会话即使超过 MinKeep 也不删。
func TestCleanSessionsKeepsFresh(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	s.Ensure("/tmp/ws")

	for i := 0; i < 5; i++ {
		writeSession(t, s, "fresh-"+string(rune('a'+i)), time.Now().Add(-time.Hour))
	}
	removed, _, _ := s.CleanSessions(SessionRetention{MaxAge: 30 * 24 * time.Hour, MinKeep: 1})
	if removed != 0 {
		t.Fatalf("未过期的不应删除，实得 %d", removed)
	}
}
