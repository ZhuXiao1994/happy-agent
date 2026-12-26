package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"happy-agent/internal/session"
)

// undoStack 记录每个 turn 的快照，支持 /undo 回滚（docs/08 §3.4）。
// 记录持久化到磁盘，跨进程仍可回滚。
type undoStack struct {
	mu          sync.Mutex
	snap        *session.Snapshot
	index       string             // 持久化索引文件路径
	lastErr     error              // 最近一次快照失败
	onBeginTurn func()             // 每轮开始时通知 policy.Hook.ResetTurn 清空已快照集合
	turns       [][]*session.Entry // 每个 turn 一组
	current     []*session.Entry
}

// SetOnBeginTurn 注册新轮次开始时的回调（用于同步清空 policy.Hook 的每轮已快照标记）。
func (u *undoStack) SetOnBeginTurn(fn func()) {
	u.mu.Lock()
	u.onBeginTurn = fn
	u.mu.Unlock()
}

// NewUndoStack 创建回滚栈。indexPath 为持久化文件路径（空则不持久化）。
func NewUndoStack(snap *session.Snapshot, indexPath string) *undoStack {
	u := &undoStack{snap: snap, index: indexPath}
	u.load()
	return u
}

// load 从磁盘加载历史（跨进程续用）。
func (u *undoStack) load() {
	if u.index == "" {
		return
	}
	data, err := os.ReadFile(u.index)
	if err != nil {
		return
	}
	var turns [][]*session.Entry
	if json.Unmarshal(data, &turns) == nil {
		// 只保留备份文件仍存在的记录
		for _, g := range turns {
			var kept []*session.Entry
			for _, e := range g {
				if !e.Existed {
					kept = append(kept, e)
					continue
				}
				if _, err := os.Stat(e.Backup); err == nil {
					kept = append(kept, e)
				}
			}
			if len(kept) > 0 {
				u.turns = append(u.turns, kept)
			}
		}
	}
}

// save 把历史写回磁盘。
func (u *undoStack) save() {
	if u.index == "" {
		return
	}
	all := append([][]*session.Entry{}, u.turns...)
	if len(u.current) > 0 {
		all = append(all, u.current)
	}
	data, err := json.Marshal(all)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(u.index), 0o755)
	// 原子写：先写 .tmp 再 rename。
	// 原实现直接 os.WriteFile 覆盖，进程在写入中途被杀会留下半截 JSON，
	// 下次 load() 解析失败 → 静默丢失整个回滚历史。
	tmp := u.index + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		if os.Rename(tmp, u.index) != nil {
			_ = os.Remove(tmp)
		}
	}
}

// Note 记录一次写入前的快照。
func (u *undoStack) Note(path string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.snap == nil {
		return
	}
	e, err := u.snap.Save(path)
	if err != nil {
		// 快照失败意味着这次写没有安全网：/undo 回不去了。
		// 不能静默——记下来，由 UI 提示用户（里程碑 68）。
		u.lastErr = fmt.Errorf("快照 %s 失败，本次改动无法回滚: %w", filepath.Base(path), err)
		return
	}
	u.current = append(u.current, e)
	u.save()
}

// LastError 返回最近一次快照失败的原因（nil 表示正常）。
func (u *undoStack) LastError() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.lastErr
}

