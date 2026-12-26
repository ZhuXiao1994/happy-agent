package core

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// GoalConfig 是 goal 模式的配置（docs/14 §4 & V113-I03）。
type GoalConfig struct {
	Objective   string // 完成判据
	MaxTurns    int
	NoProgress  int
	ReportEvery bool // 每轮末报告进度
	// MaxDuration 是总时长上限；<=0 时用 defaultGoalMaxDuration（20 分钟）。
	MaxDuration time.Duration
	// Check 可选：程序化验证命令规格（设置后绝不静默忽略，声明 met 前必须实际通过 check）。
	Check       *CheckSpec
	CheckRunner CheckRunner
}

// goalSystemFragment 注入到 system prompt 末尾，要求模型每轮末输出结构化判定（docs/14 §4.3）。
const goalSystemFragment = `

<goal_mode>
你的目标判据：%s

每一轮回复的最后，必须追加下面这个块（不放进代码围栏），用于判定进度：

<goal_check>
status: met | not_met | blocked
evidence: <一句话说明依据，例如跑了什么命令、看到什么输出>
</goal_check>

判定规则：
- met：上面判据已满足，任务完成。
- not_met：还没满足，继续推进。
- blocked：遇到无法自行解决的外部阻塞（缺少凭据、目标不存在）。
  不要因为"难"或"不确定"就报 blocked。
</goal_mode>`

// ParseGoalCheck 解析模型输出里的 <goal_check> 块。
func ParseGoalCheck(text string) (status, evidence string) {
	i := strings.Index(text, "<goal_check>")
	if i < 0 {
		return "", ""
	}
	j := strings.Index(text[i:], "</goal_check>")
	if j < 0 {
		rest := text[i+len("<goal_check>"):]
		return scanGoalFields(rest)
	}
	block := text[i+len("<goal_check>") : i+j]
	return scanGoalFields(block)
}

func scanGoalFields(block string) (status, evidence string) {
	for _, line := range strings.Split(block, "\n") {
		l := strings.TrimSpace(line)
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "status:") {
			status = strings.ToLower(strings.TrimSpace(l[len("status:"):]))
		} else if strings.HasPrefix(low, "evidence:") {
			evidence = strings.TrimSpace(l[len("evidence:"):])
		}
	}
	return
}

// StripGoalCheck 从文本里移除 <goal_check> 块（不展示给用户）。
func StripGoalCheck(text string) string {
	i := strings.Index(text, "<goal_check>")
	if i < 0 {
		return text
	}
	j := strings.Index(text[i:], "</goal_check>")
	if j < 0 {
		return strings.TrimSpace(text[:i])
	}
	return strings.TrimSpace(text[:i] + text[i+j+len("</goal_check>"):])
}

// SetSystem 更新当前会话的 system prompt（供 goal 判据动态更新使用，保留全部历史上下文，R-05）。
func (s *Session) SetSystem(sys string) { s.cfg.System = sys }

// BuildGoalSystem 把判据写入 system prompt。
func BuildGoalSystem(base, objective string) string {
	if strings.TrimSpace(objective) == "" {
		return base
	}
	return base + fmt.Sprintf(goalSystemFragment, objective)
}

// defaultGoalMaxDuration 是 goal 模式的总时长上限（可用 GoalConfig.MaxDuration 覆盖）。
const defaultGoalMaxDuration = 20 * time.Minute

