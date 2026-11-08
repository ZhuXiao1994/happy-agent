package core

import (
	"context"
	"strings"
	"testing"
)

func TestParseGoalCheckMet(t *testing.T) {
	text := `改好了。

<goal_check>
status: met
evidence: go test ./... 全绿
</goal_check>`
	status, evidence := ParseGoalCheck(text)
	if status != "met" {
		t.Fatalf("status=%q", status)
	}
	if !strings.Contains(evidence, "全绿") {
		t.Fatalf("evidence=%q", evidence)
	}
}

func TestParseGoalCheckNotMet(t *testing.T) {
	status, _ := ParseGoalCheck("<goal_check>\nstatus: not_met\nevidence: 还有 2 个失败\n</goal_check>")
	if status != "not_met" {
		t.Fatalf("status=%q", status)
	}
}

func TestParseGoalCheckMissing(t *testing.T) {
	if s, _ := ParseGoalCheck("没有判定块"); s != "" {
		t.Fatalf("应返回空，实得 %q", s)
	}
}

func TestStripGoalCheck(t *testing.T) {
	text := "正文内容\n\n<goal_check>\nstatus: met\nevidence: x\n</goal_check>"
	out := StripGoalCheck(text)
	if strings.Contains(out, "goal_check") {
		t.Fatalf("应移除判定块: %q", out)
	}
	if !strings.Contains(out, "正文内容") {
		t.Fatalf("正文应保留: %q", out)
	}
}

func TestBuildGoalSystem(t *testing.T) {
	out := BuildGoalSystem("BASE", "go test 全绿")
	if !strings.Contains(out, "BASE") || !strings.Contains(out, "go test 全绿") {
		t.Fatalf("应含基础 prompt 与判据: %q", out)
	}
	if !strings.Contains(out, "<goal_check>") {
		t.Fatal("应含判定块说明")
	}
}

func TestBuildGoalSystemEmpty(t *testing.T) {
	if got := BuildGoalSystem("BASE", ""); got != "BASE" {
		t.Fatalf("无判据时不应改动: %q", got)
	}
}

// Goal 达成即停
func TestRunGoalStopsWhenMet(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{{Text: "完成\n<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 10})
	res, met := s.RunGoal(context.Background(), "do", GoalConfig{Objective: "x"})
	if !met {
		t.Fatalf("应判定为达成，reason=%s", res.Reason)
	}
	if calls != 1 {
		t.Fatalf("达成后应停止，calls=%d", calls)
	}
	if strings.Contains(res.Final, "goal_check") {
		t.Fatal("最终输出应剥离判定块")
	}
}

// Goal 未达成则继续
func TestRunGoalContinuesWhenNotMet(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls < 3 {
			return []ModelDelta{{Text: "<goal_check>\nstatus: not_met\nevidence: not yet\n</goal_check>"}, {Stop: "stop"}}
		}
		return []ModelDelta{{Text: "<goal_check>\nstatus: met\nevidence: now done\n</goal_check>"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 10})
	_, met := s.RunGoal(context.Background(), "do", GoalConfig{Objective: "x"})
	if !met {
		t.Fatal("第三次应达成")
	}
	if calls != 3 {
		t.Fatalf("calls=%d want 3", calls)
	}
}

// Goal 受阻
func TestRunGoalBlocked(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "<goal_check>\nstatus: blocked\nevidence: 缺少凭据\n</goal_check>"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 10})
	res, met := s.RunGoal(context.Background(), "do", GoalConfig{Objective: "x"})
	if met {
		t.Fatal("blocked 不应算达成")
	}
	if res.Reason != "blocked" {
		t.Fatalf("reason=%s", res.Reason)
	}
	if !strings.Contains(res.Final, "缺少凭据") {
		t.Fatalf("应报告阻塞原因: %q", res.Final)
	}
}

// 缺判定块时视为未达成并继续
func TestRunGoalMissingCheckContinues(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{{Text: "我在做，但没给判定"}, {Stop: "stop"}}
		}
		return []ModelDelta{{Text: "<goal_check>\nstatus: met\nevidence: ok\n</goal_check>"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 10})
	_, met := s.RunGoal(context.Background(), "do", GoalConfig{Objective: "x"})
	if !met {
		t.Fatal("第二次应达成")
	}
	if calls < 2 {
		t.Fatalf("缺判定块应继续，calls=%d", calls)
	}
}

// Subagent 上下文隔离
func TestSubagentIsolation(t *testing.T) {
	var req MsgCount
	m := &stubModel{onStream: func(req2 ModelRequest) []ModelDelta {
		req.Messages = len(req2.Messages)
		return []ModelDelta{{Text: "## Answer\n找到了\n## Evidence\n- a.go:1"}, {Stop: "stop"}}
	}}
	tool := &SubagentTool{Cfg: SubagentConfig{
		Model: m,
		Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
	}}
	res := tool.Exec(context.Background(), []byte(`{"description":"where is foo"}`))
	if res.IsError {
		t.Fatalf("不应失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "找到了") {
		t.Fatalf("应含报告: %q", res.Content)
	}
	if req.Messages > 2 {
		t.Fatalf("subagent 上下文应独立且很小，实得 %d 条消息", req.Messages)
	}
}

type MsgCount struct{ Messages int }

func TestSubagentMissingArg(t *testing.T) {
	tool := &SubagentTool{Cfg: SubagentConfig{Model: &stubModel{}}}
	res := tool.Exec(context.Background(), []byte(`{}`))
	if !res.IsError {
		t.Fatal("缺 description 应报错")
	}
}

// 外层循环必须有上限，否则判据永不满足会无限循环
func TestRunGoalOuterLimit(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{{Text: "<goal_check>\nstatus: not_met\nevidence: never\n</goal_check>"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 100})
	res, met := s.RunGoal(context.Background(), "do", GoalConfig{Objective: "x", MaxTurns: 3})
	if met {
		t.Fatal("永不满足不应判定达成")
	}
	if res.Reason != "max-turns" {
		t.Fatalf("reason=%s want max-turns", res.Reason)
	}
	if calls > 3 {
		t.Fatalf("外层调用应受 MaxTurns=3 限制，实际 %d 次", calls)
	}
}
