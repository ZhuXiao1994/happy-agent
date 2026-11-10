package main

import (
	"context"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// restoreHistory 必须把会话记录真的放进 Session 历史。
//
// 里程碑 127：现有的 resume_ctx_test.go 只验证"会话文件里写了什么"，
// 没验证"恢复后模型能看到什么"。变异测试证实：
// 把 restoreHistory 改成空操作，那个 e2e 照样通过。
func TestRestoreHistoryActual(t *testing.T) {
	recs := []session.Record{
		{T: "user", Text: "读一下 a.txt"},
		{T: "tool_call", ID: "Read", CallID: "c1", Text: `{"path":"a.txt"}`},
		{T: "tool_result", ID: "Read", CallID: "c1", Content: "ALPHA-7 的内容"},
		{T: "assistant", Text: "内容是 ALPHA-7"},
	}

	s := core.NewSession(core.LoopConfig{Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3})
	restoreHistory(s, recs)

	msgs := s.History().Snapshot()
	if len(msgs) == 0 {
		t.Fatal("restoreHistory 之后历史是空的（变异测试抓的就是这个）")
	}

	var hasUser, hasCall, hasResult bool
	var sawContent bool
	for _, m := range msgs {
		switch {
		case m.Role == core.RoleUser && m.Text == "读一下 a.txt":
			hasUser = true
		case len(m.ToolCalls) > 0 && m.ToolCalls[0].Name == "Read":
			hasCall = true
		case m.Role == core.RoleTool && m.ToolResult != nil:
			hasResult = true
			if contains(m.ToolResult.Content, "ALPHA-7") {
				sawContent = true
			}
		}
	}
	if !hasUser {
		t.Error("缺少 user 消息")
	}
	if !hasCall {
		t.Error("缺少 tool_call（恢复后 agent 不知道自己读过什么）")
	}
	if !hasResult {
		t.Error("缺少 tool_result")
	}
	if !sawContent {
		t.Error("tool_result 没有真实内容")
	}
	t.Logf("恢复了 %d 条消息：user=%v call=%v result=%v content=%v",
		len(msgs), hasUser, hasCall, hasResult, sawContent)
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

type noopModel struct{}

func (noopModel) Name() string { return "noop" }
func (noopModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	ch := make(chan core.ModelDelta, 1)
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}
