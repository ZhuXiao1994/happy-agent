package core

import (
	"context"
	"testing"
	"time"
)

// hangingAfterFirstTokenModel 先发出首条增量，随后故意不因外层取消而立刻关闭流，
// 用于确定性复现 P1-02：callModel 消费流时必须直接监听 ctx.Done() 并取消下层请求。
type hangingAfterFirstTokenModel struct {
	sentFirst   chan struct{}
	streamCtxCh chan context.Context
	release     chan struct{}
}

func (m *hangingAfterFirstTokenModel) Name() string { return "hanging-after-first" }

func (m *hangingAfterFirstTokenModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	if m.streamCtxCh != nil {
		select {
		case m.streamCtxCh <- ctx:
		default:
		}
	}
	ch := make(chan ModelDelta, 2)
	go func() {
		defer close(ch)
		ch <- ModelDelta{Text: "first-chunk"}
		if m.sentFirst != nil {
			select {
			case m.sentFirst <- struct{}{}:
			default:
			}
		}
		// 故意等待外部 release（模拟慢/僵死下层未立刻关闭 channel）
		<-m.release
	}()
	return ch, nil
}

// TestReviewFixtureCancelAfterFirstToken 复现并回归验证 P1-02：
// 模型已开始流式输出后取消 ctx，Session.Run 必须立刻结束等待（无需等下层关流），
// 且向模型传递的 ctx 同步取消，防止后台继续消耗额度。
func TestReviewFixtureCancelAfterFirstToken(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	model := &hangingAfterFirstTokenModel{
		sentFirst:   make(chan struct{}, 1),
		streamCtxCh: make(chan context.Context, 1),
		release:     release,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gotText := make(chan struct{}, 1)
	s := NewSession(LoopConfig{
		Model: model,
		Tools: &stubRunner{},
		OnEvent: func(e Event) {
			if e.Kind == EvTextDelta && e.Text != nil && e.Text.Delta != "" {
				select {
				case gotText <- struct{}{}:
				default:
				}
			}
		},
	})

	done := make(chan TurnResult, 1)
	go func() {
		done <- s.Run(ctx, "hello")
	}()

	select {
	case <-gotText:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到首条流式输出")
	}

	// 收到首条流式输出后取消；此时 release 仍未关闭，若 callModel 死等 <-stream 将超时失败
	cancel()

	select {
	case res := <-done:
		if res.Reason != "canceled" {
			t.Fatalf("期望 Reason=canceled，实得 %q (err=%v)", res.Reason, res.Err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("P1-02 缺陷复现：收到首条增量后取消 ctx，callModel 仍在等待下层关闭流，未能即时退出")
	}

	select {
	case subCtx := <-model.streamCtxCh:
		if subCtx.Err() == nil {
			t.Fatal("传递给下层 Model.Stream 的 ctx 未同步取消")
		}
	default:
		t.Fatal("未捕获到下层 Model.Stream 的 ctx")
	}
}

// blockingUntilCtxDoneModel 阻塞直到传入的 ctx 结束，用于验证统一 deadline 是否传给内层调用。
type blockingUntilCtxDoneModel struct {
	hadDeadline chan bool
}

func (m *blockingUntilCtxDoneModel) Name() string { return "blocking-model" }

func (m *blockingUntilCtxDoneModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	_, ok := ctx.Deadline()
	select {
	case m.hadDeadline <- ok:
	default:
	}
	ch := make(chan ModelDelta)
	go func() {
		defer close(ch)
		<-ctx.Done()
		ch <- ModelDelta{Err: ctx.Err()}
	}()
	return ch, nil
}

// TestR04_GoalUnifiedDeadlineInterruptsInFlightRun 验证 R-04：
// RunGoal 的 MaxDuration 必须作为真实 deadline 传给内层 s.Run，超时立刻中断并返回 goal-timeout。
func TestR04_GoalUnifiedDeadlineInterruptsInFlightRun(t *testing.T) {
	m := &blockingUntilCtxDoneModel{hadDeadline: make(chan bool, 2)}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})

	done := make(chan TurnResult, 1)
	go func() {
		res, met := s.RunGoal(context.Background(), "work", GoalConfig{
			Objective:   "done",
			MaxTurns:    5,
			MaxDuration: 60 * time.Millisecond,
		})
		if met {
			t.Errorf("超时不应返回 met=true")
		}
		done <- res
	}()

	select {
	case had := <-m.hadDeadline:
		if !had {
			t.Fatal("R-04 缺陷复现：RunGoal 未将统一 deadline 传递给内层 s.Run / Model.Stream")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("未进入模型调用")
	}

	select {
	case res := <-done:
		if res.Reason != "goal-timeout" {
			t.Fatalf("期望 Reason=goal-timeout，实得 %q (err=%v)", res.Reason, res.Err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("R-04 缺陷复现：RunGoal 超时后未能中断正在运行的单轮 s.Run")
	}
}

// TestR04_GoalStopsOnBudgetAndAborted 验证 R-04：
// 内层 s.Run 遇到 budget-exceeded 或 aborted（拒绝并停止）时，RunGoal 必须立刻停止，不得继续推进下一轮。
func TestR04_GoalStopsOnBudgetAndAborted(t *testing.T) {
	t.Run("stops_on_budget_exceeded", func(t *testing.T) {
		calls := 0
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				calls = n
				return []ModelDelta{
					{Text: "working...\n<goal_check>\nstatus: not_met\nevidence: partial\n</goal_check>"},
					{HasUsage: true, UsageIn: 1000, UsageOut: 1000},
					{Stop: "stop"},
				}
			},
		}
		ct := &CostTracker{InputPerMillion: 1000, OutputPerMillion: 1000, Budget: 0.001}
		s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5, Cost: ct})
		res, met := s.RunGoal(context.Background(), "go", GoalConfig{Objective: "x", MaxTurns: 5})
		if met {
			t.Fatal("预算耗尽不应返回 met=true")
		}
		if res.Reason != "budget-exceeded" {
			t.Fatalf("期望 Reason=budget-exceeded，实得 %q", res.Reason)
		}
		if calls > 1 {
			t.Fatalf("预算超限后不应继续第 2 轮，实得调用 %d 次", calls)
		}
	})

	t.Run("stops_on_aborted", func(t *testing.T) {
		calls := 0
		m := &countingStopModel{
			onCall: func(n int) []ModelDelta {
				calls = n
				return []ModelDelta{
					{ToolIndex: 0, ToolID: "tc1", ToolName: "Write", ToolArgs: `{"path":"a.txt"}`},
					{Stop: "tool_calls"},
				}
			},
		}
		s := NewSession(LoopConfig{Model: m, Tools: &stopRunner{}, MaxTurns: 5})
		res, met := s.RunGoal(context.Background(), "go", GoalConfig{Objective: "x", MaxTurns: 5})
		if met {
			t.Fatal("用户拒绝并停止不应返回 met=true")
		}
		if res.Reason != "aborted" {
			t.Fatalf("期望 Reason=aborted，实得 %q", res.Reason)
		}
		if calls != 1 {
			t.Fatalf("aborted 后不应继续外层轮次，实得调用 %d 次", calls)
		}
	})
}

