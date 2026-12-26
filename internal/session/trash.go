package session

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultTrashRetention 是回收站保留时长：30 天（约一个月）后自动彻底删除。
const DefaultTrashRetention = 30 * 24 * time.Hour

// DefaultTrashRetentionDays 供前端/TUI 展示使用。
const DefaultTrashRetentionDays = 30

// TrashEntry 是回收站索引（trash/index.json）里的一条记录。
type TrashEntry struct {
	IndexEntry
	DeletedAt string `json:"deletedAt"`           // RFC3339：移入回收站的时间
	ExpiresAt string `json:"expiresAt"`           // RFC3339：到期自动彻底删除的时间
	Workspace string `json:"workspace,omitempty"` // 原工作区路径，便于跨项目统一展示与恢复
}

// RemainingDays 返回距离自动彻底删除还剩多少天（向上取整，最低 0）。
func (e TrashEntry) RemainingDays(now time.Time) int {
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

func (e TrashEntry) isExpired(now time.Time) bool {
	exp := e.expiresTime()
	if exp.IsZero() {
		return false
	}
	return !exp.After(now)
}

func (e TrashEntry) expiresTime() time.Time {
	if t, err := time.Parse(time.RFC3339, e.ExpiresAt); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, e.DeletedAt); err == nil {
		return t.Add(DefaultTrashRetention)
	}
	return time.Time{}
}

func (s *Store) trashDir() string       { return filepath.Join(s.Dir, "trash") }
func (s *Store) trashIndexPath() string { return filepath.Join(s.trashDir(), "index.json") }
func (s *Store) trashAttachmentsDir(sessionID string) string {
	return filepath.Join(s.trashDir(), "attachments", sessionID)
}

// sessionSidecarFiles 返回与一条会话绑定的旁侧文件（证据账本、会话用量展示、任务检查点），
// 随会话一同进入回收站、恢复或彻底清理，避免产生孤儿文件（V113-I04）。
// 注意：独立的历史账单日志保存在 <home>/billing/ 下，不随单条会话删除而撤销。
func sessionSidecarFiles(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	return []string{
		sessionID + ".evidence.json",
		sessionID + ".usage.json",
		sessionID + ".checkpoint.json",
	}
}

// moveToTrash 把单条会话的 .jsonl 文件、旁侧状态文件与附件目录移入回收站。
// 会话文件若不存在（早已被外部删掉），仍允许进入索引清理流程，返回 nil。
func (s *Store) moveToTrash(e IndexEntry, now time.Time) (TrashEntry, error) {
	if err := os.MkdirAll(s.trashDir(), 0o755); err != nil {
		return TrashEntry{}, err
	}
	srcFile := filepath.Join(s.sessionsDir(), e.File)
	dstFile := filepath.Join(s.trashDir(), e.File)
	if err := movePath(srcFile, dstFile); err != nil && !os.IsNotExist(err) {
		return TrashEntry{}, err
	}
	for _, sc := range sessionSidecarFiles(e.ID) {
		_ = movePath(filepath.Join(s.sessionsDir(), sc), filepath.Join(s.trashDir(), sc))
	}

	// 附件目录一并移入回收站，恢复时可完整还原；不存在则忽略。
	srcAttach := s.attachmentsDir(e.ID)
	if _, statErr := os.Stat(srcAttach); statErr == nil {
		dstAttach := s.trashAttachmentsDir(e.ID)
		_ = os.RemoveAll(dstAttach)
		if err := movePath(srcAttach, dstAttach); err != nil && !os.IsNotExist(err) {
			// 附件移动失败不阻断会话移入回收站，但尽量记录错误。
			return TrashEntry{
				IndexEntry: e,
				DeletedAt:  now.Format(time.RFC3339),
				ExpiresAt:  now.Add(DefaultTrashRetention).Format(time.RFC3339),
				Workspace:  s.ReadMeta().Workspace,
			}, err
		}
	}

	return TrashEntry{
		IndexEntry: e,
		DeletedAt:  now.Format(time.RFC3339),
		ExpiresAt:  now.Add(DefaultTrashRetention).Format(time.RFC3339),
		Workspace:  s.ReadMeta().Workspace,
	}, nil
}

// readTrashLocked 读取本工作区回收站索引（需在 indexMu 保护下调用）。
func (s *Store) readTrashLocked() ([]TrashEntry, error) {
	data, err := os.ReadFile(s.trashIndexPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var entries []TrashEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	ws := s.ReadMeta().Workspace
	for i := range entries {
		if entries[i].Workspace == "" && ws != "" {
			entries[i].Workspace = ws
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].DeletedAt > entries[j].DeletedAt })
	return entries, nil
}

