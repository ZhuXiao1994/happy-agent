package core

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// LoopRefineConfig 是 loop 质量迭代模式的配置（docs/design/23-loop-mode.md）。
type LoopRefineConfig struct {
	// MaxRounds 是初稿之后最多执行的审稿优化轮数；<=0 默认 3，上限 10。
	MaxRounds int
	// MaxDuration 是单次 loop 任务总墙钟上限；<=0 默认 20 分钟。
	MaxDuration time.Duration
	// Focus 是可选的审稿侧重点（如 "重点检查并发与边界条件"）。
	Focus string
}

// LoopReview 是干净视角 Critic 的结构化审稿结果。
type LoopReview struct {
	Verdict string   // "PASS" | "REVISE" | ""
	Summary string   // 一句话总结
	Issues  []string // REVISE 时的具体、可执行改进清单
	Parsed  bool     // 是否成功解析到 <loop_review> 协议块
}

const (
	defaultLoopMaxRounds   = 3
	maxLoopRoundsCap       = 10
	defaultLoopMaxDuration = 20 * time.Minute
	criticFirstTokenWait   = 90 * time.Second
	criticMaxToolSummary   = 2400
)

const loopCriticSystemPrompt = `你是一名严格、客观、克制的独立审稿人（Critic）。
你会收到：用户的原始请求、助手当前给出的答案，以及（如有）工具执行/改动摘要。
你的唯一职责是判断当前答案是否存在**实质性短板**，决定通过（PASS）还是退回优化（REVISE）。

判定红线（严禁为改而改）：
1. 只有在发现真正影响正确性、完整性、可执行性或决策质量的实质缺陷时，才返回 REVISE，例如：
   - 事实错误、逻辑漏洞、自相矛盾或关键结论缺乏依据；
   - 遗漏了用户明确要求的核心部分、重要前置前提或关键边界/反例；
   - 代码存在明显 bug、并发/安全隐患、未覆盖错误处理或关键改动未验证；
   - 结构严重失焦、冗长混乱导致难以落地使用。
2. 禁止因个人措辞偏好、细枝末节润色、强行凑条目或"显得更努力"而挑刺。
3. 若当前答案已经准确、完整、结构清晰、无明显短板，必须立刻返回 PASS。
4. issues 中的每条改进点必须具体、可执行，不超过 5 条，用与用户请求相同的语言书写。

你必须且只需输出下面这个固定结构块（不要放进代码围栏，也不要输出额外长文）：

<loop_review>
verdict: PASS | REVISE
summary: <一句话总结审稿结论>
issues:
- <若 verdict 为 REVISE，列出具体改进点；若为 PASS 可留空>
</loop_review>`

// ParseLoopReview 解析 Critic 返回的 <loop_review> 结构块。
// 容忍大小写差异、外层代码围栏与缺失闭合标签；无法解析或 verdict 非法时返回 Parsed=false。
func ParseLoopReview(text string) LoopReview {
	low := strings.ToLower(text)
	start := strings.Index(low, "<loop_review>")
	if start < 0 {
		return LoopReview{}
	}
	contentStart := start + len("<loop_review>")
	rest := text[contentStart:]
	restLow := low[contentStart:]
	if end := strings.Index(restLow, "</loop_review>"); end >= 0 {
		rest = rest[:end]
	}

	var rev LoopReview
	inIssues := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(rest, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lLow := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lLow, "verdict:"):
			inIssues = false
			v := strings.ToUpper(strings.TrimSpace(line[len("verdict:"):]))
			v = strings.Trim(v, "`*[] ")
			if strings.HasPrefix(v, "PASS") {
				rev.Verdict = "PASS"
			} else if strings.HasPrefix(v, "REVISE") {
				rev.Verdict = "REVISE"
			}
		case strings.HasPrefix(lLow, "summary:"):
			inIssues = false
			rev.Summary = strings.TrimSpace(line[len("summary:"):])
		case strings.HasPrefix(lLow, "issues:"):
			inIssues = true
			if inline := strings.TrimSpace(line[len("issues:"):]); inline != "" && !isEmptyIssuePlaceholder(inline) {
				if item := cleanIssueItem(inline); item != "" {
					rev.Issues = append(rev.Issues, item)
				}
			}
		case inIssues:
			if item := cleanIssueItem(line); item != "" && !isEmptyIssuePlaceholder(item) {
				rev.Issues = append(rev.Issues, item)
			}
		}
	}
	if rev.Verdict == "PASS" || rev.Verdict == "REVISE" {
		rev.Parsed = true
	}
	return rev
}

