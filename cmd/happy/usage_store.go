package main

// 用量与历史消费持久化（V113-I04）：
//   1. 会话展示用量：<store>/sessions/<id>.usage.json
//      随会话内容管理：/clear 清空当前对话展示，删除/恢复/清理会话时与 .jsonl 同步进出回收站；
//   2. 独立历史消费账单：<home>/billing/usage-YYYY-MM.jsonl
//      每次模型调用确认后即时追加并 Sync，不因 /clear 或删除会话而撤销已发生的真实消费；
//   3. 跨会话周期汇总（今日 / 本月）以 CallID 严格去重，合并 billing 日志 + 内存活跃记录 + 兼容旧 .usage.json，
//      且绝不静默吞掉读写/解析失败错误。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"happy-agent/internal/core"
)

var billingWriteMu sync.Mutex

func usageLedgerPath(storeDir, sessionID string) string {
	if storeDir == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(storeDir, "sessions", sessionID+".usage.json")
}

func billingDir(homeDir string) string {
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, "billing")
}

func billingFilePath(homeDir string, t time.Time) string {
	if homeDir == "" {
		return ""
	}
	if t.IsZero() {
		t = time.Now()
	}
	return filepath.Join(billingDir(homeDir), fmt.Sprintf("usage-%04d-%02d.jsonl", t.Year(), int(t.Month())))
}

// appendBillingRecord 将单条已确认模型调用即时追加到按月分片的独立消费账单并落盘同步（防崩溃丢账）。
func appendBillingRecord(homeDir string, rec core.UsageRecord) error {
	if homeDir == "" {
		return nil
	}
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = time.Now()
	}
	dst := billingFilePath(homeDir, rec.RecordedAt)
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	billingWriteMu.Lock()
	defer billingWriteMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// loadBillingRecords 读取 [since, now] 跨越月份的独立消费账单文件；遇到损坏或不可读返回明确错误。
func loadBillingRecords(homeDir string, since, now time.Time) ([]core.UsageRecord, error) {
	if homeDir == "" {
		return nil, nil
	}
	curMonth := time.Date(since.Year(), since.Month(), 1, 0, 0, 0, 0, since.Location())
	endMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var out []core.UsageRecord
	var firstErr error
	for !curMonth.After(endMonth) {
		p := billingFilePath(homeDir, curMonth)
		f, err := os.Open(p)
		if err != nil {
			if !os.IsNotExist(err) && firstErr == nil {
				firstErr = fmt.Errorf("读取历史消费账单 %s 失败: %w", filepath.Base(p), err)
			}
			curMonth = curMonth.AddDate(0, 1, 0)
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var r core.UsageRecord
			if uerr := json.Unmarshal([]byte(line), &r); uerr != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("解析历史消费账单 %s 第 %d 行失败: %w", filepath.Base(p), lineNo, uerr)
				}
				continue
			}
			if !r.RecordedAt.IsZero() && !r.RecordedAt.Before(since) {
				out = append(out, r)
			}
		}
		if serr := sc.Err(); serr != nil && firstErr == nil {
			firstErr = fmt.Errorf("读取历史消费账单 %s 中断: %w", filepath.Base(p), serr)
		}
		_ = f.Close()
		curMonth = curMonth.AddDate(0, 1, 0)
	}
	return out, firstErr
}

// loadTaskBillingRecords 扫描全部按月账单文件（覆盖跨月任务），按 TaskID（及非空 SessionID）
// 提取已确认的历史消费记录；任何打开、读取或 JSON 解析失败都会通过 firstErr 显式返回。
func loadTaskBillingRecords(homeDir, taskID, sessionID string) ([]core.UsageRecord, error) {
	if homeDir == "" || taskID == "" {
		return nil, nil
	}
	files, err := filepath.Glob(filepath.Join(billingDir(homeDir), "usage-*.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("枚举历史消费账单失败: %w", err)
	}
	sort.Strings(files)
	var out []core.UsageRecord
	var firstErr error
	for _, p := range files {
		f, oerr := os.Open(p)
		if oerr != nil {
			if !os.IsNotExist(oerr) && firstErr == nil {
				firstErr = fmt.Errorf("读取历史消费账单 %s 失败: %w", filepath.Base(p), oerr)
			}
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var r core.UsageRecord
			if uerr := json.Unmarshal([]byte(line), &r); uerr != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("解析历史消费账单 %s 第 %d 行失败: %w", filepath.Base(p), lineNo, uerr)
				}
				continue
			}
			if r.TaskID != taskID {
				continue
			}
			if sessionID != "" && r.SessionID != "" && r.SessionID != sessionID {
				continue
			}
			out = append(out, r)
		}
		if serr := sc.Err(); serr != nil && firstErr == nil {
			firstErr = fmt.Errorf("读取历史消费账单 %s 中断: %w", filepath.Base(p), serr)
		}
		_ = f.Close()
	}
	return out, firstErr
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
		if info, serr := os.Stat(dst); serr == nil && info.IsDir() {
			_ = os.Remove(tmp)
			return err
		}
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

