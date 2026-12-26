package core

import (
	"fmt"
	"sync"
)

// UnknownBudgetPolicy 控制当配置了 Budget > 0 但模型调用出现未知费率或未知用量时的预算策略。
type UnknownBudgetPolicy string

const (
	// UnknownBudgetWarn（默认）：记录未知用量/未知费率次数并标 BudgetUncertain=true，
	// 若费率已知则按保守估算费用计入预算上限（绝不静默当零），并在报表与提示中明确标注不确定性。
	UnknownBudgetWarn UnknownBudgetPolicy = "warn"
	// UnknownBudgetStrict：严格预算模式，一旦在预算启用期间遇到未知费率或未知用量调用，
	// 立即将预算视为超限（Exceeded=true），阻止发起下一次模型请求。
	UnknownBudgetStrict UnknownBudgetPolicy = "strict"
)

// CostTracker 累计全角色 token 用量与按调用冻结的美元成本，并与 UsageLedger 保持同一事实来源（docs/02 §4 T5 & V113-P1-02）。
//
// Budget <= 0 时默认不限制；并发安全（主会话与 Explore 子代理可安全共享同一个实例）。
type CostTracker struct {
	mu sync.RWMutex

	// InputPerMillion / OutputPerMillion 是未配置 PricingFor 时的兜底单价（美元 / 百万 token）。
	InputPerMillion  float64
	OutputPerMillion float64
	// Budget 是任务级美元上限；<=0 表示不限制。
	Budget float64
	// UnknownPolicy 控制预算启用期间遇到未知费率/未知用量时的处理策略（空默认 UnknownBudgetWarn）。
	UnknownPolicy UnknownBudgetPolicy

	totalIn           int
	totalOut          int
	legacyIn          int     // 仅由旧接口 Add() 累加，避免与 RecordUsage 重复计费
	legacyOut         int     // 同上
	priorSpentUSD     float64 // 检查点恢复时继承的既有已消费金额（阶段四，防止重启丢失预算）
	frozenCostUSD     float64 // 通过 RecordUsage 按调用当次独立费率冻结的已确认美元金额
	estimatedCostUSD  float64 // 用量缺失但费率已知时的保守估算金额（与已确认金额分栏，但纳入预算保护）
	unknownUsageCalls int
	unknownCostCalls  int
	overrunRiskCount  int
	seenCalls         map[string]struct{} // 按 CallID 去重，防止重试/恢复路径双计
}

// Add 兼容旧接口：按 CostTracker 兜底单价累加一次用量，返回是否已超预算。
func (c *CostTracker) Add(in, out int) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	c.totalIn += in
	c.totalOut += out
	c.legacyIn += in
	c.legacyOut += out
	exceeded := c.exceededLocked()
	c.mu.Unlock()
	return exceeded
}

// RecordUsage 将 UsageLedger 已冻结费率的单次模型调用提交到预算控制器（单一事实来源，按 CallID 去重）。
func (c *CostTracker) RecordUsage(rec UsageRecord) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if rec.CallID != "" {
		if c.seenCalls == nil {
			c.seenCalls = map[string]struct{}{}
		}
		if _, dup := c.seenCalls[rec.CallID]; dup {
			return c.exceededLocked()
		}
		c.seenCalls[rec.CallID] = struct{}{}
	}
	c.totalIn += rec.InputTokens
	c.totalOut += rec.OutputTokens
	if rec.CostKnown {
		c.frozenCostUSD += rec.ActualCostUSD
	} else {
		c.unknownCostCalls++
		if rec.EstimatedCostUSD > 0 {
			c.estimatedCostUSD += rec.EstimatedCostUSD
		}
	}
	if rec.UsageStatus == UsageUnknown {
		c.unknownUsageCalls++
	}
	return c.exceededLocked()
}

// NoteOverrunRisk 在供应商只能在调用结束后返回实际 usage、但请求前估算已有超额风险时记账标注。
func (c *CostTracker) NoteOverrunRisk(estNextUSD float64) bool {
	if c == nil || c.Budget <= 0 || estNextUSD <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.effectiveCostLocked()+estNextUSD > c.Budget {
		c.overrunRiskCount++
		return true
	}
	return false
}

