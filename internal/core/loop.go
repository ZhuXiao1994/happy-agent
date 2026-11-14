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
	// SummarizerFor 是动态摘要路由钩子（可选）。设置后每次摘要优先用它返回的
	// Summarizer（例如"最后真正答话的那个模型"），返回 nil 则回退到 Summarizer。
	// 参照 DSH：用最后答话的路由摘要，避免用"首个请求就溢出的模型"总结自己的溢出。
	SummarizerFor func() *Summarizer
	// CompactionRetries 是单次压缩最多迭代几轮（0 => 1，即最多压 2 次）。
	// 每轮压完重新计量，降到阈值以下即停；仍超则再压一轮，直至用尽重试。
	CompactionRetries int
	// SessionID 用于 guard 计数隔离。
	SessionID string
	MaxTurns  int  // 0 => 200
	MaxTokens int  // 单次输出上限
	PlanMode  bool // true => 只暴露只读工具
	OnEvent   func(Event)
	// ReasoningEffort 是思考深度（""/"off"/"low"/"medium"/"high"），透传给模型请求。
	ReasoningEffort string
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

// SetReasoningEffort 设置思考深度（""/"off"/"low"/"medium"/"high"），下一次请求生效。
func (s *Session) SetReasoningEffort(level string) { s.cfg.ReasoningEffort = level }

// ReasoningEffort 返回当前思考深度。
func (s *Session) ReasoningEffort() string { return s.cfg.ReasoningEffort }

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

	res.After = tokensOf(s.history.Snapshot())
	if res.Changed {
		s.emit(compactedEvent(s.turn, fmt.Sprintf("上下文已压缩：%d → %d token", before, res.After)))
	}
	return res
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
	sm := s.summaryModel()
	if sm == nil {
		return "", false
	}
	msgs := s.history.Snapshot()
	head, tail := SplitForSummaryByTokens(msgs, retain)
	if len(head) == 0 {
		return "", false
	}
	sum, err := sm.Summarize(ctx, s.lastSummary, head)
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

// defaultTurnMaxDuration 是单轮任务的默认墙钟上限。
// 依据：实测正常任务最长 240s，给 30 分钟足够宽松。
const defaultTurnMaxDuration = 30 * time.Minute

