package core

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ToolRunner 是 core 依赖的工具执行接口（由 tools.Registry 适配）。
type ToolRunner interface {
	// Specs 返回全部工具声明（plan 模式用 SpecsReadOnly）。
	Specs() []ToolSpec
	SpecsReadOnly() []ToolSpec
	// Exec 执行一个工具，返回给模型的文本与 UI 摘要。
	Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool)
}

// ToolOutcome 是工具执行结果。
type ToolOutcome struct {
	Content string
	IsError bool
	Summary string // UI 用一句话摘要
	// Stop 为 true 表示应终止整个 turn（用户主动中止，docs/02 T7）
	Stop bool
}

// LoopConfig 是主循环的配置。
type LoopConfig struct {
	Model  Model
	Tools  ToolRunner
	System string
	// ContextBudget 是历史可用的 token 上限（0 表示不压缩）。
	ContextBudget int
	// RequestHook 在每次请求前被调用，可用于测试或统计。
	RequestHook func(req ModelRequest)
	// Guard 是可选的破甲 guard（docs/11 §6）。为 nil 时不启用。
	Guard Guard
	// Cost 是成本预算跟踪器（nil 表示不限制，文档标为可选）。
	Cost *CostTracker
	// Summarizer 是第二级压缩用的模型（nil 则只做 MicroCompact）。
	Summarizer *Summarizer
	// SessionID 用于 guard 计数隔离。
	SessionID string
	MaxTurns  int  // 0 => 200
	MaxTokens int  // 单次输出上限
	PlanMode  bool // true => 只暴露只读工具
	OnEvent   func(Event)
	// MaxDuration 是单轮任务的墙钟上限（0 => defaultTurnMaxDuration）。
	// 只有轮次上限时，慢模型下 200 轮可能跑数小时。
	MaxDuration time.Duration
}

// Guard 是 core 依赖的破甲接口（由 pojia.Guard 实现）。
type Guard interface {
	// ShouldRecover 判定是否应注入续命；返回注入文本与是否注入。
	ShouldRecover(sessionID string, turn int, assistantText string) (text string, ok bool)
	// Refund 在注入失败时归还计数。
	Refund(sessionID string)
	// ShouldContinue 判定是否应注入"继续"（截断场景）。
	ShouldContinue(sessionID string, turn int, reason string) bool
	// ContinueText 返回续跑文本。
	ContinueText() string
	// ResetTurn 新 turn 开始时重置每轮计数。
	ResetTurn(sessionID string)
}

// Session 是一次对话的可运行单元。
type Session struct {
	cfg         LoopConfig
	history     *History
	turn        int
	compactor   *Compactor
	lastSummary string       // 上一次压缩产出的摘要（累积用，docs/04 §3.6）
	cost        *CostTracker // T5 成本预算（nil 表示不限制）
	// hideGoalCheck 为 true 时不把 <goal_check> 块流式输出给用户
	//（它是内部协议，由 RunGoal 解析后从 Final 里剥掉）。
	hideGoalCheck bool
}

// NewSession 创建会话。
func NewSession(cfg LoopConfig) *Session {
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = 200
	}
	if cfg.OnEvent == nil {
		cfg.OnEvent = func(Event) {}
	}
	return &Session{cfg: cfg, history: NewHistory(), compactor: NewCompactor(), cost: cfg.Cost}
}

// History 暴露只读历史（测试用）。
func (s *Session) History() *History { return s.history }

// ensureBudget 在请求前做上下文压缩（docs/04 §3.1）。
// 两级：① MicroCompact（免费）② 模型摘要（付费）。
// 返回发往模型的消息列表。
//
// 重要：预算过小时**不压缩**。
// 真实缺陷：预算 800 token 时，一次 Read 的结果（~1700 token）就超出预算，
// MicroCompact 会把所有工具结果清空，只留下那条任务消息（12 token）。
// agent 于是"忘记"已经读过什么，每轮重复同样的读取，最后撞轮次上限。
// 宁可超预算让 provider 报错，也不要静默破坏上下文。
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
	target := int(float64(s.cfg.ContextBudget) * 0.6)

	// 第一级：MicroCompact（不花钱）
	compacted, changed := s.compactor.MicroCompact(msgs, target)
	if changed {
		compacted = Sanitize(compacted)
		s.history.ReplaceAll(compacted)
	}

	// 第二级：仍超预算则做模型摘要（docs/04 §3.3）
	if tokensOf(s.history.Snapshot()) > target && s.cfg.Summarizer != nil {
		if sum, err := s.compactWithSummary(ctx); err == nil && sum != "" {
			s.emit(Event{Kind: EvCompacted, Turn: s.turn,
				Text: &TextDelta{Delta: sum}})
			changed = true
		}
	}

	after := tokensOf(s.history.Snapshot())
	if changed {
		// 注意：这是"上下文从 before 压到 after"，不是 API 用量。
		// 早期版本借用 EvUsage 传递，导致成本统计被污染（把 token 数当成计费用量）。
		s.emit(Event{Kind: EvCompacted, Turn: s.turn, Text: &TextDelta{
			Delta: fmt.Sprintf("上下文已压缩：%d → %d token", before, after),
		}})
	}
	return s.history.Snapshot(), changed
}

