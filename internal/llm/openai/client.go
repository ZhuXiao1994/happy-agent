// Package openai 实现 OpenAI 兼容 chat/completions 的流式客户端。
// 覆盖 DeepSeek / OpenAI / Ollama / vLLM 等 99% 端点（docs/06 §1）。
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// Client 是 OpenAI 兼容客户端。
type Client struct {
	BaseURL string // 例：https://api.deepseek.com/v1
	APIKey  string
	HTTP    *http.Client
	model   string
}

// New 创建客户端。
func New(baseURL, apiKey, model string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		HTTP:    http.DefaultClient,
		model:   model,
	}
}

func (c *Client) Name() string { return "openai" }
func (c *Client) Caps() llm.Caps {
	return llm.Caps{SupportsTools: true, ContextWindow: 64000, MaxOutput: 8192}
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	Index    int    `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type wireRequest struct {
	Model         string        `json:"model"`
	Messages      []wireMessage `json:"messages"`
	Tools         []wireTool    `json:"tools,omitempty"`
	Stream        bool          `json:"stream"`
	StreamOptions *streamOpts   `json:"stream_options,omitempty"`
	MaxTokens     int           `json:"max_tokens,omitempty"`
	Temperature   float64       `json:"temperature"`
}

type streamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireDelta struct {
	Content   string         `json:"content"`
	ToolCalls []wireToolCall `json:"tool_calls"`
}

type wireStreamResp struct {
	Choices []struct {
		Delta        wireDelta `json:"delta"`
		FinishReason string    `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func toWireMessages(system string, msgs []core.Message) []wireMessage {
	out := make([]wireMessage, 0, len(msgs)+1)
	if system != "" {
		out = append(out, wireMessage{Role: "system", Content: system})
	}
	for _, m := range msgs {
		switch m.Role {
		case core.RoleUser:
			out = append(out, wireMessage{Role: "user", Content: m.Text})
		case core.RoleAssistant:
			wm := wireMessage{Role: "assistant", Content: m.Text}
			for _, tc := range m.ToolCalls {
				var wt wireToolCall
				wt.ID = tc.ID
				wt.Type = "function"
				wt.Function.Name = tc.Name
				wt.Function.Arguments = string(tc.Args)
				wm.ToolCalls = append(wm.ToolCalls, wt)
			}
			out = append(out, wm)
		case core.RoleTool:
			if m.ToolResult != nil {
				out = append(out, wireMessage{
					Role:       "tool",
					Content:    m.ToolResult.Content,
					ToolCallID: m.ToolResult.CallID,
				})
			}
		}
	}
	return out
}

// Stream 发起流式请求。
func (c *Client) Stream(ctx context.Context, req llm.Request) (<-chan llm.Delta, error) {
	wr := wireRequest{
		Model:         req.Model,
		Messages:      toWireMessages(req.System, req.Messages),
		Stream:        true,
		StreamOptions: &streamOpts{IncludeUsage: true},
		MaxTokens:     req.MaxTokens,
		Temperature:   req.Temperature,
	}
	for _, t := range req.Tools {
		var wt wireTool
		wt.Type = "function"
		wt.Function.Name = t.Name
		wt.Function.Description = t.Description
		wt.Function.Parameters = t.Parameters
		wr.Tools = append(wr.Tools, wt)
	}
	body, err := json.Marshal(wr)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	resp, err := c.doWithRetry(ctx, httpReq)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 若上面提前返回（非 200），关闭 body；正常路径由读流 goroutine 关闭
	}()
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	ch := make(chan llm.Delta)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		parseSSE(ctx, resp.Body, ch)
	}()
	return ch, nil
}

// doWithRetry 在连接失败或 5xx/429 时重试。
//
// 真实痛点：长任务里一次网络抖动会毁掉整轮。
// 这里只覆盖**建立连接**阶段（尚未产生任何流式输出），重试完全安全。
func (c *Client) doWithRetry(ctx context.Context, req *http.Request) (*http.Response, error) {
	const maxAttempts = 3
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			wait := time.Duration(200<<uint(attempt-1)) * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			// 请求体已被消费，需要重建
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				req.Body = body
			}
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, friendlyConnErr(c.BaseURL, err)
			}
			continue // 连接错误一律可重试
		}
		// 5xx 与 429 可重试
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			lastErr = fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			continue
		}
		return resp, nil
	}
	if lastErr != nil {
		return nil, friendlyConnErr(c.BaseURL, fmt.Errorf("重试 %d 次后仍失败: %w", maxAttempts, lastErr))
	}
	return nil, fmt.Errorf("重试 %d 次后仍失败", maxAttempts)
}