// RunGoal 以 goal 语义跑一轮：反复推进直到判据满足或触顶。
// 返回最终结果与完成状态。
func (s *Session) RunGoal(ctx context.Context, userText string, gcfg GoalConfig) (TurnResult, bool) {
	s.Ledger().AddAcceptance(gcfg.Objective)
	s.Ledger().UpdateCheckpoint("goal", 0, 0, s.cost, "")
	maxTurns := gcfg.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 200
	}

	// 外层循环保护：RunGoal 可能反复调用 s.Run，
	// 必须有自己的总轮数上限，否则判据永不满足时会无限循环（真实风险）。
	maxOuter := gcfg.MaxTurns
	if maxOuter <= 0 {
		maxOuter = 200
	}
	outer := 0
	// goal 全程累计的 token，由 goalFinish 带进 TurnResult（里程碑 136）。
	goalInTokens, goalOutTokens := 0, 0
	var lastOutput string // 上一轮的产出，供超时时保留

	// 总时长上限：maxOuter×MaxTurns 最坏可达数万次模型调用。
	// 实测一个方向错误的目标（访问不存在的资源）能持续消耗十几分钟而不产出，
	// 用户会以为程序卡死。给一个明确的墙钟上限。
	maxDuration := gcfg.MaxDuration
	if maxDuration <= 0 {
		maxDuration = defaultGoalMaxDuration
	}
	deadline := time.Now().Add(maxDuration)

	// 同时接受外部取消，并构造统一任务级 deadline 传给每一轮内层 s.Run（R-04）。
	if dl, ok := ctx.Deadline(); ok {
		if dl.Before(deadline) {
			deadline = dl
		}
	}
	goalCtx, cancelGoal := context.WithDeadline(ctx, deadline)
	defer cancelGoal()
	isGoalTimeout := func() bool {
		return ctx.Err() == nil && goalCtx.Err() == context.DeadlineExceeded
	}

	for {
		outer++
		// goalFinish 统一带上最后一轮的产出，避免"跑了很久只拿到一句提示"。
		goalFinish := func(reason, note string) TurnResult {
			prev := strings.TrimSpace(lastOutput)
			res := newTurnResult(reason, outer, goalInTokens, goalOutTokens)
			res.VerifyStatus = VerifyUnknown
			switch {
			case prev != "" && note != "":
				res.Final = prev + "\n\n" + note
			case prev != "":
				res.Final = prev
			default:
				res.Final = note
			}
			return res
		}
		// withTotals 确保所有直接返回内层 TurnResult 的分支都带上全程累计用量（P1-03）。
		withTotals := func(r TurnResult) TurnResult {
			r.InputTokens = goalInTokens
			r.OutputTokens = goalOutTokens
			return r
		}
		if outer > maxOuter {
			return goalFinish("max-turns", "（goal 达到外层轮次上限，停止）"), false
		}
		if ctx.Err() != nil {
			return goalFinish("canceled", "（已取消）"), false
		}
		if isGoalTimeout() || time.Now().After(deadline) {
			return goalFinish("goal-timeout", fmt.Sprintf(
				"（goal 已达到时长上限 %s，停止。可以放宽 limits.goal_max_minutes 或拆分目标后重试）",
				maxDuration)), false
		}
		if s.cost != nil && s.cost.Exceeded() {
			return goalFinish("budget-exceeded", "（成本预算已用完，停止）"), false
		}
		s.hideGoalCheck = true
		res := s.Run(goalCtx, userText)
		s.hideGoalCheck = false
		goalInTokens += res.InputTokens
		goalOutTokens += res.OutputTokens

		if isGoalTimeout() {
			return goalFinish("goal-timeout", fmt.Sprintf(
				"（goal 已达到时长上限 %s，停止。可以放宽 limits.goal_max_minutes 或拆分目标后重试）",
				maxDuration)), false
		}
		// 非正常完成原因（error / canceled / aborted / budget-exceeded / max-turns /
		// no-progress / turn-timeout / empty-response / content-filter / incomplete-stop）
		// 一律立即停止外层推进，不得忽略终止信号继续执行（R-04）。
		if res.Reason != "completed" {
			r := withTotals(res)
			r.VerifyStatus = VerifyUnknown
			return r, false
		}

		// 解析判据
		status, evidence := ParseGoalCheck(res.Final)
		res.Final = StripGoalCheck(res.Final)
		lastOutput = res.Final // 剥掉 goal_check 之后再留存

		// M13：每轮报告进度（docs/14 §4.3）。
		s.emit(goalProgressEvent(s.turn, fmt.Sprintf("🎯 goal 进度 [turn %d/%d] %s",
			outer, maxOuter, goalStatusLabel(status, evidence))))

		switch status {
		case "met":
			// V113-I03：若配置了程序化 check，声明 met 前必须实际运行并通过，绝不静默忽略！
			if gcfg.Check != nil && strings.TrimSpace(gcfg.Check.Command) != "" {
				cr := s.runProgrammaticCheck(goalCtx, *gcfg.Check, gcfg.CheckRunner)
				if !cr.Passed {
					if stopLoop, reason, vs, _, _, summary := classifyNonExecutedCheck(cr, isGoalTimeout()); stopLoop {
						r := withTotals(res)
						r.Reason = reason
						r.VerifyStatus = vs
						if summary != "" {
							r.Final = strings.TrimSpace(r.Final) + "\n\n[goal 校验中止] " + summary
						}
						s.UsageLedger().SetTaskVerifyStatus(s.activeTaskID(), vs)
						return r, false
					}
					failMsg := fmt.Sprintf("程序化验证命令 `%s` 失败（exit=%d）：%s",
						cr.Command, cr.ExitCode, summarizeValidationOutput(cr.Output, true))
					s.emit(goalProgressEvent(s.turn, fmt.Sprintf("🎯 goal 进度 [turn %d/%d] 校验未通过：%s",
						outer, maxOuter, failMsg)))
					if s.cost != nil && s.cost.Exceeded() {
						return goalFinish("budget-exceeded", s.cost.StopNote()), false
					}
					userText = fmt.Sprintf("你声明判据已满足，但程序化验证未通过：%s\n请修复问题后重新验证，再给出 <goal_check> 判定。", failMsg)
					continue
				}
			}
			r := withTotals(res)
			r.VerifyStatus = VerifyPass
			s.UsageLedger().SetTaskVerifyStatus(s.activeTaskID(), VerifyPass)
			return r, true
		case "blocked":
			r := withTotals(res)
			r.Reason = "blocked"
			r.VerifyStatus = VerifyBlocked
			r.Final += "\n\n[goal 报告] 受阻：" + evidence
			s.UsageLedger().SetTaskVerifyStatus(s.activeTaskID(), VerifyBlocked)
			return r, false
		}

		if s.cost != nil && s.cost.Exceeded() {
			return goalFinish("budget-exceeded", "（成本预算已用完，停止）"), false
		}

		if status == "" {
			// 模型没输出判定块：视为 not_met，继续推进（docs/14 §4.3）
			userText = "继续推进目标，并在本轮末尾给出 <goal_check> 判定。"
		} else {
			userText = "判据尚未满足。继续推进，并给出 <goal_check> 判定。"
		}
	}
}

// goalStatusLabel 把判定状态翻译成给用户看的短语。
func goalStatusLabel(status, evidence string) string {
	switch status {
	case "met":
		return "判据已满足"
	case "blocked":
		return "受阻：" + evidence
	case "", "not_met":
		if evidence != "" {
			return "未满足：" + evidence
		}
		return "未满足，继续推进"
	}
	return status
}
