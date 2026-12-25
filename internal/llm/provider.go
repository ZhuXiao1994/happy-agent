// Package llm 定义模型抽象与实现。
package llm

import (
	"context"
	"encoding/json"

	"happy-agent/internal/core"
)

// Request 是一次模型请求（provider 无关的最小公共集）。
type Request struct {
	Model       string
	System      string
	Messages    []core.Message
	Tools       []core.ToolSpec
	MaxTokens   int
	Temperature float64
	// ReasoningEffort 是思考深度：""（不设置/off）/ "low" / "medium" / "high"。
	// OpenAI 兼容端用 reasoning_effort 字段；DeepSeek 系用 thinking 开关映射（见 openai 客户端）。
	ReasoningEffort string
}

// ToolCallDelta 是流式工具调用的增量。
type ToolCallDelta struct {
	Index int
	ID    string
	Name  string
	Args  string // JSON 片段，逐块累加
}

// Usage 是 token 用量（含可选缓存命中/写入量）。
type Usage struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

// StopReason 是结束原因。
type StopReason string

const (
	StopNone          StopReason = ""
	StopEnd           StopReason = "stop"
	StopLength        StopReason = "length"     // 触发 max_tokens
	StopToolCalls     StopReason = "tool_calls" // 有待执行工具
	StopContentFilter StopReason = "content_filter"
	StopUnknown       StopReason = "unknown" // 协议层结束但缺失或收到无法识别的 finish_reason
)

// mergeStopReason 合并同一条流中先后出现的结束原因，防止低优先级/未知标记覆盖明确语义原因。
func mergeStopReason(prev, next StopReason) StopReason {
	if next == StopNone {
		return prev
	}
	if prev == StopNone || prev == StopUnknown {
		return next
	}
	if next == StopUnknown {
		return prev
	}
	if prev == StopToolCalls {
		return StopToolCalls
	}
	if (prev == StopLength || prev == StopContentFilter) && next == StopEnd {
		return prev
	}
	return next
}

// Delta 是一次流式增量。
type Delta struct {
	Text       string
	ToolCall   *ToolCallDelta
	Usage      *Usage
	StopReason StopReason
	Err        error
}

// Caps 是模型能力表（docs/06 §3）。
type Caps struct {
	SupportsTools     bool
	ParallelToolCalls bool
	ContextWindow     int
	MaxOutput         int
}

// Provider 是模型提供方。
type Provider interface {
	Name() string
	Caps() Caps
	// Stream 返回只读通道，通道必被关闭；ctx 取消时尽快关闭且不再发送。
	Stream(ctx context.Context, req Request) (<-chan Delta, error)
}

// ChatResult 是一次完整响应的聚合结果（由 Collect 生成）。
type ChatResult struct {
	Text       string
	ToolCalls  []core.ToolCall
	StopReason StopReason
	Usage      Usage
}

// Collect 把 Delta 流聚合成 ChatResult。工具调用按 index 拼接。
func Collect(stream <-chan Delta) ChatResult {
	var res ChatResult
	type buf struct {
		id   string
		name string
		args []byte
	}
	bufs := map[int]*buf{}
	order := []int{}

	for d := range stream {
		if d.Err != nil {
			res.StopReason = StopNone
			return res
		}
		res.Text += d.Text
		if d.Usage != nil {
			res.Usage = *d.Usage
		}
		if d.StopReason != StopNone {
			res.StopReason = mergeStopReason(res.StopReason, d.StopReason)
		}
		if d.ToolCall != nil {
			b := bufs[d.ToolCall.Index]
			if b == nil {
				b = &buf{}
				bufs[d.ToolCall.Index] = b
				order = append(order, d.ToolCall.Index)
			}
			if d.ToolCall.ID != "" {
				b.id = d.ToolCall.ID
			}
			if d.ToolCall.Name != "" {
				b.name += d.ToolCall.Name
			}
			b.args = append(b.args, d.ToolCall.Args...)
		}
	}

	for _, idx := range order {
		b := bufs[idx]
		if b.name == "" {
			continue
		}
		args := b.args
		if len(args) == 0 {
			args = []byte("{}")
		} else if !json.Valid(args) {
			args = []byte("{}")
		}
		res.ToolCalls = append(res.ToolCalls, core.ToolCall{
			ID:   b.id,
			Name: b.name,
			Args: json.RawMessage(args),
		})
	}
	if len(res.ToolCalls) > 0 && res.StopReason == StopNone {
		res.StopReason = StopToolCalls
	}
	return res
}
