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
}

// TextEvent 便捷构造文本增量事件。
func textEvent(turn int, d string) Event {
	return Event{Kind: EvTextDelta, Turn: turn, Text: &TextDelta{Delta: d}}
}

// now 便于测试注入。
var now = time.Now
