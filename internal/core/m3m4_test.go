package core

import (
	"strings"
	"testing"
)

// M3 / M4 是 MicroCompact 的补充裁剪策略（docs/04 §3.2）。
//
// 直接测试辅助函数，而不是通过 MicroCompact —— 后者的行为受 keepFrom 边界
// 和策略 3（保底丢弃）影响，构造稳定的集成场景很脆弱，测出来的东西噪声大于信号。
// 集成层面的安全性由已有的 TestMicroCompact* 与 TestCompactKeepsValidSequence 保证。

func repeatedFailureHistory(n int, content string) []Message {
	var msgs []Message
	for i := 0; i < n; i++ {
		id := "c" + string(rune('a'+i%26))
		msgs = append(msgs, Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: "Bash"}}})
		msgs = append(msgs, Message{Role: RoleTool, ToolResult: &ToolResult{CallID: id,
			Content: content, IsError: true}})
	}
	return msgs
}

// M4：同样的失败错误重复出现，只保留最后一次。
func TestM4_DropRepeatedFailures(t *testing.T) {
	const errText = "错误：找不到文件 notfound.txt"
	msgs := repeatedFailureHistory(5, errText)

	saved := dropRepeatedFailures(msgs, len(msgs))

	kept := 0
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.Content == errText {
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("M4：5 条相同错误应只留 1 条，实得 %d", kept)
	}
	if saved <= 0 {
		t.Fatalf("M4：应有 token 节省，实得 %d", saved)
	}
	// 保留的必须是**最后**一条
	lastIdx := -1
	for i, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.Content == errText {
			lastIdx = i
		}
	}
	if lastIdx != len(msgs)-1 {
		t.Fatalf("M4：应保留最后一条（下标 %d），实际保留在 %d", len(msgs)-1, lastIdx)
	}
}

// 不同错误不应被合并。
func TestM4_DifferentErrorsKept(t *testing.T) {
	msgs := repeatedFailureHistory(1, "错误A")
	msgs = append(msgs, repeatedFailureHistory(1, "错误B")...)
	msgs = append(msgs, repeatedFailureHistory(1, "错误C")...)
	dropRepeatedFailures(msgs, len(msgs))

	kept := 0
	for _, m := range msgs {
		if m.ToolResult != nil && strings.HasPrefix(m.ToolResult.Content, "错误") {
			kept++
		}
	}
	if kept != 3 {
		t.Fatalf("不同错误都应保留，实得 %d", kept)
	}
}

func searchHistory(pairs [][2]string) []Message {
	var msgs []Message
	for i, p := range pairs {
		id := "g" + string(rune('a'+i%26))
		msgs = append(msgs, Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: id, Name: p[0], Args: []byte(p[1])}}})
		msgs = append(msgs, Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: id, Content: "结果-" + p[1]}})
	}
	return msgs
}

// M3：同一 Grep 重复调用的旧结果被省略，只留最后一次。
func TestM3_DropStaleSearchResults(t *testing.T) {
	pat := `{"pattern":"func main"}`
	pairs := [][2]string{
		{"Grep", pat}, {"Grep", pat}, {"Grep", pat}, {"Grep", pat},
	}
	msgs := searchHistory(pairs)

	saved := dropStaleSearchResults(msgs, len(msgs))

	stale, live := 0, 0
	for _, m := range msgs {
		if m.ToolResult == nil {
			continue
		}
		if strings.Contains(m.ToolResult.Content, "更早的同参数搜索结果") {
			stale++
		} else if strings.Contains(m.ToolResult.Content, "结果-") {
			live++
		}
	}
	if stale != 3 || live != 1 {
		t.Fatalf("M3：应 stale=3 live=1，实得 stale=%d live=%d", stale, live)
	}
	if saved <= 0 {
		t.Fatalf("M3：应有 token 节省，实得 %d", saved)
	}
}

// 不同 pattern 的结果都保留。
func TestM3_DifferentPatternsKept(t *testing.T) {
	pairs := [][2]string{
		{"Grep", `{"pattern":"a"}`},
		{"Grep", `{"pattern":"b"}`},
		{"Glob", `{"pattern":"**/*.go"}`},
	}
	msgs := searchHistory(pairs)
	dropStaleSearchResults(msgs, len(msgs))

	live := 0
	for _, m := range msgs {
		if m.ToolResult != nil && strings.Contains(m.ToolResult.Content, "结果-") {
			live++
		}
	}
	if live != 3 {
		t.Fatalf("不同 pattern 都应保留，实得 %d", live)
	}
}

// 非搜索类工具（如 Read）不应被 M3 处理。
func TestM3_ReadResultsUntouched(t *testing.T) {
	var msgs []Message
	for i := 0; i < 3; i++ {
		id := "r" + string(rune('a'+i))
		msgs = append(msgs, Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: id, Name: "Read", Args: []byte(`{"path":"a.go"}`)}}})
		msgs = append(msgs, Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: id, Content: "文件内容"}})
	}
	dropStaleSearchResults(msgs, len(msgs))

	live := 0
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.Content == "文件内容" {
			live++
		}
	}
	if live != 3 {
		t.Fatalf("Read 结果不应被 M3 处理，实得 %d 条完整", live)
	}
}
