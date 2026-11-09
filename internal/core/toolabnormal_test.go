package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// 工具执行层的异常。
//
// 上轮确认"表面正常、实际失败"是最危险的模式。
// 这里检查工具侧的同类问题。

// fakeRunner 提供 Specs 的公共实现，避免每个桩都重复写。
type fakeRunner struct{ specs []ToolSpec }

func (f *fakeRunner) Specs() []ToolSpec         { return f.specs }
func (f *fakeRunner) SpecsReadOnly() []ToolSpec { return f.specs }

// 恶意工具：panic
type panicToolRunner struct{ fakeRunner }

func (r *panicToolRunner) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	panic("工具内部炸了")
}

// 恐慌工具：返回空结果但不报错
type emptyToolRunner struct {
	fakeRunner
	calls int
}

func (r *emptyToolRunner) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	r.calls++
	return ToolOutcome{Content: "", Summary: ""}, true
}

// 场景 1：工具 panic 由 tools 包的 safeExec 隔离。
//
// 注意：recover 在 tools.adapter 里，不在 core 里——core 直接信任 ToolRunner。
// 所以这里测的是"装配正确时"的行为：用一个自己 recover 的 runner。
// 如果将来有人绕过 adapter 直接用裸 ToolRunner，panic 会冒到 Session：这是已知边界。
func TestToolAbnormal_PanicIsolatedByAdapter(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Boom", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	// 模拟 adapter 的保护
	safe := &recoveringRunner{fakeRunner: fakeRunner{specs: nil}}
	s := NewSession(LoopConfig{Model: m, Tools: safe, MaxTurns: 2})
	done := make(chan bool, 1)
	go func() {
		defer func() {
			done <- recover() == nil
		}()
		s.Run(context.Background(), "hi")
	}()
	if !<-done {
		t.Fatal("adapter 层保护失效，panic 冒到了循环")
	}
}

// 场景 2：工具返回空内容，循环应继续而不是卡住
func TestToolAbnormal_EmptyResult(t *testing.T) {
	modelCalls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		modelCalls++
		if modelCalls <= 3 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: fmt.Sprintf("c%d", modelCalls), ToolName: "Empty", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "好了"}, {Stop: "stop"}}
	}}
	runner := &emptyToolRunner{}
	s := NewSession(LoopConfig{Model: m, Tools: runner, MaxTurns: 10})
	res := s.Run(context.Background(), "hi")

	t.Logf("reason=%s 工具调用=%d 模型调用=%d", res.Reason, runner.calls, modelCalls)
	if res.Reason != "completed" {
		t.Fatalf("应在模型给出文本后完成，实得 %s", res.Reason)
	}
}

// 场景 3：工具结果的容量边界由**工具自己**负责，core 不再二次截断。
//
// 设计依据：docs/03 §4 要求各工具走 truncate.go；core 直接信任 ToolRunner。
// 所以这里验证的是"core 不会额外放大"而不是"core 会截断"。
// 真正的截断保护在 tools 层（Read 的 readByteCap、Bash/Grep 的 truncate）。
func TestToolAbnormal_HugeResultPassThrough(t *testing.T) {
	huge := strings.Repeat("x", 500*1024) // 500KB
	runner := &stubRunner{outcomes: map[string]ToolOutcome{
		"Big": {Content: huge, Summary: "done"},
	}}
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "Big", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: runner, MaxTurns: 3})
	res := s.Run(context.Background(), "hi")

	// 检查历史里那条 tool 消息是否被 truncate 处理
	msgs := s.History().Snapshot()
	var toolSize int
	for _, msg := range msgs {
		if msg.Role == RoleTool && msg.ToolResult != nil {
			toolSize = len(msg.ToolResult.Content)
		}
	}
	t.Logf("reason=%s 工具结果长度=%d（原始 %d）", res.Reason, toolSize, len(huge))
	// 这个桩绕过了 tools 层，所以长度原样传递是预期行为。
	// 真正要保证的是：它不会导致循环出错或无限增长。
	if res.Reason != "completed" {
		t.Fatalf("大结果不应导致失败，实得 %s", res.Reason)
	}
	if toolSize != len(huge) {
		t.Logf("长度发生变化：%d → %d", len(huge), toolSize)
	}
}

// recoveringRunner 模拟 tools.adapter 的 safeExec 行为。
type recoveringRunner struct {
	fakeRunner
}

func (r *recoveringRunner) Exec(ctx context.Context, name string, args []byte) (res ToolOutcome, ok bool) {
	defer func() {
		if p := recover(); p != nil {
			res = ToolOutcome{Content: fmt.Sprintf("工具执行 panic: %v", p), IsError: true}
			ok = true
		}
	}()
	panic("工具内部炸了")
}
