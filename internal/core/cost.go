package core

// CostTracker 累计 token 用量并按单价换算成本（docs/02 §4 T5）。
//
// 文档把 T5 标为"可选，默认关闭"：Budget 为 0 时不限制。
// 单价由外部注入（不同 provider/模型差异很大），core 不关心具体价格。
type CostTracker struct {
	// InputPerMillion / OutputPerMillion 是每百万 token 的美元单价。
	InputPerMillion  float64
	OutputPerMillion float64
	// Budget 是美元上限；<=0 表示不限制。
	Budget float64

	totalIn       int
	totalOut      int
	priorSpentUSD float64 // 检查点恢复时继承的既有已消费金额（阶段四，防止重启丢失预算）
}

// Add 累加一次用量，返回是否已超预算。
func (c *CostTracker) Add(in, out int) bool {
	c.totalIn += in
	c.totalOut += out
	if c.Budget <= 0 {
		return false
	}
	return c.Cost() >= c.Budget
}

// RestoreSpent 在任务从检查点恢复时还原既往已消费金额与 token（防止重启重置预算，阶段四）。
func (c *CostTracker) RestoreSpent(spentUSD float64, inTok, outTok int) {
	if c == nil {
		return
	}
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

// Cost 返回累计成本（美元）。
func (c *CostTracker) Cost() float64 {
	return c.priorSpentUSD +
		float64(c.totalIn)/1e6*c.InputPerMillion +
		float64(c.totalOut)/1e6*c.OutputPerMillion
}

// Totals 返回累计 token 数。
func (c *CostTracker) Totals() (in, out int) { return c.totalIn, c.totalOut }

// Exceeded 报告是否已超预算。
func (c *CostTracker) Exceeded() bool {
	if c.Budget <= 0 {
		return false
	}
	return c.Cost() >= c.Budget
}
