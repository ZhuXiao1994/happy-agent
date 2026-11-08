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

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, friendlyConnErr(c.BaseURL, err)
	}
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

// parseSSE 解析 data: 行并转成 Delta（docs/06 §2.2）。
func parseSSE(ctx context.Context, r io.Reader, ch chan<- llm.Delta) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	dirtyLines := 0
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
func friendlyConnErr(baseURL string, err error) error {
	isLocal := strings.Contains(baseURL, "127.0.0.1") || strings.Contains(baseURL, "localhost")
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