// BeginTurn 开始新的一轮。
func (u *undoStack) BeginTurn() {
	u.mu.Lock()
	if len(u.current) > 0 {
		u.turns = append(u.turns, u.current)
		u.current = nil
		u.save()
	}
	fn := u.onBeginTurn
	u.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Undo 回滚最近 n 个 turn。返回被回滚的文件数。
func (u *undoStack) Undo(n int) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// 先把当前未提交的改动算作一组
	if len(u.current) > 0 {
		u.turns = append(u.turns, u.current)
		u.current = nil
	}
	if n <= 0 {
		n = 1
	}
	if n > len(u.turns) {
		n = len(u.turns)
	}
	if n == 0 {
		return 0, fmt.Errorf("没有可回滚的改动")
	}
	restored := 0
	var conflicts []string
	for i := 0; i < n; i++ {
		group := u.turns[len(u.turns)-1]
		u.turns = u.turns[:len(u.turns)-1]
		// 同组内同一文件可能多次，倒序恢复保证回到最初状态
		seen := map[string]bool{}
		for j := len(group) - 1; j >= 0; j-- {
			e := group[j]
			if seen[e.Path] {
				continue
			}
			seen[e.Path] = true
			// 冲突检测：agent 改完之后是否又被外部改过？
			// 若有，恢复会静默覆盖别人的修改——跳过并计入冲突，不擅自覆盖。
			// 优先用持久化的 e.AfterHash（跨进程有效），退回内存表。
			expected := e.AfterHash
			if expected == "" {
				expected = u.snap.AfterHash(e.Path)
			}
			if expected != "" {
				if modified, err := session.ModifiedSince(e.Path, expected); err == nil && modified {
					conflicts = append(conflicts, filepath.Base(e.Path))
					continue
				}
			}
			if err := u.snap.Restore(e); err != nil {
				u.save()
				// 里程碑 171：必须说明**已经回滚了几个**。
				//
				// 原来直接 `return restored, err`，而 REPL 只要 err != nil
				// 就显示"回滚失败: ..."——用户以为一个都没恢复，
				// 实际前面几个已经改回去了。他可能再手动改一遍，
				// 造成新的不一致。
				if restored > 0 {
					return restored, fmt.Errorf("%s（但已成功回滚 %d 个文件）", err, restored)
				}
				return 0, err
			}
			restored++
		}
	}
	u.save()
	if len(conflicts) > 0 {
		return restored, fmt.Errorf(
			"%d 个文件在 agent 改动后又被外部修改过，已跳过以免覆盖：%v",
			len(conflicts), conflicts)
	}
	return restored, nil
}

// Depth 返回可回滚的轮数。
func (u *undoStack) Depth() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	d := len(u.turns)
	if len(u.current) > 0 {
		d++
	}
	return d
}

// PendingChange 是一条待回滚的改动（供 /diff 展示）。
type PendingChange struct {
	Path    string
	Existed bool // false 表示这个文件是本会话新建的
	Turn    int  // 第几轮（从 1 开始）
}

// Pending 返回所有尚未回滚的改动，按轮次从近到远。
//
// 用途：/diff —— 让用户看到"我这一路改了哪些文件"，再决定 /undo 几次。
func (u *undoStack) Pending() []PendingChange {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []PendingChange
	total := len(u.turns)
	if len(u.current) > 0 {
		total++
	}
	// 最近的轮次排在前面，便于用户从上往下数
	idx := total
	for i := len(u.turns) - 1; i >= 0; i-- {
		for _, e := range u.turns[i] {
			out = append(out, PendingChange{Path: e.Path, Existed: e.Existed, Turn: idx})
		}
		idx--
	}
	if len(u.current) > 0 {
		for _, e := range u.current {
			out = append(out, PendingChange{Path: e.Path, Existed: e.Existed, Turn: total})
		}
	}
	return out
}

// FinalizeTurn 在一轮结束时调用：把当前组的快照条目回填"改完后"的哈希，
// 并把该组封存进 turns。
//
// 之前只做回填不做封存，靠 Undo 里的兜底逻辑补，导致多轮改动被并成一组
// （BeginTurn 也从未在生产代码调用）。现在两件事都在这里做：
//   - 开局 BeginTurn 封上一组（见 liveSession.Run）
//   - 收尾 FinalizeTurn 回填哈希并封存本组
func (u *undoStack) FinalizeTurn() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, e := range u.current {
		if h, err := session.HashFile(e.Path); err == nil {
			e.AfterHash = h
		}
	}
	for _, g := range u.turns {
		for _, e := range g {
			if e.AfterHash != "" {
				continue
			}
			if h, err := session.HashFile(e.Path); err == nil {
				e.AfterHash = h
			}
		}
	}
	// 封存本轮改动，保证 /undo N 的 N 语义准确
	if len(u.current) > 0 {
		u.turns = append(u.turns, u.current)
		u.current = nil
	}
	u.save()
}

// referencedBackups 返回所有 undo 索引里还引用着的备份路径（这些不能删）。
func referencedBackups(indexDir string) map[string]bool {
	keep := map[string]bool{}
	entries, err := os.ReadDir(indexDir)
	if err != nil {
		return keep
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !strings.HasPrefix(e.Name(), "undo-index-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(indexDir, e.Name()))
		if err != nil {
			continue
		}
		var turns [][]*session.Entry
		if json.Unmarshal(data, &turns) != nil {
			continue
		}
		for _, g := range turns {
			for _, en := range g {
				if en != nil && en.Backup != "" {
					keep[en.Backup] = true
				}
			}
		}
	}
	return keep
}
