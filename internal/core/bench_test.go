package core

import (
	"strings"
	"testing"
)

// 上下文组装与压缩是每轮请求都要走的热路径，用 benchmark 量化。

func BenchmarkEstimateText(b *testing.B) {
	s := strings.Repeat("func Foo() { return bar } // 中文注释混排\n", 50)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = estimateText(s)
	}
}

func BenchmarkTokensOf(b *testing.B) {
	msgs := make([]Message, 200)
	for i := range msgs {
		msgs[i] = Message{Role: RoleAssistant, Text: strings.Repeat("x", 200)}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = tokensOf(msgs)
	}
}

func BenchmarkSanitize(b *testing.B) {
	msgs := make([]Message, 100)
	for i := range msgs {
		msgs[i] = Message{Role: RoleUser, Text: "hi"}
		msgs[i] = Message{Role: RoleAssistant, Text: "ok"}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Sanitize(msgs)
	}
}

func BenchmarkHistorySnapshot(b *testing.B) {
	h := NewHistory()
	for i := 0; i < 100; i++ {
		h.Append(Message{Role: RoleAssistant, Text: strings.Repeat("y", 100),
			ToolCalls: []ToolCall{{ID: "c", Name: "Read"}}})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = h.Snapshot()
	}
}

func BenchmarkMicroCompact(b *testing.B) {
	c := NewCompactor()
	msgs := make([]Message, 0, 200)
	for i := 0; i < 100; i++ {
		msgs = append(msgs, Message{Role: RoleUser, Text: "task"})
		msgs = append(msgs, Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: "c", Name: "Read"}},
			ToolResult: &ToolResult{CallID: "c",
				Content: "     1→" + strings.Repeat("line\n", 100)}})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.MicroCompact(msgs, 1000)
	}
}

func BenchmarkNeedsCompact(b *testing.B) {
	c := NewCompactor()
	msgs := make([]Message, 100)
	for i := range msgs {
		msgs[i] = Message{Role: RoleUser, Text: strings.Repeat("z", 300)}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = c.NeedsCompact(msgs, 10000)
	}
}
