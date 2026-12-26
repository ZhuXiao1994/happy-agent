package core

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestV113C_AllFourRolesUnifiedBudgetAndCachePricing(t *testing.T) {
	pricing := map[string]ModelPricing{
		"cheap/main":  {InputPerMillion: 1.0, OutputPerMillion: 2.0, CacheReadPerMillion: 0.25, Known: true},
		"mid/explore": {InputPerMillion: 10.0, OutputPerMillion: 20.0, Known: true},
		"cheap/sum":   {InputPerMillion: 10.0, OutputPerMillion: 20.0, Known: true},
		"high/judge":  {InputPerMillion: 10.0, OutputPerMillion: 20.0, Known: true},
	}
	pricingFn := func(p, m string) ModelPricing { return pricing[p+"/"+m] }

	t.Run("explore_subagent_spend_enforces_shared_task_budget", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 0.005}
		exploreM := &roleMockModel{provider: "mid", model: "explore", handler: func(call int, req ModelRequest) []ModelDelta {
			// 1000 in @ $10/M = $0.010 > $0.005 budget!
			return []ModelDelta{
				{Text: "## Answer\nfound in a.go"},
				{HasUsage: true, UsageIn: 1000, UsageOut: 0},
				{Stop: "stop"},
			}
		}}
		subTool := &SubagentTool{Cfg: SubagentConfig{
			Model:       exploreM,
			Tools:       noopTools{},
			UsageLedger: ul,
			Cost:        ct,
			PricingFor:  pricingFn,
			SessionID:   "sess-1",
			TaskID:      "task-explore",
		}}
		mainM := &roleMockModel{provider: "cheap", model: "main", handler: func(call int, req ModelRequest) []ModelDelta {
			if call == 1 {
				return []ModelDelta{
					{ToolIndex: 0, ToolID: "t1", ToolName: "Task", ToolArgs: `{"description":"find bug"}`},
					{HasUsage: true, UsageIn: 1000, UsageOut: 0, CacheRead: 800}, // 200*1/1e6 + 800*0.25/1e6 = $0.0004
					{Stop: "tool_calls"},
				}
			}
			return []ModelDelta{{Text: "should never call main again"}, {HasUsage: true, UsageIn: 10, UsageOut: 10}, {Stop: "stop"}}
		}}
		tools := noopTools{
			specs: []ToolSpec{{Name: "Task"}},
			exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				r := subTool.Exec(ctx, args)
				return ToolOutcome{Content: r.Content, IsError: r.IsError}, true
			},
		}
		s := NewSession(LoopConfig{
			Model: mainM, Tools: tools, Cost: ct, UsageLedger: ul, PricingFor: pricingFn,
			SessionID: "sess-1", TaskID: "task-explore", MaxTurns: 5,
		})
		res := s.Run(context.Background(), "investigate")
		if res.Reason != "budget-exceeded" {
			t.Fatalf("want budget-exceeded after expensive Explore, got %q", res.Reason)
		}
		if len(mainM.reqs) != 1 || len(exploreM.reqs) != 1 {
			t.Fatalf("expected 1 main + 1 explore call only, got main=%d explore=%d", len(mainM.reqs), len(exploreM.reqs))
		}
		sum := ul.TaskSummary("task-explore")
		if math.Abs(sum.ActualCostUSD-ct.Cost()) > 1e-9 {
			t.Fatalf("CostTracker ($%.6f) must exactly equal UsageLedger ($%.6f)", ct.Cost(), sum.ActualCostUSD)
		}
		// 核实缓存命中单价：$0.0004 (main with 800 cached) + $0.0100 (explore) = $0.0104
		if math.Abs(ct.Cost()-0.0104) > 1e-9 {
			t.Fatalf("expected cache-discounted total $0.010400, got $%.6f", ct.Cost())
		}
	})

	t.Run("summarizer_spend_stops_main_before_next_call", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 0.005}
		sumM := &roleMockModel{provider: "cheap", model: "sum", handler: func(call int, req ModelRequest) []ModelDelta {
			// 1000 in @ $10/M = $0.010 > $0.005 budget!
			return []ModelDelta{
				{Text: "## Goal\nshort summary"},
				{HasUsage: true, UsageIn: 1000, UsageOut: 0},
				{Stop: "stop"},
			}
		}}
		mainM := &roleMockModel{provider: "cheap", model: "main", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{{Text: "should never call main"}, {HasUsage: true, UsageIn: 10, UsageOut: 10}, {Stop: "stop"}}
		}}
		s := NewSession(LoopConfig{
			Model: mainM, Tools: noopTools{}, Cost: ct, UsageLedger: ul, PricingFor: pricingFn,
			ContextBudget: 8000, Summarizer: &Summarizer{Model: sumM},
			SessionID: "sess-sum", TaskID: "task-sum",
		})
		longLine := strings.Repeat("历史上下文内容需要压缩 ", 400)
		for i := 0; i < 12; i++ {
			s.History().Append(Message{Role: RoleUser, Text: longLine})
			s.History().Append(Message{Role: RoleAssistant, Text: longLine})
		}
		res := s.Run(context.Background(), "continue")
		if res.Reason != "budget-exceeded" {
			t.Fatalf("want budget-exceeded after expensive Summarizer, got %q", res.Reason)
		}
		if len(mainM.reqs) != 0 {
			t.Fatalf("main model must NOT be called after Summarizer blew budget, got %d calls", len(mainM.reqs))
		}
		sum := ul.TaskSummary("task-sum")
		if math.Abs(sum.ActualCostUSD-ct.Cost()) > 1e-9 {
			t.Fatalf("CostTracker ($%.6f) != UsageLedger ($%.6f)", ct.Cost(), sum.ActualCostUSD)
		}
	})

	t.Run("task_id_and_session_id_separation_and_dedup", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 1.0}
		r1 := ul.Record(UsageRecord{
			CallID: "call-dup-1", SessionID: "chat-1", TaskID: "task-A", Stage: RoleMain,
			Provider: "cheap", Model: "main", InputTokens: 100000, UsageStatus: UsageKnown,
		}, pricing["cheap/main"])
		r2 := ul.Record(UsageRecord{
			CallID: "call-dup-2", SessionID: "chat-1", TaskID: "task-B", Stage: RoleJudge,
			Provider: "high", Model: "judge", InputTokens: 10000, UsageStatus: UsageKnown,
		}, pricing["high/judge"])
		// 重复提交相同 CallID 不得双计
		ct.RecordUsage(r1)
		ct.RecordUsage(r1)
		ct.RecordUsage(r2)

		sumA := ul.TaskSummary("task-A")
		sumB := ul.TaskSummary("task-B")
		sumSess := ul.SessionSummary("chat-1")
		if math.Abs(sumA.ActualCostUSD-0.10) > 1e-9 || math.Abs(sumB.ActualCostUSD-0.10) > 1e-9 {
			t.Fatalf("task separation failed: A=$%.4f B=$%.4f", sumA.ActualCostUSD, sumB.ActualCostUSD)
		}
		if math.Abs(sumSess.ActualCostUSD-0.20) > 1e-9 || math.Abs(ct.Cost()-0.20) > 1e-9 {
			t.Fatalf("session total or dedup failed: sess=$%.4f tracker=$%.4f", sumSess.ActualCostUSD, ct.Cost())
		}
	})
}

