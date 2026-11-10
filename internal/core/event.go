package core

import "time"

// EventKind 是 core 发往 UI 的事件类型。
type EventKind int

const (
	EvTurnStarted EventKind = iota
	EvTextDelta
	EvTextDone
	EvToolStart
	EvToolEnd
	EvUsage
	EvTurnFinished
	EvError
	EvPojiaInjected // 破甲注入（docs/11 §8）
	EvCompacted     // 上下文已压缩（docs/04 §3）
	EvGoalProgress  // goal 模式每轮进度（docs/14 §4.3 M13）
)

// Event 是 core -> UI 的单向事件。UI 只读不改。
type Event struct {
	Kind EventKind
	Turn int

	Text      *TextDelta
	ToolStart *ToolStartInfo
	ToolEnd   *ToolEndInfo
	Usage     *UsageInfo
	Finished  *TurnResult
	Err       error
}

// TextDelta 是流式文本增量。
type TextDelta struct {
	Delta string
}

// ToolStartInfo 表示某个工具开始执行。
type ToolStartInfo struct {
	CallID string
	Name   string
	Args   string // 人类可读摘要
}

// ToolEndInfo 表示某个工具执行结束。
type ToolEndInfo struct {
	CallID   string
	Name     string
	Summary  string
	IsError  bool
	ExitCode int // 仅 Bash 有意义
	// Content 是工具的完整返回文本（只在需要落盘恢复时使用，
	// UI 渲染仍用 Summary）。为空表示调用方不关心。
	Content string
}

// UsageInfo 是 token 用量。
type UsageInfo struct {
	InputTokens  int
	OutputTokens int
	CacheHit     bool
}

// TurnResult 描述一轮结束的原因。
type TurnResult struct {
	Reason string // "completed" | "max-turns" | "no-progress" | "canceled" |
	// "error" | "aborted" | "budget-exceeded" | "blocked"（docs/02 §4）
	Final    string
	Err      error
	TurnsRun int
	// InputTokens / OutputTokens 是本轮的 token 用量汇总。
	//
	// 里程碑 135：这两个数一直有（CostTracker 在统计），但**从来没有展示过**——
	// 用户只能通过 --cost-budget 间接感知"钱花超了"，
	// 平时完全不知道自己这轮用了多少。加上之后可以在回合结束时给一行提示。
	InputTokens  int
	OutputTokens int
}

// TextEvent 便捷构造文本增量事件。
func textEvent(turn int, d string) Event {
	return Event{Kind: EvTextDelta, Turn: turn, Text: &TextDelta{Delta: d}}
}

// now 便于测试注入。
var now = time.Now

// newTurnResult 是 TurnResult 的**唯一构造入口**。
//
// 为什么需要（里程碑 137）：
// "每条出口都要带 token" 这件事，前面踩了五次——
// 里程碑 43（9 个终止点只修了 1 个）、92（两条组装路径）、
// 117/122（两份 taskkill）、133（两条渲染路径）、135/136（4 个 TurnResult 构造点）。
//
// 里程碑 136 加了 AST 检查兜底，但那只是"事后报警"。
// 收成一个构造器之后，新增出口时**编译器**就会提醒你填这几个字段——
// 比 AST 检查更早一步。
//
// Final 由调用方组装（各出口的文案不同），这里只负责必须一致的那几项。
func newTurnResult(reason string, turns, inTokens, outTokens int) TurnResult {
	return TurnResult{
		Reason:       reason,
		TurnsRun:     turns,
		InputTokens:  inTokens,
		OutputTokens: outTokens,
	}
}
