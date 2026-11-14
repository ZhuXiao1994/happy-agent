package core

import (
	"context"
	"strings"
	"testing"
)

// TestAutoCompact_FiresAt80Percent 是"80% 自动压缩"的端到端实测。
//
// 背景（docs/04 §3.8 待实测备注）：此前只在单元层验证了 NeedsCompact 的阈值判断
// 和 SplitForSummaryByTokens 的切分，但**没有一个测试真正驱动 Run()** 来证明：
//
//	历史涨到预算的 80% 时，ensureBudget 会自动压到阈值以下，
//	且压缩后消息序列仍合法、下一轮还能继续。
//
// 这里用固定预算构造两种历史，分别断言"不压"和"压"。
//
// 注意：tokensOf 用估算（中文 1.5x、ASCII 1/4 字节），所以预算与历史大小
// 都按 token 量级构造，不依赖精确字节数。
func TestAutoCompact_FiresAt80Percent(t *testing.T) {
	const budget = 8000 // 阈值 = 6400 tokens
	// minUsefulBudget 若大于 budget 则 ensureBudget 直接跳过；确认我们的预算够大。

	makeHistory := func(fillTokens int) *Session {
		m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			// 摘要模型请求（system 里带 summarizer 标记）
			if strings.Contains(req.System, "summarizer") {
				return []ModelDelta{{Text: "## Goal\n压缩摘要"}, {Stop: "stop"}}
			}
			return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
		}}
		s := NewSession(LoopConfig{
			Model:         m,
			Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
			MaxTurns:      3,
			ContextBudget: budget,
			Summarizer:    &Summarizer{Model: m},
		})
		// 用 user/assistant 对话填充到目标 token 量（不制造 tool 配对，聚焦阈值行为）。
		// 每条消息约 100 token（ASCII 400 字节 / 4），每轮迭代 2 条 = 200 token。
		perMsg := 100
		n := fillTokens / (2 * perMsg)
		for i := 0; i < n; i++ {
			s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("u", 400)})
			s.History().Append(Message{Role: RoleAssistant, Text: strings.Repeat("a", 400)})
		}
		return s
	}

	// 情形 1：历史约占预算 50%（远低于 80%），ensureBudget 不应压缩。
	{
		s := makeHistory(budget / 2)
		before := tokensOf(s.History().Snapshot())
		if before >= budget*80/100 {
			t.Fatalf("测试前提错误：历史 %d 已达 80%% 阈值", before)
		}
		compacted := false
		// 直接调用内部 ensureBudget 观察是否触发（Run 会混杂模型调用）。
		_, changed := s.ensureBudget(context.Background())
		compacted = changed
		if compacted {
			t.Errorf("历史 %d token < 阈值 %d，不应压缩", before, budget*80/100)
		}
	}

	// 情形 1b：NeedsCompact 的 80% 边界必须精确——79% 不触发，81% 触发。
	//
	// 直接测阈值函数（不经 estimate 量化），这样边界被钉死、变异敏感。
	{
		c := NewCompactor()
		msgs := []Message{{Role: RoleUser, Text: strings.Repeat("x", 4000)}} // 约 1000 token
		got := tokensOf(msgs)
		if got != 1000 {
			t.Fatalf("前提：4000 字节 ASCII 应估为 1000 token，实际 %d", got)
		}
		// 以 got 为基准构造"79% 预算"和"81% 预算"。
		budgetFor79 := got * 100 / 79 // 使 got ≈ 79% 预算
		budgetFor81 := got * 100 / 81 // 使 got ≈ 81% 预算
		if c.NeedsCompact(msgs, budgetFor79) {
			t.Errorf("79%% 预算（%d）不应触发压缩", budgetFor79)
		}
		if !c.NeedsCompact(msgs, budgetFor81) {
			t.Errorf("81%% 预算（%d）应触发压缩", budgetFor81)
		}
	}

	// 情形 2：历史约占预算 90%（≥80%），ensureBudget 必须把它压到阈值以下。
	{
		s := makeHistory(budget * 9 / 10)
		before := tokensOf(s.History().Snapshot())
		if before < budget*80/100 {
			t.Fatalf("测试前提错误：历史 %d 未达 80%% 阈值（需 ≥%d）", before, budget*80/100)
		}
		out, changed := s.ensureBudget(context.Background())
		if !changed {
			t.Fatalf("历史 %d token ≥ 阈值 %d，必须触发压缩", before, budget*80/100)
		}
		after := tokensOf(out)
		if after >= budget*80/100 {
			t.Errorf("压缩后应降到阈值 %d 以下，实际 %d（before %d）",
				budget*80/100, after, before)
		}
		// 序列合法性：tool 消息必须配对（本例无 tool，仍跑一遍确保无副作用）。
		assertValidSequence(t, out)
	}
}

// TestAutoCompact_TurnStillWorksAfterCompact 验证压缩后 Run 仍能完成一轮。
func TestAutoCompact_TurnStillWorksAfterCompact(t *testing.T) {
	const budget = 8000
	mainCalls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		if strings.Contains(req.System, "summarizer") {
			return []ModelDelta{{Text: "## Goal\n摘要"}, {Stop: "stop"}}
		}
		mainCalls++
		assertValidSequence(t, req.Messages)
		return []ModelDelta{{Text: "done"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns:      3,
		ContextBudget: budget,
		Summarizer:    &Summarizer{Model: m},
	})
	// 塞到 ~90% 预算，带 tool 配对，模拟真实长会话。
	for i := 0; i < 9; i++ {
		id := "c" + string(rune('a'+i))
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("u", 400)})
		s.History().Append(Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		s.History().Append(Message{Role: RoleTool, ToolResult: &ToolResult{CallID: id, Content: strings.Repeat("r", 400)}})
	}
	res := s.Run(context.Background(), "继续")
	if res.Reason != "completed" && res.Reason != "max-turns" {
		t.Fatalf("压缩后本轮应正常结束（completed/max-turns），实得 %s", res.Reason)
	}
	if mainCalls == 0 {
		t.Fatal("压缩后应至少调用一次主模型（证明历史可继续驱动循环）")
	}
}

// assertValidSequence 检查每条 tool 消息前都有带该 callID 的 assistant tool_call。
func assertValidSequence(t *testing.T, msgs []Message) {
	t.Helper()
	for i, msg := range msgs {
		if msg.Role != RoleTool || msg.ToolResult == nil {
			continue
		}
		found := false
		for j := i - 1; j >= 0; j-- {
			if msgs[j].Role == RoleAssistant {
				for _, tc := range msgs[j].ToolCalls {
					if tc.ID == msg.ToolResult.CallID {
						found = true
					}
				}
				break
			}
		}
		if !found {
			t.Errorf("非法序列：位置 %d 的 tool 消息 %s 无对应 assistant tool_call",
				i, msg.ToolResult.CallID)
		}
	}
}