func cleanIssueItem(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"- ", "* ", "• ", "· "} {
		if strings.HasPrefix(s, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	// 兼容 "1. xxx" / "1) xxx" / "1、xxx"
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i < len(s) {
		rest := s[i:]
		for _, sep := range []string{". ", ") ", "、", ".", ")"} {
			if strings.HasPrefix(rest, sep) {
				return strings.TrimSpace(rest[len(sep):])
			}
		}
	}
	return s
}

func isEmptyIssuePlaceholder(s string) bool {
	low := strings.ToLower(strings.Trim(strings.TrimSpace(s), "[]()。."))
	switch low {
	case "", "none", "n/a", "nil", "无", "无改进点", "暂无", "空", "-":
		return true
	}
	return false
}

// NormalizeLoopRounds 把用户配置的 loop 最大轮数钳位到 [1, 10]，<=0 取默认 3。
func NormalizeLoopRounds(n int) int {
	if n <= 0 {
		return defaultLoopMaxRounds
	}
	if n > maxLoopRoundsCap {
		return maxLoopRoundsCap
	}
	return n
}

// FormatLine 将 loop 审稿进度格式化为单行人类可读摘要（CLI 与 TUI 共用）。
func (p *LoopProgressInfo) FormatLine() string {
	if p == nil {
		return ""
	}
	tag := fmt.Sprintf("🔁 loop 审稿 [%d/%d]", p.Round, p.MaxRounds)
	switch p.Phase {
	case "reviewing":
		return tag + "：正在独立审视当前版本…"
	case "revise":
		n := len(p.Issues)
		detail := strings.TrimSpace(p.Summary)
		if detail == "" && n > 0 {
			detail = strings.Join(p.Issues, "；")
		}
		if detail != "" {
			return fmt.Sprintf("%s：发现 %d 处改进点（%s）→ 优化中", tag, n, detail)
		}
		return fmt.Sprintf("%s：发现 %d 处改进点 → 优化中", tag, n)
	case "pass":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("%s：审稿通过，提前收敛（%s）", tag, strings.TrimSpace(p.Summary))
		}
		return tag + "：审稿通过，提前收敛"
	case "max_rounds":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("🔁 loop [%d/%d]：%s", p.Round, p.MaxRounds, strings.TrimSpace(p.Summary))
		}
		return fmt.Sprintf("🔁 loop [%d/%d]：已达最大优化轮数，交付最佳版本", p.Round, p.MaxRounds)
	case "timeout":
		return fmt.Sprintf("🔁 loop [%d/%d]：已达时长上限，保留当前最佳版本", p.Round, p.MaxRounds)
	case "canceled":
		return fmt.Sprintf("🔁 loop [%d/%d]：已取消，保留当前已完成版本", p.Round, p.MaxRounds)
	default:
		if strings.TrimSpace(p.Summary) != "" {
			return tag + "：" + strings.TrimSpace(p.Summary)
		}
		return tag
	}
}

