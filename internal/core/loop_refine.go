package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LoopRefineConfig 是 loop 质量迭代模式的配置（docs/design/23-loop-mode.md & 阶段四）。
type LoopRefineConfig struct {
	// MaxRounds 是初稿之后最多执行的审稿优化轮数；<=0 默认 3，上限 10。
	MaxRounds int
	// MaxDuration 是单次 loop 任务总墙钟上限；<=0 默认 20 分钟。
	MaxDuration time.Duration
	// Focus 是可选的审稿侧重点（如 "重点检查并发与边界条件"）。
	Focus string
	// Check 可选：程序化验证命令规格（配置后自动走 check+judge 联动，代码变动必须重跑 check）。
	Check *CheckSpec
	// CheckRunner 可选：自定义 check 执行器（nil 时默认用 ToolCheckRunner(s.cfg.Tools)）。
	CheckRunner CheckRunner
	// CriticTools 可选：授予 Judge 的受限只读工具集（Read/Glob/Grep），用于核查真实文件。
	CriticTools ToolRunner
}

// LoopReview 是干净视角 Critic 的结构化审稿结果。
type LoopReview struct {
	Verdict  string   // "PASS" | "REVISE" | "FAIL" | "UNKNOWN" | "BLOCKED" | ""
	Summary  string   // 一句话总结
	Issues   []string // 必须修复的实质问题清单（MUST）
	Optional []string // 可选建议/润色意见（绝不触发额外轮次）
	Criteria []string // 逐条验收项与证据引用（如 "R1: PASS [log:log-1]"）
	Parsed   bool     // 是否成功解析到 <loop_review> 协议块
}

const (
	defaultLoopMaxRounds   = 5
	maxLoopRoundsCap       = 20
	defaultLoopMaxDuration = 20 * time.Minute
	criticFirstTokenWait   = 90 * time.Second
	criticMaxToolSummary   = 2400
)

