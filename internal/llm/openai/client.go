// Package openai 实现 OpenAI 兼容 chat/completions 的流式客户端。
// 覆盖 DeepSeek / OpenAI / Ollama / vLLM 等 99% 端点（docs/06 §1）。
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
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
		HTTP:    newHTTPClient(),
		model:   model,
	}
}

// newHTTPClient 返回带超时保护的 HTTP client。
//
// 不能给整个请求设 Timeout：流式响应可能持续几分钟（长回答），
// 整体超时会把正常的长输出切断。
// 正确的做法是分开设：
//   - ResponseHeaderTimeout：服务端多久内必须开始返回（防"连上了但不说话"）
//   - 建立连接超时：防 dial 阶段挂住
//
// 真实缺陷：原实现直接用 http.DefaultClient（零超时），
// 服务端接受连接后挂起时，程序会无限期卡住且毫无提示。
func newHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second, // 建连
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		// 关键：服务端必须在 2 分钟内开始响应（含首字节）。
		// 大模型首 token 延迟通常 < 30s，2 分钟足够宽松。
		ResponseHeaderTimeout: 2 * time.Minute,
	}
	return &http.Client{Transport: tr}
}

func (c *Client) Name() string { return "openai" }
func (c *Client) Caps() llm.Caps {
	return llm.Caps{SupportsTools: true, ContextWindow: 64000, MaxOutput: 8192}
}

type wireMessage struct {
	Role string `json:"role"`
	// Content 可以是：
	//   - string：纯文本（绝大多数消息）；
	//   - []wireContentPart：多模态消息（文本段 + 图片段，T7 图片上传）。
	// 用 any 承载，序列化时 string 原样输出、切片输出为数组——
	// 这样对"不支持多模态"的现有行为零影响（纯文本仍是 string）。
	Content    any            `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// wireContentPart 是多模态 content 数组的一段。
//
// 文本段：{type:"text", text:"..."}
// 图片段：{type:"image_url", image_url:{url:"data:image/png;base64,..."}}
// （OpenAI 兼容协议的标准形态，DeepSeek/多数网关一致。）
type wireContentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

type wireImageURL struct {
	URL string `json:"url"`
	// Detail 可选：low/high/auto。留空由服务端决定。
	Detail string `json:"detail,omitempty"`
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
	// ReasoningEffort：OpenAI 兼容的思考深度（low/medium/high）。空则不发送。
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Thinking：DeepSeek 等用 {type:"enabled"/"disabled"} 表达开关。仅当需要时才发。
	Thinking *thinkingObj `json:"thinking,omitempty"`
}

type thinkingObj struct {
	Type string `json:"type"`
}

// isDeepSeek 判断模型是否走 DeepSeek 系（需要 thinking 开关而非 reasoning_effort）。
func isDeepSeek(model string) bool {
	return strings.Contains(strings.ToLower(model), "deepseek")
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
		PromptTokens             int `json:"prompt_tokens"`
		CompletionTokens         int `json:"completion_tokens"`
		PromptCacheHitTokens     int `json:"prompt_cache_hit_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		PromptTokensDetails      *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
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
			out = append(out, wireMessage{Role: "user", Content: userContent(m)})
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

// userContent 把一条 user 消息转成 wire content：
//   - 无图片 → 纯字符串（与原行为完全一致）；
//   - 有图片 → []wireContentPart（文本段在前，图片段在后），OpenAI 多模态标准形态。
//
// 图片以 data URL 内联（base64），不依赖外部可访问 URL——因为用户上传的是本地文件。
func userContent(m core.Message) any {
	if len(m.Images) == 0 {
		return m.Text
	}
	parts := make([]wireContentPart, 0, len(m.Images)+1)
	if m.Text != "" {
		parts = append(parts, wireContentPart{Type: "text", Text: m.Text})
	}
	for _, im := range m.Images {
		mt := im.MediaType
		if mt == "" {
			mt = "image/png"
		}
		dataURL := "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(im.Data)
		parts = append(parts, wireContentPart{
			Type:     "image_url",
			ImageURL: &wireImageURL{URL: dataURL},
		})
	}
	// 若只有图片没有文本，也补一个空文本段——某些服务端要求至少一个 text 段。
	if len(parts) == 0 || (len(m.Images) > 0 && m.Text == "") {
		parts = append([]wireContentPart{{Type: "text", Text: ""}}, parts...)
	}
	return parts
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
	// 思考深度：标准 reasoning_effort（low/medium/high）。
	// "off" 不发送 reasoning_effort（等价默认关闭），但对 deepseek 显式发 disabled。
	if req.ReasoningEffort != "" && req.ReasoningEffort != "off" {
		wr.ReasoningEffort = req.ReasoningEffort
	}
	if isDeepSeek(req.Model) && req.ReasoningEffort != "" {
		typ := "enabled"
		if req.ReasoningEffort == "off" {
			typ = "disabled"
		}
		wr.Thinking = &thinkingObj{Type: typ}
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
		// 里程碑 172：provider 的错误响应体里**可能回显 api key**
		// （实测 DeepSeek 的 401 会写 "Your api key: sk-xxx is invalid"）。
		// 用户截图求助或把日志贴到 issue 时，key 就泄露了。
		// 转述前先脱敏——这是我们能做的保护。
		body := strings.TrimSpace(string(msg))
		hint := httpStatusHint(resp.StatusCode)
		// 里程碑 176：400 是个筐，实际原因差别很大。
		// 实测遇到 "You have insufficient credits"，而我们的通用提示
		// 在说"检查模型名或上下文窗口"——完全不相关，用户会被带偏。
		// 响应体里有真实原因，据此给针对性建议。
		if specific := bodyHint(body); specific != "" {
			hint = specific
		}
		return nil, fmt.Errorf("provider HTTP %d: %s\n%s",
			resp.StatusCode, core.RedactSecrets(body), hint)
	}

	ch := make(chan llm.Delta, 1)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		// 空闲看门狗：两次读之间超过阈值就关掉 body，
		// 让 scanner.Scan() 立刻返回错误，避免无限挂起。
		var lastActive atomic.Int64
		lastActive.Store(time.Now().UnixNano())
		watchDone := make(chan struct{})
		go func() {
			tk := time.NewTicker(streamIdleTimeout / 4)
			defer tk.Stop()
			for {
				select {
				case <-watchDone:
					return
				case <-ctx.Done():
					// 取消时立刻关闭响应体，打断阻塞在读流上的 scanner.Scan()，停止后台流量消耗（P1-02）。
					resp.Body.Close()
					return
				case <-tk.C:
					idle := time.Since(time.Unix(0, lastActive.Load()))
					if idle > streamIdleTimeout {
						resp.Body.Close()
						return
					}
				}
			}
		}()
		parseSSE(ctx, newActivityReader(resp.Body, &lastActive), ch)
		close(watchDone)
	}()
	return ch, nil
}

