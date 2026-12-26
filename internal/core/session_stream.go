package core

// 本文件承载单次流式模型调用与 Delta 聚合（从 loop.go 拆出，使 loop.go 聚焦主循环状态机
// 并满足 docs/01 < 500 物理行约束，R-07）。

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"
)

var taskIDSeq uint64

func nextGeneratedTaskID(prefix string) string {
	if prefix == "" {
		prefix = "task"
	}
	n := atomic.AddUint64(&taskIDSeq, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, now().UnixNano(), n)
}

type taskRuntimeCtxKey struct{}

// TaskRuntimeContext 随工具调用 context 传递给探索子代理等下游调用方，
// 确保所有子调用共享同一真实 SessionID / TaskID / CostTracker / UsageLedger。
type TaskRuntimeContext struct {
	SessionID   string
	TaskID      string
	Cost        *CostTracker
	UsageLedger *UsageLedger
	PricingFor  func(provider, model string) ModelPricing
}

func withTaskRuntimeContext(ctx context.Context, rc TaskRuntimeContext) context.Context {
	return context.WithValue(ctx, taskRuntimeCtxKey{}, rc)
}

func taskRuntimeContextFrom(ctx context.Context) (TaskRuntimeContext, bool) {
	if ctx == nil {
		return TaskRuntimeContext{}, false
	}
	rc, ok := ctx.Value(taskRuntimeCtxKey{}).(TaskRuntimeContext)
	return rc, ok
}

// ChatResult 是单次模型流式调用的聚合结果。
type ChatResult struct {
	Text      string
	ToolCalls []ToolCall
	Stop      string
	Usage     Usage
}

// Usage 是 token 用量（含可选缓存命中/写入 token）。
type Usage struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

// resolvePricing 解析某次模型调用应使用的独立费率；
// 优先使用 PricingFor（按 provider/model），未配置时仅在 CostTracker 配置了兜底单价时回退。
func (s *Session) resolvePricing(prov, modelName string) ModelPricing {
	if s.cfg.PricingFor != nil {
		return s.cfg.PricingFor(prov, modelName)
	}
	if s.cost != nil && (s.cost.InputPerMillion > 0 || s.cost.OutputPerMillion > 0) {
		return ModelPricing{
			InputPerMillion:  s.cost.InputPerMillion,
			OutputPerMillion: s.cost.OutputPerMillion,
			Known:            true,
		}
	}
	return ModelPricing{}
}

func (s *Session) activeSessionID() string {
	if s.activeSession != "" {
		return s.activeSession
	}
	return s.cfg.SessionID
}

func (s *Session) activeTaskID() string {
	if s.activeTask != "" {
		return s.activeTask
	}
	if s.cfg.TaskID != "" {
		return s.cfg.TaskID
	}
	return s.cfg.SessionID
}

// BindTaskContext 在当前任务生命周期内显式绑定真实的 sessionID 与 taskID，
// 贯穿主模型、Explore 子代理、Summarizer、Judge、重试与账单；返回 restore 闭包还原原状态。
func (s *Session) BindTaskContext(sessionID, taskID string) (restore func()) {
	prevSess, prevTask := s.activeSession, s.activeTask
	if sessionID != "" {
		s.activeSession = sessionID
	}
	if taskID != "" {
		s.activeTask = taskID
	}
	return func() {
		s.activeSession = prevSess
		s.activeTask = prevTask
	}
}

// SetPlanMode 更新会话只读工具暴露开关，并返回恢复闭包（供任务恢复时临时收紧权限用）。
func (s *Session) SetPlanMode(on bool) (restore func()) {
	prev := s.cfg.PlanMode
	s.cfg.PlanMode = on
	return func() { s.cfg.PlanMode = prev }
}

func (s *Session) toolContext(ctx context.Context) context.Context {
	return withTaskRuntimeContext(ctx, TaskRuntimeContext{
		SessionID:   s.activeSessionID(),
		TaskID:      s.activeTaskID(),
		Cost:        s.cost,
		UsageLedger: s.UsageLedger(),
		PricingFor:  s.cfg.PricingFor,
	})
}

// recordModelCall 将单次模型调用统一写入 UsageLedger 与 CostTracker（单一事实来源，冻结当次独立费率）。
func (s *Session) recordModelCall(stage ModelRole, m Model, u Usage, hasUsage bool, dur time.Duration, err error) {
	s.recordModelCallWithEstimate(stage, m, u, hasUsage, 0, 0, false, dur, err)
}

