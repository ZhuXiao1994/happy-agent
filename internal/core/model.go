package core

import "context"

// ModelDelta 是模型流式增量（core 层定义，避免 core -> llm 的循环依赖）。
type ModelDelta struct {
	Text       string
	ToolIndex  int
	ToolID     string
	ToolName   string
	ToolArgs   string
	UsageIn    int
	UsageOut   int
	CacheRead  int // 供应商返回的缓存命中输入 token（如 prompt_tokens_details.cached_tokens / prompt_cache_hit_tokens）
	CacheWrite int // 供应商返回的缓存写入 token（如有）
	HasUsage   bool
	Stop       string // "stop" | "length" | "tool_calls" | "content_filter" | ""
	Err        error
}

// ModelRequest 是发给模型的一次请求（core 层定义）。
type ModelRequest struct {
	Model       string
	System      string
	Messages    []Message
	Tools       []ToolSpec
	MaxTokens   int
	Temperature float64
	// ReasoningEffort 是思考深度：""/"off"/"low"/"medium"/"high"。
	ReasoningEffort string
}

// Model 是 core 依赖的模型接口（由 llm.Provider 适配）。
type Model interface {
	Name() string
	// Stream 返回只读通道，必被关闭；ctx 取消时尽快关闭。
	Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error)
}