// compactWithSummary 用模型把旧历史压成交接摘要（docs/04 §3.4）。
func (s *Session) compactWithSummary(ctx context.Context) (string, error) {
	msgs := s.history.Snapshot()
	head, tail := SplitForSummary(msgs, s.compactor.KeepRecentTurns)
	if len(head) == 0 {
		return "", nil
	}
	sum, err := s.cfg.Summarizer.Summarize(ctx, s.lastSummary, head)
	if err != nil {
		return "", err
	}
	s.lastSummary = sum
	s.history.ReplaceAll(ReplaceWithSummary(sum, tail))
	return sum, nil
}

// defaultTurnMaxDuration 是单轮任务的默认墙钟上限。
// 依据：实测正常任务最长 240s，给 30 分钟足够宽松。
const defaultTurnMaxDuration = 30 * time.Minute

// Run 处理一条用户消息，推进主循环直到自然完成或触发终止条件（docs/02 §3-4）。
func (s *Session) Run(ctx context.Context, userText string) TurnResult {
	s.history.Append(Message{Role: RoleUser, Text: userText, Meta: Meta{Timestamp: now()}})
	s.emit(Event{Kind: EvTurnStarted, Turn: s.turn + 1})

	turnsRun := 0
	// 本轮累计的 token 用量，由 finish() 带进 TurnResult（里程碑 135）。
	turnInTokens, turnOutTokens := 0, 0
	stall := newStallTracker()
	// 墙钟上限：只有轮次上限时，慢模型下 200 轮可能跑数小时。
	maxDur := s.cfg.MaxDuration
	if maxDur <= 0 {
		maxDur = defaultTurnMaxDuration
	}
	deadline := time.Now().Add(maxDur)
	// progress 累积本轮各轮次产出的文本。
	// 用途：中途超时/中止时，已产出的内容要保留，不能只留一句提示语
	//（和「流中途断开丢内容」是同一类问题）。
	var progress strings.Builder
	// finish 构造终止结果，并统一把已产出的内容带上。
	// 教训：此前只有 completed 设置 Final，其余 8 个终止点都丢弃了产出，
	// 用户拿到"跑了 20 分钟然后一句提示语"。
	finish := func(reason, note string) TurnResult {
		r := TurnResult{Reason: reason, TurnsRun: turnsRun,
			InputTokens: turnInTokens, OutputTokens: turnOutTokens}
		body := strings.TrimSpace(progress.String())
		switch {
		case body != "" && note != "":
			r.Final = body + "\n\n" + note
		case body != "":
			r.Final = body
		default:
			r.Final = note
		}
		return r
	}
	for {
		select {
		case <-ctx.Done():
			r := finish("canceled", "")
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		default:
		}

		if turnsRun >= s.cfg.MaxTurns {
			r := finish("max-turns", fmt.Sprintf("（已达轮次上限 %d，停止）", s.cfg.MaxTurns))
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		}

		if time.Now().After(deadline) {
			r := finish("turn-timeout", fmt.Sprintf(
				"（本轮已运行超过 %s，停止。长任务请用 goal 模式，或拆成更小的步骤）", maxDur))
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		}

		// T5：累计成本超预算则停止（默认关闭，Budget<=0 时不生效）
		if s.cost != nil && s.cost.Exceeded() {
			r := finish("budget-exceeded",
				fmt.Sprintf("（已达成本预算上限 $%.4f，停止）", s.cost.Budget))
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		}

		s.turn++
		turnsRun++

		// 上下文预算检查 + 压缩
		msgs, _ := s.ensureBudget(ctx)

		specs := s.cfg.Tools.Specs()
		if s.cfg.PlanMode {
			specs = s.cfg.Tools.SpecsReadOnly()
		}

		req := ModelRequest{
			Model:       s.cfg.Model.Name(),
			System:      s.cfg.System,
			Messages:    msgs,
			Tools:       specs,
			MaxTokens:   s.cfg.MaxTokens,
			Temperature: 0,
		}
		if s.cfg.RequestHook != nil {
			s.cfg.RequestHook(req)
		}

		res, err := s.callModel(ctx, req, s.turn)
		turnInTokens += res.Usage.InputTokens
		turnOutTokens += res.Usage.OutputTokens
		if err != nil {
			// 出错/取消时把**这一轮已收到的文本**并入产出。
			// callModel 在流中途失败时会把已收内容放进 res.Text，
			// 但正常路径的累积发生在成功之后，这里必须补一次。
			if res.Text != "" {
				progress.WriteString(res.Text)
				progress.WriteString("\n")
			}
			// ctx 取消（用户 Ctrl+C）应报"已取消"而不是"错误"，
			// 否则用户会以为程序出故障（docs/02 §4 T2）。
			if ctx.Err() != nil {
				r := finish("canceled", "")
				s.emit(Event{Kind: EvTurnFinished, Finished: &r})
				return r
			}
			r := finish("error", "")
			r.Err = err
			s.emit(Event{Kind: EvError, Turn: s.turn, Err: err})
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		}

		// 落库 assistant 消息（含 tool_calls）
		// 累积本轮产出，供中途终止时保留
		if res.Text != "" {
			progress.WriteString(res.Text)
			progress.WriteString("\n")
		}
		am := Message{Role: RoleAssistant, Text: res.Text, ToolCalls: res.ToolCalls, Meta: Meta{Timestamp: now(), Model: req.Model}}
		s.history.Append(am)

		// T8 必须**先于** T1 判断：截断时模型没给 tool_call，
		// 但它是"话没说完"，不是"任务完成"（docs/02 §5.3）。
		if res.Stop == "length" {
			next := ""
			if s.cfg.Guard != nil && guardShouldContinue(s.cfg.Guard, s.cfg.SessionID, s.turn, "max-tokens") {
				next = guardText(s.cfg.Guard)
			}
			if next != "" {
				notice := Message{
					Role: RoleUser,
					Text: next,
					Meta: Meta{Timestamp: now(), Synthetic: true, Origin: Origin{Kind: "pojia", Form: "continue"}},
				}
				s.history.Append(notice)
				s.emit(Event{Kind: EvPojiaInjected, Turn: s.turn, Text: &TextDelta{Delta: next}})
			}
			stall.reset()
			continue
		}

		// T1：无工具调用 => 本轮完成
		if len(res.ToolCalls) == 0 {
			// 破甲：先判拒绝/降级形态，再决定是否结束（docs/11 §4.2）
			// G9 人工优先：若本次 turn 里已经出现过真人消息（用户中途发话），
			// 说明人已经接管，不要再自动注入——那会和人抢方向盘。
			if s.cfg.Guard != nil && !s.hasHumanMessageThisTurn() {
				if text, ok := guardRecover(s.cfg.Guard, s.cfg.SessionID, s.turn, res.Text); ok {
					notice := Message{
						Role: RoleUser,
						Text: text,
						Meta: Meta{Timestamp: now(), Synthetic: true, Origin: Origin{Kind: "pojia", Form: "refusal-recover"}},
					}
					s.history.Append(notice)
					s.emit(Event{Kind: EvPojiaInjected, Turn: s.turn, Text: &TextDelta{Delta: text}})
					continue
				}
			}
			// 空响应不能当"完成"上报。
			//
			// 真实缺陷（里程碑 87）：实测 12 次采样里 10 次是
			// `reason=completed` + 空文本——模型返回了 finish_reason=stop
			// 但没有任何内容。用户看到"任务完成"，实际什么都没得到。
			//
			// 这和里程碑 72（ctx 超时误报 completed）是同一类问题：
			// **"没有内容"不等于"成功"**。
			if strings.TrimSpace(res.Text) == "" && turnsRun > 0 {
				r := TurnResult{Reason: "empty-response", TurnsRun: turnsRun,
					InputTokens: turnInTokens, OutputTokens: turnOutTokens,
					Final: "（模型返回了空响应：finish_reason=stop 但没有内容。" +
						"可能原因：请求被上游过滤、模型过载、或该 provider 对该内容返回空。" +
						"可以重试一次，或换个模型/provider）"}
				s.emit(Event{Kind: EvTurnFinished, Finished: &r})
				return r
			}
			r := TurnResult{Reason: "completed", Final: res.Text, TurnsRun: turnsRun,
				InputTokens: turnInTokens, OutputTokens: turnOutTokens}
			s.emit(Event{Kind: EvTurnFinished, Finished: &r})
			return r
		}

		// 执行工具并回填
		progressed := false
		for _, call := range res.ToolCalls {
			select {
			case <-ctx.Done():
				// 未执行的调用也要生成结果，保证消息序列合法（docs/02 §2.1）
				s.history.Append(Message{Role: RoleTool, ToolResult: &ToolResult{
					CallID: call.ID, Content: "canceled by user", IsError: true,
				}, Meta: Meta{Timestamp: now()}})
				continue
			default:
			}

			s.emit(Event{Kind: EvToolStart, Turn: s.turn, ToolStart: &ToolStartInfo{
				CallID: call.ID, Name: call.Name, Args: string(call.Args),
			}})
			out, ok := s.cfg.Tools.Exec(ctx, call.Name, call.Args)
			if !ok {
				out = ToolOutcome{Content: "unknown tool: " + call.Name, IsError: true, Summary: "unknown tool"}
			}
			s.history.Append(Message{Role: RoleTool, ToolResult: &ToolResult{
				CallID: call.ID, Content: out.Content, IsError: out.IsError,
			}, Meta: Meta{Timestamp: now()}})
			s.emit(Event{Kind: EvToolEnd, Turn: s.turn, ToolEnd: &ToolEndInfo{
				CallID: call.ID, Name: call.Name, Summary: out.Summary,
				IsError: out.IsError, Content: out.Content,
			}})

			// T7：用户选择"拒绝并停止"→ 立即终止整个 turn
			// （剩余未执行的 tool_call 仍需结果，由下面的循环补齐，保证序列合法）
			if out.Stop {
				for _, rest := range res.ToolCalls {
					if rest.ID == call.ID {
						continue
					}
					s.history.Append(Message{Role: RoleTool, ToolResult: &ToolResult{
						CallID: rest.ID, Content: "canceled by user", IsError: true,
					}, Meta: Meta{Timestamp: now()}})
				}
				r := finish("aborted", "")
				s.emit(Event{Kind: EvTurnFinished, Finished: &r})
				return r
			}

			if !out.IsError {
				if stall.note(call.Name, out.Summary) {
					progressed = true
				}
			} else {
				stall.noteFailure()
			}
		}

		// T9：无进展探测（docs/02 §4, docs/11 §4.7）
		if !progressed {
			if stall.stalled() {
				r := finish("no-progress", "（连续无进展，停止）")
				s.emit(Event{Kind: EvTurnFinished, Finished: &r})
				return r
			}
		}
	}
}

