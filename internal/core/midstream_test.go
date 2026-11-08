package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 流中途断开时，已收到的内容是否会丢失？
func TestMidStreamErrorKeepsPartialText(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		// 先给内容，再报错（模拟中途断开）
		return []ModelDelta{
			{Text: "这是一段很长的回答，"},
			{Text: "写到一半"},
			{Err: errors.New("sse: 流在中途结束（未收到 finish_reason）")},
		}
	}}

	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 5,
	})
	res := s.Run(context.Background(), "写长文")

	t.Logf("reason=%s", res.Reason)
	t.Logf("Final=%q", res.Final)
	t.Logf("Err=%v", res.Err)

	if res.Reason != "error" {
		t.Fatalf("应报 error，实得 %s", res.Reason)
	}
	// 关键：已收到的内容不应完全丢失
	if !strings.Contains(res.Final, "写到一半") && res.Final == "" {
		t.Error("已收到的部分内容完全丢失了")
	}
}
