package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TrashProjectEntry 是被软删除的项目记录（仅移走 HAPPY_HOME 下的历史数据，绝不碰本地代码目录）。
type TrashProjectEntry struct {
	ID           string `json:"id"`           // 唯一回收站条目 id（允许同一项目多次删除互不覆盖）
	Hash         string `json:"hash"`         // 原 projects/<hash> 目录名
	Workspace    string `json:"workspace"`    // 原工作区绝对路径
	Name         string `json:"name"`         // 末级项目名
	SessionCount int    `json:"sessionCount"` // 删除时包含的活跃会话条数
	DeletedAt    string `json:"deletedAt"`    // RFC3339
	ExpiresAt    string `json:"expiresAt"`    // RFC3339（默认 +30 天）
}

// RemainingDays 返回距离自动彻底删除还剩多少天（向上取整，最低 0）。
func (e TrashProjectEntry) RemainingDays(now time.Time) int {
	exp := e.expiresTime()
	if exp.IsZero() {
		return 0
	}
	rem := exp.Sub(now)
	if rem <= 0 {
		return 0
	}
	days := int((rem + 24*time.Hour - 1) / (24 * time.Hour))
	if days < 1 {
		return 1
	}
	return days
}

func (e TrashProjectEntry) isExpired(now time.Time) bool {
	exp := e.expiresTime()
	if exp.IsZero() {
		return false
	}
	return !exp.After(now)
}

func (e TrashProjectEntry) expiresTime() time.Time {
	if t, err := time.Parse(time.RFC3339, e.ExpiresAt); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, e.DeletedAt); err == nil {
		return t.Add(DefaultTrashRetention)
	}
	return time.Time{}
}

func projectTrashDir(happyHome string) string {
	return filepath.Join(happyHome, "trash", "projects")
}

func projectTrashIndexPath(happyHome string) string {
	return filepath.Join(projectTrashDir(happyHome), "index.json")
}

func readProjectTrashLocked(happyHome string) ([]TrashProjectEntry, error) {
	data, err := os.ReadFile(projectTrashIndexPath(happyHome))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var entries []TrashProjectEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].DeletedAt > entries[j].DeletedAt })
	return entries, nil
}

func writeProjectTrashLocked(happyHome string, entries []TrashProjectEntry) error {
	if len(entries) == 0 {
		entries = []TrashProjectEntry{}
	}
	return writeJSONAtomic(projectTrashIndexPath(happyHome), entries)
}

// findProjectDir 查找 workspace 对应的 HAPPY_HOME/projects/<hash> 目录。
// 优先按规范哈希查找，未命中时再按 meta.json 的 Workspace 大小写无关扫描兜底。
func findProjectDir(happyHome, workspace string) (dir string, hash string, resolvedWS string, found bool) {
	cleanWS := filepath.Clean(strings.TrimSpace(workspace))
	if cleanWS == "" {
		return "", "", "", false
	}
	st := NewStore(happyHome, cleanWS)
	if info, err := os.Stat(st.Dir); err == nil && info.IsDir() {
		ws := st.ReadMeta().Workspace
		if ws == "" {
			ws = cleanWS
		}
		return st.Dir, filepath.Base(st.Dir), ws, true
	}

	root := filepath.Join(happyHome, "projects")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return "", "", "", false
	}
	target := strings.ToLower(cleanWS)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		candDir := filepath.Join(root, d.Name())
		candWS := (&Store{Dir: candDir}).ReadMeta().Workspace
		if candWS != "" && strings.ToLower(filepath.Clean(candWS)) == target {
			return candDir, d.Name(), candWS, true
		}
	}
	return "", "", "", false
}

