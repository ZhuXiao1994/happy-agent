package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// goal 模式必须有总时长上限：判据永不满足时不能无限消耗。
func TestGoalStopsAtMaxDuration(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		// 永远报 not_met
		return []ModelDelta{
			{Text: "还在做\n<goal_check>\nstatus: not_met\nevidence: 还在尝试\n</goal_check>"},
			{Stop: "stop"},
		}
	}}
	s := NewSession(LoopConfig{
		Model:    m,
		Tools:    &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 5,
	})
	s.hideGoalCheck = false

	start := time.Now()
	res, met := s.RunGoal(context.Background(), "做点事",
		GoalConfig{Objective: "永远达不到", MaxTurns: 100000, MaxDuration: 300 * time.Millisecond})
	elapsed := time.Since(start)

	if met {
		t.Fatal("不应报告达成")
	}
	if res.Reason != "goal-timeout" {
		t.Fatalf("应因超时停止，实得 %s", res.Reason)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("应在时长上限附近停止，实际耗时 %v", elapsed)
	}
	if !strings.Contains(res.Final, "时长上限") {
		t.Fatalf("应提示时长上限，实得 %q", res.Final)
	}
	t.Logf("耗时 %v，原因 %s", elapsed, res.Reason)
}

// 判据达成时应立即返回，不受时长上限影响。
func TestGoalMetReturnsImmediately(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "做完了\n<goal_check>\nstatus: met\nevidence: 完成\n</goal_check>"},
			{Stop: "stop"},
		}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 10,
	})
	start := time.Now()
	res, met := s.RunGoal(context.Background(), "做点事",
		GoalConfig{Objective: "完成", MaxTurns: 10, MaxDuration: time.Minute})
	if !met {
		t.Fatalf("应报告达成，实得 %s", res.Reason)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("达成后应立即返回")
	}
	if strings.Contains(res.Final, "goal_check") {
		t.Fatalf("Final 里不应残留 goal_check，实得 %q", res.Final)
	}
}
