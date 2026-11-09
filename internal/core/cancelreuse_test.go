package core

import (
	"context"
	"sync/atomic"
	"testing"
)

// 一轮被取消后，同一 Session 必须能正常继续工作。
//
// 里程碑 87 曾以为"取消后会话状态不干净"，追查发现是**测试桩的问题**：
// 桩在第一次调用时返回 {Err: context.Canceled}，这个错误被算进了
// 第二次 Run。真实模型不会这样（ctx 是新的）。
//
// 这个测试用"永远返回正常内容"的桩，确认取消本身不污染会话。
func TestSessionUsableAfterCancel(t *testing.T) {
	var calls int32
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		atomic.AddInt32(&calls, 1)
		return []ModelDelta{{Text: "正常回答"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})

	// 第一次：ctx 一开始就取消
	ctx1, cancel := context.WithCancel(context.Background())
	cancel()
	res1 := s.Run(ctx1, "第一次")
	if res1.Reason != "canceled" {
		t.Fatalf("第一次应 canceled，实得 %s", res1.Reason)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("已取消的 ctx 不应调用模型，实际调用 %d 次", got)
	}

	// 第二次：必须正常
	res2 := s.Run(context.Background(), "第二次")
	if res2.Reason != "completed" {
		t.Fatalf("取消后应能正常完成，实得 %s（err=%v）", res2.Reason, res2.Err)
	}
	if res2.Final != "正常回答" {
		t.Errorf("应拿到模型输出，实得 %q", res2.Final)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("第二次 Run 应调用一次模型，实际总调用 %d 次", got)
	}
}

// 执行到一半才被取消，之后也必须能继续。
func TestSessionUsableAfterMidCancel(t *testing.T) {
	var calls int32
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			// 第一轮调工具，制造"正在工作"的状态
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "Read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "继续完成"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{
		outcomes: map[string]ToolOutcome{"Read": {Content: "x", Summary: "ok"}},
	}, MaxTurns: 5})

	ctx1, cancel := context.WithCancel(context.Background())
	// 让第一次跑起来后立刻取消
	go cancel()
	res1 := s.Run(ctx1, "第一次")
	t.Logf("第一次: reason=%s 调用数=%d", res1.Reason, atomic.LoadInt32(&calls))

	res2 := s.Run(context.Background(), "第二次")
	if res2.Reason == "error" || res2.Reason == "canceled" {
		t.Fatalf("中途取消后应能继续，实得 %s（err=%v）", res2.Reason, res2.Err)
	}
	t.Logf("第二次: reason=%s final=%q", res2.Reason, res2.Final)
}