// DeleteProject 将某个项目的 happy-agent 历史记录目录移入 30 天回收站。
// 仅操作 <HAPPY_HOME>/projects/<hash>，绝不删除用户的本地代码目录。
func DeleteProject(happyHome, workspace string) (*TrashProjectEntry, error) {
	dir, hash, ws, found := findProjectDir(happyHome, workspace)
	if !found {
		return nil, fmt.Errorf("未找到项目记录: %s", workspace)
	}

	st := &Store{Dir: dir}
	entries, _ := st.List()
	sessCount := 0
	for _, e := range entries {
		if e.Turns == 0 && strings.TrimSpace(e.Title) == "" {
			continue
		}
		sessCount++
	}

	now := time.Now()
	id := fmt.Sprintf("%s-%s-%s", hash, now.Format("20060102-150405"), randSuffix())
	dstDir := filepath.Join(projectTrashDir(happyHome), id)
	if err := os.MkdirAll(projectTrashDir(happyHome), 0o755); err != nil {
		return nil, fmt.Errorf("创建项目回收站失败: %w", err)
	}
	if err := os.Rename(dir, dstDir); err != nil {
		return nil, fmt.Errorf("移入回收站失败（请确认该项目没有占用中的会话文件）: %w", err)
	}

	name := filepath.Base(ws)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = ws
	}
	entry := TrashProjectEntry{
		ID:           id,
		Hash:         hash,
		Workspace:    ws,
		Name:         name,
		SessionCount: sessCount,
		DeletedAt:    now.Format(time.RFC3339),
		ExpiresAt:    now.Add(DefaultTrashRetention).Format(time.RFC3339),
	}

	indexMu.Lock()
	existing, _ := readProjectTrashLocked(happyHome)
	merged := append([]TrashProjectEntry{entry}, existing...)
	werr := writeProjectTrashLocked(happyHome, merged)
	indexMu.Unlock()
	if werr != nil {
		return &entry, werr
	}
	return &entry, nil
}

// ListTrashedProjects 列出回收站中所有被软删除的项目（按删除时间倒序）。
func ListTrashedProjects(happyHome string) ([]TrashProjectEntry, error) {
	indexMu.Lock()
	defer indexMu.Unlock()
	return readProjectTrashLocked(happyHome)
}