// Run 处理一条用户消息，推进主循环直到自然完成或触发终止条件（docs/02 §3-4）。
func (s *Session) Run(ctx context.Context, userText string) TurnResult {
	s.history.Append(Message{Role: RoleUser, Text: userText, Meta: Meta{Timestamp: now()}})
	s.emit(turnStartedEvent(s.turn + 1))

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
		r := newTurnResult(reason, turnsRun, turnInTokens, turnOutTokens)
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
			s.emit(turnFinishedEvent(&r))
			return r
		default:
		}

		if turnsRun >= s.cfg.MaxTurns {
			r := finish("max-turns", fmt.Sprintf("（已达轮次上限 %d，停止）", s.cfg.MaxTurns))
			s.emit(turnFinishedEvent(&r))
			return r
		}

		if time.Now().After(deadline) {
			r := finish("turn-timeout", fmt.Sprintf(
				"（本轮已运行超过 %s，停止。长任务请用 goal 模式，或拆成更小的步骤）", maxDur))
			s.emit(turnFinishedEvent(&r))
			return r
		}

		// T5：累计成本超预算则停止（默认关闭，Budget<=0 时不生效）
		if s.cost != nil && s.cost.Exceeded() {
			r := finish("budget-exceeded",
				fmt.Sprintf("（已达成本预算上限 $%.4f，停止）", s.cost.Budget))
			s.emit(turnFinishedEvent(&r))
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
			Model:           s.cfg.Model.Name(),
			System:          s.cfg.System,
			Messages:        msgs,
			Tools:           specs,
			MaxTokens:       s.cfg.MaxTokens,
			Temperature:     0,
			ReasoningEffort: s.cfg.ReasoningEffort,
		}
		if s.cfg.RequestHook != nil {
			s.cfg.RequestHook(req)
		}

		res, err := s.callModel(ctx, req, s.turn)
		turnInTokens += res.Usage.InputTokens
		turnOutTokens += res.Usage.OutputTokens
		if err != nil {
			// 出错/取消时把**这一轮已收到的文本**并入产出。
			if res.Text != "" {
				progress.WriteString(res.Text)
				progress.WriteString("\n")
			}
			// ctx 取消（用户 Ctrl+C）→ 报"已取消"。
			if ctx.Err() != nil {
				r := finish("canceled", "")
				s.emit(turnFinishedEvent(&r))
				return r
			}
			// 里程碑 206：破甲开启 + 已收到部分内容 + 网关中途断流（sse read / body closed）
			// → 不直接报错结束，而是注入"继续"续写。很多中转网关对敏感长内容会在写一半时
			// 掐断连接；直接结束等于交付半截。把它当"截断续写"处理。
			if s.cfg.Guard != nil && res.Text != "" && !s.hasHumanMessageThisTurn() &&
				guardShouldContinue(s.cfg.Guard, s.cfg.SessionID, s.turn, "max-tokens") {
				if next := guardText(s.cfg.Guard); next != "" {
					// 先把已收到的部分作为 assistant 消息入库，保证续写接得上。
					s.history.Append(Message{Role: RoleAssistant, Text: res.Text, Meta: Meta{Timestamp: now(), Model: req.Model}})
					s.history.Append(Message{
						Role: RoleUser, Text: next,
						Meta: Meta{Timestamp: now(), Synthetic: true, Origin: Origin{Kind: "pojia", Form: "continue"}},
					})
					s.emit(pojiaInjectedEvent(s.turn, next))
					s.emit(errorEvent(s.turn, fmt.Errorf("连接中途断开，已自动续写：%v", err)))
					stall.reset()
					continue
				}
			}
			r := finish("error", "")
			r.Err = err
			s.emit(errorEvent(s.turn, err))
			s.emit(turnFinishedEvent(&r))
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
				s.emit(pojiaInjectedEvent(s.turn, next))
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
					s.emit(pojiaInjectedEvent(s.turn, text))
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
				r := newTurnResult("empty-response", turnsRun, turnInTokens, turnOutTokens)
				r.Final = "（模型返回了空响应：finish_reason=stop 但没有内容。" +
					"可能原因：请求被上游过滤、模型过载、或该 provider 对该内容返回空。" +
					"可以重试一次，或换个模型/provider）"
				s.emit(turnFinishedEvent(&r))
				return r
			}
			r := newTurnResult("completed", turnsRun, turnInTokens, turnOutTokens)
			r.Final = res.Text
			s.emit(turnFinishedEvent(&r))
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

			s.emit(toolStartEvent(s.turn, call.ID, call.Name, string(call.Args)))
			out, ok := s.cfg.Tools.Exec(ctx, call.Name, call.Args)
			if !ok {
				// 模型调了不存在的工具时，光说"unknown tool"帮不上忙——
				// 它只能再猜一次，白白消耗一轮。
				//
				// 缺陷（里程碑 149）：原来只回 "unknown tool: X"，
				// 而模型最容易犯的错是**工具名大小写/别名不匹配**（read vs Read、bash vs Bash）。
				// 把可用工具名列出来，模型下一轮就能直接改对。
				// 同理，拼错了还能给出最接近的一个。
				avail := s.toolNames()
				msg := "unknown tool: " + call.Name + "；可用工具: " + strings.Join(avail, ", ")
				if near := closestName(call.Name, avail); near != "" {
					msg += "。你要用的是不是 " + near + "?"
				}
				out = ToolOutcome{Content: msg, IsError: true,
					Summary: "未知工具 " + call.Name}
			}
			s.history.Append(Message{Role: RoleTool, ToolResult: &ToolResult{
				CallID: call.ID, Content: out.Content, IsError: out.IsError,
			}, Meta: Meta{Timestamp: now()}})
			s.emit(toolEndEvent(s.turn, call.ID, call.Name, out.Summary, out.Content, out.IsError))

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
				s.emit(turnFinishedEvent(&r))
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
				s.emit(turnFinishedEvent(&r))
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
	// 首字超时：网关连上却一个 delta 都不吐时，原来会无限等（只靠 30 分钟墙钟兜底，
	// 用户盯着"请求中"干等到崩溃）。里程碑 205：首字若在 firstTokenTimeout 内没到，
	// 主动取消并报错。收到第一个事件后停表（之后靠 HTTP 层的流 idle 超时）。
	firstTokenTimeout := 90 * time.Second
	firstTimer := time.NewTimer(firstTokenTimeout)
	defer firstTimer.Stop()
	gotFirst := false
	for {
		var d ModelDelta
		var ok bool
		select {
		case d, ok = <-stream:
			if !ok {
				// 流正常关闭。
				goto streamDone
			}
		case <-firstTimer.C:
			if !gotFirst {
				return res, fmt.Errorf("模型首字超时（%s 内无任何输出）——网关可能挂起或过滤了该请求，可换 provider 重试", firstTokenTimeout)
			}
			// 已收到过首字则不该走到这（timer 已停），保险继续等。
			continue
		}
		if !gotFirst {
			gotFirst = true
			firstTimer.Stop()
		}
		_ = d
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
			s.emit(usageEvent(turn, d.UsageIn, d.UsageOut))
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
streamDone:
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
		s.emit(textDoneEvent(turn, res.Text))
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
