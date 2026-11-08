package core

import (
	"context"
	"strings"
	"testing"
)

// 端到端：摘要压缩后的历史必须能继续驱动主循环（序列合法）。
// 这是 04 §3.5 承诺的最终判据——不是"Sanitize 返回了什么"，而是"模型能不能接着用"。
func TestSummaryCompactionProducesUsableSequence(t *testing.T) {
	mainCalls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		if strings.Contains(req.System, "summarizer") {
			return []ModelDelta{{Text: "## Goal\n摘要内容"}, {Stop: "stop"}}
		}
		mainCalls++
		// 校验：每条 tool 消息前必须有带该 callID 的 assistant
		for i, msg := range req.Messages {
			if msg.Role == RoleTool {
				found := false
				for j := i - 1; j >= 0; j-- {
					if req.Messages[j].Role == RoleAssistant {
						for _, tc := range req.Messages[j].ToolCalls {
							if msg.ToolResult != nil && tc.ID == msg.ToolResult.CallID {
								found = true
							}
						}
						break
					}
					if req.Messages[j].Role == RoleUser {
						break
					}
				}
				if !found {
					t.Errorf("非法序列：位置 %d 的 tool 消息 %v 没有对应的 assistant tool_call",
						i, msg.ToolResult.CallID)
				}
			}
		}
		return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}

	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns:      5,
		ContextBudget: 300,
		Summarizer:    &Summarizer{Model: m},
	})

	// 灌入含 tool_call/tool 配对的历史
	for i := 0; i < 40; i++ {
		id := "c" + string(rune('a'+i%26))
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("u", 200)})
		s.History().Append(Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		s.History().Append(Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: id, Content: strings.Repeat("r", 300)}})
	}

	res := s.Run(context.Background(), "继续")
	if res.Reason != "completed" {
		t.Fatalf("压缩后应能继续工作，实得 %s", res.Reason)
	}
	if mainCalls == 0 {
		t.Fatal("应至少调用一次主模型")
	}
}