// activityReader 在每次读到数据时更新活动时间戳（供空闲看门狗使用）。
type activityReader struct {
	r      io.Reader
	active *atomic.Int64
}

func newActivityReader(r io.Reader, active *atomic.Int64) *activityReader {
	return &activityReader{r: r, active: active}
}

func (a *activityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 {
		a.active.Store(time.Now().UnixNano())
	}
	return n, err
}

// streamIdleTimeout 是流式响应两次数据之间的最长等待。
//
// 覆盖场景：服务端已开始返回、随后卡住不动（网关超时、进程挂起）。
// 只靠 ResponseHeaderTimeout 抓不到这种情况——header 早已返回。
const streamIdleTimeout = 90 * time.Second

// doWithRetry 在连接失败或 5xx/429 时重试。
//
// 真实痛点：长任务里一次网络抖动会毁掉整轮。
// 这里只覆盖**建立连接**阶段（尚未产生任何流式输出），重试完全安全。
func (c *Client) doWithRetry(ctx context.Context, req *http.Request) (*http.Response, error) {
	const maxAttempts = 3
	var lastErr error

	// 整条重试链的总时限。
	//
	// 真实缺陷（里程碑 79/80）：单次可能耗掉 2 分钟 ResponseHeaderTimeout
	// + 30 秒连接 + 15 秒 TLS；3 次重试叠加后，用户实测**等了 8 分钟**。
	//
	// 里程碑 80 的补充修正：只在循环头检查 deadline 是**不够的**——
	// c.HTTP.Do 会阻塞满 2 分钟，而它不会因为"总预算快用完"提前返回。
	// 实测 3 分钟预算仍然跑成了 6 分钟。
	// 现在用 context.WithDeadline 让预算真正作用到每个请求上。
	const retryBudget = 3 * time.Minute
	deadline := time.Now().Add(retryBudget)
	tooLong := func() bool { return time.Now().After(deadline) }

	// 包一层带总预算的 ctx；重试中途超出会被 Do 直接打断。
	//
	// 注意：**不能 defer cancelReq()**。
	// Stream() 拿到 response 后立刻返回，body 的读取在 goroutine 里异步进行；
	// 这里如果 cancel，会连带取消响应体，流刚读一块就断。
	// 只在提前返回（失败路径）时手动取消。
	reqCtx, cancelReq := context.WithDeadline(ctx, deadline)
	ok := false
	defer func() {
		if !ok {
			cancelReq()
		}
	}()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if tooLong() {
			if lastErr != nil {
				return nil, fmt.Errorf("重试总时长超过 %s：%w", retryBudget, lastErr)
			}
			return nil, fmt.Errorf("重试总时长超过 %s", retryBudget)
		}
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
		// 每次用**原始** req 挂上总预算 ctx：超了立刻断，不再空等单次超时。
		// 注意不能直接用 req.WithContext 覆盖 req——那会让下面的
		// req.GetBody 重建逻辑失效（WithContext 返回的是新对象）。
		attemptReq := req.WithContext(reqCtx)
		if attempt > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			attemptReq.Body = body
		}
		resp, err := c.HTTP.Do(attemptReq)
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
			lastErr = fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, core.RedactSecrets(strings.TrimSpace(string(body))))
			continue
		}
		ok = true
		return resp, nil
	}
	if lastErr != nil {
		return nil, friendlyConnErr(c.BaseURL, fmt.Errorf("重试 %d 次后仍失败: %w", maxAttempts, lastErr))
	}
	return nil, fmt.Errorf("重试 %d 次后仍失败", maxAttempts)
}

