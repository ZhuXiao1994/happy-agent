package core

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
)

type roleMockModel struct {
	provider string
	model    string
	mu       sync.Mutex
	reqs     []ModelRequest
	handler  func(call int, req ModelRequest) []ModelDelta
}

func (m *roleMockModel) Name() string         { return m.model }
func (m *roleMockModel) ProviderName() string { return m.provider }

func (m *roleMockModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	call := len(m.reqs)
	m.mu.Unlock()

	ch := make(chan ModelDelta, 8)
	for _, d := range m.handler(call, req) {
		ch <- d
	}
	close(ch)
	return ch, nil
}

// TestPhase3_CompareSingleVsRoleRoutedTaskCostAndVerification 覆盖阶段三核心验收：
// 同一跨模块任务、相同权限与验证步骤，对比单模型、Flash+独立Judge、四角色全分工组合；
// 验证每成功任务总消耗、缓存计费、4角色路由独立生效，以及 infra 错误 vs model 失败分栏统计。
func TestPhase3_CompareSingleVsRoleRoutedTaskCostAndVerification(t *testing.T) {
	pricingTable := map[string]ModelPricing{
		"premium/pro-model": {InputPerMillion: 10.0, OutputPerMillion: 30.0, CacheReadPerMillion: 2.5, Known: true},
		"fast/flash-model":  {InputPerMillion: 0.20, OutputPerMillion: 0.60, CacheReadPerMillion: 0.05, Known: true},
		"cheap/mini-model":  {InputPerMillion: 0.10, OutputPerMillion: 0.30, CacheReadPerMillion: 0.02, Known: true},
	}
	pricingFn := func(provider, model string) ModelPricing {
		return pricingTable[provider+"/"+model]
	}

	runScenario := func(t *testing.T, taskID string, mainM, exploreM, sumM, judgeM *roleMockModel, judgeThink string) (TurnResult, TaskUsageSummary) {
		t.Helper()
		ledger := NewUsageLedger()

		// 探索子代理共享同一个 UsageLedger 与 TaskID
		subCfg := SubagentConfig{
			Model:           exploreM,
			Tools:           noopTools{},
			MaxTurns:        5,
			ReasoningEffort: "low",
			UsageLedger:     ledger,
			PricingFor:      pricingFn,
			TaskID:          taskID,
		}
		subTool := &SubagentTool{Cfg: subCfg}

		tools := noopTools{
			specs: []ToolSpec{{Name: "Task"}, {Name: "Edit"}, {Name: "Bash"}},
			exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
				if name == "Task" {
					r := subTool.Exec(ctx, args)
					return ToolOutcome{Content: r.Content, IsError: r.IsError, Summary: "Task 完成"}, true
				}
				if name == "Bash" {
					return ToolOutcome{Content: "ok  ./... PASS", Summary: "Bash 完成"}, true
				}
				return ToolOutcome{Content: "edited", Summary: "Edit 完成"}, true
			},
		}

		s := NewSession(LoopConfig{
			Model:                mainM,
			Tools:                tools,
			SessionID:            taskID,
			MaxTurns:             8,
			ContextBudget:        8000,
			Summarizer:           &Summarizer{Model: sumM},
			UsageLedger:          ledger,
			PricingFor:           pricingFn,
			JudgeModel:           judgeM,
			JudgeReasoningEffort: judgeThink,
		})

		// 预置历史以便 ForceCompact 验证 Summarizer 角色记账
		longLine := strings.Repeat("历史上下文内容需要压缩 ", 300)
		for i := 0; i < 8; i++ {
			s.History().Append(Message{Role: RoleUser, Text: longLine})
			s.History().Append(Message{Role: RoleAssistant, Text: longLine})
		}
		_ = s.ForceCompact(context.Background())

		res, _ := s.RunLoopRefine(context.Background(), "修复订单折扣并验证测试通过", LoopRefineConfig{MaxRounds: 2})
		return res, ledger.TaskSummary(taskID)
	}

	makeMain := func(prov, model string) *roleMockModel {
		return &roleMockModel{
			provider: prov, model: model,
			handler: func(call int, req ModelRequest) []ModelDelta {
				switch call {
				case 1:
					return []ModelDelta{
						{ToolIndex: 0, ToolID: "t1", ToolName: "Task", ToolArgs: `{"description":"locate discount code"}`},
						{HasUsage: true, UsageIn: 8000, UsageOut: 600, CacheRead: 4000},
						{Stop: "tool_calls"},
					}
				case 2:
					return []ModelDelta{
						{ToolIndex: 0, ToolID: "e1", ToolName: "Edit", ToolArgs: `{"path":"order.go","old_string":"a","new_string":"b"}`},
						{ToolIndex: 1, ToolID: "b1", ToolName: "Bash", ToolArgs: `{"command":"go test ./..."}`},
						{HasUsage: true, UsageIn: 9000, UsageOut: 1200, CacheRead: 4000},
						{Stop: "tool_calls"},
					}
				default:
					return []ModelDelta{
						{Text: "已完成折扣修复并通过 go test ./... 验证。"},
						{HasUsage: true, UsageIn: 6000, UsageOut: 800, CacheRead: 3000},
						{Stop: "stop"},
					}
				}
			},
		}
	}
	makeExplore := func(prov, model string) *roleMockModel {
		return &roleMockModel{
			provider: prov, model: model,
			handler: func(call int, req ModelRequest) []ModelDelta {
				return []ModelDelta{
					{Text: "## Answer\n折扣逻辑在 order.go:42。"},
					{HasUsage: true, UsageIn: 4000, UsageOut: 300},
					{Stop: "stop"},
				}
			},
		}
	}
	makeSum := func(prov, model string) *roleMockModel {
		return &roleMockModel{
			provider: prov, model: model,
			handler: func(call int, req ModelRequest) []ModelDelta {
				return []ModelDelta{
					{Text: "## Goal\n修复订单折扣。"},
					{HasUsage: true, UsageIn: 5000, UsageOut: 200},
					{Stop: "stop"},
				}
			},
		}
	}
	makeJudge := func(prov, model string) *roleMockModel {
		return &roleMockModel{
			provider: prov, model: model,
			handler: func(call int, req ModelRequest) []ModelDelta {
				return []ModelDelta{
					{Text: "<loop_review>\nverdict: PASS\nsummary: 改动与测试证据完整\ncriteria:\n- R1: PASS\n</loop_review>"},
					{HasUsage: true, UsageIn: 2000, UsageOut: 150},
					{Stop: "stop"},
				}
			},
		}
	}

	// 组合 A：全单模型（昂贵强模型）
	resA, sumA := runScenario(t, "task-single",
		makeMain("premium", "pro-model"),
		makeExplore("premium", "pro-model"),
		makeSum("premium", "pro-model"),
		makeJudge("premium", "pro-model"),
		"high",
	)
	// 组合 B：Flash 主写 + 独立强模型 Judge
	judgeB := makeJudge("premium", "pro-model")
	resB, sumB := runScenario(t, "task-flash-judge",
		makeMain("fast", "flash-model"),
		makeExplore("fast", "flash-model"),
		makeSum("fast", "flash-model"),
		judgeB,
		"high",
	)
	// 组合 C：Flash 主写 + 廉价 Explore/Summarizer + 独立强模型 Judge
	exploreC := makeExplore("cheap", "mini-model")
	sumC := makeSum("cheap", "mini-model")
	judgeC := makeJudge("premium", "pro-model")
	resC, sumCReport := runScenario(t, "task-full-roles",
		makeMain("fast", "flash-model"),
		exploreC,
		sumC,
		judgeC,
		"high",
	)

	if resA.VerifyStatus != VerifyPass || resB.VerifyStatus != VerifyPass || resC.VerifyStatus != VerifyPass {
		t.Fatalf("三组验收都应 PASS: A=%q B=%q C=%q", resA.VerifyStatus, resB.VerifyStatus, resC.VerifyStatus)
	}
	// 核实 4 个角色阶段均进入统一账本
	for _, stage := range []ModelRole{RoleMain, RoleExplore, RoleSummarizer, RoleJudge} {
		if sumCReport.ByStage[stage].Calls == 0 {
			t.Fatalf("组合 C 缺少角色阶段 %q 的用量记录: %+v", stage, sumCReport.ByStage)
		}
	}
	// 核实 Judge 收到独立推理强度 high
	if len(judgeB.reqs) != 1 || judgeB.reqs[0].ReasoningEffort != "high" {
		t.Fatalf("Judge 应透传独立推理强度 high，实得 %+v", judgeB.reqs)
	}
	// 核实同等验收下，角色化低成本搭配总费用显著低于纯强模型单打
	if !(sumCReport.ActualCostUSD < sumB.ActualCostUSD && sumB.ActualCostUSD < sumA.ActualCostUSD) {
		t.Fatalf("期望成本 C < B < A，实得 A=$%.6f B=$%.6f C=$%.6f",
			sumA.ActualCostUSD, sumB.ActualCostUSD, sumCReport.ActualCostUSD)
	}
	if sumCReport.CacheReadTokens == 0 {
		t.Fatalf("账本应保留缓存命中 token 统计，实得 0")
	}

	// 验证基础设施错误（infra）与模型能力失败（model）严格分栏统计
	errLedger := NewUsageLedger()
	errLedger.Record(UsageRecord{
		TaskID: "t-err", Stage: RoleMain, Provider: "fast", Model: "flash-model",
		UsageStatus: UsageUnknown, ErrorClass: ClassifyError(errors.New("provider HTTP 503: overloaded")),
	}, ModelPricing{})
	errLedger.Record(UsageRecord{
		TaskID: "t-err", Stage: RoleJudge, Provider: "premium", Model: "pro-model",
		InputTokens: 500, OutputTokens: 100, UsageStatus: UsageKnown,
		ErrorClass: ClassifyError(errors.New("审稿输出缺少必需结构块")),
	}, pricingTable["premium/pro-model"])
	errSum := errLedger.TaskSummary("t-err")
	if errSum.InfraErrors != 1 || errSum.ModelFailures != 1 {
		t.Fatalf("期望 InfraErrors=1 ModelFailures=1，实得 %+v", errSum)
	}
}

