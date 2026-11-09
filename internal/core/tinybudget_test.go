package core

import (
	"context"
	"strings"
	"testing"
)

// 极小预算下，压缩能否让任务继续推进？
func TestTinyBudgetCompactionWorks(t *testing.T) {
	mainCalls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		mainCalls++
		if mainCalls <= 3 {
			return []ModelDelta{
				{Text: "读文件"},
				{ToolIndex: 0, ToolID: "c" + string(rune('a'+mainCalls)), ToolName: "Read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "完成"}, {Stop: "stop"}}
	}}

	runner := &stubRunner{outcomes: map[string]ToolOutcome{
		// 每次返回大内容，逼出压缩
		"Read": {Content: strings.Repeat("内容内容内容内容\n", 200), Summary: "Read"},
	}}

	s := NewSession(LoopConfig{
		Model: m, Tools: runner, MaxTurns: 50,
		ContextBudget: 800,
		Summarizer:    &Summarizer{Model: m},
	})

	res := s.Run(context.Background(), "多步任务")
	t.Logf("reason=%s turns=%d 主模型调用=%d", res.Reason, res.TurnsRun, mainCalls)
	if res.Reason != "completed" {
		t.Fatalf("极小预算下应能完成任务，实得 %s", res.Reason)
	}
}
