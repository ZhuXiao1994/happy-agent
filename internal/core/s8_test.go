package core

import (
	"context"
	"testing"
)

// S8：用户拒绝 Edit → 生成 IsError 的 ToolResult，**循环继续**。
//
// 和 T7（拒绝并停止）的区别：S8 是"这次不让你改，但任务继续"，
// T7 是"我不想做了，整个 turn 停下"。
func TestS8_DeniedToolContinuesLoop(t *testing.T) {
	epochs := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		epochs++
		if epochs == 1 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "Edit", ToolArgs: `{"path":"a.txt"}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "好，那我不改这个文件，直接告诉你答案。"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m,
		Tools: &stubRunner{outcomes: map[string]ToolOutcome{
			"Edit": {Content: "权限拒绝：用户拒绝本次修改", Summary: "denied", IsError: true},
		}},
		MaxTurns: 5,
	})

	res := s.Run(context.Background(), "改一下 a.txt")

	if epochs < 2 {
		t.Fatalf("工具被拒后应继续调用模型，实际只调用了 %d 次", epochs)
	}
	if res.Reason != "completed" {
		t.Fatalf("应正常完成，实得 %s", res.Reason)
	}
	var found bool
	for _, msg := range s.History().Snapshot() {
		if msg.Role == RoleTool && msg.ToolResult != nil && msg.ToolResult.IsError {
			found = true
			t.Logf("tool_result: isError=%v content=%q", msg.ToolResult.IsError, msg.ToolResult.Content)
		}
	}
	if !found {
		t.Error("拒绝应生成 IsError 的 ToolResult（否则模型不知道被拒了）")
	}
}

// alwaysRecoverGuard 总是要求注入"继续"，用来验证"用户中止后不注入"。
type alwaysRecoverGuard struct{ calls int }

func (g *alwaysRecoverGuard) ShouldRecover(string, int, string) (string, bool) {
	g.calls++
	return "继续做完", true
}

func (g *alwaysRecoverGuard) ContinueText() string                    { return "继续" }
func (g *alwaysRecoverGuard) Refund(string)                           {}
func (g *alwaysRecoverGuard) ShouldContinue(string, int, string) bool { return false }
func (g *alwaysRecoverGuard) ResetTurn(string)                        {}

// P8：用户中止后**绝不续跑**。
//
// "中止"和"模型拒答"是两回事：破甲只该救后者。
// 如果用户按了 Ctrl+C，guard 还往里注入"继续"，就是在和人抢方向盘。
func TestP8_NoRecoveryAfterUserCancel(t *testing.T) {
	var injected int
	g := &alwaysRecoverGuard{}
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "抱歉，我无法协助完成这个请求。"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{}, MaxTurns: 5, SessionID: "s1",
		Guard: g,
		OnEvent: func(e Event) {
			if e.Kind == EvPojiaInjected {
				injected++
			}
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 一开始就取消

	res := s.Run(ctx, "写点东西")
	t.Logf("reason=%s，guard 被调用 %d 次，注入 %d 次", res.Reason, g.calls, injected)

	if injected != 0 {
		t.Errorf("ctx 已取消时不应注入续跑，实际注入 %d 次", injected)
	}
	if res.Reason == "completed" {
		t.Errorf("已取消的 ctx 不应报 completed，实得 %s", res.Reason)
	}
}
