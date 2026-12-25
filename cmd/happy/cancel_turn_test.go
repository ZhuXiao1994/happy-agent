package main

import (
	"context"
	"testing"
)

// 第一次 Ctrl+C 只取消 turn；第二次必须返回 false，让 main 的信号处理
// 走 os.Exit。真实缺陷：turn 卡在权限确认时 cancelTurn 一直非 nil，
// 旧实现每次都返回 true，用户按多少次都退不出去。
func TestCancelTurnOnlyFirstPressCancels(t *testing.T) {
	l := &liveSession{}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	l.cancelTurn = cancel

	if !l.CancelTurn() {
		t.Fatal("第一次 Ctrl+C 应返回 true（取消本轮）")
	}
	if ctx.Err() == nil {
		t.Fatal("第一次 Ctrl+C 应取消 context")
	}
	if l.CancelTurn() {
		t.Fatal("第二次 Ctrl+C 应返回 false（强制退出），不能再次返回 true")
	}
}

// turn 正常结束后，下一次 Ctrl+C 要回到"没有可取消的 turn"。
func TestCancelTurnResetsAfterTurn(t *testing.T) {
	l := &liveSession{}
	_, cancel := context.WithCancelCause(context.Background())
	l.cancelTurn = cancel
	if !l.CancelTurn() {
		t.Fatal("第一次应取消")
	}

	// 模拟 Run 的 defer。
	l.mu.Lock()
	l.cancelTurn = nil
	l.cancelRequested = false
	l.mu.Unlock()

	if l.CancelTurn() {
		t.Fatal("没有当前 turn 时应返回 false（退出）")
	}
}
