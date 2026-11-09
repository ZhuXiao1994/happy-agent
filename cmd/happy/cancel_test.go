package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"happy-agent/internal/core"
)

// 验证 CancelTurn 能中止进行中的 turn，且不影响后续使用。
// 使用显式同步（onTurnReady）而非 sleep，保证测试确定性。
func TestCancelTurnStopsRunningTurn(t *testing.T) {
	ready := make(chan struct{})
	m := &slowModel{onStream: func(ctx context.Context) []core.ModelDelta {
		<-ctx.Done()
		return []core.ModelDelta{{Err: ctx.Err()}}
	}}

	live := &liveSession{
		mode:        "default",
		onTurnReady: func() { close(ready) },
		sess: core.NewSession(core.LoopConfig{
			Model: m, Tools: &noopRunner{}, MaxTurns: 5,
		}),
	}

	done := make(chan core.TurnResult, 1)
	go func() { done <- live.Run(context.Background(), "长任务") }()

	<-ready // 确定性等待：cancelTurn 已就位
	if !live.CancelTurn() {
		t.Fatal("CancelTurn 应返回 true")
	}

	res := <-done
	if res.Reason != "canceled" {
		t.Fatalf("取消后 reason 应为 canceled，实得 %s", res.Reason)
	}
	if live.CancelTurn() {
		t.Fatal("无进行中 turn 时 CancelTurn 应返回 false")
	}
}

// 取消后会话仍可正常使用。
func TestSessionUsableAfterCancel(t *testing.T) {
	ready := make(chan struct{})
	var readyOnce sync.Once
	cancelled := make(chan struct{})
	// 用原子计数显式区分"第一次/后续"，不依赖 ctx 时序。
	// 每次调用都必须返回内容——空响应当下会被判 empty-response。
	var calls int32
	m := &slowModel{onStream: func(ctx context.Context) []core.ModelDelta {
		if atomic.AddInt32(&calls, 1) == 1 {
			// 第一次：阻塞到被取消
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second): // 防死锁超时
			}
			return []core.ModelDelta{{Err: ctx.Err()}}
		}
		return []core.ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}

	live := &liveSession{
		// 只在第一次 turn 就绪时通知；第二次不再触发
		onTurnReady: func() { readyOnce.Do(func() { close(ready) }) },
		sess: core.NewSession(core.LoopConfig{
			Model: m, Tools: &noopRunner{}, MaxTurns: 5,
		}),
	}
	live.mode = "default"

	go func() {
		<-ready
		if live.CancelTurn() {
			close(cancelled)
		}
	}()

	res1 := live.Run(context.Background(), "第一次")
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("取消信号未送达")
	}
	if res1.Reason != "canceled" {
		t.Fatalf("第一次应被取消，实得 %s", res1.Reason)
	}

	res2 := live.Run(context.Background(), "第二次")
	// 第二次 Run 的核心断言是"会话没被第一次的取消锁死"：
	// 必须以正常方式结束，不能是 canceled / error。
	// 具体产出（completed 或 empty-response）取决于模型，
	// 这里不做假设——避免把"模型行为"写进"取消语义"的测试里。
	if res2.Reason == "canceled" || res2.Reason == "error" {
		t.Fatalf("取消后会话应可继续使用，实得 %s（err=%v）", res2.Reason, res2.Err)
	}
	t.Logf("第二次 reason=%s", res2.Reason)
}

// slowModel 按回调产生 delta。
type slowModel struct {
	onStream func(ctx context.Context) []core.ModelDelta
}

func (m *slowModel) Name() string { return "slow" }
func (m *slowModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	out := make(chan core.ModelDelta)
	go func() {
		defer close(out)
		for _, d := range m.onStream(ctx) {
			select {
			case <-ctx.Done():
				// 仍需把 Err 送出去，让 core 能识别取消
				if d.Err != nil {
					out <- d
				}
				return
			case out <- d:
			}
		}
	}()
	return out, nil
}

type noopRunner struct{}

func (noopRunner) Specs() []core.ToolSpec         { return nil }
func (noopRunner) SpecsReadOnly() []core.ToolSpec { return nil }
func (noopRunner) Exec(context.Context, string, []byte) (core.ToolOutcome, bool) {
	return core.ToolOutcome{}, false
}
