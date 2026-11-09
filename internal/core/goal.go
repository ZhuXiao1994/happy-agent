package core

import (
	"context"
	"fmt"
	"strings"
)

// GoalConfig 是 goal 模式的配置（docs/14 §4）。
type GoalConfig struct {
	Objective   string // 完成判据
	MaxTurns    int
	NoProgress  int
	ReportEvery bool // 每轮末报告进度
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

// BuildGoalSystem 把判据写入 system prompt。
func BuildGoalSystem(base, objective string) string {
	if strings.TrimSpace(objective) == "" {
		return base
	}
	return base + fmt.Sprintf(goalSystemFragment, objective)
}

// RunGoal 以 goal 语义跑一轮：反复推进直到判据满足或触顶。
// 返回最终结果与完成状态。
func (s *Session) RunGoal(ctx context.Context, userText string, gcfg GoalConfig) (TurnResult, bool) {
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

	for {
		outer++
		if outer > maxOuter {
			res := TurnResult{Reason: "max-turns", TurnsRun: outer}
			res.Final = "（goal 达到外层轮次上限，停止）"
			return res, false
		}
		s.hideGoalCheck = true
		res := s.Run(ctx, userText)
		s.hideGoalCheck = false
		if res.Reason == "error" {
			return res, false
		}

		// 解析判据
		status, evidence := ParseGoalCheck(res.Final)
		res.Final = StripGoalCheck(res.Final)

		switch status {
		case "met":
			return res, true
		case "blocked":
			res.Reason = "blocked"
			res.Final += "\n\n[goal 报告] 受阻：" + evidence
			return res, false
		}

		if res.Reason == "max-turns" || res.Reason == "no-progress" || res.Reason == "canceled" {
			return res, false
		}

		if status == "" {
			// 模型没输出判定块：视为 not_met，继续推进（docs/14 §4.3）
			userText = "继续推进目标，并在本轮末尾给出 <goal_check> 判定。"
		} else {
			userText = "判据尚未满足。继续推进，并给出 <goal_check> 判定。"
		}
	}
}