// RestoreSpent 在任务从检查点恢复时还原既往已消费金额与 token（防止重启重置预算，阶段四）。
func (c *CostTracker) RestoreSpent(spentUSD float64, inTok, outTok int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if spentUSD > 0 {
		c.priorSpentUSD = spentUSD
	}
	if inTok > 0 {
		c.totalIn = inTok
	}
	if outTok > 0 {
		c.totalOut = outTok
	}
}

func (c *CostTracker) costLocked() float64 {
	return c.priorSpentUSD +
		c.frozenCostUSD +
		float64(c.legacyIn)/1e6*c.InputPerMillion +
		float64(c.legacyOut)/1e6*c.OutputPerMillion
}

func (c *CostTracker) effectiveCostLocked() float64 {
	return c.costLocked() + c.estimatedCostUSD
}

func (c *CostTracker) exceededLocked() bool {
	if c.Budget <= 0 {
		return false
	}
	if c.UnknownPolicy == UnknownBudgetStrict && (c.unknownCostCalls > 0 || c.unknownUsageCalls > 0) {
		return true
	}
	return c.effectiveCostLocked() >= c.Budget
}

// Cost 返回累计已确认成本（美元，与 UsageLedger ActualCostUSD 同口径）。
func (c *CostTracker) Cost() float64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.costLocked()
}

// EstimatedCost 返回因供应商未返回用量而按费率保守估算的成本（美元）。
func (c *CostTracker) EstimatedCost() float64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.estimatedCostUSD
}

// EffectiveCost 返回用于预算控制的总额（已确认 + 估算）。
func (c *CostTracker) EffectiveCost() float64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.effectiveCostLocked()
}

// Totals 返回累计 token 数。
func (c *CostTracker) Totals() (in, out int) {
	if c == nil {
		return 0, 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.totalIn, c.totalOut
}

// UnknownCalls 返回累计未知用量调用数与未知费率/费用调用数。
func (c *CostTracker) UnknownCalls() (unknownUsage, unknownCost int) {
	if c == nil {
		return 0, 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.unknownUsageCalls, c.unknownCostCalls
}

// OverrunRiskCount 返回调用前估算提示存在单次超额风险的次数。
func (c *CostTracker) OverrunRiskCount() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.overrunRiskCount
}

// BudgetUncertain 报告当前预算消耗中是否存在未知费率或未知用量（不得静默视为零费用）。
func (c *CostTracker) BudgetUncertain() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.unknownCostCalls > 0 || c.unknownUsageCalls > 0
}

// Exceeded 报告是否已达预算上限（含严格模式下的未知费用保护）。
func (c *CostTracker) Exceeded() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.exceededLocked()
}

// StopNote 生成人类可读的预算终止说明，明确列出已确认费用、估算费用与未知调用提示。
func (c *CostTracker) StopNote() string {
	if c == nil {
		return "（已达成本预算上限，停止）"
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.UnknownPolicy == UnknownBudgetStrict && (c.unknownCostCalls > 0 || c.unknownUsageCalls > 0) && c.effectiveCostLocked() < c.Budget {
		return fmt.Sprintf("（成本预算严格模式：存在未知用量(%d)或未知费率(%d)调用，为防止失控消费已停止；已确认 $%.4f / 上限 $%.4f）",
			c.unknownUsageCalls, c.unknownCostCalls, c.costLocked(), c.Budget)
	}
	if c.estimatedCostUSD > 0 || c.unknownCostCalls > 0 || c.unknownUsageCalls > 0 {
		return fmt.Sprintf("（已达成本预算上限 $%.4f：已确认 $%.4f，估算 $%.4f，未知用量 %d / 未知费率 %d，停止）",
			c.Budget, c.costLocked(), c.estimatedCostUSD, c.unknownUsageCalls, c.unknownCostCalls)
	}
	return fmt.Sprintf("（已达成本预算上限 $%.4f：已确认 $%.4f，停止）", c.Budget, c.costLocked())
}

// EstimateRequestCostUSD 估算即将发出的模型请求的最低输入费用（美元），用于调用前超额风险评估。
func EstimateRequestCostUSD(req ModelRequest, pricing ModelPricing) (estIn int, estUSD float64, known bool) {
	estIn = tokensOf(req.Messages) + estimateText(req.System)
	if estIn <= 0 || !pricing.Known {
		return estIn, 0, false
	}
	usd, ok := pricing.ComputeCost(estIn, 0, 0)
	return estIn, usd, ok
}
