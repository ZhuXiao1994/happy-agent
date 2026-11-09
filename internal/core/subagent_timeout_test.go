package core

import (
	"context"
	"testing"
	"time"
)

// 子代理必须有墙钟上限，不能因为模型慢就无限等下去。
func TestSubagentRespectsTimeout(t *testing.T) {
	// 永不返回有效结果的模型
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		time.Sleep(50 * time.Millisecond)
		// 持续调工具，模拟"一直不收敛"的子代理
		return []ModelDelta{
			{Text: "继续查"},
			{ToolIndex: 0, ToolID: "c1", ToolName: "Grep", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}

	start := time.Now()
	res := RunExplore(context.Background(), SubagentConfig{
		Model:       m,
		Tools:       &stubRunner{outcomes: map[string]ToolOutcome{"Grep": {Content: "命中", Summary: "Grep"}}},
		MaxTurns:    1000,
		MaxDuration: 300 * time.Millisecond,
	}, "探索点什么")
	elapsed := time.Since(start)

	if elapsed > 5*time.Second {
		t.Fatalf("子代理应在时长上限附近停止，实际 %v", elapsed)
	}
	t.Logf("耗时 %v，turns=%d，err=%v", elapsed, res.Turns, res.Err)
}

// 调用方更短的 deadline 应优先生效。
func TestSubagentRespectsParentDeadline(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		time.Sleep(50 * time.Millisecond)
		return []ModelDelta{
			{ToolIndex: 0, ToolID: "c1", ToolName: "Grep", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	RunExplore(ctx, SubagentConfig{
		Model:       m,
		Tools:       &stubRunner{outcomes: map[string]ToolOutcome{"Grep": {Content: "命中", Summary: "Grep"}}},
		MaxTurns:    1000,
		MaxDuration: 10 * time.Minute, // 比父 ctx 长
	}, "探索")
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("应受父 ctx 限制，实际 %v", d)
	}
}