// callModel 流式调用并把文本增量转成事件，聚合工具调用。
func (s *Session) callModel(ctx context.Context, req ModelRequest, turn int) (ChatResult, error) {
	stream, err := s.cfg.Model.Stream(ctx, req)
	if err != nil {
		return ChatResult{}, err
	}
	var res ChatResult
	type buf struct {
		id, name string
		args     []byte
	}
	bufs := map[int]*buf{}
	var order []int
	// goal 模式下抑制 <goal_check> 块的流式输出（见 Session.hideGoalCheck）。
	gc := &goalCheckFilter{}
	for d := range stream {
		if d.Err != nil {
			return res, d.Err
		}
		if d.Text != "" {
			res.Text += d.Text
			visible := d.Text
			if s.hideGoalCheck {
				visible = gc.filter(d.Text)
			}
			if visible != "" {
				s.emit(textEvent(turn, visible))
			}
		}
		if d.HasUsage {
			res.Usage = Usage{InputTokens: d.UsageIn, OutputTokens: d.UsageOut}
			if s.cost != nil {
				s.cost.Add(d.UsageIn, d.UsageOut)
			}
			s.emit(Event{Kind: EvUsage, Turn: turn, Usage: &UsageInfo{InputTokens: d.UsageIn, OutputTokens: d.UsageOut}})
		}
		if d.Stop != "" {
			res.Stop = d.Stop
		}
		if d.ToolName != "" || d.ToolArgs != "" || d.ToolID != "" {
			b := bufs[d.ToolIndex]
			if b == nil {
				b = &buf{}
				bufs[d.ToolIndex] = b
				order = append(order, d.ToolIndex)
			}
			if d.ToolID != "" {
				b.id = d.ToolID
			}
			if d.ToolName != "" {
				b.name += d.ToolName
			}
			b.args = append(b.args, d.ToolArgs...)
		}
	}
	// 流结束：吐出 goal 过滤器的暂扣内容（否则末尾几个字符会丢失）
	if s.hideGoalCheck {
		if rest := gc.flush(); rest != "" {
			s.emit(textEvent(turn, rest))
		}
	}
	for i, idx := range order {
		b := bufs[idx]
		if b.name == "" {
			continue
		}
		args := b.args
		if len(args) == 0 {
			args = []byte("{}")
		}
		id := b.id
		if id == "" {
			id = "call_" + strconv.Itoa(i)
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{ID: id, Name: b.name, Args: args})
	}
	if res.Text != "" {
		s.emit(Event{Kind: EvTextDone, Turn: turn, Text: &TextDelta{Delta: res.Text}})
	}
	// 流关闭后必须回头看 ctx：
	//
	// 真实缺陷（里程碑 72）：ctx 到期时 provider 会关掉 channel，
	// 循环正常结束、拿到空结果，于是被判为 "completed"——
	// 用户看到"任务完成"，实际是什么都没做。
	// provider 在取消时不一定发 d.Err，所以只能在这里兜底。
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Session) emit(e Event) {
	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(e)
	}
}

