package core

// 本文件是上下文压缩（compaction）的**编排层**，从 loop.go 拆出以控制单文件行数
// （docs/01 规定 loop.go < 500 行）。
//
// 与 compact.go 的分工：
//   - compact.go  —— 压缩的**机制**（Compactor、MicroCompact、Sanitize、tokensOf 等纯函数）；
//   - 本文件      —— 压缩的**编排**（ensureBudget 请求前自动压缩、ForceCompact 手动压缩、
//                    摘要路由 summaryModel、摘要"必须更小"的校验 trySummarize 等），
//                    都是 *Session 的方法。

import (
	"context"
	"fmt"
)

// ensureBudget 在请求前做上下文压缩（docs/04 §3.1）。
//
// 触发仍由 NeedsCompact 判断（到 80% 才进）——阈值策略不变。
// 进来之后按 DSH 的结构处理"压得对"：
//   - 保留尾部按 token 预算（budget × RetainRatio），而非按轮数；
//   - 切分边界保证 tool 配对平衡，不靠事后 Sanitize 丢消息；
//   - 压缩目标是"降到阈值以下即止"，用 CompactionRetries 迭代，而非固定砍到 60%；
//   - 摘要必须真的更小，否则放弃（防越压越大）；
//   - 摘要失败时尝试再裁狠一点重试一次。
//
// 返回发往模型的消息列表。
//
// 预算过小时**不压缩**：宁可超预算让 provider 报错，也不要静默破坏上下文。
const minUsefulBudget = 4000

func (s *Session) ensureBudget(ctx context.Context) ([]Message, bool) {
	msgs := s.history.Snapshot()
	if s.cfg.ContextBudget <= 0 {
		return msgs, false
	}
	if s.cfg.ContextBudget < minUsefulBudget {
		return msgs, false
	}
	if !s.compactor.NeedsCompact(msgs, s.cfg.ContextBudget) {
		return msgs, false
	}
	before := tokensOf(msgs)
	// 阈值线就是"压到这里以下即可"的目标（不再固定砍到 60%）。
	threshold := int(float64(s.cfg.ContextBudget) * 0.80)
	if threshold <= 0 {
		threshold = 1
	}
	retain := s.retainTokens()

	changed := false
	// 迭代压缩：每轮先免费裁剪，再（必要时）摘要，然后重新计量。
	retries := s.cfg.CompactionRetries
	if retries <= 0 {
		retries = 1
	}
	for attempt := 0; attempt <= retries; attempt++ {
		// 第一级：MicroCompact（不花钱）。目标 = 阈值线；保留尾部按 token 预算。
		if compacted, c := s.compactor.MicroCompact(s.history.Snapshot(), threshold, retain); c {
			compacted = Sanitize(compacted)
			s.history.ReplaceAll(compacted)
			changed = true
		}
		// 已降到阈值以下 → 停。
		if tokensOf(s.history.Snapshot()) < threshold {
			break
		}
		// 第二级：仍超阈值则做模型摘要（付费）。若配置了摘要路由/摘要模型。
		if s.summaryModel() != nil {
			sum, sumChanged := s.compactWithSummaryChecked(ctx, retain)
			if sumChanged {
				s.emit(compactedEvent(s.turn, sum))
				changed = true
			}
			if tokensOf(s.history.Snapshot()) < threshold {
				break
			}
			// 摘要失败或不够小：把保留预算调小（压得更狠）再试一轮。
			if retain > 2 {
				retain = retain / 2
			}
		} else {
			// 无摘要模型，纯裁剪也只能到此为止。
			break
		}
	}

	after := tokensOf(s.history.Snapshot())
	if changed {
		s.injectEvidenceAnchor(before)
		after = tokensOf(s.history.Snapshot())
		s.Ledger().UpdateCheckpoint("compacted", 0, 0, s.cost, "")
		// 注意：这是"上下文从 before 压到 after"，不是 API 用量。
		s.emit(compactedEvent(s.turn, fmt.Sprintf("上下文已压缩：%d → %d token", before, after)))
	}
	return s.history.Snapshot(), changed
}

// retainTokens 返回保留尾部的 token 预算（相对可用预算）。
func (s *Session) retainTokens() int {
	ratio := s.compactor.RetainRatio
	if ratio <= 0 {
		return 0 // 退化为按轮数
	}
	return int(float64(s.cfg.ContextBudget) * ratio)
}

// summaryModel 解析当前应使用的摘要模型：优先动态路由 SummarizerFor，其次固定 Summarizer。
func (s *Session) summaryModel() *Summarizer {
	if s.cfg.SummarizerFor != nil {
		if sm := s.cfg.SummarizerFor(); sm != nil && sm.Model != nil {
			return sm
		}
	}
	if s.cfg.Summarizer != nil && s.cfg.Summarizer.Model != nil {
		return s.cfg.Summarizer
	}
	return nil
}