const loopCriticSystemPrompt = `你是一名严格、客观、克制的独立审稿人（Critic / Judge）。
你会收到：用户的原始请求、验证上下文、证据账本（含可能的 TEST_FILES_MODIFIED 审计提示）、助手当前答案，以及（如有）工具执行/改动摘要。
你的唯一职责是做**交付判定**，决定通过（PASS）、退回定向修复（REVISE / FAIL）、证据不足未验证（UNKNOWN）或外部受阻（BLOCKED）。严禁为改而改。

判定红线：
1. 必须严格区分 **MUST（issues:）** 与 **OPTIONAL（optional:）**：
   - issues（MUST，必须修复）：
     - 未满足的用户原始目标或必达验收项（R1..Rn）；
     - 违反用户不可变约束（C1..Cn）；
     - 实质性事实错误、逻辑漏洞、自相矛盾或关键结论缺乏依据；
     - 代码存在明显 bug、并发/安全隐患、未覆盖错误处理或缺失必需验证证据；
     - 不合理的测试删除、跳过或弱化断言以掩盖失败。
   - optional（OPTIONAL，不阻塞交付）：
     - 措辞偏好、代码/排版美观润色、非必要的额外功能或锦上添花建议。
2. 若全部 MUST 项均已满足且仅剩 optional 建议，**必须返回 verdict: PASS** 并留空 issues:（可选建议写入 optional:，绝不触发新轮次）。对于非代码任务同样适用：实质逻辑缺陷或遗漏关键约束进 issues，单纯润色进 optional。
3. 若证据中出现 TEST_FILES_MODIFIED 告警（测试被跳过/删除/弱化），必须独立核查改动是否合理；严禁放过通过跳过或删改测试掩盖失败的行为。合理新增回归测试不属于篡改。
4. 若任务明确要求运行测试、构建成功或接口实测结果，但验证上下文显示未运行程序化检查或无有效当前版本证据，必须返回 UNKNOWN 或 BLOCKED，严禁冒充程序测试 PASS。
5. 只要任务含显式验收项（R1..Rn）、不可变约束（C1..Cn）或程序化验证要求，返回 verdict: PASS 时**必须**在 criteria: 中逐项给出每个 R# 与 C# 的判定结果；仅当任务是无显式验收项、无约束且无程序化验证要求的纯审查任务时，才可省略 criteria:。
6. criteria: 中引用 [log:...] / [diff:...] 时只能引用证据账本里真实存在的引用 ID，严禁编造或改写引用 ID。
7. 未要求程序化检查的非代码任务，可依据实际文件/内容证据给出 PASS（审查通过）；逐项在 criteria 中引用当前证据。
8. issues 中每条必须具体、可执行，不超过 5 条，用与用户请求相同的语言书写。

你必须且只需输出下面这个固定结构块（不要放进代码围栏，也不要输出额外长文）：

<loop_review>
verdict: PASS | REVISE | FAIL | UNKNOWN | BLOCKED
summary: <一句话总结交付判定结论>
criteria:
- <若含显式 R#/C# 或程序化验证要求，必须逐项列出，如 R1: PASS [log:log-001]、C1: PASS；仅纯审查任务可省略>
issues:
- <若为 REVISE/FAIL，列出必须修复的实质问题；若为 PASS 必须留空>
optional:
- <可选：非阻塞的润色或优化建议，不触发额外轮次>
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

	const (
		secNone = iota
		secIssues
		secOptional
		secCriteria
	)
	var rev LoopReview
	section := secNone
	appendSectionItem := func(sec int, raw string) {
		item := cleanIssueItem(raw)
		if item == "" || isEmptyIssuePlaceholder(item) {
			return
		}
		switch sec {
		case secIssues:
			rev.Issues = append(rev.Issues, item)
		case secOptional:
			rev.Optional = append(rev.Optional, item)
		case secCriteria:
			rev.Criteria = append(rev.Criteria, item)
		}
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(rest, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lLow := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lLow, "verdict:"):
			section = secNone
			v := strings.ToUpper(strings.TrimSpace(line[len("verdict:"):]))
			v = strings.Trim(v, "`*[] ")
			switch {
			case strings.HasPrefix(v, "PASS"):
				rev.Verdict = "PASS"
			case strings.HasPrefix(v, "REVISE"):
				rev.Verdict = "REVISE"
			case strings.HasPrefix(v, "FAIL"):
				rev.Verdict = "FAIL"
			case strings.HasPrefix(v, "UNKNOWN"):
				rev.Verdict = "UNKNOWN"
			case strings.HasPrefix(v, "BLOCKED"):
				rev.Verdict = "BLOCKED"
			}
		case strings.HasPrefix(lLow, "summary:"):
			section = secNone
			rev.Summary = strings.TrimSpace(line[len("summary:"):])
		case strings.HasPrefix(lLow, "issues:"):
			section = secIssues
			appendSectionItem(section, line[len("issues:"):])
		case strings.HasPrefix(lLow, "must_fix:"):
			section = secIssues
			appendSectionItem(section, line[len("must_fix:"):])
		case strings.HasPrefix(lLow, "must:"):
			section = secIssues
			appendSectionItem(section, line[len("must:"):])
		case strings.HasPrefix(lLow, "optional:"):
			section = secOptional
			appendSectionItem(section, line[len("optional:"):])
		case strings.HasPrefix(lLow, "suggestions:"):
			section = secOptional
			appendSectionItem(section, line[len("suggestions:"):])
		case strings.HasPrefix(lLow, "nice_to_have:"):
			section = secOptional
			appendSectionItem(section, line[len("nice_to_have:"):])
		case strings.HasPrefix(lLow, "criteria:"):
			section = secCriteria
			appendSectionItem(section, line[len("criteria:"):])
		case strings.HasPrefix(lLow, "acceptance:"):
			section = secCriteria
			appendSectionItem(section, line[len("acceptance:"):])
		case section != secNone:
			appendSectionItem(section, line)
		}
	}
	switch rev.Verdict {
	case "PASS", "REVISE", "FAIL", "UNKNOWN", "BLOCKED":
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
		if p.VerifyKind == "review-only" {
			if strings.TrimSpace(p.Summary) != "" {
				return fmt.Sprintf("%s：审查通过（未运行程序化检查），提前收敛（%s）", tag, strings.TrimSpace(p.Summary))
			}
			return tag + "：审查通过（未运行程序化检查），提前收敛"
		}
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("%s：审稿通过，提前收敛（%s）", tag, strings.TrimSpace(p.Summary))
		}
		return tag + "：审稿通过，提前收敛"
	case "no_progress":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("🔁 loop [%d/%d]：连续多轮同一失败且无进展，已停止（%s）", p.Round, p.MaxRounds, strings.TrimSpace(p.Summary))
		}
		return fmt.Sprintf("🔁 loop [%d/%d]：连续多轮同一失败且无进展，已停止", p.Round, p.MaxRounds)
	case "unknown":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("%s：未验证 [UNKNOWN]（%s）", tag, strings.TrimSpace(p.Summary))
		}
		return tag + "：审稿状态未知 [UNKNOWN]，当前版本未经验证"
	case "blocked":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("%s：外部受阻 [BLOCKED]（%s）", tag, strings.TrimSpace(p.Summary))
		}
		return tag + "：外部受阻 [BLOCKED]"
	case "max_rounds":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("🔁 loop [%d/%d]：%s", p.Round, p.MaxRounds, strings.TrimSpace(p.Summary))
		}
		return fmt.Sprintf("🔁 loop [%d/%d]：已达最大优化轮数，最终版本未经复审 [UNKNOWN]", p.Round, p.MaxRounds)
	case "timeout":
		return fmt.Sprintf("🔁 loop [%d/%d]：已达时长上限，保留当前最佳版本", p.Round, p.MaxRounds)
	case "canceled":
		return fmt.Sprintf("🔁 loop [%d/%d]：已取消，保留当前已完成版本", p.Round, p.MaxRounds)
	case "aborted":
		if strings.TrimSpace(p.Summary) != "" {
			return fmt.Sprintf("🔁 loop [%d/%d]：用户中止（%s）", p.Round, p.MaxRounds, strings.TrimSpace(p.Summary))
		}
		return fmt.Sprintf("🔁 loop [%d/%d]：用户中止，任务已停止", p.Round, p.MaxRounds)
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
	// v1.14.1：一次 LoopRefine 运行启用新版证据协议（P0-01 / P0-02 统一验收闸门）。
	s.Ledger().SetEvidenceProtocol(currentEvidenceProtocol)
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
		r.VerifyStatus = VerifyUnknown
		r.Final = draftRes.Final
		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "timeout", Round: 0, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
			Summary: fmt.Sprintf("初稿阶段已达时长上限 %s", maxDuration),
		}))
		return r, 0
	}
	if draftRes.Reason != "completed" || strings.TrimSpace(draftRes.Final) == "" {
		draftRes.VerifyStatus = VerifyUnknown
		return draftRes, 0
	}

	bestDraft := draftRes.Final
	prevDraft := ""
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

	finishBest := func(reason string, vs VerifyStatus, unrevTools []string) TurnResult {
		finalText := bestDraft
		// R-02：打磨中断回退旧文字时，若该轮已执行写/命令类工具，工作区磁盘文件并未自动回滚，
		// 必须显式告警，避免把回退旧文字误导为代码已恢复。
		if len(unrevTools) > 0 {
			note := fmt.Sprintf(
				"\n\n[注意] 本轮打磨已调用写入/命令工具（%s），当前无自动代码检查点可回滚工作区文件；"+
					"以上仅保留上一轮文字答案，请通过 git diff 或 /undo 核对实际代码状态。",
				strings.Join(unrevTools, ", "))
			finalText = strings.TrimSpace(finalText) + note
		}
		compactRefinedHistory(finalText)
		r := newTurnResult(reason, totalTurns, totalIn, totalOut)
		r.VerifyStatus = vs
		r.Final = finalText
		s.UsageLedger().SetTaskVerifyStatus(s.activeTaskID(), vs)
		return r
	}

	// 2. 审稿 → 打磨闭环（最多 maxRounds 轮）
	lastFailSig := ""
	sameFailCount := 0
	reanalyzed := false
	hasCheck := lcfg.Check != nil && strings.TrimSpace(lcfg.Check.Command) != ""
	for round := 1; round <= maxRounds; round++ {
		if ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: "已取消，保留当前已完成版本（未经本轮验证）",
			}))
			return finishBest("canceled", VerifyUnknown, nil), refinedRounds
		}
		if isLoopTimeout() || now().After(deadline) {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: fmt.Sprintf("已达时长上限 %s，交付当前最佳版本（未经本轮验证）", maxDuration),
			}))
			return finishBest("loop-timeout", VerifyUnknown, nil), refinedRounds
		}
		if s.cost != nil && s.cost.Exceeded() {
			return finishBest("budget-exceeded", VerifyUnknown, nil), refinedRounds
		}

		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "reviewing", Round: round, MaxRounds: maxRounds,
		}))

		// 阶段四（check+judge）：若配置了程序化 check，先按当前代码版本跑验证；
		// 明确区分真实执行失败（FAIL 可回退修复）与拒停/拒绝/取消/超时/权限阻塞（未执行，不得冒充失败或通过）。
		var checkRes *CheckResult
		if lcfg.Check != nil && strings.TrimSpace(lcfg.Check.Command) != "" {
			cr := s.runProgrammaticCheck(loopCtx, *lcfg.Check, lcfg.CheckRunner)
			checkRes = &cr
			if !cr.Passed {
				if stopLoop, reason, vs, phase, verdict, summary := classifyNonExecutedCheck(cr, isLoopTimeout()); stopLoop {
					s.appendReviewRecord(LoopReviewRecord{
						Round:            round,
						CandidateVersion: cr.CodeVersion,
						Verdict:          verdict,
						VerifyStatus:     vs,
						Verified:         false,
						Summary:          summary,
						CheckPassed:      nil,
						CheckCodeVersion: cr.CodeVersion,
					})
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: phase, Round: round, MaxRounds: maxRounds,
						Verdict: verdict, Verified: false, Summary: summary,
					}))
					return finishBest(reason, vs, nil), refinedRounds
				}
				passed := false
				issue := fmt.Sprintf("程序化验证命令 `%s` 失败（exit=%d）：%s", cr.Command, cr.ExitCode, summarizeValidationOutput(cr.Output, true))
				s.appendReviewRecord(LoopReviewRecord{
					Round:            round,
					CandidateVersion: cr.CodeVersion,
					Verdict:          "FAIL",
					VerifyStatus:     VerifyFail,
					Verified:         false,
					Summary:          "程序化 check 未通过",
					Issues:           []string{issue},
					CheckPassed:      &passed,
					CheckCodeVersion: cr.CodeVersion,
				})
				var stagAct StagnationAction
				sig := BuildFailureSignature("check", fmt.Sprintf("exit=%d %s", cr.ExitCode, summarizeValidationOutput(cr.Output, true)), cr.CodeVersion)
				lastFailSig, sameFailCount, reanalyzed, stagAct = AdvanceStagnation(lastFailSig, sameFailCount, reanalyzed, sig)
				if stagAct == StagnationStop {
					summary := "连续多次同一程序化验证失败且无进展，已停止"
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: "no_progress", Round: round, MaxRounds: maxRounds,
						Verdict: "FAIL", Verified: false, Summary: summary, Issues: []string{issue},
					}))
					return finishBest("no-progress", VerifyFail, nil), refinedRounds
				}
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "revise", Round: round, MaxRounds: maxRounds,
					Verdict: "FAIL", Verified: false,
					Summary: "程序化验证未通过，回退修复",
					Issues:  []string{issue},
				}))
				if s.cost != nil && s.cost.Exceeded() {
					return finishBest("budget-exceeded", VerifyFail, nil), refinedRounds
				}
				refineStartIdx := len(s.history.Snapshot())
				refPrompt := buildRefinePrompt(LoopReview{
					Verdict: "FAIL",
					Summary: "程序化验证命令未通过",
					Issues:  []string{issue},
				}, round, maxRounds)
				if stagAct == StagnationReanalyze {
					refPrompt = BuildReanalyzeDirective("check", issue) + refPrompt
				}
				refRes := s.Run(loopCtx, refPrompt)
				totalIn += refRes.InputTokens
				totalOut += refRes.OutputTokens
				totalTurns += refRes.TurnsRun
				if refRes.Reason == "completed" && strings.TrimSpace(refRes.Final) != "" {
					prevDraft = bestDraft
					bestDraft = refRes.Final
					refinedRounds++
					continue
				}
				unrevTools := mutatingToolsSince(s.history.Snapshot(), refineStartIdx)
				if isLoopTimeout() {
					return finishBest("loop-timeout", VerifyFail, unrevTools), refinedRounds
				}
				if refRes.Reason == "canceled" || ctx.Err() != nil {
					return finishBest("canceled", VerifyFail, unrevTools), refinedRounds
				}
				res := finishBest(refRes.Reason, VerifyFail, unrevTools)
				res.Err = refRes.Err
				return res, refinedRounds
			}
		}

		toolSummary := summarizeRecentTools(s.history.Snapshot(), baseLen, criticMaxToolSummary)
		if ev := s.Ledger().RenderCriticEvidence(4000); ev != "" {
			if toolSummary != "" {
				toolSummary += "\n\n" + ev
			} else {
				toolSummary = ev
			}
		}
		toolSummary = FormatCheckContextForJudge(hasCheck, checkRes) + toolSummary
		if cmp := buildComparisonSection(prevDraft, bestDraft); cmp != "" {
			toolSummary = cmp + toolSummary
		}
		if s.cost != nil && s.cost.Exceeded() {
			return finishBest("budget-exceeded", VerifyUnknown, nil), refinedRounds
		}
		criticReq := s.buildCriticRequest(userText, bestDraft, toolSummary, lcfg.Focus, round, maxRounds)
		cRes, cErr := s.callCriticWithOptionalTools(loopCtx, criticReq, lcfg.CriticTools)
		totalIn += cRes.Usage.InputTokens
		totalOut += cRes.Usage.OutputTokens

		if cErr != nil {
			if errors.Is(cErr, errBudgetExceeded) {
				return finishBest("budget-exceeded", VerifyUnknown, nil), refinedRounds
			}
			if errors.Is(cErr, errToolAborted) {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "aborted", Round: round, MaxRounds: maxRounds, Verdict: "ABORTED",
					Summary: "审稿工具被用户拒绝并停止，任务已中止",
				}))
				return finishBest("aborted", VerifyUnknown, nil), refinedRounds
			}
			if ctx.Err() != nil {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "canceled", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
					Summary: "审稿途中取消，保留当前已完成版本（未验证）",
				}))
				return finishBest("canceled", VerifyUnknown, nil), refinedRounds
			}
			if isLoopTimeout() {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "timeout", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
					Summary: fmt.Sprintf("审稿途中已达时长上限 %s，保留当前已完成版本（未验证）", maxDuration),
				}))
				return finishBest("loop-timeout", VerifyUnknown, nil), refinedRounds
			}
			// R-03：Critic 调用失败不得冒充 PASS，明确标为 UNKNOWN（未验证）。
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "unknown", Round: round, MaxRounds: maxRounds,
				Verdict: string(VerifyUnknown), Verified: false,
				Summary: fmt.Sprintf("审稿失败（%v），当前版本未经验证", cErr),
			}))
			return finishBest("completed", VerifyUnknown, nil), refinedRounds
		}

		review := ParseLoopReview(cRes.Text)
		if !review.Parsed {
			// R-03：审稿输出无法解析时不得冒充 PASS，明确标为 UNKNOWN。
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "unknown", Round: round, MaxRounds: maxRounds,
				Verdict: string(VerifyUnknown), Verified: false,
				Summary: "审稿输出未含合法 <loop_review> 结构块，当前版本未经验证",
			}))
			return finishBest("completed", VerifyUnknown, nil), refinedRounds
		}
		curVer := s.Ledger().Snapshot().Checkpoint.CandidateVersion
		var checkPassedPtr *bool
		checkVer := ""
		if checkRes != nil {
			p := checkRes.Passed
			checkPassedPtr = &p
			checkVer = checkRes.CodeVersion
		}
		if review.Verdict == "PASS" {
			// 先同步真实工作区磁盘状态，捕获审稿期间的外部修改/删除/新增文件。
			_ = s.Ledger().SyncWorkspace(s.turn, "pre-pass")
			postSnap := s.Ledger().Snapshot()
			curVer = postSnap.Checkpoint.CandidateVersion
			curFP := postSnap.Checkpoint.WorkspaceFingerprint
			if postSnap.Checkpoint.WorkspaceUnknown {
				summary := "无法确认工作区是否变化（UNKNOWN），不得宣称审稿通过，需重新验证"
				if postSnap.Checkpoint.WorkspaceUnknownWhy != "" {
					summary += "：" + postSnap.Checkpoint.WorkspaceUnknownWhy
				}
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: string(VerifyUnknown),
					VerifyStatus: VerifyUnknown, Verified: false, Summary: summary,
					CheckPassed: nil, CheckCodeVersion: checkVer,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "unknown", Round: round, MaxRounds: maxRounds,
					Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
				}))
				return finishBest("completed", VerifyUnknown, nil), refinedRounds
			}
			// check+judge 强不变量：若启用了 check 且代码版本或真实工作区指纹与最近 check 通过版本不一致，必须复跑 check 才可 PASS！
			needRecheck := checkRes == nil || checkVer != curVer ||
				(curFP != "" && checkRes.WorkspaceFingerprint != "" && checkRes.WorkspaceFingerprint != curFP)
			if lcfg.Check != nil && strings.TrimSpace(lcfg.Check.Command) != "" && needRecheck {
				cr := s.runProgrammaticCheck(loopCtx, *lcfg.Check, lcfg.CheckRunner)
				checkVer = cr.CodeVersion
				if !cr.Passed {
					if stopLoop, reason, vs, phase, verdict, summary := classifyNonExecutedCheck(cr, isLoopTimeout()); stopLoop {
						s.appendReviewRecord(LoopReviewRecord{
							Round: round, CandidateVersion: curVer, Verdict: verdict, VerifyStatus: vs,
							Summary: summary, CheckPassed: nil, CheckCodeVersion: checkVer,
						})
						s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
							Phase: phase, Round: round, MaxRounds: maxRounds,
							Verdict: verdict, Verified: false, Summary: summary,
						}))
						return finishBest(reason, vs, nil), refinedRounds
					}
					p := cr.Passed
					checkPassedPtr = &p
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: curVer, Verdict: "FAIL", VerifyStatus: VerifyFail,
						Summary: "终版复跑程序化 check 失败", CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
					})
					return finishBest("completed", VerifyFail, nil), refinedRounds
				}
				p := cr.Passed
				checkPassedPtr = &p
			}
			verifyKind := "review-only"
			if hasCheck && checkRes != nil && checkRes.Passed {
				verifyKind = "programmatic+review"
			}
			// P0-01 / P0-02：Judge 自报 PASS 必须通过统一验收闸门。
			evSnap := s.Ledger().Snapshot()
			gate := EvaluatePassGate(evSnap.Spec, review, evSnap, checkRes)
			s.Ledger().ApplyAcceptanceEvaluation(gate.Statuses, gate.Evidence)
			if gate.Verdict == "PASS" {
				summary := review.Summary
				if summary == "" {
					if verifyKind == "review-only" {
						summary = "审查通过（未运行程序化检查）"
					} else {
						summary = "审稿通过，无实质短板"
					}
				}
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: string(VerifyPass),
					VerifyStatus: VerifyPass, Verified: true, Summary: summary, Issues: review.Issues,
					Optional: review.Optional, Criteria: review.Criteria, VerifyKind: verifyKind,
					CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "pass", Round: round, MaxRounds: maxRounds,
					Verdict: string(VerifyPass), Verified: true, Summary: summary,
					Optional: review.Optional, VerifyKind: verifyKind,
				}))
				return finishBest("completed", VerifyPass, nil), refinedRounds
			}
			if gate.Verdict == "FAIL" {
				issues := append([]string(nil), gate.Issues...)
				issues = append(issues, review.Issues...)
				review = LoopReview{
					Verdict: "FAIL", Summary: firstNonEmptyText(gate.Summary, review.Summary),
					Issues: issues, Optional: review.Optional, Criteria: review.Criteria, Parsed: true,
				}
				// 落入下方 REVISE/FAIL 的统一修复与停止逻辑。
			} else {
				vs := VerifyUnknown
				verdict, phase := "UNKNOWN", "unknown"
				if gate.Verdict == "BLOCKED" {
					vs, verdict, phase = VerifyBlocked, "BLOCKED", "blocked"
				}
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: verdict,
					VerifyStatus: vs, Verified: false, Summary: gate.Summary, Issues: gate.Issues,
					Optional: review.Optional, Criteria: review.Criteria, VerifyKind: verifyKind,
					CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: phase, Round: round, MaxRounds: maxRounds,
					Verdict: verdict, Verified: false, Summary: gate.Summary,
					Issues: gate.Issues, Optional: review.Optional, VerifyKind: verifyKind,
				}))
				return finishBest("completed", vs, nil), refinedRounds
			}
		}
		if review.Verdict == "UNKNOWN" {
			summary := review.Summary
			if summary == "" {
				summary = "审稿判定证据不足（UNKNOWN），当前版本未经验证"
			}
			s.appendReviewRecord(LoopReviewRecord{
				Round: round, CandidateVersion: curVer, Verdict: string(VerifyUnknown),
				VerifyStatus: VerifyUnknown, Verified: false, Summary: summary,
				Issues: review.Issues, Optional: review.Optional, Criteria: review.Criteria,
				CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
			})
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "unknown", Round: round, MaxRounds: maxRounds,
				Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
				Issues: review.Issues, Optional: review.Optional,
			}))
			return finishBest("completed", VerifyUnknown, nil), refinedRounds
		}
		if review.Verdict == "BLOCKED" {
			summary := review.Summary
			if summary == "" {
				summary = "审稿判定存在外部阻塞"
			}
			s.appendReviewRecord(LoopReviewRecord{
				Round: round, CandidateVersion: curVer, Verdict: string(VerifyBlocked),
				VerifyStatus: VerifyBlocked, Verified: false, Summary: summary,
				Issues: review.Issues, Optional: review.Optional, Criteria: review.Criteria,
				CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
			})
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "blocked", Round: round, MaxRounds: maxRounds,
				Verdict: string(VerifyBlocked), Verified: false, Summary: summary,
				Issues: review.Issues, Optional: review.Optional,
			}))
			return finishBest("blocked", VerifyBlocked, nil), refinedRounds
		}
		// REVISE / FAIL 但无具体改进清单：无法构造有效修改指令，也不得冒充 PASS（R-03）。
		if len(review.Issues) == 0 {
			summary := review.Summary
			if len(review.Optional) > 0 {
				if summary == "" {
					summary = "审稿仅提出可选建议且无必须修复项，未触发额外轮次"
				} else {
					summary += "（仅含可选建议，无必须修复项，未触发额外轮次）"
				}
			} else if summary == "" {
				summary = "审稿未给出具体可执行改进清单，当前版本未经验证"
			} else {
				summary += "（未给出可执行改进清单，当前版本未经验证）"
			}
			s.appendReviewRecord(LoopReviewRecord{
				Round: round, CandidateVersion: curVer, Verdict: string(VerifyUnknown),
				VerifyStatus: VerifyUnknown, Verified: false, Summary: summary,
				Optional: review.Optional, Criteria: review.Criteria,
				CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
			})
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "unknown", Round: round, MaxRounds: maxRounds,
				Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
				Optional: review.Optional,
			}))
			return finishBest("completed", VerifyUnknown, nil), refinedRounds
		}

		s.appendReviewRecord(LoopReviewRecord{
			Round: round, CandidateVersion: curVer, Verdict: review.Verdict,
			VerifyStatus: VerifyFail, Verified: false, Summary: review.Summary,
			Issues: review.Issues, Optional: review.Optional, Criteria: review.Criteria,
			CheckPassed: checkPassedPtr, CheckCodeVersion: checkVer,
		})
		var stagAct StagnationAction
		sig := BuildFailureSignature("judge", strings.Join(review.Issues, "; "), curVer)
		lastFailSig, sameFailCount, reanalyzed, stagAct = AdvanceStagnation(lastFailSig, sameFailCount, reanalyzed, sig)
		if stagAct == StagnationStop {
			summary := firstNonEmptyText(review.Summary, "连续多次同一审稿问题且无进展，已停止")
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "no_progress", Round: round, MaxRounds: maxRounds,
				Verdict: "FAIL", Verified: false, Summary: summary, Issues: review.Issues, Optional: review.Optional,
			}))
			return finishBest("no-progress", VerifyFail, nil), refinedRounds
		}
		s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
			Phase: "revise", Round: round, MaxRounds: maxRounds,
			Verdict: review.Verdict, Verified: false, Summary: review.Summary,
			Issues: review.Issues, Optional: review.Optional,
		}))

		if ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: "已取消，保留上一轮已完成版本",
			}))
			return finishBest("canceled", VerifyUnknown, nil), refinedRounds
		}
		if isLoopTimeout() || now().After(deadline) {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: fmt.Sprintf("已达时长上限 %s，交付当前最佳版本", maxDuration),
			}))
			return finishBest("loop-timeout", VerifyUnknown, nil), refinedRounds
		}
		if s.cost != nil && s.cost.Exceeded() {
			return finishBest("budget-exceeded", VerifyUnknown, nil), refinedRounds
		}

		refineStartIdx := len(s.history.Snapshot())
		refinePrompt := buildRefinePrompt(review, round, maxRounds)
		if stagAct == StagnationReanalyze {
			refinePrompt = BuildReanalyzeDirective("judge", review.Summary) + refinePrompt
		}
		refRes := s.Run(loopCtx, refinePrompt)
		totalIn += refRes.InputTokens
		totalOut += refRes.OutputTokens
		totalTurns += refRes.TurnsRun

		if refRes.Reason == "completed" && strings.TrimSpace(refRes.Final) != "" {
			prevDraft = bestDraft
			bestDraft = refRes.Final
			refinedRounds++
			continue
		}

		// 打磨中断：检测本轮打磨期间是否已经执行了修改工作区的工具（R-02）。
		unrevTools := mutatingToolsSince(s.history.Snapshot(), refineStartIdx)
		if isLoopTimeout() {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "timeout", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: fmt.Sprintf("打磨途中已达时长上限 %s，保留上一轮文字答案", maxDuration),
			}))
			return finishBest("loop-timeout", VerifyUnknown, unrevTools), refinedRounds
		}
		if refRes.Reason == "canceled" || ctx.Err() != nil {
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "canceled", Round: round, MaxRounds: maxRounds, Verdict: string(VerifyUnknown),
				Summary: "打磨途中已取消，保留上一轮文字答案",
			}))
			return finishBest("canceled", VerifyUnknown, unrevTools), refinedRounds
		}
		if refRes.Reason == "budget-exceeded" || refRes.Reason == "turn-timeout" || refRes.Reason == "aborted" {
			return finishBest(refRes.Reason, VerifyUnknown, unrevTools), refinedRounds
		}
		// 出错或空响应：保留已有 bestDraft，同时报告未回滚的工作区改动（如有）。
		res := finishBest(refRes.Reason, VerifyUnknown, unrevTools)
		res.Err = refRes.Err
		return res, refinedRounds
	}

	// R-03：达到轮次上限时，最后一轮刚修改完的版本并未经过 Critic 复审，必须标为 UNKNOWN（未验证）。
	s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
		Phase: "max_rounds", Round: maxRounds, MaxRounds: maxRounds,
		Verdict: string(VerifyUnknown), Verified: false,
		Summary: fmt.Sprintf("已完成 %d 轮优化，但最终修改版本尚未经复审（UNKNOWN）", refinedRounds),
	}))
	return finishBest("completed", VerifyUnknown, nil), refinedRounds
}