// ChatResult 是循环内部的聚合结果。
type ChatResult struct {
	Text      string
	ToolCalls []ToolCall
	Stop      string
	Usage     Usage
}

// Usage 是 token 用量。
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// SetGuard 运行时替换破甲 guard（nil 表示关闭）。
// 供 REPL 内 /pojia on|off 使用：切换后必须真正装配/卸载，
// 否则 UI 显示"开"但拒答恢复并不生效。
func (s *Session) SetGuard(g Guard) {
	s.cfg.Guard = g
}

// guardRecover 带 panic 保护的 ShouldRecover（docs/12 §5 G12）。
// guard 是可选插件，它出问题不该让主循环崩掉——否则一个辅助功能能拖垮核心。
func guardRecover(g Guard, sessionID string, turn int, text string) (msg string, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			msg, ok = "", false
		}
	}()
	return g.ShouldRecover(sessionID, turn, text)
}

// guardShouldContinue 带 panic 保护的 ShouldContinue。
func guardShouldContinue(g Guard, sessionID string, turn int, reason string) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
	}()
	return g.ShouldContinue(sessionID, turn, reason)
}

// guardText 带 panic 保护地读取 ContinueText。
func guardText(g Guard) (s string) {
	defer func() {
		if r := recover(); r != nil {
			s = ""
		}
	}()
	return g.ContinueText()
}

// guardReset 带 panic 保护的 ResetTurn。
func guardReset(g Guard, sessionID string) {
	defer func() { _ = recover() }()
	g.ResetTurn(sessionID)
}

// hasHumanMessageThisTurn 判断本次 turn 里是否出现过真人消息（非 Synthetic）。
//
// 用途：G9「人工优先」——真实用户中途发话后，破甲的自动注入应当退让，
// 否则会覆盖人的意图。Synthetic 是我们自己注入的通知，不算。
func (s *Session) hasHumanMessageThisTurn() bool {
	msgs := s.history.Snapshot()
	// 从后往前找：最近一条 Synthetic user（我们的注入）之后，是否还有真人 user
	lastSynthetic := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser && msgs[i].Meta.Synthetic {
			lastSynthetic = i
			break
		}
	}
	if lastSynthetic < 0 {
		return false // 没注入过，谈不上"注入后被人工打断"
	}
	for j := lastSynthetic + 1; j < len(msgs); j++ {
		if msgs[j].Role == RoleUser && !msgs[j].Meta.Synthetic {
			return true
		}
	}
	return false
}
