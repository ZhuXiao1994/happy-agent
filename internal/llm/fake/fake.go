package fake

import (
	"context"
	"fmt"
	"sync"

	"happy-agent/internal/llm"
)

// Scripted 是测试用 provider：按调用顺序回放预设响应。
// 无网络、无真实 API，用于 core 单测（docs/02 §7）。
type Scripted struct {
	mu        sync.Mutex
	responses [][]llm.Delta
	calls     []llm.Request
}

// New 用一组脚本化响应构造。
func New(responses ...[]llm.Delta) *Scripted {
	return &Scripted{responses: responses}
}

// FromText 便捷构造：一段纯文本、无工具调用的响应。
func FromText(text string) []llm.Delta {
	return []llm.Delta{
		{Text: text},
		{StopReason: llm.StopEnd, Usage: &llm.Usage{InputTokens: 100, OutputTokens: 10}},
	}
}

// FromToolCall 便捷构造：一次工具调用响应。
func FromToolCall(id, name, args string) []llm.Delta {
	return []llm.Delta{
		{ToolCall: &llm.ToolCallDelta{Index: 0, ID: id, Name: name, Args: args}},
		{StopReason: llm.StopToolCalls, Usage: &llm.Usage{InputTokens: 100, OutputTokens: 20}},
	}
}

// FromLength 便捷构造：被 max_tokens 截断。
func FromLength(text string) []llm.Delta {
	return []llm.Delta{
		{Text: text},
		{StopReason: llm.StopLength},
	}
}

func (s *Scripted) Name() string { return "fake" }
func (s *Scripted) Caps() llm.Caps {
	return llm.Caps{SupportsTools: true, ParallelToolCalls: true, ContextWindow: 64000, MaxOutput: 8192}
}

// Calls 返回已接收的请求（用于断言消息序列）。
func (s *Scripted) Calls() []llm.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]llm.Request, len(s.calls))
	copy(out, s.calls)
	return out
}

func (s *Scripted) Stream(ctx context.Context, req llm.Request) (<-chan llm.Delta, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	idx := len(s.calls) - 1
	s.mu.Unlock()

	ch := make(chan llm.Delta)
	go func() {
		defer close(ch)
		if idx >= len(s.responses) {
			ch <- llm.Delta{Err: fmt.Errorf("fake: no scripted response #%d", idx)}
			return
		}
		for _, d := range s.responses[idx] {
			select {
			case <-ctx.Done():
				ch <- llm.Delta{Err: ctx.Err()}
				return
			case ch <- d:
			}
		}
	}()
	return ch, nil
}
