package core

import (
	"context"
	"strings"
	"testing"
)

func TestCostTrackerMath(t *testing.T) {
	c := &CostTracker{InputPerMillion: 0.27, OutputPerMillion: 1.10}
	c.Add(1_000_000, 0)
	if got := c.Cost(); got < 0.269 || got > 0.271 {
		t.Fatalf("输入 100 万 token 成本应约 0.27，实得 %v", got)
	}
	c.Add(0, 1_000_000)
	if got := c.Cost(); got < 1.369 || got > 1.371 {
		t.Fatalf("累计应约 1.37，实得 %v", got)
	}
	in, out := c.Totals()
	if in != 1_000_000 || out != 1_000_000 {
		t.Fatalf("totals=(%d,%d)", in, out)
	}
}

func TestCostTrackerNoBudgetNeverExceeds(t *testing.T) {
	c := &CostTracker{InputPerMillion: 100, OutputPerMillion: 100} // Budget=0
	c.Add(1e9, 1e9)
	if c.Exceeded() {
		t.Fatal("Budget<=0 时永不超预算")
	}
}

// T5：累计成本超预算应停止本轮。
func TestT5_StopsWhenBudgetExceeded(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		// 每次消耗大量 token
		return []ModelDelta{
			{Text: "x"},
			{HasUsage: true, UsageIn: 1_000_000, UsageOut: 1_000_000},
			{ToolIndex: 0, ToolID: "c1", ToolName: "Read", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}

	cost := &CostTracker{InputPerMillion: 1.0, OutputPerMillion: 1.0, Budget: 2.5}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{
			"Read": {Content: "x", Summary: "Read 完成"},
		}},
		MaxTurns: 50,
		Cost:     cost,
	})

	res := s.Run(context.Background(), "一直跑")

	if res.Reason != "budget-exceeded" {
		t.Fatalf("T5：超预算应停止，实得 %s（调用 %d 次）", res.Reason, calls)
	}
	// 每次 2 美元，预算 2.5 → 第 2 次后停
	if calls > 3 {
		t.Fatalf("应尽早停止，实际调用 %d 次", calls)
	}
	if !strings.Contains(res.Final, "预算") {
		t.Fatalf("应提示预算原因: %q", res.Final)
	}
}

// 未超预算时正常跑完。
func TestT5_UnderBudgetContinues(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "done"},
			{HasUsage: true, UsageIn: 1000, UsageOut: 1000},
			{Stop: "stop"},
		}
	}}
	cost := &CostTracker{InputPerMillion: 1.0, OutputPerMillion: 1.0, Budget: 100}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 10, Cost: cost,
	})
	res := s.Run(context.Background(), "短任务")
	if res.Reason != "completed" {
		t.Fatalf("未超预算应正常完成，实得 %s", res.Reason)
	}
}

// 不配置 Cost 时行为不变（默认关闭）。
func TestT5_DisabledByDefault(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "ok"},
			{HasUsage: true, UsageIn: 999_999_999, UsageOut: 999_999_999},
			{Stop: "stop"},
		}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5})
	res := s.Run(context.Background(), "x")
	if res.Reason != "completed" {
		t.Fatalf("未配置预算时应正常完成，实得 %s", res.Reason)
	}
}
