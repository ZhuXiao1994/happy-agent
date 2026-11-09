package core

import (
	"context"
	"strings"
	"testing"
)

// 预算过小时不应压缩。
//
// 真实缺陷：预算 800 token 时，一次 Read 的结果（~1700 token）就超预算，
// MicroCompact 会把所有工具结果清空，只留任务消息（12 token）。
// agent 于是"忘记"读过什么，每轮重复同样的读取，最后撞 200 轮上限。
func TestTinyBudgetDoesNotDestroyContext(t *testing.T) {
	var lastMsgs []Message
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		lastMsgs = req.Messages
		if calls <= 2 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c" + string(rune('a'+calls)), ToolName: "Read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "完成"}, {Stop: "stop"}}
	}}

	big := strings.Repeat("文件内容行\n", 500)
	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{"Read": {Content: big, Summary: "Read"}}},
		MaxTurns:      20,
		ContextBudget: 800, // 小于 minUsefulBudget
	})

	res := s.Run(context.Background(), "读文件")
	if res.Reason != "completed" {
		t.Fatalf("应正常完成，实得 %s（调用 %d 次）", res.Reason, calls)
	}

	// 第二次请求里必须还能看到第一次读到的内容
	found := false
	for _, msg := range lastMsgs {
		if msg.Role == RoleTool && msg.ToolResult != nil && len(msg.ToolResult.Content) > 100 {
			found = true
		}
	}
	if !found {
		t.Fatal("工具结果被压缩清空了 —— agent 会重复读取同一文件")
	}
}

// 合理预算下压缩仍应正常工作。
func TestNormalBudgetCompacts(t *testing.T) {
	var lastMsgs []Message
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		lastMsgs = req.Messages
		if calls <= 6 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c" + string(rune('a'+calls)), ToolName: "Read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "完成"}, {Stop: "stop"}}
	}}

	// 每次读 2000 token 左右，6 次后必然超 5000*0.8
	big := strings.Repeat("x", 8000)
	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{"Read": {Content: big, Summary: "Read"}}},
		MaxTurns:      20,
		ContextBudget: 5000,
	})
	res := s.Run(context.Background(), "反复读")
	if res.Reason != "completed" {
		t.Fatalf("实得 %s", res.Reason)
	}
	// 压缩应发生：否则上下文会一直涨
	if tokensOf(lastMsgs) > 5000 {
		t.Fatalf("上下文未受控：%d token > 预算 5000", tokensOf(lastMsgs))
	}
	t.Logf("最终上下文 %d token，%d 条消息", tokensOf(lastMsgs), len(lastMsgs))
}
