package core

import (
	"math"
	"time"
)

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
	EvLoopProgress  // loop 模式每轮审稿与打磨进度（docs/design/23-loop-mode.md）
)

// Event 是 core -> UI 的单向事件。UI 只读不改。
type Event struct {
	Kind EventKind
	Turn int

	Text      *TextDelta
	ToolStart *ToolStartInfo
	ToolEnd   *ToolEndInfo
	Usage     *UsageInfo
	Loop      *LoopProgressInfo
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
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	CacheHit         bool
}

// CacheHitPercent 计算提示词缓存命中率（0-100）；inTokens<=0 返回 -1（未知）。
func CacheHitPercent(inTokens, cacheRead int) int {
	if inTokens <= 0 {
		return -1
	}
	if cacheRead <= 0 {
		return 0
	}
	if cacheRead >= inTokens {
		return 100
	}
	return int(math.Round(float64(cacheRead) * 100 / float64(inTokens)))
}

// VerifyStatus 表示结果验证状态，与任务终止原因 Reason 独立记录（R-03）。
type VerifyStatus string

const (
	VerifyNone    VerifyStatus = ""        // 非验证型流程
	VerifyPass    VerifyStatus = "PASS"    // 满足明确验收条件 / 审稿通过
	VerifyFail    VerifyStatus = "FAIL"    // 有可复现证据表明未满足
	VerifyUnknown VerifyStatus = "UNKNOWN" // 未验证、审稿失败、无法解析或达上限未复审
	VerifyBlocked VerifyStatus = "BLOCKED" // 明确外部阻塞
)

// LoopProgressInfo 描述 loop 模式一轮审稿与打磨的进度（docs/design/23-loop-mode.md）。
type LoopProgressInfo struct {
	Phase      string   // "reviewing" | "revise" | "pass" | "unknown" | "blocked" | "max_rounds" | "timeout" | "canceled"
	Round      int      // 当前审稿/优化轮次（1-based）
	MaxRounds  int      // 允许的最大优化轮数
	Verdict    string   // "PASS" | "REVISE" | "FAIL" | "UNKNOWN" | "BLOCKED" | ""
	Verified   bool     // 当前交付候选是否已经过有效审稿验证
	Summary    string   // 本轮审稿一句话结论
	Issues     []string // REVISE 时的具体改进清单
	Optional   []string // 可选建议（不触发额外轮次）
	VerifyKind string   // "programmatic+review" | "review-only" | ""
}

// TurnResult 描述一轮结束的原因与验证状态。
type TurnResult struct {
	Reason string // "completed" | "max-turns" | "no-progress" | "canceled" |
	// "error" | "aborted" | "budget-exceeded" | "blocked"（docs/02 §4）
	VerifyStatus VerifyStatus // PASS | FAIL | UNKNOWN | BLOCKED | ""（与 Reason 独立记录）
	Final        string
	Err          error
	TurnsRun     int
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

// 事件构造器（里程碑 138）。
//
// 背景：`Event` 有 6 个指针字段，每个 Kind 只该填其中一个。
// 全项目 22 处构造，全靠手填——填错字段的话，
// 渲染层会发现"这个事件什么数据都没有"，但不会有任何报错。
//
// 已有 `textEvent` 是唯一的构造器。这里把其余高频 Kind 也收进来，
// 至少让"该带什么数据"写在函数名里。

// toolStartEvent 报告一次工具调用开始。
func toolStartEvent(turn int, callID, name, args string) Event {
	return Event{Kind: EvToolStart, Turn: turn, ToolStart: &ToolStartInfo{
		CallID: callID, Name: name, Args: args,
	}}
}

// toolEndEvent 报告一次工具调用结束。
func toolEndEvent(turn int, callID, name, summary, content string, isErr bool) Event {
	return Event{Kind: EvToolEnd, Turn: turn, ToolEnd: &ToolEndInfo{
		CallID: callID, Name: name, Summary: summary,
		Content: content, IsError: isErr,
	}}
}

// turnFinishedEvent 报告一轮结束。
//
// 注意：这里**不带 Turn 字段**——历史上所有 EvTurnFinished 都不带，
// 渲染层也只用 Finished，不读 Turn。保持一致，避免有的带有的不带。
func turnFinishedEvent(r *TurnResult) Event {
	return Event{Kind: EvTurnFinished, Finished: r}
}

// compactedEvent 报告上下文被压缩。
func compactedEvent(turn int, summary string) Event {
	return Event{Kind: EvCompacted, Turn: turn, Text: &TextDelta{Delta: summary}}
}

// pojiaInjectedEvent 报告破甲注入。
func pojiaInjectedEvent(turn int, text string) Event {
	return Event{Kind: EvPojiaInjected, Turn: turn, Text: &TextDelta{Delta: text}}
}

// goalProgressEvent 报告 goal 每轮进度。
func goalProgressEvent(turn int, text string) Event {
	return Event{Kind: EvGoalProgress, Turn: turn, Text: &TextDelta{Delta: text}}
}

// loopProgressEvent 报告 loop 每轮审稿与打磨进度。
func loopProgressEvent(turn int, info *LoopProgressInfo) Event {
	return Event{Kind: EvLoopProgress, Turn: turn, Loop: info}
}

// turnStartedEvent 报告一轮开始。携带的是**即将开始**的轮次号。
func turnStartedEvent(nextTurn int) Event {
	return Event{Kind: EvTurnStarted, Turn: nextTurn}
}

// errorEvent 报告一个错误。
func errorEvent(turn int, err error) Event {
	return Event{Kind: EvError, Turn: turn, Err: err}
}

// usageEvent 报告一次模型调用的 token 用量。
func usageEvent(turn int, in, out int) Event {
	return usageEventWithCache(turn, in, out, 0, 0)
}

// usageEventWithCache 报告一次模型调用的 token 用量（含缓存命中/写入量）。
func usageEventWithCache(turn, in, out, cacheRead, cacheWrite int) Event {
	return Event{Kind: EvUsage, Turn: turn, Usage: &UsageInfo{
		InputTokens:      in,
		OutputTokens:     out,
		CacheReadTokens:  cacheRead,
		CacheWriteTokens: cacheWrite,
		CacheHit:         cacheRead > 0,
	}}
}

// textDoneEvent 报告一段流式文本结束。
// text 是整段的完整内容（渲染层可据此做收尾处理）。
func textDoneEvent(turn int, text string) Event {
	return Event{Kind: EvTextDone, Turn: turn, Text: &TextDelta{Delta: text}}
}

// BashChangeHeader 是"Bash 改动无法回滚"提示的标题。
//
// 放在 core 是因为它被两处拼接、两处识别：
//   - cmd/happy 的单次任务路径（拼进 res.Final）
//   - cmd/happy 的 liveSession.Run（同上）
//   - internal/tui 的 REPL（要从 res.Final 里找出这段单独打印）
//
// 里程碑 167：REPL 原来丢弃 Run 的返回值，这段提示在交互模式下根本看不到。
// 用同一个常量，就不会出现"改了措辞但识别不到"的错位。
const BashChangeHeader = "（Bash 执行期间工作区里这些文件发生了变化；它们不经过快照，/undo 回滚不了。注意：可能包含后台进程写入，不一定都是这条命令改的：）"
