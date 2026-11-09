package session

import (
	"os"
	"path/filepath"
	"time"
)

// CleanReport 描述一次清理的结果。
type CleanReport struct {
	RemovedFiles int
	RemovedBytes int64
	KeptFiles    int
}

// Clean 清理不再需要的快照备份（docs/08 §1.4）。
//
// 背景（里程碑 60）：备份文件只增不减。实测改同一个 5KB 文件 30 轮，
// 积累 287KB 快照（≈ 原文件 57 倍）。日常用几个月会吃掉几百 MB。
//
// 清理规则——两条都必须满足才删：
//  1. 文件修改时间早于 maxAge
//  2. 不在 keep 集合里（keep 是"仍被 undo 索引引用"的备份路径）
//
// 返回删了多少。出错继续处理其它文件，不中途退出。
func Clean(root string, maxAge time.Duration, keep map[string]bool) (CleanReport, error) {
	var rep CleanReport
	cutoff := time.Now().Add(-maxAge)

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 单个条目出错不影响整体
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if keep[path] {
			rep.KeptFiles++
			return nil
		}
		if info.ModTime().After(cutoff) {
			rep.KeptFiles++
			return nil
		}
		if rmErr := os.Remove(path); rmErr != nil {
			return nil
		}
		rep.RemovedFiles++
		rep.RemovedBytes += info.Size()
		return nil
	})
	return rep, err
}

// SnapshotSize 统计一个目录下的快照总量（供 /clean 展示"将删除多少"）。
func SnapshotSize(root string) (files int, bytes int64) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, e := d.Info(); e == nil {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return
}

// PruneEmptyDirs 删掉清理后变空的会话目录。
func PruneEmptyDirs(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(root, e.Name())
		if sub, err := os.ReadDir(p); err == nil && len(sub) == 0 {
			_ = os.Remove(p)
		}
	}
}