func (s *Session) recordModelCallWithEstimate(stage ModelRole, m Model, u Usage, hasUsage bool, estIn, estOut int, overrunRisk bool, dur time.Duration, err error) {
	if stage == "" {
		stage = RoleMain
	}
	prov := providerNameOf(m)
	modelName := ""
	if m != nil {
		modelName = m.Name()
	}
	status := UsageUnknown
	if hasUsage {
		status = UsageKnown
	}
	pricing := s.resolvePricing(prov, modelName)
	rec := UsageRecord{
		SessionID:        s.activeSessionID(),
		TaskID:           s.activeTaskID(),
		Stage:            stage,
		Provider:         prov,
		Model:            modelName,
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		UsageStatus:      status,
		OverrunRisk:      overrunRisk,
		DurationMs:       dur.Milliseconds(),
		ErrorClass:       ClassifyError(err),
	}
	// 供应商未返回 usage 但已知费率时，附加保守估算金额（保持 UsageStatus=unknown / CostKnown=false，
	// 不混入 ActualCostUSD，但供预算控制器避免把未知调用静默视为零费用）。
	if !hasUsage && pricing.Known && (estIn > 0 || estOut > 0) {
		if estCost, ok := pricing.ComputeCost(estIn, estOut, 0); ok {
			rec.EstimatedCostUSD = estCost
		}
	}
	if err != nil {
		rec.ErrorMsg = err.Error()
	}
	recorded := s.UsageLedger().Record(rec, pricing)
	if s.cost != nil {
		_ = s.cost.RecordUsage(recorded)
	}
}

// callModel 流式调用并把文本增量转成事件，聚合工具调用。
func (s *Session) callModel(ctx context.Context, req ModelRequest, turn int) (res ChatResult, retErr error) {
	start := now()
	hasUsage := false
	stage := s.cfg.Stage
	if stage == "" {
		stage = RoleMain
	}
	pricing := s.resolvePricing(providerNameOf(s.cfg.Model), s.cfg.Model.Name())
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
		s.recordModelCallWithEstimate(stage, s.cfg.Model, res.Usage, hasUsage, estIn, estOut, overrunRisk, now().Sub(start), retErr)
	}()

	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stream, err := s.cfg.Model.Stream(callCtx, req)
	if err != nil {
		return ChatResult{}, err
	}
	type buf struct {
		id, name string
		args     []byte
	}
	bufs := map[int]*buf{}
	var order []int
	gc := &goalCheckFilter{}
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
				goto streamDone
			}
		case <-ctx.Done():
			return res, ctx.Err()
		case <-firstTimer.C:
			if !gotFirst {
				return res, fmt.Errorf("模型首字超时（%s 内无任何输出）——网关可能挂起或过滤了该请求，可换 provider 重试", firstTokenTimeout)
			}
			continue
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
			visible := d.Text
			if s.hideGoalCheck {
				visible = gc.filter(d.Text)
			}
			if visible != "" {
				s.emit(textEvent(turn, visible))
			}
		}
		if d.HasUsage {
			hasUsage = true
			res.Usage = Usage{
				InputTokens:      d.UsageIn,
				OutputTokens:     d.UsageOut,
				CacheReadTokens:  d.CacheRead,
				CacheWriteTokens: d.CacheWrite,
			}
			s.emit(usageEventWithCache(turn, d.UsageIn, d.UsageOut, d.CacheRead, d.CacheWrite))
		}
		if d.Stop != "" {
			res.Stop = mergeCoreStop(res.Stop, d.Stop)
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
	// 流关闭后必须回头看 ctx：provider 取消时未必发 d.Err，在此兜底（里程碑 72）。
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, nil
}

// abortOnBeforeToolError 在工具执行前的持久化钩子失败时 fail-closed 中止本轮：
// 绝不启动当前及后续工具，并为剩余每个 tool_call 补齐合法的 tool_result。
func (s *Session) abortOnBeforeToolError(remaining []ToolCall, berr error, turnsRun, inTok, outTok int) TurnResult {
	for i, call := range remaining {
		msg := "aborted: skipped after checkpoint persistence failure"
		summary := "检查点持久化失败，已跳过"
		if i == 0 {
			msg = "检查点持久化失败，已阻止执行工具: " + berr.Error()
			summary = "检查点持久化失败，已阻止执行"
		}
		s.history.Append(Message{
			Role: RoleTool,
			ToolResult: &ToolResult{
				CallID:  call.ID,
				Content: msg,
				IsError: true,
			},
			Meta: Meta{Timestamp: now()},
		})
		if i == 0 {
			s.emit(toolEndEvent(s.turn, call.ID, call.Name, summary, msg, true))
		}
	}
	r := newTurnResult("checkpoint-persist-failed", turnsRun, inTok, outTok)
	r.VerifyStatus = VerifyUnknown
	r.Err = berr
	s.emit(turnFinishedEvent(&r))
	return r
}
