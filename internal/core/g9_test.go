package core

import "testing"

// G9：注入点之后有真人消息 → 不注入（人工优先）。
func TestG9_HumanMessageSuppressesInjection(t *testing.T) {
	// 构造：模型拒答 → 我们的 guard 想注入 → 但注入点之后有真人消息
	s := NewSession(LoopConfig{Model: &stubModel{}, Tools: &stubRunner{}, MaxTurns: 5})
	h := s.History()

	// 真人第一次说话
	h.Append(Message{Role: RoleUser, Text: "开始"})
	// 我们注入过一次
	h.Append(Message{Role: RoleUser, Text: "继续", Meta: Meta{Synthetic: true}})
	// 真人又说话了（人工接管）
	h.Append(Message{Role: RoleUser, Text: "停，换个方向"})

	if !s.hasHumanMessageThisTurn() {
		t.Fatal("注入之后有真人消息，应判定为人工优先")
	}

	// 反向：没有注入时，不应误判
	s2 := NewSession(LoopConfig{Model: &stubModel{}, Tools: &stubRunner{}, MaxTurns: 5})
	s2.History().Append(Message{Role: RoleUser, Text: "开始"})
	if s2.hasHumanMessageThisTurn() {
		t.Fatal("没有注入记录时不应判定为人工优先")
	}

	// 反向：只有注入，没有后续真人消息
	s3 := NewSession(LoopConfig{Model: &stubModel{}, Tools: &stubRunner{}, MaxTurns: 5})
	s3.History().Append(Message{Role: RoleUser, Text: "开始"})
	s3.History().Append(Message{Role: RoleUser, Text: "继续", Meta: Meta{Synthetic: true}})
	if s3.hasHumanMessageThisTurn() {
		t.Fatal("注入之后没有真人消息，不应判定为人工优先")
	}
}
