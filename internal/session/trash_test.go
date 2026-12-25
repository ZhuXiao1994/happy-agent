package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTrashSoftDeleteAndRestoreWithAttachments(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "ws-a")
	st := NewStore(home, ws)

	w, err := st.NewSession(ws, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Append(Record{T: "user", Text: "hello recycle bin"}); err != nil {
		t.Fatal(err)
	}
	w.NoteTurn("hello recycle bin")
	id := w.ID()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// 模拟上传的附件。
	adir := st.attachmentsDir(id)
	if err := os.MkdirAll(adir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adir, "note.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1) 软删除：活跃列表清空，移入回收站（含附件）。
	deleted, err := st.DeleteSessions([]string{id})
	if err != nil {
		t.Fatalf("DeleteSessions failed: %v", err)
	}
	if len(deleted) != 1 || deleted[0] != id {
		t.Fatalf("unexpected deleted: %v", deleted)
	}
	if active, _ := st.List(); len(active) != 0 {
		t.Fatalf("active list should be empty, got %d", len(active))
	}
	if _, err := os.Stat(adir); !os.IsNotExist(err) {
		t.Fatalf("original attachment dir should be moved away, err=%v", err)
	}

	trashed, err := st.TrashList()
	if err != nil {
		t.Fatalf("TrashList failed: %v", err)
	}
	if len(trashed) != 1 || trashed[0].ID != id {
		t.Fatalf("unexpected trash list: %+v", trashed)
	}
	if trashed[0].RemainingDays(time.Now()) != DefaultTrashRetentionDays {
		t.Fatalf("expected %d remaining days, got %d", DefaultTrashRetentionDays, trashed[0].RemainingDays(time.Now()))
	}
	if trashed[0].Workspace != ws {
		t.Fatalf("expected workspace %q, got %q", ws, trashed[0].Workspace)
	}

	// rebuildIndex 不应把回收站里的会话重新混入活跃列表。
	if rebuilt, err := st.rebuildIndex(); err != nil || len(rebuilt) != 0 {
		t.Fatalf("rebuildIndex should ignore trashed sessions, got %d err=%v", len(rebuilt), err)
	}

	// 2) 恢复：回到活跃列表，记录和附件完整保留。
	restored, err := st.RestoreTrash([]string{id[:8]})
	if err != nil {
		t.Fatalf("RestoreTrash failed: %v", err)
	}
	if len(restored) != 1 || restored[0] != id {
		t.Fatalf("unexpected restored: %v", restored)
	}
	if trashedAfter, _ := st.TrashList(); len(trashedAfter) != 0 {
		t.Fatalf("trash should be empty after restore, got %d", len(trashedAfter))
	}
	active, err := st.List()
	if err != nil || len(active) != 1 || active[0].ID != id {
		t.Fatalf("restored session missing in active list: %+v err=%v", active, err)
	}
	recs, err := st.LoadRecords(active[0])
	if err != nil || len(recs) < 2 {
		t.Fatalf("restored records incomplete: %d err=%v", len(recs), err)
	}
	gotAttach, err := os.ReadFile(filepath.Join(adir, "note.txt"))
	if err != nil || string(gotAttach) != "payload" {
		t.Fatalf("restored attachment mismatch: %q err=%v", string(gotAttach), err)
	}
}

func TestTrashAutoPurgeAfter30Days(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "ws-exp")
	st := NewStore(home, ws)

	mk := func(title string) string {
		w, err := st.NewSession(ws, "m")
		if err != nil {
			t.Fatal(err)
		}
		_ = w.Append(Record{T: "user", Text: title})
		w.NoteTurn(title)
		id := w.ID()
		_ = w.Close()
		time.Sleep(2 * time.Millisecond)
		return id
	}

	oldID := mk("old-one")
	freshID := mk("fresh-one")

	// 给 oldID 挂一个附件以验证过期彻底删除能连带清理附件。
	_ = os.MkdirAll(st.attachmentsDir(oldID), 0o755)
	_ = os.WriteFile(filepath.Join(st.attachmentsDir(oldID), "a.txt"), []byte("old"), 0o644)

	if _, err := st.DeleteSessions([]string{oldID, freshID}); err != nil {
		t.Fatal(err)
	}

	// 手动把 oldID 的过期时间改成 1 小时前，freshID 保持 30 天后。
	now := time.Now()
	indexMu.Lock()
	entries, err := st.readTrashLocked()
	if err != nil {
		indexMu.Unlock()
		t.Fatal(err)
	}
	for i := range entries {
		if entries[i].ID == oldID {
			entries[i].DeletedAt = now.Add(-31 * 24 * time.Hour).Format(time.RFC3339)
			entries[i].ExpiresAt = now.Add(-1 * time.Hour).Format(time.RFC3339)
		}
	}
	if err := st.writeTrashLocked(entries); err != nil {
		indexMu.Unlock()
		t.Fatal(err)
	}
	indexMu.Unlock()

	removed, freed, err := PurgeAllExpiredTrash(home, now)
	if err != nil {
		t.Fatalf("PurgeAllExpiredTrash failed: %v", err)
	}
	if removed != 1 || freed <= 0 {
		t.Fatalf("expected 1 expired removed (>0 bytes), got removed=%d freed=%d", removed, freed)
	}

	left, err := st.TrashList()
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].ID != freshID {
		t.Fatalf("expected only freshID left, got %+v", left)
	}
	if _, err := os.Stat(st.trashAttachmentsDir(oldID)); !os.IsNotExist(err) {
		t.Fatalf("expired attachment dir should be permanently removed, err=%v", err)
	}
}