func TestV113C_UnknownUsageAndPricingBudgetPoliciesAndFailures(t *testing.T) {
	t.Run("strict_policy_halts_on_unknown_pricing", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 1.0, UnknownPolicy: UnknownBudgetStrict}
		mainM := &roleMockModel{provider: "unpriced", model: "mystery", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "r1", ToolName: "Read", ToolArgs: `{}`},
				{HasUsage: true, UsageIn: 500, UsageOut: 100},
				{Stop: "tool_calls"},
			}
		}}
		s := NewSession(LoopConfig{
			Model: mainM, Tools: noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				return ToolOutcome{Content: "ok"}, true
			}},
			Cost: ct, UsageLedger: ul,
			PricingFor: func(p, m string) ModelPricing { return ModelPricing{Known: false} },
			MaxTurns:   5,
		})
		res := s.Run(context.Background(), "go")
		if res.Reason != "budget-exceeded" || len(mainM.reqs) != 1 || !ct.BudgetUncertain() {
			t.Fatalf("strict policy must halt after 1 unpriced call: reason=%q calls=%d uncertain=%v",
				res.Reason, len(mainM.reqs), ct.BudgetUncertain())
		}
		if !strings.Contains(res.Final, "未知") {
			t.Fatalf("StopNote should explicitly warn about unknown pricing/usage: %q", res.Final)
		}
	})

	t.Run("warn_policy_estimates_missing_usage_without_silently_treating_as_zero", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 0.005, UnknownPolicy: UnknownBudgetWarn}
		mainM := &roleMockModel{provider: "known", model: "expensive", handler: func(call int, req ModelRequest) []ModelDelta {
			// 供应商不返回 usage，但请求很长且费率已知 ($10/M) → 估算费用超过 $0.005，阻止第 2 次调用！
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "r1", ToolName: "Read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}}
		s := NewSession(LoopConfig{
			Model: mainM, Tools: noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				return ToolOutcome{Content: "ok"}, true
			}},
			Cost: ct, UsageLedger: ul,
			PricingFor: func(p, m string) ModelPricing {
				return ModelPricing{Known: true, InputPerMillion: 10.0, OutputPerMillion: 20.0}
			},
			MaxTurns: 5,
		})
		bigPrompt := strings.Repeat("estimate token payload ", 300) // > 1000 tokens => > $0.01 estimated
		res := s.Run(context.Background(), bigPrompt)
		if res.Reason != "budget-exceeded" || len(mainM.reqs) != 1 {
			t.Fatalf("warn policy must estimate missing usage and enforce budget: reason=%q calls=%d est=$%.6f",
				res.Reason, len(mainM.reqs), ct.EstimatedCost())
		}
		if ct.Cost() != 0 || ct.EstimatedCost() <= 0 || !ct.BudgetUncertain() {
			t.Fatalf("estimated cost must stay separate from actual cost: actual=$%.6f est=$%.6f uncertain=%v",
				ct.Cost(), ct.EstimatedCost(), ct.BudgetUncertain())
		}
		sum := ul.TaskSummary("")
		if sum.ActualCostUSD != 0 || sum.EstimatedCostUSD <= 0 || sum.UnknownUsageCalls != 1 {
			t.Fatalf("ledger summary must separate known/estimated/unknown: %+v", sum)
		}
	})

	t.Run("failed_and_canceled_calls_still_recorded_without_double_count", func(t *testing.T) {
		ul := NewUsageLedger()
		ct := &CostTracker{Budget: 1.0}
		m := &roleMockModel{provider: "p", model: "m", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{HasUsage: true, UsageIn: 10000, UsageOut: 2000},
				{Err: errors.New("provider HTTP 503")},
			}
		}}
		s := NewSession(LoopConfig{
			Model: m, Tools: noopTools{}, Cost: ct, UsageLedger: ul,
			PricingFor: func(p, m string) ModelPricing {
				return ModelPricing{Known: true, InputPerMillion: 1.0, OutputPerMillion: 2.0}
			},
		})
		res := s.Run(context.Background(), "hi")
		if res.Reason != "error" {
			t.Fatalf("want error, got %q", res.Reason)
		}
		sum := ul.TaskSummary("")
		want := 10000.0/1e6*1.0 + 2000.0/1e6*2.0
		if sum.Calls != 1 || sum.InfraErrors != 1 || math.Abs(sum.ActualCostUSD-want) > 1e-9 || math.Abs(ct.Cost()-want) > 1e-9 {
			t.Fatalf("failed call accounting mismatch: sum=%+v tracker=$%.6f want=$%.6f", sum, ct.Cost(), want)
		}
	})
}