func usageDedupKey(r core.UsageRecord, fallbackSource string) string {
	if r.CallID != "" {
		return "id:" + r.CallID
	}
	sid := r.SessionID
	if sid == "" {
		sid = r.TaskID
	}
	if sid == "" {
		sid = fallbackSource
	}
	return fmt.Sprintf("legacy:%s|%s|%s|%s|%d|%d|%d|%d",
		sid, r.Stage, r.Provider, r.Model, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.RecordedAt.UnixNano())
}

func usageSessionKey(r core.UsageRecord, fallbackSource string) string {
	if r.SessionID != "" {
		return "sess:" + r.SessionID
	}
	if r.TaskID != "" {
		return "task:" + r.TaskID
	}
	if fallbackSource != "" {
		return "file:" + strings.ToLower(filepath.Clean(fallbackSource))
	}
	return "active"
}

// aggregateUsageByScope 按维度汇总用量（保持与旧测试兼容的签名）：
//   - "session"：仅当前活跃对话展示（受 /clear 归零影响）
//   - "today"：本地当日 00:00 起，跨全部项目的真实历史消费（不受 /clear 或删会话撤销）
//   - "month"：本地当月 1 日 00:00 起，跨全部项目的真实历史消费
func aggregateUsageByScope(homeDir, activePath string, activeRecords []core.UsageRecord, scope string, now time.Time) (core.TaskUsageSummary, int) {
	sum, cnt, _ := aggregateUsageByScopeWithErr(homeDir, activePath, activeRecords, scope, now)
	return sum, cnt
}

// aggregateUsageByScopeWithErr 与 aggregateUsageByScope 相同，但显式返回读取/解析账单错误，避免静默显示为 0。
func aggregateUsageByScopeWithErr(homeDir, activePath string, activeRecords []core.UsageRecord, scope string, now time.Time) (core.TaskUsageSummary, int, error) {
	scope = normalizeUsageScope(scope)
	if scope == "session" {
		sum := core.SummarizeUsageRecords(activeRecords, "", time.Time{})
		cnt := 0
		if sum.Calls > 0 {
			cnt = 1
		}
		return sum, cnt, nil
	}

	var since time.Time
	loc := now.Location()
	if scope == "today" {
		since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	} else {
		since = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	}

	var all []core.UsageRecord
	seenCall := map[string]struct{}{}
	seenSession := map[string]struct{}{}
	var firstErr error

	addRec := func(r core.UsageRecord, fallbackSource string) {
		if r.RecordedAt.IsZero() || r.RecordedAt.Before(since) {
			return
		}
		dk := usageDedupKey(r, fallbackSource)
		if _, dup := seenCall[dk]; dup {
			return
		}
		seenCall[dk] = struct{}{}
		all = append(all, r)
		seenSession[usageSessionKey(r, fallbackSource)] = struct{}{}
	}

	// 1) 独立按月历史消费账单（/clear 与删会话不会撤销已发生消费）
	if homeDir != "" {
		bRecs, bErr := loadBillingRecords(homeDir, since, now)
		if bErr != nil && firstErr == nil {
			firstErr = bErr
		}
		for _, r := range bRecs {
			addRec(r, "billing")
		}
	}

	// 2) 当前活跃会话的内存记录（确保刚发生尚未/无法写盘的调用立即可见，按 CallID 去重不双计）
	activeFallback := activePath
	if activeFallback == "" {
		activeFallback = "active"
	}
	for _, r := range activeRecords {
		addRec(r, activeFallback)
	}

	// 3) 兼容扫描既有项目的 *.usage.json（覆盖升级前历史或仅落盘会话；按 CallID 去重不双计）
	if homeDir != "" {
		pattern := filepath.Join(homeDir, "projects", "*", "sessions", "*.usage.json")
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if activePath != "" && pathsEqual(f, activePath) {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("读取会话用量文件 %s 失败: %w", filepath.Base(f), err)
				}
				continue
			}
			recs, err := core.LoadUsageRecords(raw)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("解析会话用量文件 %s 失败: %w", filepath.Base(f), err)
				}
				continue
			}
			for _, r := range recs {
				addRec(r, f)
			}
		}
	}

	return core.SummarizeUsageRecords(all, "", since), len(seenSession), firstErr
}
