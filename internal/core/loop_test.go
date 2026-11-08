package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/fake"
)

// testRunner 是脚本化的 ToolRunner。
type testRunner struct {
	outcomes map[string]core.ToolOutcome
	readOnly []string
	calls    []string
}

func (r *testRunner) Specs() []core.ToolSpec {
	return []core.ToolSpec{
		{Name: "Read", Parameters: json.RawMessage(`{}`)},
		{Name: "Edit", Parameters: json.RawMessage(`{}`)},
	}
}
func (r *testRunner) SpecsReadOnly() []core.ToolSpec {
	return []core.ToolSpec{{Name: "Read", Parameters: json.RawMessage(`{}`)}}
}
func (r *testRunner) Exec(_ context.Context, name string, _ []byte) (core.ToolOutcome, bool) {
	r.calls = append(r.calls, name)
	out, ok := r.outcomes[name]
	if !ok {
		return core.ToolOutcome{Content: "nope", IsError: true, Summary: "err"}, true
	}
	return out, true
}

func newSess(t *testing.T, p *fake.Scripted, run *testRunner, maxTurns int, plan bool) *core.Session {
	t.Helper()
	if run == nil {
		run = &testRunner{outcomes: map[string]core.ToolOutcome{}}
	}
	return core.NewSession(core.LoopConfig{
		Model:     llm.AsModel(p, "fake-model"),
		Tools:     run,
		System:    "sys",
		MaxTurns:  maxTurns,
		MaxTokens: 1000,
		PlanMode:  plan,
	})
}

// TestSingleTextTurn：一次 provider 调用即结束。
func TestSingleTextTurn(t *testing.T) {
	p := fake.New(fake.FromText("你好"))
	s := newSess(t, p, nil, 50, false)
	res := s.Run(context.Background(), "hi")
	if res.Reason != "completed" {
		t.Fatalf("reason=%s want completed", res.Reason)
	}
	if got := len(p.Calls()); got != 1 {
		t.Fatalf("provider calls=%d want 1", got)
	}
}

// TestToolThenAnswer：消息序列 user -> assistant(tool) -> tool -> assistant(text)。
func TestToolThenAnswer(t *testing.T) {
	p := fake.New(
		fake.FromToolCall("c1", "Read", `{"path":"a.go"}`),
		fake.FromText("读完了"),
	)
	run := &testRunner{outcomes: map[string]core.ToolOutcome{
		"Read": {Content: "1→package a", Summary: "Read 完成"},
	}}
	s := newSess(t, p, run, 50, false)
	res := s.Run(context.Background(), "读 a.go")
	if res.Reason != "completed" {
		t.Fatalf("reason=%s", res.Reason)
	}
	if len(run.calls) != 1 || run.calls[0] != "Read" {
		t.Fatalf("tool calls=%v", run.calls)
	}
	// 断言第二次请求的历史里包含 tool 结果
	calls := p.Calls()
	if len(calls) != 2 {
		t.Fatalf("provider calls=%d want 2", len(calls))
	}
	msgs := calls[1].Messages
	if len(msgs) != 3 {
		t.Fatalf("history len=%d want 3 (user, assistant, tool)", len(msgs))
	}
	if msgs[1].Role != core.RoleAssistant || len(msgs[1].ToolCalls) != 1 {
		t.Fatalf("msgs[1] 应为 assistant 带 1 个 toolcall: %+v", msgs[1])
	}
	if msgs[2].Role != core.RoleTool || msgs[2].ToolResult == nil || msgs[2].ToolResult.CallID != "c1" {
		t.Fatalf("msgs[2] 应为 tool 结果 c1: %+v", msgs[2])
	}
}

// TestMaxTurns：达到上限即停。
func TestMaxTurns(t *testing.T) {
	// 每次都返回工具调用，永远不完成
	var responses [][]llm.Delta
	for i := 0; i < 10; i++ {
		responses = append(responses, fake.FromToolCall("c", "Read", `{}`))
	}
	p := fake.New(responses...)
	run := &testRunner{outcomes: map[string]core.ToolOutcome{
		"Read": {Content: "x", Summary: "Read 完成"},
	}}
	s := newSess(t, p, run, 3, false)
	res := s.Run(context.Background(), "loop")
	if res.Reason != "max-turns" {
		t.Fatalf("reason=%s want max-turns", res.Reason)
	}
	if res.TurnsRun != 3 {
		t.Fatalf("turns=%d want 3", res.TurnsRun)
	}
}

