package main

import (
	"context"
	"sync"

	"happy-agent/internal/core"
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
}

// Run 执行一轮。
func (l *liveSession) Run(ctx context.Context, text string) core.TurnResult {
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	return s.Run(ctx, text)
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
