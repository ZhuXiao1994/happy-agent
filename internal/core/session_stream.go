package core

// 本文件承载单次流式模型调用与 Delta 聚合（从 loop.go 拆出，使 loop.go 聚焦主循环状态机
// 并满足 docs/01 < 500 物理行约束，R-07）。

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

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

// recordModelCall 将单次模型调用统一写入 UsageLedger（冻结当次 provider/model 费率，阶段三）。
func (s *Session) recordModelCall(stage ModelRole, m Model, u Usage, hasUsage bool, dur time.Duration, err error) {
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
	var pricing ModelPricing
	if s.cfg.PricingFor != nil {
		pricing = s.cfg.PricingFor(prov, modelName)
	}
	rec := UsageRecord{
		TaskID:           s.cfg.SessionID,
		Stage:            stage,
		Provider:         prov,
		Model:            modelName,
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		UsageStatus:      status,
		DurationMs:       dur.Milliseconds(),
		ErrorClass:       ClassifyError(err),
	}
	if err != nil {
		rec.ErrorMsg = err.Error()
	}
	_ = s.UsageLedger().Record(rec, pricing)
}

// callModel 流式调用并把文本增量转成事件，聚合工具调用。
func (s *Session) callModel(ctx context.Context, req ModelRequest, turn int) (res ChatResult, retErr error) {
	start := now()
	hasUsage := false
	stage := s.cfg.Stage
	if stage == "" {
		stage = RoleMain
	}
	defer func() {
		s.recordModelCall(stage, s.cfg.Model, res.Usage, hasUsage, now().Sub(start), retErr)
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
			if s.cost != nil {
				s.cost.Add(d.UsageIn, d.UsageOut)
			}
			s.emit(usageEvent(turn, d.UsageIn, d.UsageOut))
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
