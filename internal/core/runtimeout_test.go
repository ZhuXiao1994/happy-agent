package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 单轮任务也必须有墙钟上限：慢模型下 200 轮可能跑数小时。
func TestRunRespectsMaxDuration(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		time.Sleep(30 * time.Millisecond)
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Grep", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	s := NewSession(LoopConfig{
		Model:       m,
		Tools:       &stubRunner{outcomes: map[string]ToolOutcome{"Grep": {Content: "命中", Summary: "Grep"}}},
		MaxTurns:    10000,
		MaxDuration: 300 * time.Millisecond,
	})
	start := time.Now()
	res := s.Run(context.Background(), "长任务")
	elapsed := time.Since(start)

	if res.Reason != "turn-timeout" {
		t.Fatalf("应因时长上限停止，实得 %s（turns=%d）", res.Reason, res.TurnsRun)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("应在上限附近停止，实际 %v", elapsed)
	}
	if !strings.Contains(res.Final, "长任务请用 goal 模式") {
		t.Fatalf("应给出建议，实得 %q", res.Final)
	}
	t.Logf("耗时 %v，turns=%d", elapsed, res.TurnsRun)
}

// 正常任务不受影响。
func TestRunNormalTaskUnaffected(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "完成"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 10, MaxDuration: 30 * time.Minute,
	})
	res := s.Run(context.Background(), "短任务")
	if res.Reason != "completed" {
		t.Fatalf("应正常完成，实得 %s", res.Reason)
	}
}
