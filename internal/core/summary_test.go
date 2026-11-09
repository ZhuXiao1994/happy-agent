package core

import (
	"context"
	"strings"
	"testing"
)

func TestSplitForSummary(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "t1"},
		{Role: RoleAssistant, Text: "a1"},
		{Role: RoleUser, Text: "t2"},
		{Role: RoleAssistant, Text: "a2"},
		{Role: RoleUser, Text: "t3"},
		{Role: RoleAssistant, Text: "a3"},
		{Role: RoleUser, Text: "t4"},
		{Role: RoleAssistant, Text: "a4"},
	}
	head, tail := SplitForSummary(msgs, 2)
	if len(tail) == 0 {
		t.Fatal("应保留尾部")
	}
	// 尾部应含最近 2 轮（t3,a3,t4,a4）
	if len(tail) != 4 {
		t.Fatalf("tail=%d want 4", len(tail))
	}
	if tail[0].Text != "t3" {
		t.Fatalf("tail 起点应为 t3，实得 %q", tail[0].Text)
	}
	if len(head) != 4 {
		t.Fatalf("head=%d want 4", len(head))
	}
}

func TestReplaceWithSummary(t *testing.T) {
	tail := []Message{
		{Role: RoleUser, Text: "next task"},
	}
	out := ReplaceWithSummary("## Goal\n修 bug", tail)
	if len(out) != 2 {
		t.Fatalf("out=%d want 2", len(out))
	}
	if !strings.Contains(out[0].Text, "交接摘要") {
		t.Fatalf("首条应是摘要: %q", out[0].Text)
	}
	if !out[0].Meta.Synthetic {
		t.Fatal("摘要应标记 Synthetic")
	}
	if out[0].Meta.Origin.Kind != "system" {
		t.Fatalf("Origin.Kind=%q", out[0].Meta.Origin.Kind)
	}
	if out[1].Text != "next task" {
		t.Fatal("尾部应保留")
	}
}

func TestReplaceWithSummarySanitizes(t *testing.T) {
	// 尾部以孤立 tool 开头，应被 sanitize 清掉
	tail := []Message{
		{Role: RoleTool, ToolResult: &ToolResult{CallID: "x", Content: "orphan"}},
		{Role: RoleUser, Text: "q"},
	}
	out := ReplaceWithSummary("summary", tail)
	for _, m := range out {
		if m.Role == RoleTool {
			t.Fatal("孤立 tool 应被清除")
		}
	}
}

func TestSummarizerProducesText(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "## Goal\n完成 X\n## Next step\n跑测试"}, {Stop: "stop"}}
	}}
	s := &Summarizer{Model: m}
	msgs := []Message{
		{Role: RoleUser, Text: "做 X"},
		{Role: RoleAssistant, Text: "好的"},
	}
	out, err := s.Summarize(context.Background(), "", msgs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "## Goal") {
		t.Fatalf("摘要格式不符: %q", out)
	}
}

func TestSummarizerAccumulates(t *testing.T) {
	var got string
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		got = req.Messages[0].Text
		return []ModelDelta{{Text: "merged"}, {Stop: "stop"}}
	}}
	s := &Summarizer{Model: m}
	s.Summarize(context.Background(), "OLD_SUMMARY", []Message{{Role: RoleUser, Text: "new"}})
	if !strings.Contains(got, "OLD_SUMMARY") {
		t.Fatal("摘要请求应包含上一次摘要（累积，docs/04 §3.6）")
	}
}

func TestSummarizerNilModel(t *testing.T) {
	s := &Summarizer{}
	if _, err := s.Summarize(context.Background(), "", nil); err == nil {
		t.Fatal("未配置模型应报错")
	}
}

// 集成：超预算时先 MicroCompact，仍超则摘要
func TestLoopUsesSummaryWhenMicroInsufficient(t *testing.T) {
	summaryCalled := false
	mainCalls := 0

	// 用一个 model：当 system 含 "summarizer" 时返回摘要，否则返回正常回答
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		if strings.Contains(req.System, "summarizer") {
			summaryCalled = true
			return []ModelDelta{{Text: "## Goal\nSUMMARY_OK"}, {Stop: "stop"}}
		}
		mainCalls++
		return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}

	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns:      5,
		ContextBudget: 5000, // 需 >= minUsefulBudget(4000) 才会压缩
		Summarizer:    &Summarizer{Model: m},
	})
	// 灌入大量纯文本历史（MicroCompact 无法裁剪，必须靠摘要）
	for i := 0; i < 40; i++ {
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("x", 1200)})
		s.History().Append(Message{Role: RoleAssistant, Text: strings.Repeat("y", 1200)})
	}
	s.Run(context.Background(), "do it")

	if !summaryCalled {
		t.Fatal("MicroCompact 不足时应触发摘要压缩")
	}
	if mainCalls == 0 {
		t.Fatal("应至少调用一次主模型")
	}
	// 压缩后历史应大幅缩短
	if s.History().Len() > 20 {
		t.Fatalf("压缩后历史应显著缩短，实得 %d 条", s.History().Len())
	}
}

// 无 Summarizer 时不应崩
func TestLoopWithoutSummarizer(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "ok"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model:         m,
		Tools:         &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns:      5,
		ContextBudget: 100,
	})
	for i := 0; i < 30; i++ {
		s.History().Append(Message{Role: RoleUser, Text: strings.Repeat("z", 300)})
	}
	res := s.Run(context.Background(), "x")
	if res.Reason != "completed" {
		t.Fatalf("无摘要器也不应失败，reason=%s", res.Reason)
	}
}