// sendDelta 在监听 ctx.Done() 的前提下发送流式增量，防止上层取消退出后 goroutine 泄漏（P1-02）。
func sendDelta(ctx context.Context, ch chan<- llm.Delta, d llm.Delta) bool {
	select {
	case ch <- d:
		return true
	case <-ctx.Done():
		return false
	}
}

// sendCancelErr 在取消退出时尽量投递一次 ctx.Err()（兼顾阻塞消费方与提前退出消费方）。
func sendCancelErr(ch chan<- llm.Delta, err error) {
	select {
	case ch <- llm.Delta{Err: err}:
	case <-time.After(20 * time.Millisecond):
	}
}

// parseSSE 解析 data: 行并转成 Delta（docs/06 §2.2）。
func parseSSE(ctx context.Context, r io.Reader, ch chan<- llm.Delta) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	dirtyLines := 0
	sawFinish := false
	for sc.Scan() {
		if ctx.Err() != nil {
			sendDelta(context.Background(), ch, llm.Delta{Err: ctx.Err()})
			return
		}
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			// [DONE] 是协议层传输结束标记，不是语义层 finish_reason（P1-01）：
			// - 若已收到明确的 finish_reason，绝不能再补发 StopEnd 覆盖它；
			// - 若从未收到 finish_reason，发出 StopUnknown 保留不确定状态，而不是强行变成功。
			if !sawFinish {
				if !sendDelta(ctx, ch, llm.Delta{StopReason: llm.StopUnknown}) {
					return
				}
			}
			warnDirty(ctx, ch, dirtyLines)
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
			sendDelta(ctx, ch, llm.Delta{Err: fmt.Errorf("provider error: %s (%s)", sp.Error.Message, sp.Error.Type)})
			return
		}
		for _, choice := range sp.Choices {
			if choice.Delta.Content != "" {
				if !sendDelta(ctx, ch, llm.Delta{Text: choice.Delta.Content}) {
					return
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				if !sendDelta(ctx, ch, llm.Delta{ToolCall: &llm.ToolCallDelta{
					Index: tc.Index, ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments,
				}}) {
					return
				}
			}
			if choice.FinishReason != "" {
				sawFinish = true
				if !sendDelta(ctx, ch, llm.Delta{StopReason: mapFinish(choice.FinishReason)}) {
					return
				}
			}
		}
		if sp.Usage != nil {
			cacheRead := sp.Usage.PromptCacheHitTokens
			if sp.Usage.PromptTokensDetails != nil && sp.Usage.PromptTokensDetails.CachedTokens > cacheRead {
				cacheRead = sp.Usage.PromptTokensDetails.CachedTokens
			}
			if sp.Usage.CacheReadInputTokens > cacheRead {
				cacheRead = sp.Usage.CacheReadInputTokens
			}
			if !sendDelta(ctx, ch, llm.Delta{Usage: &llm.Usage{
				InputTokens:      sp.Usage.PromptTokens,
				OutputTokens:     sp.Usage.CompletionTokens,
				CacheReadTokens:  cacheRead,
				CacheWriteTokens: sp.Usage.CacheCreationInputTokens,
			}}) {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			sendCancelErr(ch, ctx.Err())
			return
		}
		// 看门狗主动关掉 body 时会报 "use of closed network connection"，
		// 那是我们自己的超时，翻译成用户能理解的话。
		if strings.Contains(err.Error(), "use of closed network connection") ||
			strings.Contains(err.Error(), "connection reset") {
			sendDelta(ctx, ch, llm.Delta{Err: fmt.Errorf(
				"流式响应中断：服务端超过 %s 没有发送数据（或连接被重置）。可能是网络不稳定或服务端超时",
				streamIdleTimeout)})
			return
		}
		sendDelta(ctx, ch, llm.Delta{Err: fmt.Errorf("sse read: %w", err)})
		return
	}
	if ctx.Err() != nil {
		sendCancelErr(ch, ctx.Err())
		return
	}
	warnDirty(ctx, ch, dirtyLines)
	// 流自然结束但没有 finish_reason：连接在中途断了。
	if !sawFinish {
		sendDelta(ctx, ch, llm.Delta{Err: fmt.Errorf("sse: 流在中途结束（未收到 finish_reason），响应可能不完整")})
	}
}

