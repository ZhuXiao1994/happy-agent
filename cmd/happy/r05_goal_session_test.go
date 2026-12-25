package main

import (
	"context"
	"strings"
	"testing"

	"happy-agent/internal/core"
)

type captureSystemModel struct {
	seenSystems []string
	seenMsgs    [][]core.Message
}

func (m *captureSystemModel) Name() string { return "capture-system" }

func (m *captureSystemModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	m.seenSystems = append(m.seenSystems, req.System)
	cp := append([]core.Message(nil), req.Messages...)
	m.seenMsgs = append(m.seenMsgs, cp)
	ch := make(chan core.ModelDelta, 2)
	ch <- core.ModelDelta{Text: "完成\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>"}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}

// TestR05_WebFirstGoalRunUsesRebuiltSessionAndPreservesHistory 复现并验证 R-05：
// 在 Web/REPL 首次以 goal 模式发送消息（此前 goalObjective 为空）时，
// onGoalSet 重建 Session 后，当前这第一轮 Run 必须立刻运行在新建的 Session 上（带目标判据），
// 且不能丢失已有对话上下文。
func TestR05_WebFirstGoalRunUsesRebuiltSessionAndPreservesHistory(t *testing.T) {
	oldModel := &captureSystemModel{}
	newModel := &captureSystemModel{}

	oldSess := core.NewSession(core.LoopConfig{
		Model:  oldModel,
		Tools:  noopRunner{},
		System: "BASE_SYSTEM_PROMPT",
	})
	oldSess.History().Append(core.Message{Role: core.RoleUser, Text: "前序上下文问题"})
	oldSess.History().Append(core.Message{Role: core.RoleAssistant, Text: "前序上下文回答"})

	live := &liveSession{
		sess: oldSess,
		mode: "goal",
	}
	live.onGoalSet = func(obj string) {
		live.mu.Lock()
		carry := live.sess.History().Snapshot()
		live.mu.Unlock()
		ns := core.NewSession(core.LoopConfig{
			Model:  newModel,
			Tools:  noopRunner{},
			System: core.BuildGoalSystem("BASE_SYSTEM_PROMPT", obj),
		})
		for _, m := range carry {
			ns.History().Append(m)
		}
		live.mu.Lock()
		live.sess = ns
		live.mu.Unlock()
	}

	res := live.Run(context.Background(), "修到 go test ./... 全绿")
	if res.Reason != "completed" {
		t.Fatalf("期望 completed，实得 %q (err=%v)", res.Reason, res.Err)
	}
	if len(oldModel.seenSystems) > 0 {
		t.Fatalf("R-05 缺陷复现：onGoalSet 重建 Session 后，首轮仍在旧 Session 上执行（旧模型被调用 %d 次）",
			len(oldModel.seenSystems))
	}
	if len(newModel.seenSystems) != 1 {
		t.Fatalf("期望重建后的新 Session 被调用 1 次，实得 %d 次", len(newModel.seenSystems))
	}
	if !strings.Contains(newModel.seenSystems[0], "修到 go test ./... 全绿") {
		t.Fatalf("新 Session 的 system prompt 未包含目标判据: %s", newModel.seenSystems[0])
	}
	foundCarry := false
	for _, msg := range newModel.seenMsgs[0] {
		if strings.Contains(msg.Text, "前序上下文问题") {
			foundCarry = true
			break
		}
	}
	if !foundCarry {
		t.Fatalf("重建 Session 丢失了已有上下文历史: %+v", newModel.seenMsgs[0])
	}
}
