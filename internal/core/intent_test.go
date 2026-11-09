package core

import (
	"strings"
	"testing"
)

// 压缩后必须保留任务意图（首条 user 消息），否则 agent 会"忘记要做什么"。
func TestMicroCompactKeepsTaskIntent(t *testing.T) {
	c := NewCompactor()
	var msgs []Message
	msgs = append(msgs, Message{Role: RoleUser, Text: "这是任务：读 README.md 并列出要点"})
	for i := 0; i < 30; i++ {
		id := "c" + string(rune('a'+i%26))
		msgs = append(msgs, Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		msgs = append(msgs, Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: id, Content: strings.Repeat("x", 2000)}})
	}

	out, _ := c.MicroCompact(msgs, 400)

	var taskText string
	for _, m := range out {
		if m.Role == RoleUser && strings.Contains(m.Text, "这是任务") {
			taskText = m.Text
			break
		}
	}
	if taskText == "" {
		t.Fatal("压缩把任务意图删掉了 —— agent 会忘记要做什么")
	}
	t.Logf("任务已保留: %q", taskText)
	t.Logf("压缩后消息数=%d tokens=%d", len(out), tokensOf(out))
}
