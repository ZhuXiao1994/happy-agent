package core

import (
	"fmt"
	"sort"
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

// BudgetSnapshot 是可跨重启耐久化的任务预算控制器状态快照（V113.1-C & V113.2）。
type BudgetSnapshot struct {
	BudgetUSD             float64             `json:"budget_usd,omitempty"`
	SpentUSD              float64             `json:"spent_usd,omitempty"`
	EstimatedSpentUSD     float64             `json:"estimated_spent_usd,omitempty"`
	UnknownUsageCalls     int                 `json:"unknown_usage_calls,omitempty"`
	UnknownCostCalls      int                 `json:"unknown_cost_calls,omitempty"`
	UnknownPolicy         UnknownBudgetPolicy `json:"unknown_policy,omitempty"`
	CallIDs               []string            `json:"call_ids,omitempty"`
	BudgetUncertain       bool                `json:"budget_uncertain,omitempty"`
	BudgetUncertainReason string              `json:"budget_uncertain_reason,omitempty"`
}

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

	taskID                string // 绑定的任务 ID，防止连续任务误共享累计花费
	totalIn               int
	totalOut              int
	legacyIn              int     // 仅由旧接口 Add() 累加，避免与 RecordUsage 重复计费
	legacyOut             int     // 同上
	priorSpentUSD         float64 // 检查点恢复时继承的既有已消费金额（阶段四，防止重启丢失预算）
	priorEstimatedUSD     float64 // 检查点恢复时继承的既有估算消费金额
	priorUnknownUsage     int     // 检查点恢复时继承的既有未知用量调用数
	priorUnknownCost      int     // 检查点恢复时继承的既有未知费率调用数
	frozenCostUSD         float64 // 通过 RecordUsage 按调用当次独立费率冻结的已确认美元金额
	estimatedCostUSD      float64 // 用量缺失但费率已知时的保守估算金额（与已确认金额分栏，但纳入预算保护）
	unknownUsageCalls     int
	unknownCostCalls      int
	overrunRiskCount      int
	budgetUncertain       bool
	budgetUncertainReason string
	seenCalls             map[string]struct{} // 按 CallID 去重，防止重试/恢复路径双计
}

// BindTaskID 绑定当前预算控制器归属的任务 ID。
func (c *CostTracker) BindTaskID(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.taskID = id
	c.mu.Unlock()
}

// TaskID 返回当前预算控制器归属的任务 ID。
func (c *CostTracker) TaskID() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.taskID
}

