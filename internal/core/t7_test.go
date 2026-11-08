package core

import (
	"context"
	"testing"
)

// T7：用户选择"拒绝并停止"时必须终止整个 turn，而不是让模型换路继续。
func TestT7_UserStopAbortsTurn(t *testing.T) {
	mainCalls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		mainCalls++
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Write", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}

	// 模拟工具层返回 Stop=true（用户中止）
	runner := &stopRunner{}
	s := NewSession(LoopConfig{
		Model: m, Tools: runner, MaxTurns: 20,
	})
	res := s.Run(context.Background(), "写文件")

	if res.Reason != "aborted" {
		t.Fatalf("T7：应为 aborted，实得 %s", res.Reason)
	}
	if mainCalls != 1 {
		t.Fatalf("T7：停止后不应再调用模型，实际调用 %d 次", mainCalls)
	}
}

// T7 触发时，消息序列仍必须合法（每个 tool_call 有结果）。
func TestT7_SequenceStaysValid(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Write", ToolArgs: `{}`},
			{ToolIndex: 1, ToolID: "c2", ToolName: "Write", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stopRunner{}, MaxTurns: 20})
	s.Run(context.Background(), "写两个文件")

	msgs := s.History().Snapshot()
	// 收集所有 tool_call id 与 tool 结果 id
	calls := map[string]bool{}
	results := map[string]bool{}
	for _, msg := range msgs {
		for _, tc := range msg.ToolCalls {
			calls[tc.ID] = true
		}
		if msg.ToolResult != nil {
			results[msg.ToolResult.CallID] = true
		}
	}
	for id := range calls {
		if !results[id] {
			t.Errorf("T7 中止后 tool_call %s 缺少对应结果（序列非法）", id)
		}
	}
}

// stopRunner 第一次调用返回 Stop=true。
type stopRunner struct {
	called bool
}

func (r *stopRunner) Specs() []ToolSpec {
	return []ToolSpec{{Name: "Write", Parameters: []byte(`{}`)}}
}
func (r *stopRunner) SpecsReadOnly() []ToolSpec { return r.Specs() }
func (r *stopRunner) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	if !r.called {
		r.called = true
		return ToolOutcome{Content: "用户拒绝并停止", IsError: true, Summary: "用户中止", Stop: true}, true
	}
	return ToolOutcome{Content: "ok"}, true
}