// TestNoProgress：连续全失败工具触发 T9。
func TestNoProgress(t *testing.T) {
	// 注意：无进展判定要求 idle 达阈值 **且** 尝试次数达上限（stallAttemptCeiling=40）。
	// 这是为避免误杀"探测环境时反复失败"的行为（真实基准暴露的问题）。
	var responses [][]llm.Delta
	for i := 0; i < 80; i++ {
		responses = append(responses, fake.FromToolCall("c", "Edit", `{}`))
	}
	p := fake.New(responses...)
	run := &testRunner{outcomes: map[string]core.ToolOutcome{
		"Edit": {Content: "fail", IsError: true, Summary: "错误"},
	}}
	s := newSess(t, p, run, 100, false)
	res := s.Run(context.Background(), "stuck")
	if res.Reason != "no-progress" {
		t.Fatalf("reason=%s want no-progress (turns=%d)", res.Reason, res.TurnsRun)
	}
}

// 连续失败但未达尝试上限时，不应判定卡死（避免误伤环境探测）
func TestNoProgressDoesNotKillExploration(t *testing.T) {
	var responses [][]llm.Delta
	for i := 0; i < 15; i++ {
		responses = append(responses, fake.FromToolCall("c", "Bash", `{}`))
	}
	responses = append(responses, fake.FromText("done"))
	p := fake.New(responses...)
	run := &testRunner{outcomes: map[string]core.ToolOutcome{
		"Bash": {Content: "fail", IsError: true, Summary: "错误"},
	}}
	s := newSess(t, p, run, 100, false)
	res := s.Run(context.Background(), "explore")
	if res.Reason != "completed" {
		t.Fatalf("15 次失败后应继续并完成，实得 reason=%s", res.Reason)
	}
}

// TestCancel：ctx 取消后干净退出。
func TestCancel(t *testing.T) {
	// 构造一个永远不返回的流
	p := fake.New()
	run := &testRunner{outcomes: map[string]core.ToolOutcome{}}
	s := newSess(t, p, run, 50, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := s.Run(ctx, "x")
	if res.Reason != "canceled" {
		t.Fatalf("reason=%s want canceled", res.Reason)
	}
}

// TestToolErrorStillProducesResult：工具失败仍生成 tool 结果，消息序列合法。
func TestToolErrorStillProducesResult(t *testing.T) {
	p := fake.New(
		fake.FromToolCall("c1", "Edit", `{}`),
		fake.FromText("好的，我换个方式"),
	)
	run := &testRunner{outcomes: map[string]core.ToolOutcome{}} // Edit 未注册 => IsError
	s := newSess(t, p, run, 50, false)
	s.Run(context.Background(), "改")
	calls := p.Calls()
	if len(calls) < 2 {
		t.Fatal("至少两次调用")
	}
	var toolMsg *core.Message
	for i := range calls[1].Messages {
		if calls[1].Messages[i].Role == core.RoleTool {
			toolMsg = &calls[1].Messages[i]
		}
	}
	if toolMsg == nil || toolMsg.ToolResult == nil {
		t.Fatal("失败工具也必须生成 tool 结果")
	}
	if !toolMsg.ToolResult.IsError {
		t.Fatal("应为 IsError=true")
	}
}

// TestPlanModeOnlyReadTools：plan 模式下发给模型的工具不含写工具。
func TestPlanModeOnlyReadTools(t *testing.T) {
	p := fake.New(fake.FromText("计划如下"))
	s := newSess(t, p, nil, 50, true)
	s.Run(context.Background(), "先别改")
	calls := p.Calls()
	if len(calls[0].Tools) != 1 || calls[0].Tools[0].Name != "Read" {
		t.Fatalf("plan 模式应只有 Read，实得 %+v", calls[0].Tools)
	}
}

// TestStreamError：provider 报错时终止为 error。
func TestStreamError(t *testing.T) {
	p := fake.New([]llm.Delta{{Err: errors.New("boom")}})
	s := newSess(t, p, nil, 50, false)
	res := s.Run(context.Background(), "x")
	if res.Reason != "error" {
		t.Fatalf("reason=%s want error", res.Reason)
	}
}
