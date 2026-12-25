package llm

import (
	"context"

	"happy-agent/internal/core"
)

// AsModel 把 Provider 适配成 core.Model（core 不依赖 llm，故在此桥接）。
func AsModel(p Provider, model string) core.Model {
	return &modelAdapter{p: p, model: model}
}

type modelAdapter struct {
	p     Provider
	model string
}

func (a *modelAdapter) Name() string         { return a.model }
func (a *modelAdapter) ProviderName() string { return a.p.Name() }

func (a *modelAdapter) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	lreq := Request{
		Model:           req.Model,
		System:          req.System,
		Messages:        req.Messages,
		Tools:           req.Tools,
		MaxTokens:       req.MaxTokens,
		Temperature:     req.Temperature,
		ReasoningEffort: req.ReasoningEffort,
	}
	src, err := a.p.Stream(ctx, lreq)
	if err != nil {
		return nil, err
	}
	out := make(chan core.ModelDelta)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case d, ok := <-src:
				if !ok {
					return
				}
				md := core.ModelDelta{Text: d.Text, Err: d.Err}
				if d.Usage != nil {
					md.HasUsage = true
					md.UsageIn = d.Usage.InputTokens
					md.UsageOut = d.Usage.OutputTokens
					md.CacheRead = d.Usage.CacheReadTokens
					md.CacheWrite = d.Usage.CacheWriteTokens
				}
				if d.StopReason != StopNone {
					md.Stop = string(d.StopReason)
				}
				if d.ToolCall != nil {
					md.ToolIndex = d.ToolCall.Index
					md.ToolID = d.ToolCall.ID
					md.ToolName = d.ToolCall.Name
					md.ToolArgs = d.ToolCall.Args
				}
				select {
				case out <- md:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
