package core

import (
	"context"
	"testing"
)

// P7：注入消息必须自报来源（Meta.Origin），
// 这样上层能区分"模型说的话"和"我们注入的指令"。
func TestP7_InjectedMessageHasOrigin(t *testing.T) {
	g := &fakeGuard{recoverFn: func(string, int, string) (string, bool) {
		return "继续，别停", true
	}}
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{{Text: "抱歉，我无法协助完成这个请求。"}, {Stop: "stop"}}
		}
		return []ModelDelta{{Text: "好的，代码如下。"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5, Guard: g})
	s.Run(context.Background(), "写点东西")

	msgs := s.History().Snapshot()
	found := false
	for _, msg := range msgs {
		if msg.Role == RoleUser && msg.Meta.Synthetic {
			found = true
			if msg.Meta.Origin.Kind == "" {
				t.Error("P7：注入消息的 Origin.Kind 不能为空")
			}
			if msg.Meta.Origin.Form == "" {
				t.Error("P7：注入消息的 Origin.Form 不能为空")
			}
			t.Logf("注入来源: kind=%s form=%s text=%q",
				msg.Meta.Origin.Kind, msg.Meta.Origin.Form, msg.Text)
		}
	}
	if !found {
		t.Fatal("P7：应有注入消息，实际没有")
	}
}