// ClonePolicy 基于当前兜底单价创建一个全新的任务级预算控制器（不携带旧任务花费）。
func (c *CostTracker) ClonePolicy(budget float64, policy UnknownBudgetPolicy) *CostTracker {
	if c == nil {
		return &CostTracker{Budget: budget, UnknownPolicy: policy}
	}
	c.mu.RLock()
	inM, outM := c.InputPerMillion, c.OutputPerMillion
	c.mu.RUnlock()
	return &CostTracker{
		InputPerMillion:  inM,
		OutputPerMillion: outM,
		Budget:           budget,
		UnknownPolicy:    policy,
	}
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

// Snapshot 返回当前预算控制器的完整可持久化快照。
func (c *CostTracker) Snapshot() BudgetSnapshot {
	if c == nil {
		return BudgetSnapshot{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var ids []string
	if len(c.seenCalls) > 0 {
		ids = make([]string, 0, len(c.seenCalls))
		for id := range c.seenCalls {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}
	return BudgetSnapshot{
		BudgetUSD:             c.Budget,
		SpentUSD:              c.costLocked(),
		EstimatedSpentUSD:     c.estimatedCostLocked(),
		UnknownUsageCalls:     c.priorUnknownUsage + c.unknownUsageCalls,
		UnknownCostCalls:      c.priorUnknownCost + c.unknownCostCalls,
		UnknownPolicy:         c.UnknownPolicy,
		CallIDs:               ids,
		BudgetUncertain:       c.budgetUncertain,
		BudgetUncertainReason: c.budgetUncertainReason,
	}
}

// RestoreBudgetState 在恢复检查点时幂等对账既往花费、估算费用、未知调用计数与 CallID 集合，
// 同一 liveSession 重复恢复绝不双计，跨进程重启也不会丢失任何已消费或未知风险计数。
func (c *CostTracker) RestoreBudgetState(snap BudgetSnapshot) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	allPresent := len(snap.CallIDs) > 0
	for _, id := range snap.CallIDs {
		if id == "" {
			continue
		}
		if _, ok := c.seenCalls[id]; !ok {
			allPresent = false
			break
		}
	}
	if !allPresent {
		liveCost := c.frozenCostUSD +
			float64(c.legacyIn)/1e6*c.InputPerMillion +
			float64(c.legacyOut)/1e6*c.OutputPerMillion
		if needed := snap.SpentUSD - liveCost; needed > c.priorSpentUSD {
			c.priorSpentUSD = needed
		}
		if needed := snap.EstimatedSpentUSD - c.estimatedCostUSD; needed > c.priorEstimatedUSD {
			c.priorEstimatedUSD = needed
		}
		if needed := snap.UnknownUsageCalls - c.unknownUsageCalls; needed > c.priorUnknownUsage {
			c.priorUnknownUsage = needed
		}
		if needed := snap.UnknownCostCalls - c.unknownCostCalls; needed > c.priorUnknownCost {
			c.priorUnknownCost = needed
		}
	}
	if len(snap.CallIDs) > 0 {
		if c.seenCalls == nil {
			c.seenCalls = make(map[string]struct{}, len(snap.CallIDs))
		}
		for _, id := range snap.CallIDs {
			if id != "" {
				c.seenCalls[id] = struct{}{}
			}
		}
	}
	if snap.BudgetUncertain {
		c.budgetUncertain = true
		if c.budgetUncertainReason == "" {
			c.budgetUncertainReason = snap.BudgetUncertainReason
		}
	}
}

// MarkBudgetUncertain 标记当前任务预算存在不确定性（如账单读写失败或未收敛崩溃），
// 严格模式（UnknownBudgetStrict）下将立即阻断后续模型请求。
func (c *CostTracker) MarkBudgetUncertain(reason string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.budgetUncertain = true
	if reason != "" {
		if c.budgetUncertainReason == "" {
			c.budgetUncertainReason = reason
		} else if !containsSubstring(c.budgetUncertainReason, reason) {
			c.budgetUncertainReason += "；" + reason
		}
	}
}

func containsSubstring(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// BudgetUncertainReason 返回预算不确定原因（若存在）。
func (c *CostTracker) BudgetUncertainReason() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.budgetUncertainReason
}

func legacyUsageRecordKey(r UsageRecord) string {
	return fmt.Sprintf("legacy:%s|%s|%s|%s|%s|%d|%d|%d|%.10f|%.10f|%s|%v|%d",
		r.TaskID, r.SessionID, r.Stage, r.Provider, r.Model,
		r.InputTokens, r.OutputTokens, r.CacheReadTokens,
		r.ActualCostUSD, r.EstimatedCostUSD, r.UsageStatus, r.CostKnown,
		r.RecordedAt.UnixNano())
}

// ReconcileUsageRecords 将外部恢复的任务级用量记录（UsageLedger + 持久化 billing）
// 与当前检查点预算状态对账（V113.2 P1）：
//   - 严格按 TaskID（以及非空时的 SessionID）过滤，绝不用整个 session/month 消费误判本任务；
//   - 有 CallID 的记录严格按 CallID 去重，仅补记检查点尚未包含的新调用；
//   - 无 CallID 的旧 schema 记录按内容指纹去重后与当前基线保守取差额补足，防止双计或漏计。
func (c *CostTracker) ReconcileUsageRecords(taskID, sessionID string, records []UsageRecord) int {
	if c == nil || taskID == "" || len(records) == 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seenCalls == nil {
		c.seenCalls = map[string]struct{}{}
	}
	newCalls := 0
	var legacyActual, legacyEst float64
	var legacyUnknownUsage, legacyUnknownCost int
	var legacyIn, legacyOut int
	hasNewLegacy := false

	for _, r := range records {
		if r.TaskID != taskID {
			continue
		}
		if sessionID != "" && r.SessionID != "" && r.SessionID != sessionID {
			continue
		}
		if r.CallID != "" {
			if _, dup := c.seenCalls[r.CallID]; dup {
				continue
			}
			c.seenCalls[r.CallID] = struct{}{}
			c.totalIn += r.InputTokens
			c.totalOut += r.OutputTokens
			if r.CostKnown {
				c.frozenCostUSD += r.ActualCostUSD
			} else {
				c.unknownCostCalls++
				if r.EstimatedCostUSD > 0 {
					c.estimatedCostUSD += r.EstimatedCostUSD
				}
			}
			if r.UsageStatus == UsageUnknown {
				c.unknownUsageCalls++
			}
			newCalls++
			continue
		}
		lk := legacyUsageRecordKey(r)
		if _, dup := c.seenCalls[lk]; dup {
			continue
		}
		c.seenCalls[lk] = struct{}{}
		hasNewLegacy = true
		legacyIn += r.InputTokens
		legacyOut += r.OutputTokens
		if r.CostKnown {
			legacyActual += r.ActualCostUSD
		} else {
			legacyUnknownCost++
			if r.EstimatedCostUSD > 0 {
				legacyEst += r.EstimatedCostUSD
			}
		}
		if r.UsageStatus == UsageUnknown {
			legacyUnknownUsage++
		}
		newCalls++
	}

	if hasNewLegacy {
		curActual := c.costLocked()
		if legacyActual > curActual {
			c.priorSpentUSD += legacyActual - curActual
		}
		curEst := c.estimatedCostLocked()
		if legacyEst > curEst {
			c.priorEstimatedUSD += legacyEst - curEst
		}
		curUU, curUC := c.totalUnknownLocked()
		if legacyUnknownUsage > curUU {
			c.priorUnknownUsage += legacyUnknownUsage - curUU
		}
		if legacyUnknownCost > curUC {
			c.priorUnknownCost += legacyUnknownCost - curUC
		}
		c.totalIn += legacyIn
		c.totalOut += legacyOut
	}
	return newCalls
}

func (c *CostTracker) costLocked() float64 {
	return c.priorSpentUSD +
		c.frozenCostUSD +
		float64(c.legacyIn)/1e6*c.InputPerMillion +
		float64(c.legacyOut)/1e6*c.OutputPerMillion
}

func (c *CostTracker) estimatedCostLocked() float64 {
	return c.priorEstimatedUSD + c.estimatedCostUSD
}

func (c *CostTracker) effectiveCostLocked() float64 {
	return c.costLocked() + c.estimatedCostLocked()
}

func (c *CostTracker) totalUnknownLocked() (unknownUsage, unknownCost int) {
	return c.priorUnknownUsage + c.unknownUsageCalls, c.priorUnknownCost + c.unknownCostCalls
}

func (c *CostTracker) exceededLocked() bool {
	if c.Budget <= 0 {
		return false
	}
	uu, uc := c.totalUnknownLocked()
	if c.UnknownPolicy == UnknownBudgetStrict && (uc > 0 || uu > 0 || c.budgetUncertain) {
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
	return c.estimatedCostLocked()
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
	return c.totalUnknownLocked()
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

// BudgetUncertain 报告当前预算消耗中是否存在未知费率、未知用量或账单不确定标记（不得静默视为零费用）。
func (c *CostTracker) BudgetUncertain() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	uu, uc := c.totalUnknownLocked()
	return uc > 0 || uu > 0 || c.budgetUncertain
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
	uu, uc := c.totalUnknownLocked()
	est := c.estimatedCostLocked()
	if c.UnknownPolicy == UnknownBudgetStrict && (uc > 0 || uu > 0 || c.budgetUncertain) && c.effectiveCostLocked() < c.Budget {
		extra := ""
		if c.budgetUncertainReason != "" {
			extra = "，原因: " + c.budgetUncertainReason
		}
		return fmt.Sprintf("（成本预算严格模式：存在未知用量(%d)、未知费率(%d)或预算不确定(%v)状态%s，为防止失控消费已停止；已确认 $%.4f / 上限 $%.4f）",
			uu, uc, c.budgetUncertain, extra, c.costLocked(), c.Budget)
	}
	if est > 0 || uc > 0 || uu > 0 {
		return fmt.Sprintf("（已达成本预算上限 $%.4f：已确认 $%.4f，估算 $%.4f，未知用量 %d / 未知费率 %d，停止）",
			c.Budget, c.costLocked(), est, uu, uc)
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