func (s *Store) writeTrashLocked(entries []TrashEntry) error {
	if len(entries) == 0 {
		entries = []TrashEntry{}
	}
	return writeJSONAtomic(s.trashIndexPath(), entries)
}

// TrashList 列出本工作区回收站中的会话（按删除时间倒序）。
func (s *Store) TrashList() ([]TrashEntry, error) {
	indexMu.Lock()
	defer indexMu.Unlock()
	return s.readTrashLocked()
}

// RestoreTrash 按 id 前缀从回收站恢复一个或多个会话，返回实际恢复的 id 列表。
func (s *Store) RestoreTrash(prefixes []string) ([]string, error) {
	if len(prefixes) == 0 {
		return nil, nil
	}
	indexMu.Lock()
	entries, err := s.readTrashLocked()
	indexMu.Unlock()
	if err != nil {
		return nil, err
	}

	matched := map[string]bool{}
	var targets []TrashEntry
	for _, e := range entries {
		for _, p := range prefixes {
			if p != "" && (e.ID == p || strings.HasPrefix(e.ID, p)) {
				if !matched[e.ID] {
					matched[e.ID] = true
					targets = append(targets, e)
				}
				break
			}
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	if err := os.MkdirAll(s.sessionsDir(), 0o755); err != nil {
		return nil, err
	}

	restoredSet := map[string]bool{}
	var restored []string
	var firstErr error
	for _, e := range targets {
		srcFile := filepath.Join(s.trashDir(), e.File)
		dstFile := filepath.Join(s.sessionsDir(), e.File)
		if err := movePath(srcFile, dstFile); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("恢复会话 %s 失败: %w", e.ID, err)
			}
			continue
		}
		for _, sc := range sessionSidecarFiles(e.ID) {
			_ = movePath(filepath.Join(s.trashDir(), sc), filepath.Join(s.sessionsDir(), sc))
		}
		// 附件目录若存在则一并恢复。
		srcAttach := s.trashAttachmentsDir(e.ID)
		if _, statErr := os.Stat(srcAttach); statErr == nil {
			dstAttach := s.attachmentsDir(e.ID)
			_ = os.RemoveAll(dstAttach)
			if err := movePath(srcAttach, dstAttach); err != nil && !os.IsNotExist(err) {
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		if err := s.upsertIndex(e.IndexEntry); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		restoredSet[e.ID] = true
		restored = append(restored, e.ID)
	}

	if len(restoredSet) > 0 {
		indexMu.Lock()
		cur, rerr := s.readTrashLocked()
		if rerr == nil {
			remaining := make([]TrashEntry, 0, len(cur))
			for _, e := range cur {
				if !restoredSet[e.ID] {
					remaining = append(remaining, e)
				}
			}
			if werr := s.writeTrashLocked(remaining); werr != nil && firstErr == nil {
				firstErr = werr
			}
		}
		indexMu.Unlock()
	}

	return restored, firstErr
}

// PurgeTrash 按 id 前缀永久彻底删除回收站里的指定会话，返回彻底删除的 id 列表。
func (s *Store) PurgeTrash(prefixes []string) ([]string, error) {
	if len(prefixes) == 0 {
		return nil, nil
	}
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := s.readTrashLocked()
	if err != nil {
		return nil, err
	}
	matched := map[string]bool{}
	var victims []TrashEntry
	for _, e := range entries {
		for _, p := range prefixes {
			if p != "" && (e.ID == p || strings.HasPrefix(e.ID, p)) {
				if !matched[e.ID] {
					matched[e.ID] = true
					victims = append(victims, e)
				}
				break
			}
		}
	}
	if len(victims) == 0 {
		return nil, nil
	}

	purgedSet := map[string]bool{}
	var purged []string
	var firstErr error
	for _, e := range victims {
		if err := os.Remove(filepath.Join(s.trashDir(), e.File)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, sc := range sessionSidecarFiles(e.ID) {
			_ = os.Remove(filepath.Join(s.trashDir(), sc))
		}
		if err := os.RemoveAll(s.trashAttachmentsDir(e.ID)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
		purgedSet[e.ID] = true
		purged = append(purged, e.ID)
	}

	remaining := make([]TrashEntry, 0, len(entries))
	for _, e := range entries {
		if !purgedSet[e.ID] {
			remaining = append(remaining, e)
		}
	}
	if werr := s.writeTrashLocked(remaining); werr != nil && firstErr == nil {
		firstErr = werr
	}
	return purged, firstErr
}

// EmptyTrash 永久清空本工作区的回收站，返回彻底删除的条数。
func (s *Store) EmptyTrash() (int, error) {
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := s.readTrashLocked()
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, nil
	}

	purged := 0
	var remaining []TrashEntry
	var firstErr error
	for _, e := range entries {
		if err := os.Remove(filepath.Join(s.trashDir(), e.File)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, e)
			continue
		}
		for _, sc := range sessionSidecarFiles(e.ID) {
			_ = os.Remove(filepath.Join(s.trashDir(), sc))
		}
		if err := os.RemoveAll(s.trashAttachmentsDir(e.ID)); err != nil && firstErr == nil {
			firstErr = err
		}
		purged++
	}
	if werr := s.writeTrashLocked(remaining); werr != nil && firstErr == nil {
		firstErr = werr
	}
	return purged, firstErr
}

// PurgeExpiredTrash 彻底清理本工作区回收站中已超过保留期（默认 30 天）的会话。
func (s *Store) PurgeExpiredTrash(now time.Time) (int, int64, error) {
	if now.IsZero() {
		now = time.Now()
	}
	indexMu.Lock()
	defer indexMu.Unlock()

	entries, err := s.readTrashLocked()
	if err != nil || len(entries) == 0 {
		return 0, 0, err
	}

	removed := 0
	var freed int64
	var remaining []TrashEntry
	var firstErr error
	for _, e := range entries {
		if !e.isExpired(now) {
			remaining = append(remaining, e)
			continue
		}
		p := filepath.Join(s.trashDir(), e.File)
		if info, serr := os.Stat(p); serr == nil {
			freed += info.Size()
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, e)
			continue
		}
		for _, sc := range sessionSidecarFiles(e.ID) {
			_ = os.Remove(filepath.Join(s.trashDir(), sc))
		}
		_ = os.RemoveAll(s.trashAttachmentsDir(e.ID))
		removed++
	}
	if removed > 0 {
		if werr := s.writeTrashLocked(remaining); werr != nil && firstErr == nil {
			firstErr = werr
		}
	}
	return removed, freed, firstErr
}

// ListAllTrash 扫描 HAPPY_HOME/projects/ 下全部项目的回收站条目（按删除时间倒序）。
func ListAllTrash(happyHome string) ([]TrashEntry, error) {
	root := filepath.Join(happyHome, "projects")
	dirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var all []TrashEntry
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		st := &Store{Dir: filepath.Join(root, d.Name())}
		items, lerr := st.TrashList()
		if lerr != nil || len(items) == 0 {
			continue
		}
		all = append(all, items...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].DeletedAt > all[j].DeletedAt })
	return all, nil
}

