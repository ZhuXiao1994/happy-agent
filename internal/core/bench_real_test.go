package core

import (
	"strings"
	"testing"
)

// 真实规模的 benchmark：长会话 + 大工具结果。
//
// 现有 bench_test.go 用的是 100-200 条小消息。
// 但真实会话可能几百条、工具结果几十 KB——
// 这才是压缩和快照真正要处理的数据量。

func realHistory(n int, toolSize int) []Message {
	msgs := make([]Message, 0, n)
	for i := 0; i < n/2; i++ {
		msgs = append(msgs, Message{Role: RoleUser, Text: "请帮我看看这个函数"})
		msgs = append(msgs, Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: "c", Name: "Read", Args: []byte(`{"path":"a.go"}`)}}})
		msgs = append(msgs, Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: "c", Content: strings.Repeat("代码行内容\n", toolSize/12)}})
	}
	return msgs
}

func BenchmarkRealTokensOf(b *testing.B) {
	for _, size := range []int{50, 200, 500} {
		msgs := realHistory(size, 2000)
		b.Run(strings.Repeat("m", 1)+itoaBench(size), func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = tokensOf(msgs)
			}
		})
	}
}

func BenchmarkRealSnapshot(b *testing.B) {
	for _, size := range []int{50, 200, 500} {
		msgs := realHistory(size, 2000)
		h := NewHistory()
		for _, m := range msgs {
			h.Append(m)
		}
		b.Run(itoaBench(size), func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = h.Snapshot()
			}
		})
	}
}

func BenchmarkRealMicroCompact(b *testing.B) {
	msgs := realHistory(400, 3000)
	b.Logf("历史规模: %d 条消息, %d token", len(msgs), tokensOf(msgs))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := NewCompactor()
		_, _ = c.MicroCompact(msgs, 20000)
	}
}

func itoaBench(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	return string(d)
}