// RestoreTrashedProject 从回收站恢复一个项目及其所有会话与附件。
// 若原工作区期间被重新打开而新建了目录，则无损合并其中的会话与附件，不覆盖新产生的对话。
func RestoreTrashedProject(happyHome, id string) (*TrashProjectEntry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("缺少项目回收站 ID")
	}

	indexMu.Lock()
	entries, err := readProjectTrashLocked(happyHome)
	indexMu.Unlock()
	if err != nil {
		return nil, err
	}

	var target *TrashProjectEntry
	for i := range entries {
		if entries[i].ID == id || strings.HasPrefix(entries[i].ID, id) {
			cp := entries[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("回收站中找不到项目 %q", id)
	}

	srcDir := filepath.Join(projectTrashDir(happyHome), target.ID)
	dstDir := filepath.Join(happyHome, "projects", target.Hash)
	if target.Hash == "" && target.Workspace != "" {
		dstDir = NewStore(happyHome, target.Workspace).Dir
	}

	if _, statErr := os.Stat(srcDir); statErr != nil {
		return nil, fmt.Errorf("回收站项目数据已丢失: %w", statErr)
	}
	if err := os.MkdirAll(filepath.Dir(dstDir), 0o755); err != nil {
		return nil, err
	}

	if _, dstErr := os.Stat(dstDir); os.IsNotExist(dstErr) {
		if err := os.Rename(srcDir, dstDir); err != nil {
			return nil, fmt.Errorf("恢复项目目录失败: %w", err)
		}
	} else {
		// 目标项目目录已存在（删除后用户又打开过该项目）：无损合并会话、附件与子回收站。
		if err := mergeRestoredProjectDir(srcDir, dstDir, target.Workspace); err != nil {
			return nil, err
		}
		_ = os.RemoveAll(srcDir)
	}

	indexMu.Lock()
	cur, rerr := readProjectTrashLocked(happyHome)
	if rerr == nil {
		remaining := make([]TrashProjectEntry, 0, len(cur))
		for _, e := range cur {
			if e.ID != target.ID {
				remaining = append(remaining, e)
			}
		}
		_ = writeProjectTrashLocked(happyHome, remaining)
	}
	indexMu.Unlock()
	return target, nil
}

// mergeRestoredProjectDir 将回收站中的旧项目数据无损合并进已存在的项目目录。
func mergeRestoredProjectDir(srcDir, dstDir, workspace string) error {
	srcStore := &Store{Dir: srcDir}
	dstStore := &Store{Dir: dstDir}
	if err := dstStore.Ensure(workspace); err != nil {
		return err
	}

	// 1) 合并活跃会话与对应附件。
	srcEntries, _ := srcStore.List()
	for _, e := range srcEntries {
		srcFile := filepath.Join(srcStore.sessionsDir(), e.File)
		dstFile := filepath.Join(dstStore.sessionsDir(), e.File)
		if _, err := os.Stat(dstFile); os.IsNotExist(err) {
			if err := movePath(srcFile, dstFile); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		srcAttach := srcStore.attachmentsDir(e.ID)
		dstAttach := dstStore.attachmentsDir(e.ID)
		if _, err := os.Stat(srcAttach); err == nil {
			if _, derr := os.Stat(dstAttach); os.IsNotExist(derr) {
				_ = movePath(srcAttach, dstAttach)
			}
		}
		if err := dstStore.upsertIndex(e); err != nil {
			return err
		}
	}

	// 2) 合并该项目内原有的会话回收站条目。
	srcTrash, _ := srcStore.TrashList()
	if len(srcTrash) > 0 {
		for _, te := range srcTrash {
			sf := filepath.Join(srcStore.trashDir(), te.File)
			df := filepath.Join(dstStore.trashDir(), te.File)
			if _, err := os.Stat(df); os.IsNotExist(err) {
				_ = movePath(sf, df)
			}
			sa := srcStore.trashAttachmentsDir(te.ID)
			da := dstStore.trashAttachmentsDir(te.ID)
			if _, err := os.Stat(sa); err == nil {
				if _, derr := os.Stat(da); os.IsNotExist(derr) {
					_ = movePath(sa, da)
				}
			}
		}
		indexMu.Lock()
		dstTrash, _ := dstStore.readTrashLocked()
		seen := map[string]bool{}
		for _, d := range dstTrash {
			seen[d.ID] = true
		}
		for _, t := range srcTrash {
			if !seen[t.ID] {
				dstTrash = append(dstTrash, t)
				seen[t.ID] = true
			}
		}
		_ = dstStore.writeTrashLocked(dstTrash)
		indexMu.Unlock()
	}
	return nil
}

// PurgeTrashedProject 永久彻底删除回收站里的指定项目记录（不碰本地代码目录）。
func PurgeTrashedProject(happyHome, id string) (*TrashProjectEntry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("缺少项目回收站 ID")
	}
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := readProjectTrashLocked(happyHome)
	if err != nil {
		return nil, err
	}
	var target *TrashProjectEntry
	remaining := make([]TrashProjectEntry, 0, len(entries))
	for _, e := range entries {
		if target == nil && (e.ID == id || strings.HasPrefix(e.ID, id)) {
			cp := e
			target = &cp
			continue
		}
		remaining = append(remaining, e)
	}
	if target == nil {
		return nil, fmt.Errorf("回收站中找不到项目 %q", id)
	}
	if err := os.RemoveAll(filepath.Join(projectTrashDir(happyHome), target.ID)); err != nil {
		return nil, err
	}
	if err := writeProjectTrashLocked(happyHome, remaining); err != nil {
		return target, err
	}
	return target, nil
}

// PurgeExpiredTrashedProjects 彻底清理超过 30 天保留期的项目回收站条目。
func PurgeExpiredTrashedProjects(happyHome string, now time.Time) (int, int64, error) {
	if now.IsZero() {
		now = time.Now()
	}
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := readProjectTrashLocked(happyHome)
	if err != nil || len(entries) == 0 {
		return 0, 0, err
	}

	removed := 0
	var freed int64
	var remaining []TrashProjectEntry
	var firstErr error
	for _, e := range entries {
		if !e.isExpired(now) {
			remaining = append(remaining, e)
			continue
		}
		p := filepath.Join(projectTrashDir(happyHome), e.ID)
		freed += dirSizeBytes(p)
		if err := os.RemoveAll(p); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, e)
			continue
		}
		removed++
	}
	if removed > 0 {
		if werr := writeProjectTrashLocked(happyHome, remaining); werr != nil && firstErr == nil {
			firstErr = werr
		}
	}
	return removed, freed, firstErr
}

// EmptyTrashedProjects 永久清空所有被软删除的项目记录。
func EmptyTrashedProjects(happyHome string) (int, error) {
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := readProjectTrashLocked(happyHome)
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	purged := 0
	var remaining []TrashProjectEntry
	var firstErr error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(projectTrashDir(happyHome), e.ID)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, e)
			continue
		}
		purged++
	}
	if werr := writeProjectTrashLocked(happyHome, remaining); werr != nil && firstErr == nil {
		firstErr = werr
	}
	return purged, firstErr
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