// CompactResult 是手动 /compact 的执行结果。
type CompactResult struct {
	// Before / After 是压缩前后的历史 token 估算量。
	Before, After int
	// Changed 表示是否真的发生了压缩（历史太短或已无可压内容时为 false）。
	Changed bool
	// Summarized 表示是否走了模型摘要（第二级），false 表示只做了无损裁剪。
	Summarized bool
	// SummaryUsage 是本次压缩期间摘要模型实际确认消耗的 token（含重试与被丢弃摘要）。
	SummaryUsage Usage
	// SummaryUsageKnown 为 true 表示供应商返回了真实 usage；false 表示未知（不静默当零）。
	SummaryUsageKnown bool
}

// ForceCompact 手动触发一次上下文压缩（/compact 命令用）。
//
// 与 ensureBudget 的区别：它不看"是否到 80% 阈值"，只要调用就一定尝试压缩。
// 策略同 DSH 的 compactNow：保留预算按 token（默认 = 预算 × RetainRatio），
// 先免费裁剪，仍超则摘要；摘要必须更小，否则放弃。手动压缩通常"嫌太长"，
// 因此当历史较大时把保留预算再调小一档，下手略狠。
func (s *Session) ForceCompact(ctx context.Context) CompactResult {
	msgs := s.history.Snapshot()
	before := tokensOf(msgs)
	res := CompactResult{Before: before, After: before}

	// 手动压缩目标：砍到一半左右（下限 minUsefulBudget，避免压得太碎丢任务意图）。
	target := before / 2
	if target < minUsefulBudget {
		target = minUsefulBudget
	}
	if before <= target {
		return res
	}
	retain := s.retainTokens()

	// 迭代：裁剪 + 摘要，直到 <= target 或用尽重试。
	retries := s.cfg.CompactionRetries
	if retries <= 0 {
		retries = 1
	}
	for attempt := 0; attempt <= retries; attempt++ {
		if compacted, c := s.compactor.MicroCompact(s.history.Snapshot(), target, retain); c {
			compacted = Sanitize(compacted)
			s.history.ReplaceAll(compacted)
			res.Changed = true
		}
		if tokensOf(s.history.Snapshot()) <= target {
			break
		}
		if s.summaryModel() != nil {
			sum, sumChanged := s.compactWithSummaryChecked(ctx, retain)
			if sumChanged {
				res.Summarized = true
				res.Changed = true
				s.emit(compactedEvent(s.turn, sum))
			}
			if tokensOf(s.history.Snapshot()) <= target {
				break
			}
			if retain > 2 {
				retain = retain / 2
			}
		} else {
			break
		}
	}

	if res.Changed {
		s.injectEvidenceAnchor(before)
		s.Ledger().UpdateCheckpoint("compacted", 0, 0, s.cost, "")
	}
	res.After = tokensOf(s.history.Snapshot())
	inTok, outTok, known := s.drainCompactUsage()
	res.SummaryUsage = Usage{InputTokens: inTok, OutputTokens: outTok}
	res.SummaryUsageKnown = known
	if res.Changed {
		s.emit(compactedEvent(s.turn, fmt.Sprintf("上下文已压缩：%d → %d token", before, res.After)))
	}
	return res
}

// injectEvidenceAnchor 在压缩后的历史顶部维护唯一的 <task_evidence> 证据锚点（阶段二）。
// 摘要不作为已验证证据的唯一来源：原始 TaskSpec、不可变约束、文件版本与验证结果独立锚定，
// 且按预算受控裁剪，避免把压缩后的历史反推回原大小以上。
func (s *Session) injectEvidenceAnchor(beforeTokens int) {
	if !s.Ledger().HasEvidence() {
		return
	}
	briefBytes := 3600
	if s.cfg.ContextBudget > 0 {
		// 证据锚点最多占可用上下文的 ~15%（16K≈9.6KB → 约 3000B，32K/64K → 4000B）
		b := s.cfg.ContextBudget * 60 / 100
		if b < 1400 {
			b = 1400
		}
		if b > 4400 {
			b = 4400
		}
		briefBytes = b
	}
	brief := s.Ledger().RenderBrief(briefBytes)
	if brief == "" {
		return
	}
	cur := s.history.Snapshot()
	updated := UpsertEvidenceAnchor(cur, brief)
	// 若注入完整锚点会使历史比压缩前更大，退回仅保留高优片段（TaskSpec 硬保留）。
	if beforeTokens > 0 && tokensOf(updated) >= beforeTokens {
		brief = s.Ledger().RenderBrief(1400)
		updated = UpsertEvidenceAnchor(cur, brief)
	}
	s.history.ReplaceAll(updated)
}

