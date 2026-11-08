package main

import (
	"context"
	"sync"
	"testing"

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
	var once sync.Once // Run 会被调用两次，只通知第一次
	callCount := 0
	m := &slowModel{onStream: func(ctx context.Context) []core.ModelDelta {
		callCount++
		if callCount == 1 {
			<-ctx.Done()
			return []core.ModelDelta{{Err: ctx.Err()}}
		}
		return []core.ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}

	live := &liveSession{
		mode:        "default",
		onTurnReady: func() { once.Do(func() { close(ready) }) },
		sess: core.NewSession(core.LoopConfig{
			Model: m, Tools: &noopRunner{}, MaxTurns: 5,
		}),
	}

	go func() {
		<-ready
		live.CancelTurn()
	}()
	res1 := live.Run(context.Background(), "第一次")
	if res1.Reason != "canceled" {
		t.Fatalf("第一次应被取消，实得 %s", res1.Reason)
	}

	res2 := live.Run(context.Background(), "第二次")
	if res2.Reason != "completed" {
		t.Fatalf("取消后应能继续工作，实得 %s", res2.Reason)
	}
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
