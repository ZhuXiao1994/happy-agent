package session

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// SessionRetention 是会话文件的保留策略（docs/08 §1.4）。
type SessionRetention struct {
	MaxAge  time.Duration // 超过这个时长的会话可被清理
	MinKeep int           // 最近的这么多个会话永远保留
}

// DefaultSessionRetention 返回默认策略：30 天或最近 50 个（取保护更强的一侧）。
func DefaultSessionRetention() SessionRetention {
	return SessionRetention{MaxAge: 30 * 24 * time.Hour, MinKeep: 50}
}

// CleanSessions 按保留策略删除旧会话及其索引条目。
//
// 规则：一个会话要被删除，必须**同时**满足
//   - 不是最近 MinKeep 个之一
//   - 最后更新时间早于 MaxAge
//
// 用"且"而不是"或"的原因：活跃项目可能一天产生几十个会话，
// 单纯按数量删会删掉当天的；而按时间单一判定又会留着大量陈旧的小文件。
// 两个条件叠加，才既不会误删近期活跃记录，又能回收长期不用的。
//
// 返回删除的文件数与字节数。
func (s *Store) CleanSessions(r SessionRetention) (int, int64, error) {
	entries, err := s.List()
	if err != nil {
		return 0, 0, err
	}
	if len(entries) == 0 {
		return 0, 0, nil
	}

	// 按最后更新时间倒序：最近的在前
	sort.SliceStable(entries, func(i, j int) bool {
		return lastTime(entries[i]).After(lastTime(entries[j]))
	})

	cutoff := time.Now().Add(-r.MaxAge)
	removed := 0
	var freed int64
	keptIndex := make([]IndexEntry, 0, len(entries))

	for i, e := range entries {
		protectByCount := i < r.MinKeep
		protectByTime := !lastTime(e).Before(cutoff)
		if protectByCount || protectByTime {
			keptIndex = append(keptIndex, e)
			continue
		}
		p := filepath.Join(s.sessionsDir(), e.File)
		info, statErr := os.Stat(p)
		if statErr == nil {
			freed += info.Size()
		}
		if rmErr := os.Remove(p); rmErr == nil || os.IsNotExist(rmErr) {
			// 连带删除该会话的附件目录（T7/T8 上传落盘），避免自动清理留下孤儿文件。
			// 附件目录名 = 会话 id（见 DeleteSessions / live.go UploadAttachments）。
			_ = os.RemoveAll(s.attachmentsDir(e.ID))
			removed++
			continue
		}
		// 删不掉（被占用）：留着索引，下回再试
		keptIndex = append(keptIndex, e)
	}

	if removed > 0 {
		// 索引写不回去必须上报（里程碑 169）。
		//
		// 原来写 `_ = writeJSONAtomic(...)`——文件已经删了，索引却还是旧的，
		// 返回值仍然说"清理成功"。
		// 后果：下次启动 /sessions 会列出已经不存在的会话，用户点进去报错。
		if err := writeJSONAtomic(s.indexPath(), keptIndex); err != nil {
			return removed, freed, fmt.Errorf("清理了 %d 个会话，但索引写回失败（%w）——"+
				"/sessions 可能仍列出它们", removed, err)
		}
	}
	return removed, freed, nil
}

// lastTime 取条目的最后更新时间，解析失败时回退到创建时间。
func lastTime(e IndexEntry) time.Time {
	if t, err := time.Parse(time.RFC3339, e.UpdatedAt); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, e.CreatedAt); err == nil {
		return t
	}
	return time.Time{}
}