func TestTrashManualPurgeAndCrossProjectEmpty(t *testing.T) {
	home := t.TempDir()
	st1 := NewStore(home, filepath.Join(home, "p1"))
	st2 := NewStore(home, filepath.Join(home, "p2"))

	w1, _ := st1.NewSession(filepath.Join(home, "p1"), "m")
	w1.NoteTurn("chat-1")
	id1 := w1.ID()
	_ = w1.Close()

	w2, _ := st2.NewSession(filepath.Join(home, "p2"), "m")
	w2.NoteTurn("chat-2")
	id2 := w2.ID()
	_ = w2.Close()

	if _, err := st1.DeleteSessions([]string{id1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.DeleteSessions([]string{id2}); err != nil {
		t.Fatal(err)
	}

	all, err := ListAllTrash(home)
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 trashed across projects, got %d err=%v", len(all), err)
	}

	purged, err := st1.PurgeTrash([]string{id1})
	if err != nil || len(purged) != 1 {
		t.Fatalf("PurgeTrash failed: %v err=%v", purged, err)
	}
	if left1, _ := st1.TrashList(); len(left1) != 0 {
		t.Fatalf("st1 trash should be empty, got %d", len(left1))
	}

	n, err := EmptyAllTrash(home)
	if err != nil || n != 1 {
		t.Fatalf("EmptyAllTrash expected 1, got %d err=%v", n, err)
	}
	if allAfter, _ := ListAllTrash(home); len(allAfter) != 0 {
		t.Fatalf("all trash should be empty, got %d", len(allAfter))
	}
}

func TestProjectTrashDeleteRestoreMergeAndAutoPurge(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "my-repo")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	// 放一个真实代码文件，确认删除项目绝对不会碰它。
	srcCode := filepath.Join(ws, "main.go")
	if err := os.WriteFile(srcCode, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := NewStore(home, ws)
	w1, err := st.NewSession(ws, "m")
	if err != nil {
		t.Fatal(err)
	}
	_ = w1.Append(Record{T: "user", Text: "first chat"})
	w1.NoteTurn("first chat")
	id1 := w1.ID()
	_ = w1.Close()

	// 1) 删除项目：项目从 RecentWorkspaces 消失，本地代码目录完好，进入 30 天项目回收站。
	entry, err := DeleteProject(home, ws)
	if err != nil {
		t.Fatalf("DeleteProject failed: %v", err)
	}
	if entry.SessionCount != 1 || entry.Name != "my-repo" {
		t.Fatalf("unexpected trash project entry: %+v", entry)
	}
	if _, err := os.Stat(srcCode); err != nil {
		t.Fatalf("local source file must NEVER be deleted: %v", err)
	}
	if rw, _ := RecentWorkspaces(home, 10); len(rw) != 0 {
		t.Fatalf("deleted project should not appear in RecentWorkspaces, got %+v", rw)
	}

	// 2) 删除后用户重新打开同一工作区并产生新对话，再从回收站恢复旧项目 → 两次对话无损合并。
	st2 := NewStore(home, ws)
	time.Sleep(2 * time.Millisecond)
	w2, err := st2.NewSession(ws, "m")
	if err != nil {
		t.Fatal(err)
	}
	_ = w2.Append(Record{T: "user", Text: "second chat"})
	w2.NoteTurn("second chat")
	id2 := w2.ID()
	_ = w2.Close()

	if _, err := RestoreTrashedProject(home, entry.ID); err != nil {
		t.Fatalf("RestoreTrashedProject (merge) failed: %v", err)
	}
	merged, err := st2.List()
	if err != nil || len(merged) != 2 {
		t.Fatalf("expected 2 merged sessions (%s & %s), got %+v err=%v", id1, id2, merged, err)
	}

	// 3) 再次删除并模拟超过 30 天 → PurgeAllExpiredTrash 彻底清理。
	entry2, err := DeleteProject(home, ws)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	indexMu.Lock()
	list, _ := readProjectTrashLocked(home)
	for i := range list {
		if list[i].ID == entry2.ID {
			list[i].ExpiresAt = now.Add(-1 * time.Hour).Format(time.RFC3339)
		}
	}
	_ = writeProjectTrashLocked(home, list)
	indexMu.Unlock()

	removed, freed, err := PurgeAllExpiredTrash(home, now)
	if err != nil || removed != 1 || freed <= 0 {
		t.Fatalf("expected 1 expired project purged (>0 bytes), got removed=%d freed=%d err=%v", removed, freed, err)
	}
	if left, _ := ListTrashedProjects(home); len(left) != 0 {
		t.Fatalf("project trash should be empty, got %+v", left)
	}
	if _, err := os.Stat(srcCode); err != nil {
		t.Fatalf("local source file must still exist after permanent purge: %v", err)
	}
}