// RunLoopRefine 以 loop 质量打磨模式执行一次用户请求：
// 主会话产出初稿 -> 干净视角 Critic 审稿 -> REVISE 则打磨迭代，PASS 立刻提前收敛。
// 返回最终 TurnResult（累计全部主会话与 Critic token）以及实际完成的优化轮数。
func (s *Session) RunLoopRefine(ctx context.Context, userText string, lcfg LoopRefineConfig) (TurnResult, int) {
	maxRounds := NormalizeLoopRounds(lcfg.MaxRounds)
	maxDuration := lcfg.MaxDuration
	if maxDuration <= 0 {
		maxDuration = defaultLoopMaxDuration
	}
	deadline := now().Add(maxDuration)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	// 构造全任务统一 deadline，透传到初稿、审稿、打磨全部阶段（R-04）。
	loopCtx, cancelLoop := context.WithDeadline(ctx, deadline)
	defer cancelLoop()
	isLoopTimeout := func() bool {
		return ctx.Err() == nil && loopCtx.Err() == context.DeadlineExceeded
	}

	// 记录进入本轮前的历史快照，便于多轮打磨后收拢中间草稿，不污染后续上下文。
	baseMsgs := s.history.Snapshot()
	baseLen := len(baseMsgs)

	totalIn, totalOut, totalTurns := 0, 0, 0
	refinedRounds := 0

	// 1. 初稿阶段（主会话正常执行，可自由调用工具）
	draftRes := s.Run(loopCtx, userText)
	totalIn += draftRes.InputTokens
	totalOut += draftRes.OutputTokens
	totalTurns += draftRes.TurnsRun

	if isLoopTimeout() {
		r := newTurnResult("loop-timeout", totalTurns, totalIn, totalOut)
		r.Final = draftRes.Final
		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "timeout", Round: 0, MaxRounds: maxRounds,
			Summary: fmt.Sprintf("初稿阶段已达时长上限 %s", maxDuration),
		}))
		return r, 0
	}
	if draftRes.Reason != "completed" || strings.TrimSpace(draftRes.Final) == "" {
		return draftRes, 0
	}

	bestDraft := draftRes.Final
	origUserMsg := Message{Role: RoleUser, Text: userText, Meta: Meta{Timestamp: now()}}
	if snap := s.history.Snapshot(); len(snap) > baseLen && snap[baseLen].Role == RoleUser {
		origUserMsg = snap[baseLen]
	}

	// 收拢多轮打磨历史：仅保留原始提问与最终高质量定稿，避免中间草稿和审稿提示污染后续对话。
	compactRefinedHistory := func(finalText string) {
		if refinedRounds <= 0 || strings.TrimSpace(finalText) == "" {
			return
		}
		finalMsgs := make([]Message, 0, len(baseMsgs)+2)
		finalMsgs = append(finalMsgs, baseMsgs...)
		finalMsgs = append(finalMsgs, origUserMsg)
		finalMsgs = append(finalMsgs, Message{
			Role: RoleAssistant,
			Text: finalText,
			Meta: Meta{Timestamp: now(), Model: s.cfg.Model.Name()},
		})
		s.history.ReplaceAll(finalMsgs)
	}

	finishBest := func(reason string) TurnResult {
		compactRefinedHistory(bestDraft)
		r := newTurnResult(reason, totalTurns, totalIn, totalOut)
		r.Final = bestDraft
		return r
	}

	// 2. 审稿 → 打磨闭环（最多 maxRounds 轮）
	for round := 1; round <= maxRounds; round++ {
		if ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds,
				Summary: "已取消，保留当前已完成版本",
			}))
			return finishBest("canceled"), refinedRounds
		}
		if isLoopTimeout() || now().After(deadline) {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds,
				Summary: fmt.Sprintf("已达时长上限 %s，交付当前最佳版本", maxDuration),
			}))
			return finishBest("loop-timeout"), refinedRounds
		}
		if s.cost != nil && s.cost.Exceeded() {
			return finishBest("budget-exceeded"), refinedRounds
		}

		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "reviewing", Round: round, MaxRounds: maxRounds,
		}))

		toolSummary := summarizeRecentTools(s.history.Snapshot(), baseLen, criticMaxToolSummary)
		criticReq := s.buildCriticRequest(userText, bestDraft, toolSummary, lcfg.Focus, round, maxRounds)
		cRes, cErr := s.callCritic(loopCtx, criticReq)
		totalIn += cRes.Usage.InputTokens
		totalOut += cRes.Usage.OutputTokens

		if cErr != nil {
			if ctx.Err() != nil {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "canceled", Round: round, MaxRounds: maxRounds,
					Summary: "审稿途中取消，保留当前已完成版本",
				}))
				return finishBest("canceled"), refinedRounds
			}
			if isLoopTimeout() {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "timeout", Round: round, MaxRounds: maxRounds,
					Summary: fmt.Sprintf("审稿途中已达时长上限 %s，保留当前已完成版本", maxDuration),
				}))
				return finishBest("loop-timeout"), refinedRounds
			}
			// Critic 临时失败时保守交付已有的最佳版本，避免把已完成的好答案报废。
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "pass", Round: round, MaxRounds: maxRounds, Verdict: "PASS",
				Summary: fmt.Sprintf("审稿跳过（%v），交付当前版本", cErr),
			}))
			return finishBest("completed"), refinedRounds
		}

		review := ParseLoopReview(cRes.Text)
		if !review.Parsed || review.Verdict != "REVISE" || len(review.Issues) == 0 {
			summary := review.Summary
			if summary == "" {
				if !review.Parsed {
					summary = "审稿输出未含结构块，保守通过并收敛"
				} else {
					summary = "审稿通过，无实质短板"
				}
			}
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "pass", Round: round, MaxRounds: maxRounds,
				Verdict: "PASS", Summary: summary,
			}))
			return finishBest("completed"), refinedRounds
		}

		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "revise", Round: round, MaxRounds: maxRounds,
			Verdict: "REVISE", Summary: review.Summary, Issues: review.Issues,
		}))

		if ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds,
				Summary: "已取消，保留上一轮已完成版本",
			}))
			return finishBest("canceled"), refinedRounds
		}
		if isLoopTimeout() || now().After(deadline) {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds,
				Summary: fmt.Sprintf("已达时长上限 %s，交付当前最佳版本", maxDuration),
			}))
			return finishBest("loop-timeout"), refinedRounds
		}
		if s.cost != nil && s.cost.Exceeded() {
			return finishBest("budget-exceeded"), refinedRounds
		}

		refinePrompt := buildRefinePrompt(review, round, maxRounds)
		refRes := s.Run(loopCtx, refinePrompt)
		totalIn += refRes.InputTokens
		totalOut += refRes.OutputTokens
		totalTurns += refRes.TurnsRun

		if isLoopTimeout() {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds,
				Summary: fmt.Sprintf("打磨途中已达时长上限 %s，保留上一轮完整答案", maxDuration),
			}))
			return finishBest("loop-timeout"), refinedRounds
		}

		if refRes.Reason == "completed" && strings.TrimSpace(refRes.Final) != "" {
			bestDraft = refRes.Final
			refinedRounds++
			continue
		}

		// 打磨中途被取消/超时/中止/出错：完整保留最近一版已完成的 bestDraft，不丢内容（L6）。
		if refRes.Reason == "canceled" || ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds,
				Summary: "打磨途中已取消，保留上一轮完整答案",
			}))
			return finishBest("canceled"), refinedRounds
		}
		if refRes.Reason == "budget-exceeded" || refRes.Reason == "turn-timeout" || refRes.Reason == "aborted" {
			return finishBest(refRes.Reason), refinedRounds
		}
		// 出错或空响应：保留已有 bestDraft，避免丢失前序轮次成果。
		res := finishBest(refRes.Reason)
		res.Err = refRes.Err
		return res, refinedRounds
	}

	s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
		Phase: "max_rounds", Round: maxRounds, MaxRounds: maxRounds,
		Summary: fmt.Sprintf("已完成 %d 轮优化，交付当前最佳版本", refinedRounds),
	}))
	return finishBest("completed"), refinedRounds
}

