package core

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// turn-timeout 触发时，已经产出的内容不应丢失。
// 真实缺陷：Final 只放了提示语，此前累积的文本全被丢弃。
func TestTurnTimeoutKeepsProgress(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		// 每轮都产出一段文本 + 调工具，模拟长任务持续推进
		return []ModelDelta{
			{Text: "第" + strconv.Itoa(calls) + "步完成。"},
			{ToolIndex: 0, ToolID: "c", ToolName: "Read", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	s := NewSession(LoopConfig{
		Model: m,
		Tools: &stubRunner{outcomes: map[string]ToolOutcome{
			"Read": {Content: "内容", Summary: "Read"},
		}},
		MaxTurns:    100000,
		MaxDuration: 250 * time.Millisecond,
	})
	res := s.Run(context.Background(), "长任务")

	if res.Reason != "turn-timeout" {
		t.Fatalf("应超时，实得 %s", res.Reason)
	}
	// 关键：应保留已产出的内容
	if !strings.Contains(res.Final, "步完成") {
		t.Fatalf("超时后应保留已产出的内容，实得 Final=%q", res.Final)
	}
	t.Logf("Final 长度 %d，turns=%d", len(res.Final), res.TurnsRun)
}