// warnDirty 在流结束（含 [DONE]）时告警脏行数量，避免静默丢失 finish_reason。
func warnDirty(ctx context.Context, ch chan<- llm.Delta, dirty int) {
	if dirty > 0 {
		sendDelta(ctx, ch, llm.Delta{Err: fmt.Errorf("sse: 跳过 %d 条无法解析的 data 行（可能丢失 finish_reason）", dirty)})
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
		if strings.TrimSpace(s) == "" {
			return llm.StopNone
		}
		return llm.StopUnknown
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

	// 超时类错误：服务可达但不响应，和"没启动"是两回事
	if strings.Contains(msg, "timeout awaiting response headers") ||
		strings.Contains(msg, "context deadline exceeded") {
		return fmt.Errorf("%w\n排查：连接已建立但服务端没有及时响应。"+
			"可能是模型过载、请求过大（尝试缩小上下文），或代理/网关超时", err)
	}

	// HTTP 状态错误：服务可达，问题在服务端
	if strings.Contains(msg, "provider HTTP") {
		return fmt.Errorf("%w\n排查：服务已连通，但返回了错误状态。检查模型名是否正确、额度是否用完、"+
			"或该模型是否支持原生 tool calling", err)
	}

	if !isLocal {
		// 附上 DNS 诊断。
		//
		// 为什么需要（里程碑 85）：Go 在"连上了但被中间人断开"的情况下
		// 只会返回一个裸 EOF——实测 HTTPS 请求一个不存在的域名，
		// 错误就是 `Post "...": EOF`，没有任何线索。
		//
		// 根因常见于 TUN 模式代理（Clash/sing-box 等）：
		// 它们把**所有**域名劫持到 198.18.0.0/15，不认识的域名直接断连。
		// 用户看到 EOF 无从判断是"域名写错"还是"代理没配好"。
		//
		// 这里把域名解析结果附在错误里——如果解析出 198.18.x.x，
		// 用户立刻能看出"被代理接管了"。
		return fmt.Errorf("无法连接模型端点 %s: %w\n%s\n"+
			"请检查网络与 base_url 配置（happy --dump-config 可查看当前值）",
			baseURL, err, dnsHint(baseURL))
	}
	return fmt.Errorf("无法连接本地模型端点 %s: %w\n"+
		"排查：① 本地服务是否已启动（如 `ollama serve`）② 端口是否一致 "+
		"③ 用 `curl %s/models` 确认可达\n"+
		"注：本地小模型的工具调用支持有限，happy 当前按原生 tool calling 调用，未做提示词降级",
		baseURL, err, strings.TrimSuffix(baseURL, "/"))
}

// dnsHint 解析 baseURL 的域名并生成诊断提示。
//
// 只在连接失败后调用——正常路径不做任何额外网络操作。
// 用途见 friendlyConnErr 里的说明。
func dnsHint(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "诊断：base_url 无法解析为 URL（检查是否漏了 https://）"
	}
	host := u.Hostname()
	if host == "" {
		return "诊断：base_url 里没有域名（检查是否漏了 https:// 和主机名）"
	}
	ips, lookupErr := net.LookupHost(host)
	if lookupErr != nil {
		return fmt.Sprintf("诊断：域名 %s 解析失败（%v）——检查拼写或 DNS 设置", host, lookupErr)
	}
	// RFC 2544 段：TUN 模式代理的典型特征
	proxied := false
	for _, ip := range ips {
		if strings.HasPrefix(ip, "198.18.") || strings.HasPrefix(ip, "198.19.") {
			proxied = true
			break
		}
	}
	if proxied {
		return fmt.Sprintf("诊断：%s 被解析到 %s（198.18.0.0/15 是 TUN 代理的保留段）。\n"+
			"  连接由本地代理接管；如果代理不认识这个域名就会返回 EOF。\n"+
			"  排查：确认代理已连接、该域名在代理规则内，或把代理切到全局/直连再试",
			host, strings.Join(ips, ", "))
	}
	return fmt.Sprintf("诊断：%s 解析到 %s", host, strings.Join(ips, ", "))
}