// mutatingToolsSince 返回历史中自 fromIdx 起执行过的可能改动工作区的工具名（去重有序）。
func mutatingToolsSince(msgs []Message, fromIdx int) []string {
	if fromIdx < 0 || fromIdx >= len(msgs) {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range msgs[fromIdx:] {
		for _, tc := range m.ToolCalls {
			switch tc.Name {
			case "Read", "Glob", "Grep", "Task":
				continue
			default:
				if !seen[tc.Name] {
					seen[tc.Name] = true
					out = append(out, tc.Name)
				}
			}
		}
	}
	return out
}

// criticModel 返回用于 Loop 独立审稿的模型：优先使用阶段三配置的 JudgeModel，否则复用主模型。
func (s *Session) criticModel() Model {
	if s.cfg.JudgeModel != nil {
		return s.cfg.JudgeModel
	}
	return s.cfg.Model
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
	cm := s.criticModel()
	req := ModelRequest{
		Model:           cm.Name(),
		System:          loopCriticSystemPrompt,
		Messages:        []Message{{Role: RoleUser, Text: b.String(), Meta: Meta{Timestamp: now()}}},
		Tools:           nil, // 严格隔离：Critic 不暴露任何工具
		MaxTokens:       maxTok,
		Temperature:     0,
		ReasoningEffort: s.cfg.JudgeReasoningEffort,
	}
	if s.cfg.RequestHook != nil {
		s.cfg.RequestHook(req)
	}
	return req
}

// callCritic 以干净单轮流式调用审稿模型（Judge），不发 EvTextDelta，统一计入 UsageLedger 与 CostTracker。
func (s *Session) callCritic(ctx context.Context, req ModelRequest) (res ChatResult, retErr error) {
	if s.cost != nil && s.cost.Exceeded() {
		return ChatResult{}, errBudgetExceeded
	}
	cm := s.criticModel()
	start := now()
	hasUsage := false
	pricing := s.resolvePricing(providerNameOf(cm), cm.Name())
	estIn, estUSD, _ := EstimateRequestCostUSD(req, pricing)
	overrunRisk := false
	if s.cost != nil && estUSD > 0 {
		overrunRisk = s.cost.NoteOverrunRisk(estUSD)
	}
	defer func() {
		estOut := 0
		if !hasUsage && res.Text != "" {
			estOut = estimateText(res.Text)
		}
		s.recordModelCallWithEstimate(RoleJudge, cm, res.Usage, hasUsage, estIn, estOut, overrunRisk, now().Sub(start), retErr)
	}()

	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stream, err := cm.Stream(callCtx, req)
	if err != nil {
		return ChatResult{}, err
	}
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
			hasUsage = true
			res.Usage = Usage{
				InputTokens:      d.UsageIn,
				OutputTokens:     d.UsageOut,
				CacheReadTokens:  d.CacheRead,
				CacheWriteTokens: d.CacheWrite,
			}
			s.emit(usageEvent(s.turn, d.UsageIn, d.UsageOut))
		}
		if d.ToolName != "" || d.ToolArgs != "" || d.ToolID != "" {
			// 供 callCriticWithOptionalTools 收集 Judge 只读工具调用
			var tc *ToolCall
			for i := range res.ToolCalls {
				if i == d.ToolIndex {
					tc = &res.ToolCalls[i]
					break
				}
			}
			for len(res.ToolCalls) <= d.ToolIndex {
				res.ToolCalls = append(res.ToolCalls, ToolCall{})
			}
			tc = &res.ToolCalls[d.ToolIndex]
			if d.ToolID != "" {
				tc.ID = d.ToolID
			}
			if d.ToolName != "" {
				tc.Name += d.ToolName
			}
			if d.ToolArgs != "" {
				tc.Args = append(tc.Args, d.ToolArgs...)
			}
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
