package main

// 按会话持久化用量账本（<store>/sessions/<id>.usage.json）及跨会话周期汇总（今日 / 本月）。

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"happy-agent/internal/core"
)

func usageLedgerPath(storeDir, sessionID string) string {
	if storeDir == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(storeDir, "sessions", sessionID+".usage.json")
}

func saveSessionUsage(storeDir, sessionID string, l *core.UsageLedger) error {
	if storeDir == "" || sessionID == "" || l == nil || l.Len() == 0 {
		return nil
	}
	raw, err := l.MarshalJSON()
	if err != nil {
		return err
	}
	dst := usageLedgerPath(storeDir, sessionID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if rerr := os.Rename(tmp, dst); rerr != nil {
			_ = os.Remove(tmp)
			return rerr
		}
	}
	return nil
}

func loadSessionUsage(storeDir, sessionID string) ([]core.UsageRecord, error) {
	p := usageLedgerPath(storeDir, sessionID)
	if p == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return core.LoadUsageRecords(raw)
}

func normalizeUsageScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "today":
		return "today"
	case "month":
		return "month"
	default:
		return "session"
	}
}

// aggregateUsageByScope 按维度汇总用量：
//   - "session"：仅当前活跃会话（含内存最新记录）
//   - "today"：本地当日 00:00 起，跨全部项目已落盘会话 + 当前活跃会话内存记录
//   - "month"：本地当月 1 日 00:00 起，跨全部项目已落盘会话 + 当前活跃会话内存记录
//
// 返回汇总结果与该时间窗口内产生过调用的会话数量。
func aggregateUsageByScope(homeDir, activePath string, activeRecords []core.UsageRecord, scope string, now time.Time) (core.TaskUsageSummary, int) {
	scope = normalizeUsageScope(scope)
	if scope == "session" {
		sum := core.SummarizeUsageRecords(activeRecords, "", time.Time{})
		cnt := 0
		if sum.Calls > 0 {
			cnt = 1
		}
		return sum, cnt
	}

	var since time.Time
	loc := now.Location()
	if scope == "today" {
		since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	} else {
		since = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	}

	var all []core.UsageRecord
	sessionsCount := 0

	// 1) 当前活跃会话的内存记录（去重磁盘同文件，确保本轮未落盘或刚更新的数据立即可见）
	activeMatched := false
	for _, r := range activeRecords {
		if !r.RecordedAt.IsZero() && !r.RecordedAt.Before(since) {
			all = append(all, r)
			activeMatched = true
		}
	}
	if activeMatched {
		sessionsCount++
	}

	// 2) 扫描全部项目的已落盘 *.usage.json
	if homeDir != "" {
		pattern := filepath.Join(homeDir, "projects", "*", "sessions", "*.usage.json")
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if activePath != "" && pathsEqual(f, activePath) {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			recs, err := core.LoadUsageRecords(raw)
			if err != nil || len(recs) == 0 {
				continue
			}
			fileMatched := false
			for _, r := range recs {
				if !r.RecordedAt.IsZero() && !r.RecordedAt.Before(since) {
					all = append(all, r)
					fileMatched = true
				}
			}
			if fileMatched {
				sessionsCount++
			}
		}
	}

	return core.SummarizeUsageRecords(all, "", since), sessionsCount
}