// parseSSE 解析 data: 行并转成 Delta（docs/06 §2.2）。
func parseSSE(ctx context.Context, r io.Reader, ch chan<- llm.Delta) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	dirtyLines := 0
	sawFinish := false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			ch <- llm.Delta{StopReason: llm.StopEnd}
			warnDirty(ch, dirtyLines)
			return
		}
		var sp wireStreamResp
		if err := json.Unmarshal([]byte(payload), &sp); err != nil {
			// 容错策略（docs/06 §2.2）：
			// 单条脏行不终止整个流——兼容网关/本地模型会插入心跳、非标准行。
			// 但**不能静默**：记录数量，流结束时若有过脏行则告警，
			// 以免把"finish_reason 丢失"误当成正常结束。
			dirtyLines++
			continue
		}
		if sp.Error != nil {
			ch <- llm.Delta{Err: fmt.Errorf("provider error: %s (%s)", sp.Error.Message, sp.Error.Type)}
			return
		}
		for _, choice := range sp.Choices {
			if choice.Delta.Content != "" {
				ch <- llm.Delta{Text: choice.Delta.Content}
			}
			for _, tc := range choice.Delta.ToolCalls {
				ch <- llm.Delta{ToolCall: &llm.ToolCallDelta{
					Index: tc.Index, ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments,
				}}
			}
			if choice.FinishReason != "" {
				sawFinish = true
				ch <- llm.Delta{StopReason: mapFinish(choice.FinishReason)}
			}
		}
		if sp.Usage != nil {
			ch <- llm.Delta{Usage: &llm.Usage{InputTokens: sp.Usage.PromptTokens, OutputTokens: sp.Usage.CompletionTokens}}
		}
		select {
		case <-ctx.Done():
			ch <- llm.Delta{Err: ctx.Err()}
			return
		default:
		}
	}
	if err := sc.Err(); err != nil {
		ch <- llm.Delta{Err: fmt.Errorf("sse read: %w", err)}
		return
	}
	warnDirty(ch, dirtyLines)
	// 流自然结束但没有 finish_reason：连接在中途断了。
	//
	// 真实缺陷：此前这里静默返回，上层把半截模型输出当成"正常完成"，
	// 用户看到的是被截断的答案却毫无提示。正常结束一定有 finish_reason
	//（stop / length / tool_calls / content_filter），没有就是中断。
	if !sawFinish {
		ch <- llm.Delta{Err: fmt.Errorf("sse: 流在中途结束（未收到 finish_reason），响应可能不完整")}
	}
}

// warnDirty 在流结束（含 [DONE]）时告警脏行数量，避免静默丢失 finish_reason。
func warnDirty(ch chan<- llm.Delta, dirty int) {
	if dirty > 0 {
		ch <- llm.Delta{Err: fmt.Errorf("sse: 跳过 %d 条无法解析的 data 行（可能丢失 finish_reason）", dirty)}
	}
}

func mapFinish(s string) llm.StopReason {
	switch s {
	case "stop":
		return llm.StopEnd
	case "length":
		return llm.StopLength
	case "tool_calls", "function_call":
		return llm.StopToolCalls
	case "content_filter":
		return llm.StopContentFilter
	default:
		return llm.StopNone
	}
}

// friendlyConnErr 把底层连接错误翻译成可操作提示（本地模型端点常见）。
// friendlyConnErr 把底层网络错误翻译成可操作的提示。
//
// 注意区分两类：
//   - 真正的连接失败（dial/refused/timeout）→ 服务可能没启动
//   - HTTP 状态错误（5xx/4xx）→ 服务已启动，是服务端问题
//
// 混为一谈会误导用户（例如 503 时说"服务是否已启动"）。
func friendlyConnErr(baseURL string, err error) error {
	isLocal := strings.Contains(baseURL, "127.0.0.1") || strings.Contains(baseURL, "localhost")
	msg := err.Error()

	// HTTP 状态错误：服务可达，问题在服务端
	if strings.Contains(msg, "provider HTTP") {
		return fmt.Errorf("%w\n排查：服务已连通，但返回了错误状态。检查模型名是否正确、额度是否用完、"+
			"或该模型是否支持原生 tool calling", err)
	}

	if !isLocal {
		return fmt.Errorf("无法连接模型端点 %s: %w\n"+
			"请检查网络与 base_url 配置（happy --dump-config 可查看当前值）", baseURL, err)
	}
	return fmt.Errorf("无法连接本地模型端点 %s: %w\n"+
		"排查：① 本地服务是否已启动（如 `ollama serve`）② 端口是否一致 "+
		"③ 用 `curl %s/models` 确认可达\n"+
		"注：本地小模型的工具调用支持有限，happy 当前按原生 tool calling 调用，未做提示词降级",
		baseURL, err, strings.TrimSuffix(baseURL, "/"))
}
