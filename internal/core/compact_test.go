package core

import (
	"strings"
	"testing"
)

// T-SAN1: 开头的孤立 tool 消息应被丢弃
func TestSanitizeOrphanTool(t *testing.T) {
	msgs := []Message{
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "c1", Content: "x"}},
		{Role: RoleUser, Text: "hi"},
	}
	out := Sanitize(msgs)
	if len(out) != 1 || out[0].Role != RoleUser {
		t.Fatalf("孤立 tool 应丢弃，实得 %d 条: %+v", len(out), out)
	}
}

// T-SAN2: assistant 有 tool_call 但无结果 => 移除该 tool_call
func TestSanitizeDanglingToolCall(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, Text: "我要读文件", ToolCalls: []ToolCall{{ID: "c1", Name: "Read"}}},
		{Role: RoleUser, Text: "继续"},
	}
	out := Sanitize(msgs)
	for _, m := range out {
		if len(m.ToolCalls) > 0 {
			t.Fatalf("悬空 tool_call 应被移除: %+v", m)
		}
	}
}

// T-SAN3: 合法的 assistant + tool 对保留
func TestSanitizeKeepsValidPair(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "Read"}}},
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "c1", Content: "data"}},
		{Role: RoleAssistant, Text: "done"},
	}
	out := Sanitize(msgs)
	if len(out) != 4 {
		t.Fatalf("合法序列应完整保留，实得 %d: %+v", len(out), out)
	}
}

// T-SAN4: 多个 tool 结果紧跟在 assistant 后是合法的
func TestSanitizeMultipleToolResults(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1"}, {ID: "c2"}}},
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "c1"}},
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "c2"}},
	}
	out := Sanitize(msgs)
	if len(out) != 4 {
		t.Fatalf("应保留 4 条，实得 %d", len(out))
	}
}

// T-SAN5: 连续 assistant 合并
func TestSanitizeMergesConsecutiveAssistant(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, Text: "A"},
		{Role: RoleAssistant, Text: "B"},
	}
	out := Sanitize(msgs)
	if len(out) != 2 {
		t.Fatalf("连续 assistant 应合并，实得 %d", len(out))
	}
	if out[1].Text != "A\nB" {
		t.Fatalf("合并内容错误: %q", out[1].Text)
	}
}

// T-CM1: MicroCompact 丢弃旧 Read 且只保留最近 N 条
func TestMicroCompactDropsOldReads(t *testing.T) {
	c := NewCompactor()
	c.MicroKeepReads = 1
	var msgs []Message
	msgs = append(msgs, Message{Role: RoleUser, Text: "task"})
	for i := 0; i < 10; i++ {
		msgs = append(msgs, Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: idOf(i), Name: "Read"}}})
		msgs = append(msgs, Message{Role: RoleTool, ToolResult: &ToolResult{
			CallID: idOf(i), Content: "     1→package x\n    2→func f() {}\n",
		}})
	}
	// 加一个最近的 user 消息，把前者推到"较旧"
	msgs = append(msgs, Message{Role: RoleUser, Text: "next"})

	out, changed := c.MicroCompact(msgs, 100)
	if !changed {
		t.Fatal("应发生裁剪")
	}
	omitted := 0
	for _, m := range out {
		if m.ToolResult != nil && strings.Contains(m.ToolResult.Content, "已省略") {
			omitted++
		}
	}
	if omitted == 0 {
		t.Fatal("旧 Read 结果应被省略")
	}
}

// T-CM2: 未超预算时不裁剪
func TestMicroCompactNoopWhenUnderBudget(t *testing.T) {
	c := NewCompactor()
	msgs := []Message{{Role: RoleUser, Text: "hi"}}
	_, changed := c.MicroCompact(msgs, 100000)
	if changed {
		t.Fatal("未超预算不应裁剪")
	}
}

// T-CM3: NeedsCompact 在 80% 阈值触发
func TestNeedsCompactThreshold(t *testing.T) {
	c := NewCompactor()
	long := strings.Repeat("x", 400) // ~100 tokens
	msgs := []Message{{Role: RoleUser, Text: long}}
	if c.NeedsCompact(msgs, 1000) {
		t.Fatal("未达阈值不应触发")
	}
	if !c.NeedsCompact(msgs, 100) {
		t.Fatal("超过 80% 应触发")
	}
}

// T-CM4: 压缩后序列仍然合法
func TestCompactKeepsValidSequence(t *testing.T) {
	c := NewCompactor()
	c.MicroKeepReads = 0
	big := strings.Repeat("line of content\n", 200)
	msgs := []Message{
		{Role: RoleUser, Text: "task"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "Read"}}},
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "c1", Content: "     1→" + big}},
		{Role: RoleUser, Text: "next"},
	}
	out, _ := c.MicroCompact(msgs, 10)
	out = Sanitize(out)
	for i, m := range out {
		if m.Role == RoleTool {
			// 必须前面有带该 callID 的 assistant
			if i == 0 {
				t.Fatal("tool 消息不能出现在开头")
			}
			prev := out[i-1]
			if prev.Role != RoleAssistant && prev.Role != RoleTool {
				t.Fatalf("tool 消息前应是 assistant，实得 %s", prev.Role)
			}
		}
	}
}

// 集成：超预算时主循环会压缩而不是崩
func TestLoopCompactsUnderBudget(t *testing.T) {
	calls := 0
	var lastMsgs []Message
	model := &stubModel{
		onStream: func(req ModelRequest) []ModelDelta {
			calls++
			lastMsgs = req.Messages
			return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
		},
	}
	s := NewSession(LoopConfig{
		Model:         model,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns:      5,
		ContextBudget: 5000, // 合理预算下触发压缩（下限 4000，见 ensureBudget）
	})
	// 先灌入大量历史
	for i := 0; i < 30; i++ {
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("x", 800)})
		s.History().Append(Message{Role: RoleAssistant, Text: "ok"})
	}
	s.Run(t.Context(), "do it")
	if calls == 0 {
		t.Fatal("应至少调用一次模型")
	}
	if len(lastMsgs) >= 60 {
		t.Fatalf("压缩后消息数应减少，实得 %d", len(lastMsgs))
	}
}

func idOf(i int) string {
	return "c" + string(rune('a'+i))
}