// httpStatusHint 按状态码给出排查建议。
//
// 动机（里程碑 86）：服务端返回的错误体通常带 code/param，
// 但不同状态码的排查方向完全不同，用户未必知道从哪下手。
// 只加一行动作建议，不重复服务端已有的信息。
func httpStatusHint(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "排查：请求被拒。如果是 unsupported_model，说明该模型不在这个端点上；" +
			"如果是 context_length，把上下文调小或换个窗口更大的模型；" +
			"如果提到 credits/balance/quota，是账户额度用完了，需要充值"
	case http.StatusUnauthorized:
		return "排查：鉴权失败。检查 api_key 是否正确、是否过期，以及它是否属于这个 base_url 的供应商"
	case http.StatusForbidden:
		return "排查：无权限。该 key 存在但不能访问这个模型或端点，检查账号权限与地区限制"
	case http.StatusNotFound:
		return "排查：端点不存在。检查 base_url 是否少了或多了 /v1，以及模型名拼写"
	case http.StatusRequestEntityTooLarge:
		return "排查：请求过大。压缩上下文（/compact 或调小 limits.max_output），或换更大的模型窗口"
	case http.StatusTooManyRequests:
		return "排查：触发限流。降低并发、放慢节奏，或稍后重试（已自动重试过 3 次）"
	}
	if status >= 500 {
		return "排查：供应商服务端错误。通常几分钟内自愈；持续出现请检查该供应商的状态页"
	}
	return ""
}

// bodyHint 从响应体里识别出具体原因，给出针对性的排查建议。
//
// 为什么要单独做（里程碑 176）：400 覆盖的原因太多，
// 按状态码给提示必然有一半是错的。
//
// 只匹配**明确的**关键词，识别不出就返回空串，回退到按状态码的通用提示。
func bodyHint(body string) string {
	l := strings.ToLower(body)
	switch {
	case containsAny(l, "insufficient credit", "insufficient_quota", "quota exceeded",
		"balance", "billing", "payment required", "out of credits"):
		return "排查：账户额度不足。到供应商控制台充值或换一个有额度的 key"
	case containsAny(l, "unsupported_model", "model_not_found", "does not exist", "no such model"):
		return "排查：模型不存在或不可用。检查 model 拼写，以及该供应商是否提供这个模型"
	case containsAny(l, "context_length", "maximum context", "too many tokens", "context window"):
		return "排查：超出上下文窗口。压缩上下文（/compact）或换窗口更大的模型"
	case containsAny(l, "invalid api key", "incorrect api key", "authentication"):
		return "排查：鉴权失败。检查 api_key 是否正确、是否过期"
	case containsAny(l, "rate limit", "too many requests"):
		return "排查：触发限流。稍后重试或降低频率"
	case containsAny(l, "image", "vision", "multimodal", "image_url", "does not support image",
		"not support image", "text-only", "text only"):
		// T7 图片降级：当前模型不支持视觉输入时，明确告诉用户换模型，而不是让它
		// 反复尝试"用脚本读像素"（那会触发一串权限确认，像卡死）。
		return "排查：**当前模型可能不支持图片输入**（视觉/多模态）。请换一个支持视觉的模型，" +
			"或移除图片改用文字描述——不要试图用 Bash 脚本逐像素读图。"
	case containsAny(l, "invalid_request_error", "invalid parameter", "malformed"):
		return "排查：请求参数不合法。可能是该 provider 不支持某个字段，或 tool 定义格式不符"
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
