package core

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// goal 超时时也应保留上一轮产出。
func TestGoalTimeoutKeepsLastOutput(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{
			{Text: "已完成第" + strconv.Itoa(calls) + "阶段\n<goal_check>\nstatus: not_met\nevidence: 继续\n</goal_check>"},
			{Stop: "stop"},
		}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5,
	})
	res, met := s.RunGoal(context.Background(), "做点事",
		GoalConfig{Objective: "永不达成", MaxTurns: 100000, MaxDuration: 250 * time.Millisecond})

	if met {
		t.Fatal("不应达成")
	}
	if res.Reason != "goal-timeout" {
		t.Fatalf("应超时，实得 %s", res.Reason)
	}
	if !strings.Contains(res.Final, "已完成第") {
		t.Fatalf("超时后应保留上一轮产出，实得 %q", res.Final)
	}
	if !strings.Contains(res.Final, "时长上限") {
		t.Fatal("应包含超时提示")
	}
	t.Logf("Final 前 60 字符: %.60s", res.Final)
}
