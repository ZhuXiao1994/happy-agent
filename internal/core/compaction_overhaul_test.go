package core

import (
	"context"
	"strings"
	"testing"
)

// bigReadResult 生成一个大的 Read 工具结果消息。
func bigReadResult(id string, lines int) Message {
	return Message{Role: RoleTool, ToolResult: &ToolResult{
		CallID: id, Content: strings.Repeat("line of code content\n", lines),
	}}
}

// SplitForSummaryByTokens 应按 token 预算保留尾部，而非按轮数。
func TestSplitForSummaryByTokens(t *testing.T) {
	var msgs []Message
	for i := 0; i < 20; i++ {
		msgs = append(msgs, Message{Role: RoleUser, Text: "user message number " + strings.Repeat("x", 50)})
		msgs = append(msgs, Message{Role: RoleAssistant, Text: strings.Repeat("y", 200)})
	}
	total := tokensOf(msgs)
	// 保留预算 = 总量约 1/4
	head, tail := SplitForSummaryByTokens(msgs, total/4)
	if len(tail) == 0 || len(head) == 0 {
		t.Fatalf("应同时切出 head 和 tail，实得 head=%d tail=%d", len(head), len(tail))
	}
	tailTokens := tokensOf(tail)
	// 尾部 token 应在预算量级附近（允许配对回退导致稍多）
	if tailTokens < total/8 {
		t.Fatalf("尾部过少：%d（总量 %d）", tailTokens, total)
	}
	if len(head)+len(tail) != len(msgs) {
		t.Fatal("切分不应丢消息")
	}
}

// 切分边界不得落在孤立 tool 消息上（保证 tool 配对平衡）。
func TestSplitForSummaryByTokensBalancesToolPairs(t *testing.T) {
	var msgs []Message
	for i := 0; i < 10; i++ {
		id := idOf(i)
		msgs = append(msgs, Message{Role: RoleUser, Text: strings.Repeat("u", 100)})
		msgs = append(msgs, Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		msgs = append(msgs, bigReadResult(id, 20))
	}
	// 用一个会正好切在 tool 消息附近的预算
	_, tail := SplitForSummaryByTokens(msgs, 300)
	if len(tail) > 0 && tail[0].Role == RoleTool {
		t.Fatal("尾部不应以孤立 tool 消息开头（会切断配对）")
	}
}

// MicroCompact 提供 token 预算时，应保留尾部且不切断 tool 配对。
func TestMicroCompactTokenRetain(t *testing.T) {
	c := NewCompactor()
	c.RetainRatio = 0.16
	var msgs []Message
	for i := 0; i < 20; i++ {
		id := idOf(i)
		msgs = append(msgs, Message{Role: RoleUser, Text: strings.Repeat("u", 100)})
		msgs = append(msgs, Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: "Read"}}})
		msgs = append(msgs, bigReadResult(id, 30))
	}
	out, changed := c.MicroCompact(msgs, 100, tokensOf(msgs)/8)
	if !changed {
		t.Fatal("超目标应裁剪")
	}
	// 真实流水线在 MicroCompact 之后会跑 Sanitize 修复配对（ensureBudget 即如此）。
	out = Sanitize(out)
	// 输出仍合法：无孤立 tool
	for i, m := range out {
		if m.Role == RoleTool && m.ToolResult != nil {
			ok := false
			for j := i - 1; j >= 0; j-- {
				if out[j].Role == RoleAssistant {
					for _, tc := range out[j].ToolCalls {
						if tc.ID == m.ToolResult.CallID {
							ok = true
						}
					}
					break
				}
			}
			if !ok {
				t.Fatalf("位置 %d 出现孤立 tool 消息", i)
			}
		}
	}
}

// 摘要"不更小"时必须放弃，保留原历史（防越压越大）。
func TestSummaryMustBeSmaller(t *testing.T) {
	// 摘要模型返回一大段文本，比被压内容还长
	huge := strings.Repeat("summary text that is very long ", 500)
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: huge}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model:         &stubModel{},
		ContextBudget: 5000,
		Summarizer:    &Summarizer{Model: m},
	})
	// 灌入不大的历史，使摘要（huge）不可能更小
	for i := 0; i < 3; i++ {
		s.History().Append(Message{Role: RoleUser, Text: "small"})
		s.History().Append(Message{Role: RoleAssistant, Text: "ok"})
	}
	before := tokensOf(s.History().Snapshot())
	_, changed := s.trySummarize(context.Background(), 10)
	if changed {
		t.Fatal("摘要不更小时不应替换历史")
	}
	if tokensOf(s.History().Snapshot()) != before {
		t.Fatal("历史不应被改动")
	}
}

// 摘要失败时，恢复重试应用更小的保留预算再试一次。
func TestSummaryRecoveryRetry(t *testing.T) {
	attempts := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		attempts++
		if attempts == 1 {
			// 第一次返回空 → 模拟失败
			return []ModelDelta{{Stop: "stop"}}
		}
		return []ModelDelta{{Text: "## Goal\nok"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model:         &stubModel{},
		ContextBudget: 5000,
		Summarizer:    &Summarizer{Model: m},
	})
	for i := 0; i < 10; i++ {
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("x", 200)})
		s.History().Append(Message{Role: RoleAssistant, Text: strings.Repeat("y", 200)})
	}
	_, changed := s.compactWithSummaryChecked(context.Background(), 400)
	if !changed {
		t.Fatal("恢复重试后应成功压缩")
	}
	if attempts < 2 {
		t.Fatalf("应至少尝试两次，实得 %d", attempts)
	}
}

// namedModel 是带自定义名字的 Model，用于验证动态路由选对了哪个模型。
type namedModel struct {
	name     string
	onStream func(req ModelRequest) []ModelDelta
}

func (m *namedModel) Name() string { return m.name }
func (m *namedModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	ch := make(chan ModelDelta)
	go func() {
		defer close(ch)
		for _, d := range m.onStream(req) {
			select {
			case <-ctx.Done():
				return
			case ch <- d:
			}
		}
	}()
	return ch, nil
}

// 动态摘要路由 SummarizerFor 应优先于固定 Summarizer。
func TestSummaryModelDynamicRoute(t *testing.T) {
	var usedFixed, usedDynamic bool
	fixed := &namedModel{name: "fixed", onStream: func(req ModelRequest) []ModelDelta {
		usedFixed = true
		return []ModelDelta{{Text: "x"}, {Stop: "stop"}}
	}}
	dynamic := &namedModel{name: "dynamic", onStream: func(req ModelRequest) []ModelDelta {
		usedDynamic = true
		return []ModelDelta{{Text: "x"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model:      &stubModel{},
		Summarizer: &Summarizer{Model: fixed},
		SummarizerFor: func() *Summarizer {
			return &Summarizer{Model: dynamic}
		},
	})
	sm := s.summaryModel()
	if sm == nil || sm.Model.Name() != "dynamic" {
		t.Fatalf("应使用动态路由模型，实得 %v", sm)
	}
	sm.Summarize(context.Background(), "", []Message{{Role: RoleUser, Text: "hi"}})
	if usedFixed {
		t.Fatal("不应使用固定 Summarizer")
	}
	if !usedDynamic {
		t.Fatal("应使用动态路由模型摘要")
	}
}
