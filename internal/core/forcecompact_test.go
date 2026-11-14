package core

import (
	"strings"
	"testing"
)

// ForceCompact 应把超长历史砍显著缩短。
func TestForceCompactShrinksHistory(t *testing.T) {
	s := NewSession(LoopConfig{Model: &stubModel{}, MaxTurns: 5})
	// 灌入大量大块 tool 结果（模拟长会话）
	for i := 0; i < 30; i++ {
		id := "c" + string(rune('a'+i%26))
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("u", 300)})
		s.History().Append(Message{Role: RoleAssistant,
			ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		s.History().Append(Message{Role: RoleTool,
			ToolResult: &ToolResult{CallID: id, Content: strings.Repeat("r", 400)}})
	}
	before := tokensOf(s.History().Snapshot())
	res := s.ForceCompact(nil)
	if !res.Changed {
		t.Fatal("长历史应发生压缩")
	}
	if res.After >= before {
		t.Fatalf("压缩后 token 应减少：before=%d after=%d", before, res.After)
	}
	if res.After != tokensOf(s.History().Snapshot()) {
		t.Errorf("res.After 应与实际历史 token 一致")
	}
	// 序列仍合法（tool 消息有对应 assistant）
	for i, m := range s.History().Snapshot() {
		if m.Role == RoleTool && m.ToolResult != nil {
			ok := false
			for j := i - 1; j >= 0; j-- {
				if s.History().Snapshot()[j].Role == RoleAssistant {
					for _, tc := range s.History().Snapshot()[j].ToolCalls {
						if tc.ID == m.ToolResult.CallID {
							ok = true
						}
					}
					break
				}
			}
			if !ok {
				t.Errorf("位置 %d 的 tool 消息无对应 assistant", i)
			}
		}
	}
}

// 短历史 ForceCompact 应是无操作。
func TestForceCompactNoopOnSmallHistory(t *testing.T) {
	s := NewSession(LoopConfig{Model: &stubModel{}, MaxTurns: 5})
	s.History().Append(Message{Role: RoleUser, Text: "你好"})
	s.History().Append(Message{Role: RoleAssistant, Text: "在"})
	res := s.ForceCompact(nil)
	if res.Changed {
		t.Fatal("短历史不应压缩")
	}
	if res.Before != res.After {
		t.Errorf("无操作时 before 应等于 after")
	}
}
