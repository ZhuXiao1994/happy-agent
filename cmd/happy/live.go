package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// liveSession 是支持运行时切换配置的会话包装（docs/14 §2.2）。
// 模式/边界/破甲切换会影响下一次 Run，不需要重建会话。
type liveSession struct {
	mu       sync.Mutex
	sess     *core.Session
	mode     string
	boundary string
	pojia    bool

	// rebuild 在配置变化时重建底层会话配置。
	rebuild func(mode string) *core.Session

	// undo / store / loader 支撑 /undo 与 /sessions
	undo   *undoStack
	store  *session.Store
	loader func(recs []session.Record) *core.Session

	// goal 模式（docs/14 §4）
	goalObjective string
	onGoalSet     func(obj string)
	onGoalDone    func(met bool)
}

// Run 执行一轮。goal 模式走判据循环（docs/14 §4.2）。
func (l *liveSession) Run(ctx context.Context, text string) core.TurnResult {
	l.mu.Lock()
	s := l.sess
	mode := l.mode
	goalObj := l.goalObjective
	l.mu.Unlock()

	if mode == "goal" {
		obj := goalObj
		if obj == "" {
			// 进入 goal 模式后第一条消息即判据（docs/14 §4.2 方式二）
			obj = text
			l.mu.Lock()
			l.goalObjective = obj
			l.mu.Unlock()
			if l.onGoalSet != nil {
				l.onGoalSet(obj)
			}
		}
		res, met := s.RunGoal(ctx, text, core.GoalConfig{Objective: obj, MaxTurns: 200})
		if l.onGoalDone != nil {
			l.onGoalDone(met)
		}
		return res
	}
	return s.Run(ctx, text)
}

// SetGoalObjective 设定 goal 判据（/mode goal <判据>）。
func (l *liveSession) SetGoalObjective(obj string) {
	l.mu.Lock()
	l.goalObjective = obj
	l.mu.Unlock()
}

// GoalObjective 返回当前判据。
func (l *liveSession) GoalObjective() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.goalObjective
}

// SetMode 切换模式并重建。
func (l *liveSession) SetMode(mode string) {
	l.mu.Lock()
	l.mode = mode
	if l.rebuild != nil {
		l.sess = l.rebuild(mode)
	}
	l.mu.Unlock()
}

// Mode 返回当前模式。
func (l *liveSession) Mode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode
}

// SetBoundary 设置边界（由权限守卫在下次判定时读取）。
func (l *liveSession) SetBoundary(b string) {
	l.mu.Lock()
	l.boundary = b
	l.mu.Unlock()
}

// Boundary 返回当前边界。
func (l *liveSession) Boundary() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.boundary
}

// SetPojia 切换破甲。
func (l *liveSession) SetPojia(on bool) bool {
	l.mu.Lock()
	l.pojia = on
	l.mu.Unlock()
	return on
}

// Pojia 返回破甲状态。
func (l *liveSession) Pojia() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pojia
}

// Undo 回滚最近 n 轮文件改动（docs/08 §3.4）。
func (l *liveSession) Undo(n int) (int, error) {
	l.mu.Lock()
	u := l.undo
	l.mu.Unlock()
	if u == nil {
		return 0, fmt.Errorf("未启用快照，无法回滚")
	}
	return u.Undo(n)
}

// Sessions 列出历史会话（docs/08 §1.5）。
func (l *liveSession) Sessions() []tui.SessionInfo {
	l.mu.Lock()
	st := l.store
	l.mu.Unlock()
	if st == nil {
		return nil
	}
	entries, err := st.List()
	if err != nil {
		return nil
	}
	out := make([]tui.SessionInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, tui.SessionInfo{
			ID: e.ID, Title: e.Title, Updated: shortTime(e.UpdatedAt), Turns: e.Turns,
		})
	}
	return out
}

// Resume 按 id 前缀恢复会话。
func (l *liveSession) Resume(prefix string) error {
	l.mu.Lock()
	st, load := l.store, l.loader
	l.mu.Unlock()
	if st == nil || load == nil {
		return fmt.Errorf("未启用会话存储")
	}
	entry, err := st.FindByPrefix(prefix)
	if err != nil {
		return err
	}
	recs, err := st.LoadRecords(*entry)
	if err != nil {
		return err
	}
	s := load(recs)
	l.mu.Lock()
	l.sess = s
	l.mu.Unlock()
	return nil
}

// shortTime 把 RFC3339 压成 MM-DD HH:MM。
func shortTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	return t.Format("01-02 15:04")
}