// PurgeAllExpiredTrash 清理 HAPPY_HOME 下全部已过期的会话回收站与项目回收站条目。
func PurgeAllExpiredTrash(happyHome string, now time.Time) (int, int64, error) {
	if now.IsZero() {
		now = time.Now()
	}
	totalN := 0
	var totalBytes int64
	var firstErr error

	root := filepath.Join(happyHome, "projects")
	if dirs, err := os.ReadDir(root); err == nil {
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			st := &Store{Dir: filepath.Join(root, d.Name())}
			n, b, perr := st.PurgeExpiredTrash(now)
			totalN += n
			totalBytes += b
			if perr != nil && firstErr == nil {
				firstErr = perr
			}
		}
	} else if !os.IsNotExist(err) {
		firstErr = err
	}

	pn, pb, perr := PurgeExpiredTrashedProjects(happyHome, now)
	totalN += pn
	totalBytes += pb
	if perr != nil && firstErr == nil {
		firstErr = perr
	}
	return totalN, totalBytes, firstErr
}

// EmptyAllTrash 永久清空 HAPPY_HOME 下全部项目的会话回收站与项目回收站。
func EmptyAllTrash(happyHome string) (int, error) {
	total := 0
	var firstErr error

	root := filepath.Join(happyHome, "projects")
	if dirs, err := os.ReadDir(root); err == nil {
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			st := &Store{Dir: filepath.Join(root, d.Name())}
			n, eerr := st.EmptyTrash()
			total += n
			if eerr != nil && firstErr == nil {
				firstErr = eerr
			}
		}
	} else if !os.IsNotExist(err) {
		firstErr = err
	}

	pn, perr := EmptyTrashedProjects(happyHome)
	total += pn
	if perr != nil && firstErr == nil {
		firstErr = perr
	}
	return total, firstErr
}

// movePath 移动文件或目录；若目标已存在先移除，若跨卷则回退到复制后删除。
func movePath(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(src); err != nil {
		return err
	}
	_ = os.Remove(dst)
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// 回退：仅支持普通文件的跨卷复制+删除（目录同卷下 Rename 均成功）。
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("移动目录失败: %s -> %s", src, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
	if err != nil {
		_ = in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	_ = in.Close()
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	return os.Remove(src)
}
