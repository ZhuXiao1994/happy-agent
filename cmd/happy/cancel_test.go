package main

import (
	"context"
	"sync"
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
	// 桩的行为必须由 ctx 决定，而不是由调用计数决定。
	//
	// 踩过的坑（里程碑 87/88）：原来用计数区分"第一次阻塞、后续返回内容"，
	// 但第一次那次调用在取消后仍然可能被计入，导致第二次 Run 拿到
	// {Err: context.Canceled}，看起来像"取消后会话坏掉了"。
	//
	// 现在的规则：
	//   - ctx 已取消 → 返回取消错误（真实模型的行为）
	//   - ctx 未取消 → 必须返回内容（否则会被判 empty-response）
	m := &slowModel{onStream: func(ctx context.Context) []core.ModelDelta {
		select {
		case <-ctx.Done():
			return []core.ModelDelta{{Err: ctx.Err()}}
		case <-time.After(200 * time.Millisecond):
			// 给取消信号留出到达时间
			select {
			case <-ctx.Done():
				return []core.ModelDelta{{Err: ctx.Err()}}
			default:
				return []core.ModelDelta{{Text: "ok"}, {Stop: "stop"}}
			}
		}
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
	// 取消后会话必须完全可用：正常完成并拿到内容。
	// 根因已确认（里程碑 88）——之前失败是桩的计数问题，不是产品缺陷。
	if res2.Reason != "completed" {
		t.Fatalf("取消后应能正常完成，实得 %s（err=%v）", res2.Reason, res2.Err)
	}
	if res2.Final != "ok" {
		t.Errorf("应拿到模型输出，实得 %q", res2.Final)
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