// TestR04_LoopRefineUnifiedDeadlineInterruptsInFlightStage 验证 R-04：
// RunLoopRefine 的 MaxDuration 必须作为统一 deadline 传给初稿/审稿/打磨阶段，超时返回 loop-timeout。
func TestR04_LoopRefineUnifiedDeadlineInterruptsInFlightStage(t *testing.T) {
	m := &blockingUntilCtxDoneModel{hadDeadline: make(chan bool, 2)}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})

	done := make(chan TurnResult, 1)
	go func() {
		res, _ := s.RunLoopRefine(context.Background(), "write doc", LoopRefineConfig{
			MaxRounds:   3,
			MaxDuration: 60 * time.Millisecond,
		})
		done <- res
	}()

	select {
	case had := <-m.hadDeadline:
		if !had {
			t.Fatal("R-04 缺陷复现：RunLoopRefine 未将统一 deadline 传递给内层阶段")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("未进入模型调用")
	}

	select {
	case res := <-done:
		if res.Reason != "loop-timeout" {
			t.Fatalf("期望 Reason=loop-timeout，实得 %q (err=%v)", res.Reason, res.Err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("R-04 缺陷复现：RunLoopRefine 超时后未能中断正在运行的阶段")
	}
}

type countingStopModel struct {
	n      int
	onCall func(n int) []ModelDelta
}

func (m *countingStopModel) Name() string { return "counting-stop" }

func (m *countingStopModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	m.n++
	ch := make(chan ModelDelta, 8)
	for _, d := range m.onCall(m.n) {
		ch <- d
	}
	close(ch)
	return ch, nil
}