// TestPhase3_ModelSwitchNeverRecalculatesHistoricalCost 验证：
// 切换模型/供应商后，历史记录按旧模型费率冻结，绝不以新单价重算旧用量。
func TestPhase3_ModelSwitchNeverRecalculatesHistoricalCost(t *testing.T) {
	ledger := NewUsageLedger()
	cheapPrice := ModelPricing{InputPerMillion: 0.10, OutputPerMillion: 0.40, Known: true}
	expensivePrice := ModelPricing{InputPerMillion: 10.0, OutputPerMillion: 30.0, Known: true}

	// 第 1 次用便宜模型：100,000 in ($0.01) + 50,000 out ($0.02) = $0.03
	ledger.Record(UsageRecord{
		TaskID: "t1", Stage: RoleMain, Provider: "cheap", Model: "flash",
		InputTokens: 100000, OutputTokens: 50000, UsageStatus: UsageKnown,
	}, cheapPrice)

	// 切换为昂贵模型：10,000 in ($0.10) + 5,000 out ($0.15) = $0.25
	ledger.Record(UsageRecord{
		TaskID: "t1", Stage: RoleMain, Provider: "expensive", Model: "pro",
		InputTokens: 10000, OutputTokens: 5000, UsageStatus: UsageKnown,
	}, expensivePrice)

	sum := ledger.TaskSummary("t1")
	want := 0.03 + 0.25
	if math.Abs(sum.ActualCostUSD-want) > 1e-9 {
		t.Fatalf("切换模型后总成本应为 $%.6f（旧费率冻结 + 新费率），实得 $%.6f", want, sum.ActualCostUSD)
	}
	recs := ledger.Records()
	if math.Abs(recs[0].ActualCostUSD-0.03) > 1e-9 {
		t.Fatalf("历史第一笔费用被污染: $%.6f", recs[0].ActualCostUSD)
	}
}