// UpsertEvidenceAnchor 替换（或插入）位于消息序列顶部的唯一证据锚点消息。
func UpsertEvidenceAnchor(msgs []Message, brief string) []Message {
	filtered := make([]Message, 0, len(msgs)+1)
	for _, m := range msgs {
		if m.Meta.Origin.Kind == "system" && m.Meta.Origin.Form == "evidence" {
			continue
		}
		filtered = append(filtered, m)
	}
	if brief == "" {
		return Sanitize(filtered)
	}
	anchor := Message{
		Role: RoleUser,
		Text: brief,
		Meta: Meta{
			Timestamp: now(),
			Synthetic: true,
			Origin:    Origin{Kind: "system", Form: "evidence"},
		},
	}
	out := make([]Message, 0, len(filtered)+1)
	out = append(out, anchor)
	out = append(out, filtered...)
	return Sanitize(out)
}

// recordSummaryUsage 将摘要模型消耗记入会话事件流与待并入本轮的累计量（P1-04）。
// CostTracker 与 UsageLedger 统一由紧随其后的 recordModelCall 按摘要模型独立费率一次性记账，避免双计。
func (s *Session) recordSummaryUsage(u Usage, known bool) {
	if !known {
		return
	}
	s.pendingCompactKnown = true
	if u.InputTokens == 0 && u.OutputTokens == 0 {
		return
	}
	s.pendingCompactIn += u.InputTokens
	s.pendingCompactOut += u.OutputTokens
	s.emit(usageEventWithCache(s.turn, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens))
}

// drainCompactUsage 取出并清空暂存的摘要模型用量。
func (s *Session) drainCompactUsage() (inTok, outTok int, known bool) {
	inTok, outTok, known = s.pendingCompactIn, s.pendingCompactOut, s.pendingCompactKnown
	s.pendingCompactIn, s.pendingCompactOut, s.pendingCompactKnown = 0, 0, false
	return inTok, outTok, known
}

// compactWithSummaryChecked 做一次摘要压缩，并施加"摘要必须更小"的约束：
// 若"摘要块 + 保留尾部"不比被压掉的 head 更小，就放弃本次摘要（不改历史），
// 返回 changed=false。这是防止"越压越大"的关键检查（参照 DSH region.ts）。
//
// 内部带一次恢复重试：首次摘要失败（返回空/报错）时，把保留预算减半再摘要一次。
func (s *Session) compactWithSummaryChecked(ctx context.Context, retain int) (string, bool) {
	first, firstChanged := s.trySummarize(ctx, retain)
	if firstChanged {
		return first, true
	}
	// 恢复重试：压得更狠（保留更少），给摘要腾出确定性收益空间。
	if retain > 2 {
		if smaller, changed := s.trySummarize(ctx, retain/2); changed {
			return smaller, true
		}
	}
	return "", false
}

// trySummarize 执行一次"切分 → 摘要 → 校验更小 → 替换"。成功且确实更小才改历史。
func (s *Session) trySummarize(ctx context.Context, retain int) (string, bool) {
	if s.cost != nil && s.cost.Exceeded() {
		return "", false
	}
	sm := s.summaryModel()
	if sm == nil {
		return "", false
	}
	msgs := s.history.Snapshot()
	head, tail := SplitForSummaryByTokens(msgs, retain)
	if len(head) == 0 {
		return "", false
	}
	prevSummary := s.lastSummary
	if s.Ledger().HasEvidence() {
		if brief := s.Ledger().RenderBrief(1800); brief != "" {
			if prevSummary != "" {
				prevSummary += "\n\n" + brief
			} else {
				prevSummary = brief
			}
		}
	}
	estIn := tokensOf(head) + estimateText(prevSummary)
	pricing := s.resolvePricing(providerNameOf(sm.Model), sm.Model.Name())
	overrunRisk := false
	if s.cost != nil && pricing.Known && estIn > 0 {
		if estUSD, ok := pricing.ComputeCost(estIn, 0, 0); ok {
			overrunRisk = s.cost.NoteOverrunRisk(estUSD)
		}
	}
	sumStart := now()
	sum, usage, hasUsage, err := sm.SummarizeWithUsage(ctx, prevSummary, head)
	// 先记账再校验：即使失败、重试或因"摘要不够小"被丢弃，实际产生的 token 消耗也必须入账（P1-04 & 阶段三）。
	s.recordSummaryUsage(usage, hasUsage)
	estOut := 0
	if !hasUsage && sum != "" {
		estOut = estimateText(sum)
	}
	s.recordModelCallWithEstimate(RoleSummarizer, sm.Model, usage, hasUsage, estIn, estOut, overrunRisk, now().Sub(sumStart), err)
	if err != nil || sum == "" {
		return "", false
	}
	next := ReplaceWithSummary(sum, tail)
	nextTokens := tokensOf(next)
	// 摘要必须更小：新历史必须比原历史小，否则放弃本次摘要（防越压越大）。
	if nextTokens >= tokensOf(msgs) {
		return "", false
	}
	s.lastSummary = sum
	s.history.ReplaceAll(next)
	return sum, true
}