func (s *Session) buildCriticRequest(userText, draft, toolSummary, focus string, round, maxRounds int) ModelRequest {
	var b strings.Builder
	fmt.Fprintf(&b, "## 审稿轮次\n第 %d / %d 轮\n\n", round, maxRounds)
	b.WriteString("## 用户原始请求\n")
	b.WriteString(strings.TrimSpace(userText))
	b.WriteString("\n\n")
	if strings.TrimSpace(focus) != "" {
		b.WriteString("## 额外审稿焦点\n")
		b.WriteString(strings.TrimSpace(focus))
		b.WriteString("\n\n")
	}
	if strings.TrimSpace(toolSummary) != "" {
		b.WriteString("## 工具执行与改动摘要\n")
		b.WriteString(toolSummary)
		b.WriteString("\n\n")
	}
	b.WriteString("## 当前版本答案\n")
	b.WriteString(strings.TrimSpace(draft))
	b.WriteString("\n\n请按系统提示词要求严格审稿，并仅输出 <loop_review> 结构块。")

	maxTok := s.cfg.MaxTokens
	if maxTok <= 0 || maxTok > 2048 {
		maxTok = 2048
	}
	req := ModelRequest{
		Model:       s.cfg.Model.Name(),
		System:      loopCriticSystemPrompt,
		Messages:    []Message{{Role: RoleUser, Text: b.String(), Meta: Meta{Timestamp: now()}}},
		Tools:       nil, // 严格隔离：Critic 不暴露任何工具
		MaxTokens:   maxTok,
		Temperature: 0,
	}
	if s.cfg.RequestHook != nil {
		s.cfg.RequestHook(req)
	}
	return req
}