// TestPhase3_MissingUsageUnknownPricingAndCacheBilling 验证：
// 缺失用量标 unknown、未知费率标 CostKnown=false、实际与估算严格分开、缓存命中按缓存单价计费。
func TestPhase3_MissingUsageUnknownPricingAndCacheBilling(t *testing.T) {
	ledger := NewUsageLedger()
	p := ModelPricing{InputPerMillion: 2.0, OutputPerMillion: 8.0, CacheReadPerMillion: 0.5, Known: true}

	// 1. 缺失用量 → UsageUnknown, CostKnown=false
	r1 := ledger.Record(UsageRecord{TaskID: "t2", Stage: RoleMain, Provider: "p1", Model: "m1", UsageStatus: UsageUnknown}, p)
	if r1.CostKnown || r1.ActualCostUSD != 0 {
		t.Fatalf("缺失用量不得记作已知费用: %+v", r1)
	}

	// 2. 真实用量但供应商未配费率 → CostKnown=false
	r2 := ledger.Record(UsageRecord{
		TaskID: "t2", Stage: RoleMain, Provider: "unpriced", Model: "m2",
		InputTokens: 10000, OutputTokens: 2000, UsageStatus: UsageKnown,
	}, ModelPricing{Known: false})
	if r2.CostKnown || r2.ActualCostUSD != 0 {
		t.Fatalf("未配费率供应商不得假设费用: %+v", r2)
	}

	// 3. 估算用量与实际费用严格分开
	r3 := ledger.Record(UsageRecord{
		TaskID: "t2", Stage: RoleSummarizer, Provider: "p1", Model: "m1",
		InputTokens: 1000000, OutputTokens: 0, UsageStatus: UsageEstimated,
	}, p)
	if r3.CostKnown || r3.ActualCostUSD != 0 || math.Abs(r3.EstimatedCostUSD-2.0) > 1e-9 {
		t.Fatalf("估算用量应仅计入 EstimatedCostUSD，不混入 ActualCostUSD: %+v", r3)
	}

	// 4. 缓存命中计费：1,000,000 总输入含 800,000 缓存命中 → 200k*$2/M ($0.40) + 800k*$0.5/M ($0.40) + 100k*$8/M ($0.80) = $1.60
	r4 := ledger.Record(UsageRecord{
		TaskID: "t2", Stage: RoleMain, Provider: "p1", Model: "m1",
		InputTokens: 1000000, CacheReadTokens: 800000, OutputTokens: 100000, UsageStatus: UsageKnown,
	}, p)
	if !r4.CostKnown || math.Abs(r4.ActualCostUSD-1.60) > 1e-9 {
		t.Fatalf("缓存命中计费期望 $1.60，实得 %+v", r4)
	}

	sum := ledger.TaskSummary("t2")
	if sum.UnknownUsageCalls != 1 || sum.UnknownCostCalls != 3 {
		t.Fatalf("未知用量/未知费用计数不符: %+v", sum)
	}
	if _, err := ledger.MarshalJSON(); err != nil {
		t.Fatalf("MarshalJSON 失败: %v", err)
	}
	var _ = json.Marshal
}