// callCritic 以干净单轮流式调用模型，不发 EvTextDelta（不泄露内部审稿块到正文），仅累计用量。
func (s *Session) callCritic(ctx context.Context, req ModelRequest) (ChatResult, error) {
	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stream, err := s.cfg.Model.Stream(callCtx, req)
	if err != nil {
		return ChatResult{}, err
	}
	var res ChatResult
	firstTimer := time.NewTimer(criticFirstTokenWait)
	defer firstTimer.Stop()
	gotFirst := false
	for {
		var d ModelDelta
		var ok bool
		select {
		case d, ok = <-stream:
			if !ok {
				goto done
			}
		case <-firstTimer.C:
			if !gotFirst {
				return res, fmt.Errorf("Critic 首字超时（%s）", criticFirstTokenWait)
			}
			continue
		case <-ctx.Done():
			return res, ctx.Err()
		}
		if !gotFirst {
			gotFirst = true
			firstTimer.Stop()
		}
		if d.Err != nil {
			return res, d.Err
		}
		if d.Text != "" {
			res.Text += d.Text
		}
		if d.HasUsage {
			res.Usage = Usage{InputTokens: d.UsageIn, OutputTokens: d.UsageOut}
			if s.cost != nil {
				s.cost.Add(d.UsageIn, d.UsageOut)
			}
			s.emit(usageEvent(s.turn, d.UsageIn, d.UsageOut))
		}
		if d.Stop != "" {
			res.Stop = d.Stop
		}
	}
done:
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, nil
}

func buildRefinePrompt(rev LoopReview, round, maxRounds int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "独立审稿（第 %d/%d 轮）指出了以下需要实质改进的问题：\n", round, maxRounds)
	if rev.Summary != "" {
		fmt.Fprintf(&b, "审稿总结：%s\n", rev.Summary)
	}
	b.WriteString("\n改进清单：\n")
	for i, it := range rev.Issues {
		fmt.Fprintf(&b, "%d. %s\n", i+1, it)
	}
	b.WriteString("\n请你：\n")
	b.WriteString("- 若涉及代码、文件或验证缺口，先调用工具核实、修正或补充测试；\n")
	b.WriteString("- 逐项解决上述实质问题，避免画蛇添足或破坏原有正确内容；\n")
	b.WriteString("- 最终直接输出**完整、自包含的优化后版本**（不要只给修改补丁，也不要提及\"审稿人\"字样）。")
	return b.String()
}

// summarizeRecentTools 从本轮历史中提炼精简的工具执行摘要，供 Critic 核对事实依据。
func summarizeRecentTools(msgs []Message, fromIdx int, maxBytes int) string {
	if fromIdx < 0 {
		fromIdx = 0
	}
	if fromIdx >= len(msgs) {
		return ""
	}
	callMeta := map[string]string{}
	var lines []string
	for _, m := range msgs[fromIdx:] {
		for _, tc := range m.ToolCalls {
			args := strings.TrimSpace(string(tc.Args))
			if len(args) > 160 {
				args = args[:160] + "…"
			}
			callMeta[tc.ID] = fmt.Sprintf("%s(%s)", tc.Name, args)
		}
		if m.Role == RoleTool && m.ToolResult != nil {
			tr := m.ToolResult
			label := callMeta[tr.CallID]
			if label == "" {
				label = tr.CallID
			}
			status := "ok"
			if tr.IsError {
				status = "error"
			}
			preview := firstNonEmptyLine(tr.Content, 160)
			line := fmt.Sprintf("- %s [%s]", label, status)
			if preview != "" {
				line += ": " + preview
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		cut := maxBytes
		for cut > 0 && (out[cut]&0xC0) == 0x80 {
			cut--
		}
		out = out[:cut] + "\n…（其余工具摘要已省略）"
	}
	return out
}

func firstNonEmptyLine(s string, maxRunes int) string {
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		r := []rune(ln)
		if len(r) > maxRunes {
			return string(r[:maxRunes-1]) + "…"
		}
		return ln
	}
	return ""
}
